//go:build !windows

package systemctl

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestWithoutSystemd(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	fake := `#!/bin/sh
echo "$*" >>"` + calls + `"
case "$*" in
"list-unit-files --no-legend casaos*") printf 'casaos.service enabled\ncasaos-gateway.service disabled\n' ;;
"list-unit-files --no-legend nothing*") exit 1 ;;
"is-active casaos.service") echo active ;;
"is-active casaos-gateway.service") echo inactive; exit 3 ;;
"is-enabled casaos") echo enabled ;;
"is-enabled broken") echo "no dinit" >&2; exit 1 ;;
"stop nosuch") echo "unit nosuch not found" >&2; exit 5 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(fake), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := bootedDir
	bootedDir = filepath.Join(dir, "no-systemd")
	t.Cleanup(func() { bootedDir = old })

	services, err := ListServices("casaos*")
	want := []Service{{Name: "casaos.service", Running: true}, {Name: "casaos-gateway.service"}}
	if err != nil || !reflect.DeepEqual(services, want) {
		t.Fatalf("ListServices: %v %v", services, err)
	}
	if services, err = ListServices("nothing*"); err != nil || len(services) != 0 {
		t.Fatalf("ListServices with no match: %v %v", services, err)
	}
	if enabled, err := IsServiceEnabled("casaos"); err != nil || !enabled {
		t.Fatalf("IsServiceEnabled: %v %v", enabled, err)
	}
	if _, err := IsServiceEnabled("broken"); err == nil || !strings.Contains(err.Error(), "no dinit") {
		t.Fatalf("IsServiceEnabled on a failing systemctl: %v", err)
	}
	if err := StopService("nosuch"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("StopService of an unknown unit: %v", err)
	}

	_ = os.Remove(calls)
	for _, err := range []error{
		EnableService("/x/a.service"), DisableService("a"), StartService("a"),
		StopService("a"), RestartService("a", false), ReloadDaemon(),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(calls)
	if wantCalls := "enable --now /x/a.service\ndisable --now a\nstart a\nstop a\nrestart a\ndaemon-reload\n"; err != nil || string(got) != wantCalls {
		t.Fatalf("calls: %q %v", got, err)
	}
}
