package appdata

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
)

const validPolicy = "[policy]\nVersion = 1\nGeneration = 7\n\n[directory.appdata]\nRoot = /media/ssd/apps\nMountPoint = /media/ssd\nFilesystemUUID = abcdef01-1234-5678-abcd-0123456789ab\nFilesystemType = ext4\n"

func TestPolicy(t *testing.T) {
	p, err := ParsePolicy([]byte(validPolicy))
	if err != nil {
		t.Fatal(err)
	}
	m, ok := p.Mappings[AppData]
	if !ok || p.Generation != 7 || m.Root != "/media/ssd/apps" || m.MountPoint != "/media/ssd" {
		t.Fatalf("unexpected policy: %#v", p)
	}
	for _, id := range []DirectoryID{AppData, Documents, Downloads, Gallery, Media} {
		if got, ok := id.LogicalPath(); !ok || !strings.HasPrefix(got, "/DATA/") {
			t.Errorf("logical path for %s: %q, %t", id, got, ok)
		}
	}
	if _, ok := DirectoryID("../etc").LogicalPath(); ok {
		t.Fatal("unknown ID accepted")
	}
}

func TestRejectUnsafePolicy(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"empty", ""},
		{"partial", "[policy]\nVersion = 1\n"},
		{"unknown version", strings.Replace(validPolicy, "Version = 1", "Version = 2", 1)},
		{"zero generation", strings.Replace(validPolicy, "Generation = 7", "Generation = 0", 1)},
		{"duplicate", validPolicy + "Root = /media/other\n"},
		{"duplicate section", validPolicy + "[policy]\n"},
		{"unknown key", validPolicy + "LogicalPath = /etc\n"},
		{"future section", validPolicy + "[directory.media]\nRoot = /media/ssd/media\n"},
		{"traversal", strings.Replace(validPolicy, "/media/ssd/apps", "/media/ssd/../apps", 1)},
		{"relative", strings.Replace(validPolicy, "/media/ssd/apps", "media/ssd/apps", 1)},
		{"sibling", strings.Replace(validPolicy, "/media/ssd/apps", "/media/ssd-old/apps", 1)},
		{"unsafe mount", strings.ReplaceAll(validPolicy, "/media/ssd", "/var/lib")},
		{"system mount", strings.ReplaceAll(validPolicy, "/media/ssd", "/media")},
		{"interpolation", strings.Replace(validPolicy, "/media/ssd/apps", "/media/ssd/${ROOT}", 1)},
		{"control", strings.Replace(validPolicy, "/media/ssd/apps", "/media/ssd/a\x00pps", 1)},
		{"unsupported fs", strings.Replace(validPolicy, "ext4", "nfs", 1)},
		{"invalid uuid", strings.Replace(validPolicy, "abcdef01-1234-5678-abcd-0123456789ab", "empty", 1)},
		{"inline comment", validPolicy + "FilesystemType = ext4 # comment\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParsePolicy([]byte(tc.raw)); err == nil {
				t.Fatal("invalid policy accepted")
			}
		})
	}
}

func TestReadPolicyState(t *testing.T) {
	digest := sha256.Sum256([]byte(validPolicy))
	committed := fmt.Sprintf("[guard]\nState = committed\nGeneration = 7\nPolicySHA256 = %x\n", digest)
	pending := strings.Replace(committed, "committed", "pending", 1)
	type entry struct {
		raw string
		err error
	}
	missing := entry{err: fs.ErrNotExist}
	for _, tc := range []struct {
		name          string
		policy, fence entry
		gate          GateEvidence
		want          State
	}{
		{"legacy", missing, missing, GateAbsent, Legacy},
		{"unknown gate", missing, missing, GateUnknown, Blocked},
		{"policy only", entry{raw: validPolicy}, missing, GateAbsent, Blocked},
		{"fence only", missing, entry{raw: committed}, GatePresent, Blocked},
		{"gate only", missing, missing, GatePresent, Blocked},
		{"unreadable policy", entry{err: fs.ErrPermission}, missing, GateAbsent, Blocked},
		{"unreadable fence", missing, entry{err: fs.ErrPermission}, GateAbsent, Blocked},
		{"pending", entry{raw: validPolicy}, entry{raw: pending}, GatePresent, Pending},
		{"missing gate", entry{raw: validPolicy}, entry{raw: committed}, GateAbsent, Blocked},
		{"mismatch", entry{raw: validPolicy + "# changed\n"}, entry{raw: committed}, GatePresent, Blocked},
		{"stale generation", entry{raw: validPolicy}, entry{raw: strings.Replace(committed, "Generation = 7", "Generation = 8", 1)}, GatePresent, Blocked},
		{"committed", entry{raw: validPolicy}, entry{raw: committed}, GatePresent, Committed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read := func(path string) ([]byte, error) {
				if path == PolicyPath {
					return []byte(tc.policy.raw), tc.policy.err
				}
				if path == FencePath {
					return []byte(tc.fence.raw), tc.fence.err
				}
				return nil, errors.New("unexpected path")
			}
			if got := ReadPolicyState(read, tc.gate); got.State != tc.want {
				t.Errorf("state = %s, want %s: %s", got.State, tc.want, got.Reason)
			}
		})
	}
}
