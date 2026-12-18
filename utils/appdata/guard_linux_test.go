package appdata

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestProtectedRecordAndLease(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root in an isolated Linux test environment")
	}
	dir, err := os.MkdirTemp("/run", "appdata-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	record := filepath.Join(dir, "record")
	if err := os.WriteFile(record, []byte(validPolicy), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadProtectedRecord(record); err != nil || string(got) != validPolicy {
		t.Fatalf("read: %q, %v", got, err)
	}
	if _, err := ReadProtectedRecord(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	symlink := filepath.Join(dir, "symlink")
	if err := os.Symlink(record, symlink); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadProtectedRecord(symlink); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unsafe symlink: %v", err)
	}
	hardlink := filepath.Join(dir, "hardlink")
	if err := os.Link(record, hardlink); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadProtectedRecord(record); err == nil {
		t.Fatal("multiply linked record accepted")
	}
	if err := os.Remove(hardlink); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(record, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadProtectedRecord(record); err == nil {
		t.Fatal("public record accepted")
	}
	if err := os.Chmod(record, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadProtectedRecord(filepath.Join(dir, "missing")); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("untrusted parent hid as absence: %v", err)
	}
	if _, err := readOptionalLegacyRecord(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("legacy missing record in writable parent: %v", err)
	}
	if _, err := readOptionalLegacyRecord(record); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("existing insecure record treated as missing: %v", err)
	}
	// Data directories and their parents may retain CasaOS's 0777 mode.
	data := filepath.Join(dir, "data")
	if err := os.Mkdir(data, 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(data, 0777); err != nil {
		t.Fatal(err)
	}
	dataFD, before, err := OpenLayoutDirectory(data)
	if err != nil {
		t.Fatal(err)
	}
	defer dataFD.Close()
	if err := os.Rename(data, data+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(data, 0777); err != nil {
		t.Fatal(err)
	}
	secondFD, after, err := OpenLayoutDirectory(data)
	if err != nil {
		t.Fatal(err)
	}
	defer secondFD.Close()
	if before == after {
		t.Fatal("replacement directory was not detected")
	}
	if pinned, err := ObserveDirectory(dataFD); err != nil || pinned != before {
		t.Fatalf("pinned identity: %#v %v", pinned, err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	handle, observed, err := OpenLayoutDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if observed.MountID == 0 || observed.Inode == 0 || observed.Device == "" {
		t.Fatalf("identity: %#v", observed)
	}
	lease, err := TryLayoutLease(record, false)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if second, err := TryLayoutLease(record, true); !errors.Is(err, unix.EWOULDBLOCK) {
		if second != nil {
			second.Close()
		}
		t.Fatalf("exclusive lease while shared: %v", err)
	}
}

func TestVerifyLogicalBindSource(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "app"), 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(dir, "app", "link")); err != nil {
		t.Fatal(err)
	}
	fd, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer fd.Close()
	lease := ReadyLease{Logical: fd}
	for _, source := range []string{"/DATA/AppData/app", "/DATA/AppData/app/new/child"} {
		if err := lease.VerifyLogicalBindSource(source); err != nil {
			t.Fatalf("%s: %v", source, err)
		}
	}
	for _, source := range []string{"/DATA/AppData", "/DATA/AppData/app/link", "/DATA/AppData/app/link/passwd", "/DATA/AppData/app/../app"} {
		if err := lease.VerifyLogicalBindSource(source); err == nil {
			t.Fatalf("unsafe source accepted: %s", source)
		}
	}
}
