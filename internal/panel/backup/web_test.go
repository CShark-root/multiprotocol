package backup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"panel/internal/panel/store"
)

func TestWebRestoreRejectsChanges(t *testing.T) {
	dir, ctx := t.TempDir(), t.Context()
	path := filepath.Join(dir, dbName)
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	admin, err := st.CreateFirstAdmin(ctx, "admin", "hash", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err = Write(ctx, st, dir, &archive); err != nil {
		t.Fatal(err)
	}
	allow := func() bool { return true }
	changed := bytes.Clone(archive.Bytes())
	changed[len(changed)/2] ^= 1
	if err = QueueWeb(ctx, dir, changed, admin, allow); !errors.Is(err, ErrUnknownArchive) {
		t.Fatal(err)
	}
	if err = QueueWeb(ctx, dir, archive.Bytes(), admin, func() bool { return false }); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	if err = QueueWeb(ctx, dir, archive.Bytes(), admin, allow); err != nil {
		t.Fatal(err)
	}
	if err = st.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := dbDigest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, webQueue, dbName), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = ApplyWeb(dir); err == nil {
		t.Fatal("accepted damaged staged DB")
	}
	after, err := dbDigest(dir)
	if err != nil || before != after {
		t.Fatal("live database changed")
	}
	if status, _ := WebStatus(dir); status != "failed" {
		t.Fatal(status)
	}
}
