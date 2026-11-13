package branch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"golang.org/x/sys/unix"
)

func withLifecycleLock(root, name string, fn func() error) (retErr error) {
	if fn == nil {
		return fmt.Errorf("lifecycle callback is nil")
	}
	if !validName.MatchString(name) {
		return fmt.Errorf("invalid branch name %q", name)
	}

	lockDirectory := filepath.Join(root, ".lifecycle-locks")
	if err := os.MkdirAll(lockDirectory, 0755); err != nil {
		return fmt.Errorf("create lifecycle lock directory: %w", err)
	}

	lock, err := os.OpenFile(
		filepath.Join(lockDirectory, name+".lock"),
		os.O_CREATE|os.O_RDWR,
		0644,
	)
	if err != nil {
		return fmt.Errorf("open lifecycle lock: %w", err)
	}

	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		_ = lock.Close()
		return fmt.Errorf("lock branch lifecycle: %w", err)
	}

	defer func() {
		unlockErr := unix.Flock(int(lock.Fd()), unix.LOCK_UN)
		closeErr := lock.Close()
		retErr = errors.Join(
			retErr,
			wrapLifecycleError("unlock branch lifecycle", unlockErr),
			wrapLifecycleError("close lifecycle lock", closeErr),
		)
	}()

	return fn()
}

func withLifecycleLocks(branches []*Branch, fn func() error) error {
	if len(branches) == 0 {
		return fmt.Errorf("no branches supplied for lifecycle lock")
	}

	ordered := append([]*Branch(nil), branches...)
	for _, branch := range ordered {
		if branch == nil {
			return fmt.Errorf("nil branch supplied for lifecycle lock")
		}
	}
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].lifecyclePath() < ordered[j].lifecyclePath()
	})

	var acquire func(int) error
	acquire = func(index int) error {
		if index == len(ordered) {
			return fn()
		}
		branch := ordered[index]
		return withLifecycleLock(
			branch.root,
			branch.metadata.Name,
			func() error { return acquire(index + 1) },
		)
	}

	return acquire(0)
}

func (b *Branch) lifecyclePath() string {
	return filepath.Join(b.root, ".lifecycle-locks", b.metadata.Name+".lock")
}

func wrapLifecycleError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}

// Archive marks a branch read-only while preserving its history.
func Archive(root, name string) error {
	return withLifecycleLock(root, name, func() error {
		metadata, err := readMetadata(root, name)
		if err != nil {
			return err
		}
		if metadata.Name != name {
			return fmt.Errorf("invalid metadata for branch %q", name)
		}
		if metadata.Archived {
			return nil
		}

		metadata.Archived = true
		if err := rewriteJSON(filepath.Join(root, name, "metadata.json"), metadata); err != nil {
			return err
		}
		return syncDirectory(root)
	})
}

// Delete removes a branch that has no children. The main branch cannot be
// deleted. Archived branches may be deleted explicitly.
func Delete(root, name string) error {
	if name == "main" {
		return fmt.Errorf("cannot delete the main branch")
	}

	return withLifecycleLock(root, name, func() error {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			return fmt.Errorf("read branch %q: %w", name, err)
		}

		entries, err := os.ReadDir(root)
		if err != nil {
			return fmt.Errorf("read branch root: %w", err)
		}
		for _, entry := range entries {
			if !entry.IsDir() || entry.Name() == name || entry.Name()[0] == '.' {
				continue
			}
			metadata, err := readMetadata(root, entry.Name())
			if err != nil {
				return fmt.Errorf("inspect child branch %q: %w", entry.Name(), err)
			}
			if metadata.Parent == name {
				return fmt.Errorf("cannot delete branch %q: child %q exists", name, entry.Name())
			}
		}

		if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
			return fmt.Errorf("delete branch %q: %w", name, err)
		}
		return syncDirectory(root)
	})
}

func readMetadata(root, name string) (Metadata, error) {
	if !validName.MatchString(name) {
		return Metadata{}, fmt.Errorf("invalid branch name %q", name)
	}
	var metadata Metadata
	if err := readJSON(filepath.Join(root, name, "metadata.json"), &metadata); err != nil {
		return Metadata{}, err
	}
	if metadata.Version != 1 || metadata.Name != name {
		return Metadata{}, fmt.Errorf("invalid metadata for branch %q", name)
	}
	return metadata, nil
}
