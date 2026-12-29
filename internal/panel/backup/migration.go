package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"panel/internal/panel/config"
	"panel/internal/panel/store"
	"panel/internal/shared/privatefile"
)

const setupFile = ".setup-code"

// Only the installer / local show-url command may display this capability.
func InitSetupCode(dir string, needed bool) error {
	path := filepath.Join(dir, setupFile)
	if !needed {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if SetupCode(dir) != "" {
		return nil
	}
	return privatefile.Write(path, []byte(rand.Text()+"\n"))
}

func SetupCode(dir string) string {
	if dir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(dir, setupFile))
	code := strings.TrimSpace(string(data))
	if err != nil || len(code) < 26 {
		return ""
	}
	return code
}

func CheckSetupCode(dir, code string) bool {
	expected := SetupCode(dir)
	return expected != "" && subtle.ConstantTimeCompare([]byte(expected), []byte(strings.TrimSpace(code))) == 1
}

type migrationPlan struct {
	CodeHash [32]byte
	Files    map[string][32]byte
}

var ErrAddress = errors.New("original panel address unavailable")

// QueueMigration is only called on a fresh install after local proof of ownership.
// The ordinary web restore keeps its local-receipt and same-key requirements.
func QueueMigration(ctx context.Context, dir string, data []byte, code string, original bool, authorize func() bool) (config.Config, error) {
	var cfg config.Config
	if !CheckSetupCode(dir, code) || !authorize() {
		return cfg, store.ErrConflict
	}
	stage, err := os.MkdirTemp(dir, ".web-migrate-")
	if err != nil {
		return cfg, err
	}
	defer os.RemoveAll(stage)
	files, err := unpackLimited(bytes.NewReader(data), stage, 512<<20)
	if err != nil || !slices.Contains(files, config.FileName) {
		return cfg, ErrUnknownArchive
	}
	if err = validateSnapshot(stage, files); err != nil {
		return cfg, ErrUnknownArchive
	}
	st, err := store.Open(ctx, filepath.Join(stage, dbName))
	if err != nil {
		return cfg, ErrUnknownArchive
	}
	names, err := st.AdminUsernames(ctx)
	if err == nil && len(names) == 1 {
		_, err = st.AdminByUsername(ctx, names[0])
	}
	if closeErr := st.Close(); err != nil || closeErr != nil || len(names) != 1 {
		return cfg, ErrUnknownArchive
	}
	cfg, err = config.Load(stage)
	if err != nil {
		return cfg, ErrUnknownArchive
	}
	local, err := config.Load(dir)
	if err != nil {
		return cfg, err
	}
	if !original {
		cfg.Listen, cfg.BasePath, cfg.PublicHost, cfg.LANSubPort = local.Listen, local.BasePath, local.PublicHost, local.LANSubPort
		cfg.TLSCert, cfg.TLSKey = local.TLSCert, local.TLSKey
	} else {
		// External key paths are not part of a portable archive.
		_, port, _ := net.SplitHostPort(cfg.Listen)
		p, e := strconv.ParseUint(port, 10, 16)
		if cfg.TLSCert != "" || e != nil || p == 0 {
			return cfg, ErrAddress
		}
		if cfg.Listen != local.Listen {
			l, e := net.Listen("tcp", cfg.Listen)
			if e != nil {
				return cfg, ErrAddress
			}
			l.Close()
		}
	}
	if cfg.Validate() != nil {
		return cfg, ErrAddress
	}
	if err = config.Save(stage, cfg); err != nil {
		return cfg, err
	}
	info := &migrationPlan{CodeHash: sha256.Sum256([]byte(SetupCode(dir))), Files: map[string][32]byte{}}
	for _, name := range extra {
		b, e := os.ReadFile(filepath.Join(stage, name))
		if errors.Is(e, os.ErrNotExist) && name != "master.key" && name != config.FileName {
			continue
		}
		if e != nil || len(b) > 1<<20 {
			return cfg, ErrUnknownArchive
		}
		info.Files[name] = sha256.Sum256(b)
	}
	digest, err := dbDigest(stage)
	if err != nil {
		return cfg, err
	}
	plan, err := json.Marshal(webPlan{Created: time.Now(), Digest: digest, Migration: info})
	if err != nil {
		return cfg, err
	}
	if err = os.WriteFile(filepath.Join(stage, "plan.json"), plan, 0600); err != nil {
		return cfg, err
	}
	if ctx.Err() != nil || !authorize() || !CheckSetupCode(dir, code) {
		return cfg, store.ErrConflict
	}
	return cfg, os.Rename(stage, filepath.Join(dir, webQueue))
}

func applyMigration(dir, stage string, plan *migrationPlan) error {
	code := SetupCode(dir)
	if code == "" || sha256.Sum256([]byte(code)) != plan.CodeHash {
		return store.ErrConflict
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, dbName)+"?mode=ro")
	if err != nil {
		return err
	}
	var count int
	err = db.QueryRow("SELECT count(*) FROM admins").Scan(&count)
	if closeErr := db.Close(); err != nil || closeErr != nil || count != 0 {
		return store.ErrConflict
	}
	files := []string{dbName}
	for _, name := range extra {
		want, ok := plan.Files[name]
		if !ok && name != "master.key" && name != config.FileName {
			continue
		}
		b, e := os.ReadFile(filepath.Join(stage, name))
		if !ok || e != nil || sha256.Sum256(b) != want {
			return ErrUnknownArchive
		}
		files = append(files, name)
	}
	if err = installSnapshot(stage, dir, files); err != nil {
		return err
	}
	return InitSetupCode(dir, false)
}
