// Package appdata describes the global directory placement policy.
// Parsing is independent of mounting or checking live storage.
package appdata

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ReCasaOS/CasaOS-Common/utils/constants"
)

const (
	PolicyPath = constants.DefaultConfigPath + "/data-directories.ini"
	// Keep independent evidence outside legacy service data directories, which
	// CasaOS's generic directory helper may have created with mode 0777.
	FencePath     = "/var/lib/recasaos-data-directories/fence.ini"
	MaxRecordSize = 16 * 1024
)

type DirectoryID string

const (
	AppData   DirectoryID = "appdata"
	Documents DirectoryID = "documents"
	Downloads DirectoryID = "downloads"
	Gallery   DirectoryID = "gallery"
	Media     DirectoryID = "media"
)

func (id DirectoryID) LogicalPath() (string, bool) {
	switch id {
	case AppData:
		return constants.DefaultAppDataPath, true
	case Documents:
		return "/DATA/Documents", true
	case Downloads:
		return "/DATA/Downloads", true
	case Gallery:
		return "/DATA/Gallery", true
	case Media:
		return "/DATA/Media", true
	default:
		return "", false
	}
}

type Mapping struct {
	Root           string
	MountPoint     string
	FilesystemUUID string
	FilesystemType string
}

type Policy struct {
	Version    uint64
	Generation uint64
	Mappings   map[DirectoryID]Mapping
}

// State describes durable configuration only. Committed does not establish
// readiness: the caller still needs to verify the live mount and its guard.
type State string

const (
	Legacy    State = "legacy"
	Pending   State = "pending"
	Committed State = "committed"
	Blocked   State = "blocked"
	Ready     State = "ready"
)

type Reason string

const (
	PolicyMismatch    Reason = "POLICY_MISMATCH"
	DeviceMissing     Reason = "DEVICE_MISSING"
	WrongDevice       Reason = "WRONG_DEVICE"
	ReadOnly          Reason = "READ_ONLY"
	TargetOccupied    Reason = "TARGET_OCCUPIED"
	UnsupportedStack  Reason = "UNSUPPORTED_STACK"
	MigrationRequired Reason = "MIGRATION_REQUIRED"
)

type Snapshot struct {
	State  State
	Reason Reason
	Policy Policy
}

var uuidPattern = regexp.MustCompile(`^[[:xdigit:]]{8}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{12}$`)

// GateEvidence must be derived from independently inspected persistent gate
// state. Its zero value intentionally cannot authorize either mode.
type GateEvidence uint8

const (
	GateUnknown GateEvidence = iota
	GateAbsent
	GatePresent
)

func wholePath(parent, child string) bool {
	if parent == "/" {
		return path.IsAbs(child)
	}
	return parent == child || strings.HasPrefix(child, parent+"/")
}

// validPhysicalPath uses Linux path semantics even in platform-independent tests.
func validPhysicalPath(p string) bool {
	if !path.IsAbs(p) || p != path.Clean(p) || strings.ContainsAny(p, "\\$`{}") {
		return false
	}
	for _, c := range p {
		if unicode.IsControl(c) {
			return false
		}
	}
	return true
}

func ParsePolicy(raw []byte) (Policy, error) {
	fields, err := parseRecord(raw, map[string][]string{
		"policy":            {"Version", "Generation"},
		"directory.appdata": {"Root", "MountPoint", "FilesystemUUID", "FilesystemType"},
	})
	if err != nil {
		return Policy{}, err
	}
	version, err := positiveNumber(fields["policy"]["Version"])
	if err != nil || version != 1 {
		return Policy{}, errors.New("unsupported policy version")
	}
	generation, err := positiveNumber(fields["policy"]["Generation"])
	if err != nil {
		return Policy{}, err
	}
	entry := fields["directory.appdata"]
	m := Mapping{Root: entry["Root"], MountPoint: entry["MountPoint"], FilesystemUUID: entry["FilesystemUUID"], FilesystemType: entry["FilesystemType"]}
	if err := ValidateMapping(m); err != nil {
		return Policy{}, err
	}
	return Policy{Version: version, Generation: generation, Mappings: map[DirectoryID]Mapping{AppData: m}}, nil
}

