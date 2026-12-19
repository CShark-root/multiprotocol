// Package backup packs what is needed to bring the panel back on another
// server: the database (users, inbounds with their keys, routing, WARP,
// domain), panel.json (port, secret paths), the database encryption key and
// the domain certificate.
// Cores, geo databases and the self-signed panel certificate are not
// included: the installer and the panel recreate them.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"panel/internal/panel/config"
	"panel/internal/panel/store"
)

// Files besides the database, relative to the data dir.
var extra = []string{"panel.json", "master.key", "tls/acme/cert.pem", "tls/acme/key.pem", "tls/acme/account.key"}

const dbName = "panel.db"

// Write streams a .tar.gz backup of dataDir to w.
func Write(ctx context.Context, st *store.Store, dataDir string, w io.Writer) error {
	tmp, err := os.MkdirTemp(dataDir, "backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	snap := filepath.Join(tmp, dbName)
	if err := st.Snapshot(ctx, snap); err != nil {
		return fmt.Errorf("database snapshot: %w", err)
	}
	digest := sha256.New()
	gz := gzip.NewWriter(io.MultiWriter(w, digest))
	tw := tar.NewWriter(gz)
	add := func(name, path string) error {
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) && name != dbName && name != "master.key" {
			return nil
		}
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		return err
	}
	if err := add(dbName, snap); err != nil {
		return err
	}
	for _, name := range extra {
		if err := add(name, filepath.Join(dataDir, filepath.FromSlash(name))); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return registerArchive(dataDir, digest.Sum(nil))
}

// Name is the suggested file name.
func Name(now time.Time) string {
	return "multiprotocol-backup-" + now.Format("2006-01-02-1504") + ".tar.gz"
}

// Restore unpacks a backup into dataDir. The panel must be stopped. The
// current files are kept next to them with a ".before-restore" suffix.
func Restore(r io.Reader, dataDir string) ([]string, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	if err := Recover(dataDir); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(dataDir, ".restore-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	files, err := unpack(r, stage)
	if err != nil {
		return nil, err
	}
	if err := validateSnapshot(stage, files); err != nil {
		return nil, err
	}
	if !slices.Contains(files, "master.key") {
		files = append(files, "master.key")
	}
	if err := installSnapshot(stage, dataDir, files); err != nil {
		return nil, err
	}
	return files, nil
}

func unpack(r io.Reader, stage string) ([]string, error) {
	return unpackLimited(r, stage, 0)
}

func unpackLimited(r io.Reader, stage string, limit int64) ([]string, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("not a panel backup: %w", err)
	}
	defer gz.Close()
	var stream io.Reader = gz
	bounded := &io.LimitedReader{R: gz, N: limit + 1}
	if limit > 0 {
		stream = bounded
	}
	tr := tar.NewReader(stream)
	allowed := map[string]bool{dbName: true}
	for _, e := range extra {
		allowed[e] = true
	}
	var restored []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return restored, err
		}
		// Only known names: a crafted archive cannot write anywhere else.
		if !allowed[h.Name] {
			continue
		}
		if h.Typeflag != tar.TypeReg || h.Size > 1<<30 || (limit > 0 && h.Name != dbName && h.Size > 1<<20) || slices.Contains(restored, h.Name) {
			return nil, fmt.Errorf("invalid or duplicate backup entry %q", h.Name)
		}
		dst := filepath.Join(stage, filepath.FromSlash(h.Name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return restored, err
		}
		_, err = io.Copy(f, io.LimitReader(tr, h.Size))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return restored, err
		}
		restored = append(restored, h.Name)
	}
	// tar may finish before gzip has checked its trailer.
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return nil, err
	}
	if limit > 0 && bounded.N == 0 {
		return nil, errors.New("expanded archive too large")
	}
	if !slices.Contains(restored, dbName) {
		return restored, errors.New("the archive has no database")
	}
	return restored, nil
}

// Check the original database before running migrations. Legacy plaintext
// archives receive a new key in the staging directory.
func validateSnapshot(stage string, files []string) error {
	if slices.Contains(files, "panel.json") {
		if _, err := config.Load(stage); err != nil {
			return err
		}
	}
	path := filepath.Join(stage, dbName)
	db, err := sql.Open("sqlite", path+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRow("PRAGMA quick_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("database integrity: %s", result)
	}
	var tables int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('users','admins','settings','schema_migrations')").Scan(&tables); err != nil {
		return err
	}
	if tables != 4 {
		return errors.New("not a panel database")
	}
	var encrypted bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM settings WHERE key='encryption_check')").Scan(&encrypted); err != nil {
		return err
	}
	if !slices.Contains(files, "master.key") {
		if encrypted {
			return errors.New("encrypted backup is missing master.key")
		}
	}
	if err := db.Close(); err != nil {
		return err
	}
	// Open verifies the key and migrates only the staged copy.
	st, err := store.Open(context.Background(), path)
	if err != nil {
		return err
	}
	return errors.Join(st.ClearRestoredRuntime(context.Background()), st.Close())
}
