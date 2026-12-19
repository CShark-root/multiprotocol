package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
)

const restoreMarker = ".restore-pending"

// The database must be closed. Preserve the original files until all replacements
// are durable. A pending marker always means rollback, even after another crash.
type restorePlan map[string]bool

func syncPath(path string, dir bool) error {
	if dir && runtime.GOOS == "windows" {
		return nil
	}
	flag := os.O_RDONLY
	if !dir {
		flag = os.O_RDWR
	}
	f, err := os.OpenFile(path, flag, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func (plan restorePlan) flush(dir string) error {
	for name := range plan {
		parent := filepath.Dir(filepath.Join(dir, name))
		for parent != filepath.Clean(dir) {
			if err := syncPath(parent, true); err != nil {
				return err
			}
			parent = filepath.Dir(parent)
		}
	}
	return syncPath(dir, true)
}

func (plan restorePlan) finish(dir string) error {
	if err := plan.flush(dir); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, restoreMarker)); err != nil {
		return err
	}
	return syncPath(dir, true)
}

// Recover must run before opening config or SQLite, with the panel stopped.
func Recover(dir string) error {
	b, err := os.ReadFile(filepath.Join(dir, restoreMarker))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var plan restorePlan
	if err = json.Unmarshal(b, &plan); err != nil {
		return err
	}
	if len(plan) == 0 {
		return errors.New("empty restore journal")
	}
	for name := range plan {
		if name != dbName && name != dbName+"-wal" && name != dbName+"-shm" && !slices.Contains(extra, name) {
			return fmt.Errorf("invalid restore path %q", name)
		}
	}
	for name, exists := range plan {
		dst := filepath.Join(dir, name)
		if exists {
			old := dst + ".before-restore"
			info, err := os.Lstat(old)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("invalid rollback file %s", old)
			}
			if cur, err := os.Lstat(dst); err == nil && os.SameFile(info, cur) {
				continue
			}
			if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err := copySnapshotFile(old, dst); err != nil {
				return err
			}
		} else if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return plan.finish(dir)
}

func installSnapshot(stage, dir string, files []string) (err error) {
	plan := restorePlan{}
	for _, name := range append(slices.Clone(files), dbName+"-wal", dbName+"-shm") {
		dst := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		info, err := os.Lstat(dst)
		if errors.Is(err, os.ErrNotExist) {
			plan[name] = false
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unexpected file type: %s", dst)
		}
		plan[name] = true
	}
	for _, name := range files {
		if err := syncPath(filepath.Join(stage, name), false); err != nil {
			return err
		}
	}
	for name, exists := range plan {
		if !exists {
			continue
		}
		dst := filepath.Join(dir, name)
		old := dst + ".before-restore"
		if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := copySnapshotFile(dst, old); err != nil {
			return err
		}
	}
	if err := plan.flush(dir); err != nil {
		return err
	}
	b, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	tmp := filepath.Join(stage, restoreMarker)
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	if err := syncPath(tmp, false); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, restoreMarker)); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, Recover(dir))
		}
	}()
	if err := syncPath(dir, true); err != nil {
		return err
	}
	for name, exists := range plan {
		if exists {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				return err
			}
		}
	}
	for _, name := range files {
		if err := os.Rename(filepath.Join(stage, name), filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return plan.finish(dir)
}

func copySnapshotFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}
