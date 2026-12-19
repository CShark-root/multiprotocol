package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"panel/internal/panel/store"
)

const webQueue = ".web-restore-ready"
const webResult = ".web-restore-result"
const MaxWebBytes = 64 << 20

var ErrUnknownArchive = errors.New("archive not registered on this server")

// Receipts are deliberately outside the backup. Do not open an uploaded
// SQLite database until the exact compressed archive is recognized.
func receipt(dir string, sum []byte) string {
	return filepath.Join(dir, ".backup-receipts", fmt.Sprintf("%x", sum))
}
func registerArchive(dir string, sum []byte) error {
	p := receipt(dir, sum)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte("v1"), 0600)
}

type webPlan struct {
	Migration        *migrationPlan
	AdminID, Version int64
	Created          time.Time
	Digest           [32]byte
}

func dbDigest(dir string) (out [32]byte, err error) {
	f, err := os.Open(filepath.Join(dir, dbName))
	if err != nil {
		return out, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return out, err
	}
	copy(out[:], h.Sum(nil))
	return out, nil
}

func sameKey(stage, dir string) bool {
	a, e := os.ReadFile(filepath.Join(stage, "master.key"))
	b, f := os.ReadFile(filepath.Join(dir, "master.key"))
	return e == nil && f == nil && len(a) == 32 && bytes.Equal(a, b)
}

// QueueWeb validates privately while the old panel is running. Publish only
// after rechecking the initiating session. Nothing touches the live DB here.
func QueueWeb(ctx context.Context, dir string, data []byte, admin store.Admin, authorize func() bool) error {
	sum := sha256.Sum256(data)
	if b, err := os.ReadFile(receipt(dir, sum[:])); err != nil || string(b) != "v1" {
		return ErrUnknownArchive
	}
	stage, err := os.MkdirTemp(dir, ".web-restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	files, err := unpack(bytes.NewReader(data), stage)
	if err != nil {
		return err
	}
	if !sameKey(stage, dir) {
		return ErrUnknownArchive
	}
	if err = validateSnapshot(stage, files); err != nil {
		return err
	}
	digest, err := dbDigest(stage)
	if err != nil {
		return err
	}
	plan := webPlan{AdminID: admin.ID, Version: admin.AuthVersion, Created: time.Now(), Digest: digest}
	b, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(stage, "plan.json"), b, 0600); err != nil {
		return err
	}
	if ctx.Err() != nil || !authorize() {
		return store.ErrConflict
	}
	return os.Rename(stage, filepath.Join(dir, webQueue))
}

// At startup claim once, before the panel opens its database. On crash the
// existing restore journal handles rollback. A claimed request is never replayed.
func ApplyWeb(dir string) (err error) {
	ready := filepath.Join(dir, webQueue)
	if _, err = os.Stat(ready); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".web-applying-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	stage := filepath.Join(tmp, "snapshot")
	if err = os.Rename(ready, stage); err != nil {
		return err
	}
	defer func() {
		status := "ok"
		if err != nil {
			status = "failed"
		}
		err = errors.Join(err, os.WriteFile(filepath.Join(dir, webResult), []byte(status), 0600))
	}()
	var plan webPlan
	b, err := os.ReadFile(filepath.Join(stage, "plan.json"))
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, &plan); err != nil {
		return err
	}
	digest, err := dbDigest(stage)
	if err != nil {
		return err
	}
	if plan.Digest != digest || time.Since(plan.Created) > 5*time.Minute || time.Since(plan.Created) < 0 {
		return errors.New("invalid or expired web restore")
	}
	if plan.Migration != nil {
		return applyMigration(dir, stage, plan.Migration)
	}
	if !sameKey(stage, dir) {
		return ErrUnknownArchive
	}
	if err = keepAdmin(dir, stage, plan); err != nil {
		return err
	}
	return installSnapshot(stage, dir, []string{dbName})
}

// Keep the current credentials including the latest consumed TOTP step.
// The local key, TLS files and panel.json remain untouched.
func keepAdmin(dir, stage string, plan webPlan) error {
	db, err := sql.Open("sqlite", filepath.Join(stage, dbName))
	if err != nil {
		return err
	}
	defer db.Close()
	live, err := sql.Open("sqlite", filepath.Join(dir, dbName)+"?mode=ro")
	if err != nil {
		return err
	}
	defer live.Close()
	var username, hash string
	var secret sql.NullString
	var created, step int64
	if err = live.QueryRow(`SELECT username,password_hash,totp_secret,created_at,totp_step FROM admins WHERE id=? AND auth_version=? AND (SELECT count(*) FROM admins)=1`, plan.AdminID, plan.Version).Scan(&username, &hash, &secret, &created, &step); err != nil {
		return err
	}
	if err = keepControlState(live, db); err != nil {
		return err
	}
	if err = live.Close(); err != nil {
		return err
	}
	res, err := db.Exec(`UPDATE admins SET username=?,password_hash=?,totp_secret=?,created_at=?,auth_version=?,totp_step=? WHERE id=? AND (SELECT count(*) FROM admins)=1`, username, hash, secret, created, plan.Version, step, plan.AdminID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return store.ErrConflict
	}
	if err = db.Close(); err != nil {
		return err
	}
	st, err := store.Open(context.Background(), filepath.Join(stage, dbName))
	if err != nil {
		return err
	}
	defer st.Close()
	if _, err = st.AdminByID(context.Background(), plan.AdminID); err != nil {
		return err
	}
	if err = st.AddAudit(context.Background(), store.AuditEntry{AdminID: plan.AdminID, Action: "backup.restore", TargetType: "system"}, time.Now()); err != nil {
		return err
	}
	return st.Close()
}

// Restoring old rows must not reauthorize former bot operators or node tokens.
// A deleted node needs a fresh join code. Keep IDs allocated since the backup
// unavailable to new users, even if a node still has outstanding counters.
func keepControlState(live, db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var telegram string
	err = live.QueryRow("SELECT value_json FROM settings WHERE key='telegram'").Scan(&telegram)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.Exec("DELETE FROM settings WHERE key='telegram'")
	case err == nil:
		_, err = tx.Exec("INSERT OR REPLACE INTO settings(key,value_json) VALUES('telegram',?)", telegram)
	}
	if err != nil {
		return err
	}
	for _, table := range []string{"users", "inbounds", "nodes"} {
		var high int64
		if err := live.QueryRow("SELECT max(highest,coalesce((SELECT max(id) FROM "+table+"),0)) FROM deleted_ids WHERE entity=?", table).Scan(&high); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE deleted_ids SET highest=max(highest,?) WHERE entity=?", high, table); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("UPDATE nodes SET token_hash='disabled-'||id,last_seen=0"); err != nil {
		return err
	}
	rows, err := live.Query("SELECT id,token_hash,last_traffic_id FROM nodes")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var token, last string
		if err := rows.Scan(&id, &token, &last); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE nodes SET token_hash=?,last_traffic_id=? WHERE id=?", token, last, id); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

func WebStatus(dir string) (string, int64) {
	p := filepath.Join(dir, webResult)
	info, err := os.Stat(p)
	if err != nil {
		return "", 0
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", 0
	}
	return string(b), info.ModTime().Unix()
}
