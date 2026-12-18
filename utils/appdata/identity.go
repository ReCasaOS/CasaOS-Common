package appdata

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
)

// Mount is the subset of /proc/self/mountinfo needed to check the layout.
type Mount struct {
	ID, Parent                      uint64
	Device, Root, Point, Filesystem string
	ReadOnly                        bool
}

func ParseMountInfo(r io.Reader) ([]Mount, error) {
	var mounts []Mount
	seen := make(map[uint64]bool)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	for scanner.Scan() {
		f := strings.Split(scanner.Text(), " ")
		sep := -1
		for i := 6; i < len(f); i++ {
			if f[i] == "-" {
				sep = i
				break
			}
		}
		if sep < 6 || len(f) != sep+4 {
			return nil, errors.New("malformed mountinfo")
		}
		id, err := positiveNumber(f[0])
		parent, parentErr := strconv.ParseUint(f[1], 10, 64)
		major, minor, ok := strings.Cut(f[2], ":")
		_, majorErr := strconv.ParseUint(major, 10, 32)
		_, minorErr := strconv.ParseUint(minor, 10, 32)
		if err != nil || parentErr != nil || !ok || majorErr != nil || minorErr != nil || seen[id] {
			return nil, errors.New("invalid or duplicate mount identity")
		}
		root, rootErr := decodeMountPath(f[3])
		point, pointErr := decodeMountPath(f[4])
		if rootErr != nil || pointErr != nil || !path.IsAbs(root) || !path.IsAbs(point) {
			return nil, errors.New("invalid mount path")
		}
		seen[id] = true
		mounts = append(mounts, Mount{ID: id, Parent: parent, Device: f[2], Root: root, Point: point, Filesystem: f[sep+1],
			ReadOnly: containsOption(f[5], "ro") || containsOption(f[sep+3], "ro")})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(mounts) == 0 {
		return nil, errors.New("empty mountinfo")
	}
	return mounts, nil
}

func decodeMountPath(s string) (string, error) {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			out.WriteByte(s[i])
			continue
		}
		if i+3 >= len(s) {
			return "", errors.New("truncated mount path escape")
		}
		code := s[i+1 : i+4]
		switch code {
		case "040":
			out.WriteByte(' ')
		case "011":
			out.WriteByte('\t')
		case "012":
			out.WriteByte('\n')
		case "134":
			out.WriteByte('\\')
		default:
			return "", fmt.Errorf("unknown mount path escape %q", code)
		}
		i += 3
	}
	return out.String(), nil
}

func containsOption(options, name string) bool {
	for _, option := range strings.Split(options, ",") {
		if option == name {
			return true
		}
	}
	return false
}

type DeviceIdentity struct {
	Device, UUID string
}

// Object identifies an open directory in the same mount namespace as the table.
type Object struct {
	MountID uint64
	Device  string
	Inode   uint64
}

// VerifySource verifies the currently selected filesystem independently of the
// logical bind. It rejects ambiguous device aliases and nested mount points,
// except for the one already verified logical bind during a readiness check.
func VerifySource(m Mapping, mounts []Mount, disks []DeviceIdentity, physical Object, logicalMountID uint64) (Mount, Reason) {
	var backing Mount
	for _, mount := range mounts {
		if mount.Point == m.MountPoint {
			if backing.ID != 0 {
				return Mount{}, UnsupportedStack
			}
			backing = mount
		}
	}
	if backing.ID == 0 {
		return Mount{}, DeviceMissing
	}
	if backing.ReadOnly {
		return Mount{}, ReadOnly
	}
	if backing.Filesystem != m.FilesystemType || backing.Root != "/" ||
		physical.Device != backing.Device || physical.MountID != backing.ID || physical.Inode == 0 {
		return Mount{}, WrongDevice
	}
	matches := 0
	for _, disk := range disks {
		if strings.EqualFold(disk.UUID, m.FilesystemUUID) {
			matches++
			if disk.Device != backing.Device {
				return Mount{}, WrongDevice
			}
		}
	}
	if matches != 1 {
		return Mount{}, WrongDevice
	}
	if !wholePath(m.MountPoint, m.Root) {
		return Mount{}, PolicyMismatch
	}
	for _, mount := range mounts {
		if mount.ID == backing.ID || mount.ID == logicalMountID {
			continue
		}
		if mount.Device == backing.Device {
			if mount.Point == "/" {
				return Mount{}, WrongDevice
			}
			return Mount{}, UnsupportedStack
		}
		if wholePath(m.MountPoint, mount.Point) {
			return Mount{}, UnsupportedStack
		}
	}
	return backing, ""
}

// VerifyMounts checks an observation. A successful result is only useful while
// the inspected directory handles and layout lease remain held. The caller must
// supply a complete block-device UUID inventory and the owned guard mount ID.
func VerifyMounts(m Mapping, mounts []Mount, disks []DeviceIdentity, physical, logical Object, guardID uint64) Reason {
	logicalPath, _ := AppData.LogicalPath()
	var top, guard Mount
	for _, mount := range mounts {
		if mount.ID == logical.MountID {
			top = mount
		}
		if mount.ID == guardID {
			guard = mount
		}
	}
	backing, reason := VerifySource(m, mounts, disks, physical, top.ID)
	if reason != "" {
		return reason
	}
	if top.ReadOnly {
		return ReadOnly
	}
	relative := strings.TrimPrefix(m.Root, m.MountPoint)
	expectedRoot := path.Join("/", relative)
	if top.ID == 0 || top.Point != logicalPath || top.Filesystem != backing.Filesystem || top.Device != backing.Device ||
		top.Root != expectedRoot || logical.Device != physical.Device || physical.Inode == 0 || logical.Inode != physical.Inode {
		return WrongDevice
	}
	if guard.ID == 0 || guard.ID == top.ID || guard.Point != logicalPath || guard.Filesystem != "tmpfs" ||
		guard.Root != "/" || !guard.ReadOnly || top.Parent != guard.ID {
		return UnsupportedStack
	}
	for _, mount := range mounts {
		if mount.ID == backing.ID || mount.ID == top.ID || mount.ID == guard.ID {
			continue
		}
		if wholePath(logicalPath, mount.Point) {
			return UnsupportedStack
		}
	}
	return ""
}