// ValidateMapping checks the shape of a proposal before any path is opened.
// It cannot prove the identity or availability of the mounted filesystem.
func ValidateMapping(m Mapping) error {
	if !validPhysicalPath(m.Root) || !validPhysicalPath(m.MountPoint) ||
		(!strings.HasPrefix(m.MountPoint, "/media/") && !strings.HasPrefix(m.MountPoint, "/mnt/")) ||
		!wholePath(m.MountPoint, m.Root) {
		return errors.New("invalid physical AppData path")
	}
	if !uuidPattern.MatchString(m.FilesystemUUID) || (m.FilesystemType != "ext4" && m.FilesystemType != "xfs") {
		return errors.New("unsupported filesystem identity")
	}
	return nil
}

func positiveNumber(s string) (uint64, error) {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n == 0 || strconv.FormatUint(n, 10) != s {
		return 0, errors.New("invalid positive integer")
	}
	return n, nil
}

// parseRecord accepts a deliberately narrow INI grammar. Strict duplicate and
// unknown-key rejection is required before values can influence privileged I/O.
func parseRecord(raw []byte, schema map[string][]string) (map[string]map[string]string, error) {
	if len(raw) > MaxRecordSize || !utf8.Valid(raw) {
		return nil, errors.New("invalid record size or encoding")
	}
	fields := make(map[string]map[string]string)
	var section string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		for _, c := range line {
			if unicode.IsControl(c) && c != '\t' {
				return nil, errors.New("control character in record")
			}
		}
		line = strings.Trim(line, " \t")
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line[1 : len(line)-1]
			if _, allowed := schema[section]; !allowed || fields[section] != nil {
				return nil, errors.New("unknown or repeated section")
			}
			fields[section] = make(map[string]string)
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.Trim(key, " \t"), strings.Trim(value, " \t")
		if !ok || fields[section] == nil || value == "" || strings.ContainsAny(value, "#;\t") {
			return nil, errors.New("invalid record assignment")
		}
		allowed := false
		for _, k := range schema[section] {
			if key == k {
				allowed = true
				break
			}
		}
		if _, repeated := fields[section][key]; !allowed || repeated {
			return nil, errors.New("unknown or repeated key")
		}
		fields[section][key] = value
	}
	for name, keys := range schema {
		if len(fields[name]) != len(keys) {
			return nil, errors.New("incomplete record")
		}
	}
	return fields, nil
}

// ReadPolicyState reconciles policy, fence and independently verified gate
// evidence. The supplied reader must reject unsafe parents and file types,
// distinguish genuine absence from unreadable paths, and bound input size.
// Callers must hold the layout lease during reading and use of the snapshot.
func ReadPolicyState(read func(string) ([]byte, error), gate GateEvidence) Snapshot {
	raw, policyErr := read(PolicyPath)
	fence, fenceErr := read(FencePath)
	if errors.Is(policyErr, fs.ErrNotExist) && errors.Is(fenceErr, fs.ErrNotExist) && gate == GateAbsent {
		return Snapshot{State: Legacy}
	}
	blocked := Snapshot{State: Blocked, Reason: PolicyMismatch}
	if policyErr != nil || fenceErr != nil || gate != GatePresent {
		return blocked
	}
	policy, err := ParsePolicy(raw)
	if err != nil {
		return blocked
	}
	fields, err := parseRecord(fence, map[string][]string{"guard": {"State", "Generation", "PolicySHA256"}})
	if err != nil {
		return blocked
	}
	g := fields["guard"]
	generation, err := positiveNumber(g["Generation"])
	if err != nil || generation != policy.Generation ||
		g["PolicySHA256"] != fmt.Sprintf("%x", sha256.Sum256(raw)) {
		return blocked
	}
	state := State(g["State"])
	if state != Pending && state != Committed {
		return blocked
	}
	return Snapshot{State: state, Policy: policy}
}
