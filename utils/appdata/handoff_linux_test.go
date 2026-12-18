package appdata

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestDetachedBindHandoff0777(t *testing.T) {
	if os.Getenv("RECASAOS_ISOLATED_MOUNT_TEST") != "1" {
		t.Skip("requires an isolated Linux mount namespace")
	}
	base, err := os.MkdirTemp("/run", "appdata-handoff-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0777); err != nil {
		t.Fatal(err)
	}
	logical, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer logical.Close()
	lease := ReadyLease{Logical: logical}
	for _, kind := range []string{"directory", "file"} {
		t.Run(kind, func(t *testing.T) {
			source := filepath.Join(root, kind)
			outside := filepath.Join(base, "outside-"+kind)
			alias := filepath.Join(base, "alias-"+kind)
			witness := func(p string) string { return p }
			if kind == "directory" {
				for _, p := range []string{source, outside, alias} {
					if err := os.Mkdir(p, 0777); err != nil {
						t.Fatal(err)
					}
				}
				witness = func(p string) string { return filepath.Join(p, "witness") }
			} else if err := os.WriteFile(alias, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(witness(source), []byte("approved"), 0777); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(witness(outside), []byte("unrelated"), 0600); err != nil {
				t.Fatal(err)
			}
			cloned, err := lease.CloneLogicalBindSource("/DATA/AppData/" + kind)
			if err != nil {
				t.Fatal(err)
			}
			defer cloned.Close()
			if err := os.Rename(source, source+"-old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, source); err != nil {
				t.Fatal(err)
			}
			if _, err := lease.CloneLogicalBindSource("/DATA/AppData/" + kind); err == nil {
				t.Fatal("replacement symlink accepted")
			}
			// Simulate attaching to a protected daemon-visible path after the
			// original path was replaced. The clone must still be the approved inode.
			if err := unix.MoveMount(int(cloned.Fd()), "", unix.AT_FDCWD, alias, unix.MOVE_MOUNT_F_EMPTY_PATH); err != nil {
				t.Fatal(err)
			}
			defer unix.Unmount(alias, 0)
			if got, err := os.ReadFile(witness(alias)); err != nil || string(got) != "approved" {
				t.Fatalf("redirected bind: %q, %v", got, err)
			}
			if err := os.WriteFile(witness(alias), []byte("updated"), 0600); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(witness(outside)); err != nil || string(got) != "unrelated" {
				t.Fatalf("unrelated source mutated: %q, %v", got, err)
			}
			if got, err := os.ReadFile(witness(source + "-old")); err != nil || string(got) != "updated" {
				t.Fatalf("approved source unchanged: %q, %v", got, err)
			}
		})
	}
}
