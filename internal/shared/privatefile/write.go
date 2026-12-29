// Package privatefile writes owner-only configuration and state files.
package privatefile

import (
	"errors"
	"os"
	"path/filepath"
)

// Write replaces path only after the new data has been written and closed.
// CreateTemp opens a fresh file with mode 0600 in the destination directory.
// Reusing a fixed temporary file would preserve its previous permissions.
func Write(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".private-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
