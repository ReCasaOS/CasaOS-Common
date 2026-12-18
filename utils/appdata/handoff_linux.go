package appdata

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// CloneLogicalBindSource prepares a detached, non-recursive bind of the exact
// verified source descriptor. The caller owns the returned descriptor. It must
// attach it to a protected daemon-visible mountpoint and retain that mount for
// the consumer's full lifetime. Neither this function nor a detached mount
// establishes daemon readiness or enables managed enrollment.
func (l *ReadyLease) CloneLogicalBindSource(source string) (*os.File, error) {
	f, err := l.OpenLogicalBindSource(source)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var before unix.Statx_t
	if err := bindSourceStat(f, &before); err != nil {
		return nil, err
	}
	cloned, err := unix.OpenTree(int(f.Fd()), "", unix.AT_EMPTY_PATH|unix.OPEN_TREE_CLONE|unix.OPEN_TREE_CLOEXEC)
	if err != nil {
		return nil, err
	}
	mount := os.NewFile(uintptr(cloned), source)
	var after unix.Statx_t
	if err := bindSourceStat(mount, &after); err != nil {
		mount.Close()
		return nil, err
	}
	if before.Ino != after.Ino || before.Dev_major != after.Dev_major || before.Dev_minor != after.Dev_minor ||
		before.Mode&unix.S_IFMT != after.Mode&unix.S_IFMT || before.Mnt_id == after.Mnt_id {
		mount.Close()
		return nil, errors.New("detached bind does not match verified source")
	}
	return mount, nil
}

func bindSourceStat(f *os.File, st *unix.Statx_t) error {
	const mask = unix.STATX_MNT_ID | unix.STATX_TYPE | unix.STATX_INO
	if err := unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH|unix.AT_SYMLINK_NOFOLLOW, mask, st); err != nil {
		return err
	}
	kind := st.Mode & unix.S_IFMT
	if st.Mask&mask != mask || (kind != unix.S_IFDIR && kind != unix.S_IFREG) {
		return errors.New("bind source identity unavailable")
	}
	return nil
}
