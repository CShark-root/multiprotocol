package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"panel/internal/panel/config"
	"panel/internal/panel/store"
)

func TestRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(src, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.CreateUser(ctx, store.UserFields{Name: "phone", Enabled: true}, "tok", "uuid", time.Now())
	if err := config.Save(src, config.Config{Listen: ":1234", BasePath: "paneltest", SubPath: "subtest123", PublicHost: "example.org", Decoy: config.DecoyNotFound}); err != nil {
		t.Fatal(err)
	}
	admin, err := st.CreateFirstAdmin(ctx, "admin", "hash", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, store.Session{AdminID: admin.ID, TokenHash: "old"}, admin.AuthVersion); err != nil {
		t.Fatal(err)
	}
	node, err := st.CreateNode(ctx, "n", "example.org", "hash", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.QueueNodeCommand(ctx, node.ID, "restart"); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := Write(ctx, st, src, &buf); err != nil {
		t.Fatal(err)
	}
	st.Close()

	dst := t.TempDir()
	os.WriteFile(filepath.Join(dst, "panel.json"), []byte("old"), 0o600)
	if _, err := Restore(bytes.NewReader(buf.Bytes()[:buf.Len()-4]), dst); err == nil {
		t.Fatal("accepted a truncated gzip trailer")
	}
	if b, err := os.ReadFile(filepath.Join(dst, "panel.json")); err != nil || string(b) != "old" {
		t.Fatal("truncated archive changed the live settings")
	}
	got, err := Restore(bytes.NewReader(buf.Bytes()), dst)
	if err != nil || len(got) != 3 {
		t.Fatalf("restored %v, %v", got, err)
	}
	if runtime.GOOS != "windows" {
		for _, name := range append(got, "panel.json.before-restore") {
			info, err := os.Stat(filepath.Join(dst, name))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0600 {
				t.Errorf("%s restored with permissions %o", name, info.Mode().Perm())
			}
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "panel.json.before-restore")); string(b) != "old" {
		t.Error("the previous file must be kept")
	}
	st2, err := store.Open(ctx, filepath.Join(dst, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if _, err := st2.SessionByHash(ctx, "old"); err != store.ErrNotFound {
		t.Fatalf("restored session: %v", err)
	}
	if cmd, _, err := st2.NextNodeCommand(ctx, node.ID); err != nil || cmd != "" {
		t.Fatalf("restored command %q: %v", cmd, err)
	}
	if users, _ := st2.ListUsers(ctx); len(users) != 1 || users[0].Name != "phone" {
		t.Fatalf("users after restore: %+v", users)
	}
}

func TestRestoreIgnoresForeignPaths(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"../../evil", "/etc/passwd", "panel.db"} {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: 1, Typeflag: tar.TypeReg})
		tw.Write([]byte("x"))
	}
	tw.Close()
	gz.Close()
	dst := t.TempDir()
	got, err := unpack(&buf, dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "panel.db" {
		t.Fatalf("restored %v", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(dst)), "evil")); err == nil {
		t.Fatal("wrote outside the data dir")
	}
}

func TestEncryptRoundTrip(t *testing.T) {
	plain := []byte("tar.gz bytes")
	enc, err := Encrypt(plain, "a long passphrase")
	if err != nil || !IsEncrypted(enc) || bytes.Contains(enc, plain) {
		t.Fatalf("encrypt: %v", err)
	}
	if got, err := Decrypt(enc, "a long passphrase"); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("decrypt: %q %v", got, err)
	}
	if _, err := Decrypt(enc, "wrong password!"); err != ErrBadPassword {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := Encrypt(plain, "short"); err == nil {
		t.Fatal("accepted a short password")
	}
}

func TestRestoreRejectsIncompleteBackupBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "panel.json")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "panel.json", Size: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(&buf, dir); err == nil {
		t.Fatal("accepted archive without database")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "original" {
		t.Fatalf("changed live settings: %q, %v", b, err)
	}
}

func TestRestoreRollsBackOnFileConflict(t *testing.T) {
	dir, stage := t.TempDir(), t.TempDir()
	path := filepath.Join(dir, dbName)
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "master.key"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := installSnapshot(stage, dir, []string{dbName, "master.key"}); err == nil {
		t.Fatal("expected conflict")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "original" {
		t.Fatalf("failed rollback: %q, %v", b, err)
	}
}

func TestRecoverInterruptedRestore(t *testing.T) {
	dir := t.TempDir()
	for name, value := range map[string]string{
		restoreMarker:             `{"panel.db":true,"master.key":true,"panel.json":false}`,
		"panel.db.before-restore": "old db", "master.key.before-restore": "old key", "panel.db": "partial", "panel.json": "new",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := Recover(dir); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"panel.db": "old db", "master.key": "old key"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(b) != want {
			t.Fatalf("%s: %q, %v", name, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "panel.json")); !os.IsNotExist(err) {
		t.Fatal("partial settings remain")
	}
}
