package store

import (
	"os"
	"path/filepath"
)

// atomicWrite writes data to path via a temp file in the same directory and
// then renames it into place. On every supported OS (including Windows since
// Go 1.5) os.Rename will replace an existing file, giving us crash-safe
// snapshots: a partially-written temp file is never visible at the real path.
func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()

	cleanup := func() { _ = os.Remove(tmpName) }

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}
