package appdata

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"
)

// GatePath is persistent independent managed-mode evidence. Only LocalStorage
// may provision the drop-in. A package update must preserve it.
const GatePath = "/etc/systemd/system/docker.service.d/90-recasaos-appdata-managed.conf"

const GateContent = "[Service]\nExecStartPre=/usr/bin/casaos-local-storage -check-appdata\n"

// ReadSystemPolicy never interprets an unreadable or unfamiliar gate as absent.
// The effective systemd configuration still needs independent verification.
func ReadSystemPolicy() Snapshot {
	raw, err := ReadProtectedRecord(GatePath)
	gate := GateUnknown
	switch {
	case errors.Is(err, os.ErrNotExist):
		gate = GateAbsent
	case err == nil && bytes.Equal(raw, []byte(GateContent)):
		gate = GatePresent
	}
	reader := ReadProtectedRecord
	if gate == GateAbsent {
		reader = readOptionalLegacyRecord
	}
	return ReadPolicyState(reader, gate)
}

// Old installations may have a root-owned state directory with 0777. When the
// independent, protected managed-mode gate is genuinely absent, establish
// whether a record is absent by opening its existing ancestors without links.
// No bytes from an insecure record are ever accepted. An existing or unreadable
// record remains a configuration conflict.
func readOptionalLegacyRecord(p string) ([]byte, error) {
	raw, err := ReadProtectedRecord(p)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return raw, err
	}
	probe, probeErr := openPath(p, unix.O_RDONLY, false)
	if probe != nil {
		probe.Close()
	}
	if errors.Is(probeErr, os.ErrNotExist) {
		return nil, probeErr
	}
	return nil, err
}

func ReadMounts() ([]Mount, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseMountInfo(f)
}

// openProtected walks trusted root-owned directories without following links.
// Nonblocking opens prevent a hostile file type from hanging a privileged reader.
func openProtected(p string, flags int) (*os.File, error) {
	return openPath(p, flags, true)
}

// Data directory modes are deliberately independent of policy file modes.
// In particular CasaOS creates its standard data directories with 0777.
// An open descriptor pins the inode, but it does not pin the pathname.
func openPath(p string, flags int, protected bool) (*os.File, error) {
	if !path.IsAbs(p) || p == "/" || path.Clean(p) != p {
		return nil, errors.New("invalid protected path")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, part := range parts {
		last := i == len(parts)-1
		openFlags := unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_RDONLY | unix.O_DIRECTORY
		if last {
			openFlags = flags | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
		}
		next, openErr := unix.Openat(fd, part, openFlags, 0)
		unix.Close(fd)
		if openErr != nil {
			return nil, &os.PathError{Op: "openat", Path: p, Err: openErr}
		}
		fd = next
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			unix.Close(fd)
			return nil, err
		}
		if st.Uid != 0 || (protected && st.Mode&0022 != 0) || (!last && st.Mode&unix.S_IFMT != unix.S_IFDIR) {
			unix.Close(fd)
			return nil, errors.New("untrusted path ownership or permissions")
		}
	}
	return os.NewFile(uintptr(fd), p), nil
}

// ReadProtectedRecord is the production reader for policy and fence records.
// Missing entries can only be reported after the existing ancestors were checked.
func ReadProtectedRecord(p string) ([]byte, error) {
	f, err := openProtected(p, unix.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0077 != 0 || st.Nlink != 1 || st.Size > MaxRecordSize {
		return nil, errors.New("untrusted policy record")
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxRecordSize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxRecordSize {
		return nil, errors.New("policy record too large")
	}
	return raw, nil
}

// OpenLayoutDirectory pins an existing root-owned directory, including
// world-writable data directories. It never follows links or creates a path.
// The caller must compare the visible mount identity before and after a mount
// change and hold the layout lease. A writable path is not a trusted pathname.
func OpenLayoutDirectory(p string) (*os.File, Object, error) {
	f, err := openPath(p, unix.O_RDONLY|unix.O_DIRECTORY, false)
	if err != nil {
		return nil, Object{}, err
	}
	obj, err := ObserveDirectory(f)
	if err != nil {
		f.Close()
		return nil, Object{}, err
	}
	return f, obj, nil
}

// ObserveDirectory identifies the pinned directory, even if its pathname has
// been replaced since it was opened.
func ObserveDirectory(f *os.File) (Object, error) {
	var st unix.Statx_t
	err := unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID|unix.STATX_INO|unix.STATX_TYPE, &st)
	if err != nil || st.Mask&(unix.STATX_MNT_ID|unix.STATX_INO) != (unix.STATX_MNT_ID|unix.STATX_INO) {
		if err == nil {
			err = errors.New("mount or inode identity unavailable")
		}
		return Object{}, err
	}
	if st.Mask&unix.STATX_TYPE == 0 || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return Object{}, errors.New("not a directory")
	}
	return Object{MountID: st.Mnt_id, Device: fmt.Sprintf("%d:%d", st.Dev_major, st.Dev_minor), Inode: st.Ino}, nil
}

// TryLayoutLease takes a nonblocking advisory lease on a pre-provisioned
// root-only lock file. The caller implements bounded retry and closes the
// returned file to release the lease. No lock inode is created or replaced.
func TryLayoutLease(lockPath string, exclusive bool) (*os.File, error) {
	f, err := openProtected(lockPath, unix.O_RDWR)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		f.Close()
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0077 != 0 || st.Nlink != 1 {
		f.Close()
		return nil, errors.New("untrusted layout lock")
	}
	operation := unix.LOCK_SH
	if exclusive {
		operation = unix.LOCK_EX
	}
	if err := unix.Flock(int(f.Fd()), operation|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
