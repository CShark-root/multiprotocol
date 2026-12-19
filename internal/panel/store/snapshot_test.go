package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestSnapshotDuringUncommittedWrite(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := Open(ctx, filepath.Join(dir, "panel.db"))
	must(t, err)
	defer st.Close()
	_, err = st.CreateFirstAdmin(ctx, "before", "hash", time.Now())
	must(t, err)
	tx, err := st.db.BeginTx(ctx, nil)
	must(t, err)
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, "UPDATE admins SET username='after'")
	must(t, err)
	limited, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	path := filepath.Join(dir, "snapshot.db")
	must(t, st.Snapshot(limited, path))
	must(t, tx.Commit())
	snap, err := sql.Open("sqlite", path)
	must(t, err)
	defer snap.Close()
	var name string
	must(t, snap.QueryRowContext(ctx, "SELECT username FROM admins").Scan(&name))
	if name != "before" {
		t.Fatalf("snapshot included uncommitted write: %q", name)
	}
	_, err = st.AdminByUsername(ctx, "after")
	must(t, err)
}

func TestTransactionReleasesConnectionOnPanic(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	must(t, err)
	defer st.Close()
	func() {
		defer func() {
			if recover() != "stop" {
				t.Fatal("expected callback panic")
			}
		}()
		_ = st.inTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "INSERT INTO admins(username,password_hash,created_at) VALUES('temp','hash',1)")
			must(t, err)
			panic("stop")
		})
	}()
	limited, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	n, err := st.CountAdmins(limited)
	must(t, err)
	if n != 0 {
		t.Fatal("partial transaction persisted")
	}
}
