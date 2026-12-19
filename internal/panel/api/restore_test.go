package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"panel/internal/panel/api"
	"panel/internal/panel/auth"
	"panel/internal/panel/backup"
	"panel/internal/panel/config"
	"panel/internal/panel/service"
	"panel/internal/panel/store"
)

func TestWebRestore(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		name := "tar.gz"
		if encrypted {
			name = "mpbk"
		}
		t.Run(name, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			path := filepath.Join(dir, "panel.db")
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			st, err := store.Open(ctx, path)
			check(err)
			defer st.Close()
			cfg, _, err := config.LoadOrCreate(dir)
			check(err)
			a := auth.NewService(st)
			admin, err := a.Setup(ctx, "admin", "original-password")
			check(err)
			token, err := a.CreateSession(ctx, admin, "ip", "browser")
			check(err)
			restart := make(chan bool, 1)
			h := api.New(api.Deps{Web: fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}, Auth: a, Store: st, Events: service.NewEvents(st), Logger: slog.Default(), TLS: true, BasePath: base, Panel: api.PanelConfig{Current: cfg, DataDir: dir, WebRestore: true, Restart: func() { restart <- true }}})
			post := func(url string, b *bytes.Buffer, typ, origin string) *httptest.ResponseRecorder {
				r := httptest.NewRequest("POST", "https://example.org/"+base+"/api/system/"+url, b)
				r.Header.Set("Content-Type", typ)
				r.Header.Set("Origin", origin)
				r.Header.Set("X-Panel-Restore", "1")
				r.AddCookie(&http.Cookie{Name: "sid", Value: token})
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				return w
			}
			node, err := st.CreateNode(ctx, "node", "example.org", "old", time.Now())
			check(err)
			check(st.SetSetting(ctx, "telegram", "old chat"))
			out := post("backup", bytes.NewBufferString(`{"password":"original-password"}`), "application/json", "https://example.org")
			if out.Code != 200 {
				t.Fatal(out.Code, out.Body.String())
			}
			data := out.Body.Bytes()
			if encrypted {
				data, err = backup.Encrypt(data, "secret-password")
				check(err)
			}
			check(st.SetNodeToken(ctx, node.ID, "new"))
			check(st.SetSetting(ctx, "telegram", "new chat"))
			check(a.ChangePassword(ctx, admin, "original-password", "current-password", token))
			newAdmin, err := st.AdminByID(ctx, admin.ID)
			check(err)
			secret := auth.NewTOTPSecret()
			check(st.SetAdminTOTP(ctx, newAdmin, secret, -1, ""))
			newAdmin, err = st.AdminByID(ctx, admin.ID)
			check(err)
			token, err = a.CreateSession(ctx, newAdmin, "ip", "browser")
			check(err)
			later, err := st.CreateUser(ctx, store.UserFields{Name: "later", Enabled: true}, "token", "uuid", time.Now())
			check(err)
			submit := func(file []byte, password, code, origin string, want int) {
				t.Helper()
				var b bytes.Buffer
				mw := multipart.NewWriter(&b)
				cred, err := json.Marshal(map[string]any{"password": password, "archivePassword": "secret-password", "confirmed": true, "code": code})
				check(err)
				check(mw.WriteField("credentials", string(cred)))
				part, err := mw.CreateFormFile("archive", "backup."+name)
				check(err)
				_, err = io.Copy(part, bytes.NewReader(file))
				check(err)
				check(mw.Close())
				w := post("restore", &b, mw.FormDataContentType(), origin)
				if w.Code != want {
					t.Fatalf("got %d, want %d: %s", w.Code, want, w.Body.String())
				}
			}
			const origin = "https://example.org"
			submit(data, "current-password", "", "https://other.example.org", 403)
			submit(data, "original-password", "", origin, 403)
			submit(data, "current-password", "", origin, 403)
			submit([]byte("foreign"), "current-password", totpNow(secret, 0), origin, 400)
			submit(data, "current-password", totpNow(secret, 1), origin, 202)
			users, err := st.ListUsers(ctx)
			check(err)
			if len(users) != 1 {
				t.Fatal("changed live database before restart")
			}
			select {
			case <-restart:
			case <-time.After(3 * time.Second):
				t.Fatal("missing restart")
			}
			check(st.Close())
			check(backup.ApplyWeb(dir))
			check(backup.ApplyWeb(dir))
			restored, err := store.Open(ctx, path)
			check(err)
			defer restored.Close()
			users, err = restored.ListUsers(ctx)
			check(err)
			if len(users) != 0 {
				t.Fatal("snapshot not restored")
			}
			var chat string
			_, err = restored.GetSetting(ctx, "telegram", &chat)
			check(err)
			if chat != "new chat" {
				t.Fatal("old telegram access restored")
			}
			if _, err = restored.NodeByToken(ctx, "old"); err == nil {
				t.Fatal("old node token accepted")
			}
			_, err = restored.NodeByToken(ctx, "new")
			check(err)
			fresh, err := restored.CreateUser(ctx, store.UserFields{Name: "fresh", Enabled: true}, "fresh", "uuid2", time.Now())
			check(err)
			if fresh.ID <= later.ID {
				t.Fatal("reused an ID after restore")
			}
			current, err := restored.AdminByID(ctx, admin.ID)
			check(err)
			if current.PasswordHash != newAdmin.PasswordHash || current.TOTPSecret != secret {
				t.Fatal("credentials rolled back")
			}
			if _, err = auth.NewService(restored).Authenticate(ctx, token); err == nil {
				t.Fatal("old session still active")
			}
			if status, _ := backup.WebStatus(dir); status != "ok" {
				t.Fatal(status)
			}
		})
	}
}
