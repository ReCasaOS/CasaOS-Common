package appdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	LayoutLockPath = "/var/lib/recasaos-data-directories/lock"
	BootGuardPath  = "/run/recasaos-appdata-guard/guard.ini"
)

type BlockDevice struct {
	Device     string `json:"maj:min"`
	UUID       string `json:"uuid"`
	Type       string `json:"type"`
	Filesystem string `json:"fstype"`
	Removable  bool   `json:"rm"`
	ReadOnly   bool   `json:"ro"`
}

func ReadBlockDevices(ctx context.Context) ([]BlockDevice, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "lsblk", "--json", "--list", "--output", "MAJ:MIN,UUID,TYPE,FSTYPE,RM,RO").Output()
	if err != nil {
		return nil, err
	}
	var inventory struct {
		Devices []BlockDevice `json:"blockdevices"`
	}
	if err := json.Unmarshal(raw, &inventory); err != nil {
		return nil, err
	}
	if len(inventory.Devices) == 0 {
		return nil, errors.New("empty block inventory")
	}
	seen := map[string]bool{}
	for _, block := range inventory.Devices {
		if block.Device == "" || seen[block.Device] {
			return nil, errors.New("missing or duplicate block identity")
		}
		seen[block.Device] = true
	}
	return inventory.Devices, nil
}

// VerifyBlockInventory checks that exactly one supported local writable block
// device carries the selected UUID, then supplies the full UUID inventory.
func VerifyBlockInventory(m Mapping, blocks []BlockDevice) ([]DeviceIdentity, Reason) {
	var identities []DeviceIdentity
	matches := 0
	for _, block := range blocks {
		identities = append(identities, DeviceIdentity{Device: block.Device, UUID: block.UUID})
		if strings.EqualFold(block.UUID, m.FilesystemUUID) {
			matches++
			if block.ReadOnly {
				return nil, ReadOnly
			}
			if block.Removable || (block.Type != "disk" && block.Type != "part") || block.Filesystem != m.FilesystemType {
				return nil, UnsupportedStack
			}
		}
	}
	if matches != 1 {
		return nil, WrongDevice
	}
	return identities, ""
}

type ReadinessError struct{ Reason Reason }

func (e ReadinessError) Error() string { return fmt.Sprintf("AppData unavailable: %s", e.Reason) }

// ReadyLease holds the layout lock and both directory descriptors during a
// managed operation. Legacy installations have no managed descriptors.
type ReadyLease struct {
	Policy          Policy
	Source, Logical *os.File
	lock            *os.File
}

func (l *ReadyLease) Close() {
	for _, f := range []*os.File{l.Logical, l.Source, l.lock} {
		if f != nil {
			f.Close()
		}
	}
}

// VerifyLogicalBindSource checks a source by walking from the verified AppData
// descriptor. Existing links and nested mounts are rejected. A missing suffix
// is allowed only for read-only preflight; it must be opened again when a
// runtime bind is prepared.
func (l *ReadyLease) VerifyLogicalBindSource(source string) error {
	f, err := l.OpenLogicalBindSource(source)
	if f != nil {
		f.Close()
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// OpenLogicalBindSource returns an existing regular file or directory pinned by
// descriptor. Its pathname can change after this call; privileged consumers
// must use the descriptor itself for operations that require stable identity.
func (l *ReadyLease) OpenLogicalBindSource(source string) (*os.File, error) {
	logical, _ := AppData.LogicalPath()
	if l.Logical == nil || filepath.Clean(source) != source || !strings.HasPrefix(source, logical+"/") {
		return nil, errors.New("source is not a normalized managed AppData subpath")
	}
	root, err := ObserveDirectory(l.Logical)
	if err != nil {
		return nil, err
	}
	fd, err := unix.FcntlInt(l.Logical.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		if fd >= 0 {
			unix.Close(fd)
		}
	}()
	parts := strings.Split(strings.TrimPrefix(source, logical+"/"), "/")
	for i, part := range parts {
		flags := unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		}
		next, err := unix.Openat(fd, part, flags, 0)
		if err != nil {
			return nil, err
		}
		unix.Close(fd)
		fd = next
		var st unix.Statx_t
		if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH|unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID|unix.STATX_TYPE, &st); err != nil {
			return nil, err
		}
		kind := st.Mode & unix.S_IFMT
		if st.Mask&(unix.STATX_MNT_ID|unix.STATX_TYPE) != (unix.STATX_MNT_ID|unix.STATX_TYPE) ||
			st.Mnt_id != root.MountID || (kind != unix.S_IFDIR && kind != unix.S_IFREG) {
			return nil, errors.New("managed AppData bind crosses a link, special file or mount")
		}
	}
	f := os.NewFile(uintptr(fd), source)
	fd = -1
	return f, nil
}
func readBootGuard(generation uint64) (uint64, error) {
	raw, err := ReadProtectedRecord(BootGuardPath)
	if err != nil {
		return 0, err
	}
	fields, err := parseRecord(raw, map[string][]string{"boot": {"Generation", "GuardMountID", "BootID", "MountNamespace"}})
	if err != nil {
		return 0, err
	}
	entry := fields["boot"]
	g, err := positiveNumber(entry["Generation"])
	if err != nil || g != generation {
		return 0, errors.New("guard generation mismatch")
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || strings.TrimSpace(string(boot)) != entry["BootID"] {
		return 0, errors.New("guard boot mismatch")
	}
	ns, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil || ns != entry["MountNamespace"] {
		return 0, errors.New("guard namespace mismatch")
	}
	return positiveNumber(entry["GuardMountID"])
}

// CheckReady verifies current managed mounts under a shared lease. A lease
// cannot protect against device failure or an external mount operation, so
// destructive consumers also need descriptor-relative I/O and rechecks.
func CheckReady(ctx context.Context) (_ *ReadyLease, err error) {
	initial := ReadSystemPolicy()
	if initial.State == Legacy {
		return &ReadyLease{}, nil
	}
	fail := func(r Reason) (*ReadyLease, error) { return nil, ReadinessError{Reason: r} }
	if initial.State != Committed {
		return fail(PolicyMismatch)
	}
	lock, err := TryLayoutLease(LayoutLockPath, false)
	if err != nil {
		return fail(PolicyMismatch)
	}
	lease := &ReadyLease{lock: lock}
	defer func() {
		if err != nil {
			lease.Close()
		}
	}()
	snapshot := ReadSystemPolicy()
	if snapshot.State != Committed || snapshot.Policy.Generation != initial.Policy.Generation {
		return fail(PolicyMismatch)
	}
	lease.Policy = snapshot.Policy
	m := snapshot.Policy.Mappings[AppData]
	guard, guardErr := readBootGuard(snapshot.Policy.Generation)
	if guardErr != nil {
		return fail(UnsupportedStack)
	}
	mounts, readErr := ReadMounts()
	if readErr != nil {
		return fail(DeviceMissing)
	}
	blocks, readErr := ReadBlockDevices(ctx)
	if readErr != nil {
		return fail(DeviceMissing)
	}
	disks, reason := VerifyBlockInventory(m, blocks)
	if reason != "" {
		return fail(reason)
	}
	var source, logical Object
	lease.Source, source, err = OpenLayoutDirectory(m.Root)
	if err != nil {
		return fail(DeviceMissing)
	}
	lease.Logical, logical, err = OpenLayoutDirectory("/DATA/AppData")
	if err != nil {
		return fail(DeviceMissing)
	}
	if reason = VerifyMounts(m, mounts, disks, source, logical, guard); reason != "" {
		return fail(reason)
	}
	return lease, nil
}
