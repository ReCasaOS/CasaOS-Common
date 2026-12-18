package appdata

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

// ClassifyManagedPath checks both the given path and the resolved existing
// prefix. An unavailable observation must be treated as an error by writers.
// The check is advisory unless the caller also protects the ensuing operation.
func ClassifyManagedPath(raw string) (Relation, error) {
	snapshot := ReadSystemPolicy()
	if snapshot.State == Legacy {
		return Unrelated, nil
	}
	m, ok := snapshot.Policy.Mappings[AppData]
	if !ok {
		return Unrelated, ReadinessError{Reason: PolicyMismatch}
	}
	logical, _ := AppData.LogicalPath()
	legacySystem := "/var/lib/casaos/files/AppData"
	if !filepath.IsAbs(raw) {
		return Unrelated, errors.New("path must be absolute")
	}
	candidate := filepath.Clean(raw)
	for _, root := range []string{logical, m.Root, legacySystem} {
		if r := relation(root, candidate); r != Unrelated {
			return r, nil
		}
	}
	// Follow only the existing prefix. A dangling symlink or an inaccessible
	// component cannot be treated as a new ordinary directory.
	current := candidate
	var missing []string
	for {
		real, err := filepath.EvalSymlinks(current)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				real = filepath.Join(real, missing[i])
			}
			for _, root := range []string{logical, m.Root, legacySystem} {
				if r := relation(root, real); r != Unrelated {
					return r, nil
				}
			}
			mounts, err := ReadMounts()
			if err != nil {
				return Unrelated, err
			}
			return ClassifyResolved(m, mounts, real)
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(current) == current {
			return Unrelated, err
		}
		if _, lstatErr := os.Lstat(current); !errors.Is(lstatErr, os.ErrNotExist) {
			return Unrelated, errors.New("unresolved existing path component")
		}
		missing = append(missing, filepath.Base(current))
		current = filepath.Dir(current)
	}
}

// RefuseManagedOverlap is for operations that must never recursively touch a
// managed directory, such as a whole-directory export or engine relocation.
func RefuseManagedOverlap(p string) error {
	r, err := ClassifyManagedPath(p)
	if err != nil {
		return err
	}
	if r != Unrelated {
		return errors.New("operation overlaps managed AppData")
	}
	return nil
}

// CheckExport refuses a whole AppData root, parent or alternate mount view.
// Explicit logical subfolders retain their existing account and share rules.
func CheckExport(ctx context.Context, p string) error {
	r, err := ClassifyManagedPath(p)
	if err != nil {
		return err
	}
	if r == Unrelated {
		return nil
	}
	logical, _ := AppData.LogicalPath()
	if r != Descendant || relation(logical, filepath.Clean(p)) != Descendant {
		return errors.New("share overlaps managed AppData")
	}
	lease, err := CheckReady(ctx)
	if err != nil {
		return err
	}
	lease.Close()
	return nil
}

// CheckFilePath keeps ordinary parent listings and unrelated folders usable.
// Callers doing recursive work must separately check the affected entries.
func CheckFilePath(ctx context.Context, p string, entry bool) error {
	r, err := ClassifyManagedPath(p)
	if err != nil {
		return err
	}
	if r == Unrelated || (r == Ancestor && !entry) {
		return nil
	}
	logical, _ := AppData.LogicalPath()
	logicalRelation := relation(logical, filepath.Clean(p))
	if r == Ancestor || (entry && logicalRelation == Root) || (logicalRelation != Root && logicalRelation != Descendant) {
		return errors.New("operation could expose or detach managed AppData")
	}
	lease, err := CheckReady(ctx)
	if err != nil {
		return err
	}
	lease.Close()
	return nil
}
