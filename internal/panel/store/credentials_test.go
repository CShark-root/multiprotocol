package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestSessionCredentialSnapshot(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	must(t, err)
	defer st.Close()
	now := time.Now().Truncate(time.Second)
	a, err := st.CreateFirstAdmin(ctx, "admin", "original", now)
	must(t, err)
	expiry := now.Add(time.Hour)
	for _, token := range []string{"active", "revoked"} {
		must(t, st.CreateSession(ctx, Session{AdminID: a.ID, TokenHash: token, CreatedAt: now, ExpiresAt: expiry}, a.AuthVersion))
	}
	snapshot, err := st.AdminBySession(ctx, "revoked", now)
	must(t, err)
	must(t, st.DeleteSession(ctx, "revoked"))
	if err := st.ChangeAdminPassword(ctx, snapshot, "bad", "revoked", false); !errors.Is(err, ErrConflict) {
		t.Fatalf("revoked session changed password: %v", err)
	}
	if err := st.SetAdminTOTP(ctx, snapshot, "secret", 1, "revoked"); !errors.Is(err, ErrConflict) {
		t.Fatalf("revoked session changed MFA: %v", err)
	}
	must(t, st.ChangeAdminPassword(ctx, a, "new", "active", false))
	got, err := st.AdminBySession(ctx, "active", now)
	if err != nil || got.PasswordHash != "new" || got.AuthVersion != a.AuthVersion+1 {
		t.Fatalf("active session missing updated credentials: %v", err)
	}
	if _, err := st.AdminBySession(ctx, "active", expiry); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session: %v", err)
	}
	if _, err := st.AdminBySession(ctx, "revoked", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked session: %v", err)
	}
}

func TestCredentialChangeRollbackAndReplay(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "panel.db")
	st, err := Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { st.Close() }()
	a, err := st.CreateFirstAdmin(ctx, "admin", "original", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	session := Session{AdminID: a.ID, TokenHash: "token"}
	must(t, st.CreateSession(ctx, session, a.AuthVersion))
	_, err = st.db.Exec(`CREATE TRIGGER fail_logout BEFORE DELETE ON sessions BEGIN SELECT RAISE(ABORT,'write failed'); END`)
	must(t, err)
	if err := st.ChangeAdminPassword(ctx, a, "new", "", false); err == nil {
		t.Fatal("logout failure ignored")
	}
	got, err := st.AdminByID(ctx, a.ID)
	if err != nil || got.PasswordHash != "original" {
		t.Fatal("partial credential update")
	}
	_, err = st.db.Exec("DROP TRIGGER fail_logout")
	must(t, err)
	must(t, st.SetAdminTOTP(ctx, a, "secret", 100, ""))
	if err := st.CreateSession(ctx, session, a.AuthVersion); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale login: %v", err)
	}
	current, err := st.AdminByID(ctx, a.ID)
	must(t, err)
	if ok, err := st.ConsumeTOTP(ctx, current, 101); err != nil || !ok {
		t.Fatal("first code rejected")
	}
	must(t, st.Close())
	reopened, err := Open(ctx, file)
	must(t, err)
	st = reopened
	if ok, err := st.ConsumeTOTP(ctx, current, 101); err != nil || ok {
		t.Fatal("replayed code after restart")
	}
}
