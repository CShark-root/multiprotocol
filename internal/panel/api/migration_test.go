package api_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"mime/multipart"
	"net/http/httptest"
	"panel/internal/panel/api"
	"panel/internal/panel/auth"
	"panel/internal/panel/backup"
	"panel/internal/panel/config"
	"panel/internal/panel/service"
	"panel/internal/panel/store"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"
)

func TestFirstRunMigration(t *testing.T) {
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	source := t.TempDir()
	cfg, _, err := config.LoadOrCreate(source)
	check(err)
	st, err := store.Open(ctx, filepath.Join(source, "panel.db"))
	check(err)
	defer st.Close()
	a := auth.NewService(st)
	admin, err := a.Setup(ctx, "owner", "original-password")
	check(err)
	secret := auth.NewTOTPSecret()
	check(st.SetAdminTOTP(ctx, admin, secret, -1, ""))
	admin, err = st.AdminByID(ctx, admin.ID)
	check(err)
	sid, err := a.CreateSession(ctx, admin, "ip", "browser")
	check(err)
	_, err = st.CreateUser(ctx, store.UserFields{Name: "phone", Enabled: true}, "token", "uuid", time.Now())
	check(err)
	_, err = st.CreateNode(ctx, "node", "example.org", "node-hash", time.Now())
	check(err)
	var b bytes.Buffer
	check(backup.Write(ctx, st, source, &b))
	encrypted, err := backup.Encrypt(b.Bytes(), "archive-pass")
	check(err)
	for _, kind := range []string{"original", "destination", "concurrent"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			local, _, err := config.LoadOrCreate(dir)
			check(err)
			path := filepath.Join(dir, "panel.db")
			live, err := store.Open(ctx, path)
			check(err)
			defer live.Close()
			check(backup.InitSetupCode(dir, true))
			code := backup.SetupCode(dir)
			if code == "" {
				t.Fatal("missing setup code")
			}
			svc := auth.NewService(live)
			handler := api.New(api.Deps{Web: fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}, Auth: svc, Store: live, Events: service.NewEvents(live), Logger: slog.Default(), TLS: true, BasePath: local.BasePath, Panel: api.PanelConfig{Current: local, DataDir: dir, WebRestore: true, Restart: func() {}}})
			post := func(key, pass string, data []byte, want int) {
				t.Helper()
				var buf bytes.Buffer
				mw := multipart.NewWriter(&buf)
				raw, _ := json.Marshal(map[string]any{"confirmed": true, "code": key, "archivePassword": pass, "originalAddress": kind == "original"})
				check(mw.WriteField("credentials", string(raw)))
				part, e := mw.CreateFormFile("archive", "backup")
				check(e)
				_, e = part.Write(data)
				check(e)
				check(mw.Close())
				req := httptest.NewRequest("POST", "https://example.org/"+local.BasePath+"/api/auth/migrate", &buf)
				req.Header.Set("Content-Type", mw.FormDataContentType())
				req.Header.Set("Origin", "https://example.org")
				req.Header.Set("X-Panel-Restore", "1")
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				if w.Code != want {
					t.Fatalf("status %d instead of %d: %s", w.Code, want, w.Body.String())
				}
			}
			post("wrong", "", b.Bytes(), 403)
			post(code, "wrong", encrypted, 400)
			post(code, "", []byte("broken"), 400)
			if kind == "original" {
				post(code, "archive-pass", encrypted, 202)
			} else {
				post(code, "", b.Bytes(), 202)
			}
			post(code, "", b.Bytes(), 409)
			if count, _ := live.CountAdmins(ctx); count != 0 {
				t.Fatal("changed live database before restart")
			}
			if kind == "concurrent" {
				_, err = svc.Setup(ctx, "local", "new-password")
				check(err)
			}
			check(live.Close())
			err = backup.ApplyWeb(dir)
			if kind == "concurrent" {
				if err == nil {
					t.Fatal("overwrote a configured panel")
				}
				return
			}
			check(err)
			check(backup.ApplyWeb(dir))
			if backup.SetupCode(dir) != "" {
				t.Fatal("setup code reusable")
			}
			restored, err := store.Open(ctx, path)
			check(err)
			defer restored.Close()
			owner, err := restored.AdminByUsername(ctx, "owner")
			check(err)
			if owner.TOTPSecret != secret || owner.PasswordHash != admin.PasswordHash {
				t.Fatal("lost admin credentials")
			}
			if _, err = auth.NewService(restored).Authenticate(ctx, sid); err == nil {
				t.Fatal("session restored")
			}
			users, err := restored.ListUsers(ctx)
			check(err)
			if len(users) != 1 || users[0].Name != "phone" {
				t.Fatal("lost user")
			}
			_, err = restored.NodeByToken(ctx, "node-hash")
			check(err)
			got, err := config.Load(dir)
			check(err)
			if kind == "original" && got != cfg || kind == "destination" && (got.BasePath != local.BasePath || got.Listen != local.Listen || got.SubPath != cfg.SubPath) {
				t.Fatal("wrong address policy")
			}
		})
	}
}
