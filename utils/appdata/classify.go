package appdata

import (
	"errors"
	"path"
	"strings"
)

type Relation string

const (
	Unrelated  Relation = "unrelated"
	Ancestor   Relation = "ancestor"
	Root       Relation = "root"
	Descendant Relation = "descendant"
)

func relation(root, candidate string) Relation {
	switch {
	case root == candidate:
		return Root
	case candidate == "/" || wholePath(candidate, root):
		return Ancestor
	case wholePath(root, candidate):
		return Descendant
	default:
		return Unrelated
	}
}

// ClassifyResolved accounts for an additional bind view of the same device.
// The caller must also classify the lexical path, resolve symlinks in existing
// ancestors and refuse ambiguous or unavailable resolution before writing.
func ClassifyResolved(m Mapping, mounts []Mount, candidate string) (Relation, error) {
	if !path.IsAbs(candidate) || path.Clean(candidate) != candidate {
		return Unrelated, errors.New("candidate must be a normalized absolute path")
	}
	logical, _ := AppData.LogicalPath()
	for _, root := range []string{logical, m.Root} {
		if r := relation(root, candidate); r != Unrelated {
			return r, nil
		}
	}
	var backing, containing Mount
	for _, mount := range mounts {
		if mount.Point == m.MountPoint {
			if backing.ID != 0 {
				return Unrelated, errors.New("ambiguous backing mount")
			}
			backing = mount
		}
		if mount.Point == "/" || wholePath(mount.Point, candidate) {
			if len(mount.Point) > len(containing.Point) {
				containing = mount
			} else if mount.Point == containing.Point {
				return Unrelated, errors.New("ambiguous candidate mount")
			}
		}
	}
	if backing.ID == 0 || containing.ID == 0 {
		return Unrelated, errors.New("mount observation unavailable")
	}
	root := path.Join(backing.Root, strings.TrimPrefix(m.Root, backing.Point))
	// Operations on a directory above an alternate mount may cross into a
	// protected subtree even when that directory itself is on another disk.
	for _, mount := range mounts {
		if mount.Device == backing.Device && mount.Point != candidate &&
			wholePath(candidate, mount.Point) && relation(root, mount.Root) != Unrelated {
			return Ancestor, nil
		}
	}
	if containing.Device != backing.Device {
		return Unrelated, nil
	}
	actual := path.Join(containing.Root, strings.TrimPrefix(candidate, containing.Point))
	return relation(root, actual), nil
}
