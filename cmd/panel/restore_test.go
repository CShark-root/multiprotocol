package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"panel/internal/panel/backup"
	"panel/internal/panel/config"
	"panel/internal/panel/store"
)

func TestConsoleMigration(t *testing.T) {
	ctx, src := t.Context(), t.TempDir()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	cfg, _, err := config.LoadOrCreate(src)
	check(err)
	st, err := store.Open(ctx, filepath.Join(src, "panel.db"))
	check(err)
	defer st.Close()
	admin, err := st.CreateFirstAdmin(ctx, "original", "old hash", now)
	check(err)
	check(st.SetAdminTOTP(ctx, admin, "otp", 10, ""))
	u, err := st.CreateUser(ctx, store.UserFields{Name: "phone", Enabled: true, TrafficLimit: 500, SpeedLimitMbps: 10, AmneziaKey: "vpn://example"}, "token", "uuid", now)
	check(err)
	check(st.AddTraffic(ctx, map[int64]int64{u.ID: 120}, now))
	node, err := st.CreateNode(ctx, "remote", "remote.example.org", "node-hash", now)
	check(err)
	ib, err := st.CreateInbound(ctx, store.InboundFields{Protocol: "vless", Transport: "tcp", Port: 443, Enabled: true, NodeID: node.ID, Settings: store.InboundSettings{Reality: &store.RealitySettings{PrivateKey: "private"}}}, now)
	check(err)
	check(st.SetSetting(ctx, "telegram", "original bot"))
	check(st.SetSetting(ctx, "routing", "original routing"))
	check(os.MkdirAll(filepath.Join(src, "tls", "acme"), 0700))
	for _, name := range []string{"cert.pem", "key.pem", "account.key"} {
		check(os.WriteFile(filepath.Join(src, "tls", "acme", name), []byte(name), 0600))
	}
	var archive bytes.Buffer
	check(backup.Write(ctx, st, src, &archive))
	check(st.Close())
	for _, ext := range []string{"tar.gz", "mpbk"} {
		t.Run(ext, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			dir := t.TempDir()
			target := filepath.Join(dir, "panel.db")
			old, err := store.Open(ctx, target)
			check(err)
			check(old.Close())
			key, err := os.ReadFile(filepath.Join(dir, "master.key"))
			check(err)
			data := archive.Bytes()
			if ext == "mpbk" {
				data, err = backup.Encrypt(data, "test password")
				check(err)
				r, w, err := os.Pipe()
				check(err)
				defer r.Close()
				_, err = w.WriteString("test password\n")
				check(err)
				check(w.Close())
				previous := os.Stdin
				os.Stdin = r
				defer func() { os.Stdin = previous }()
			}
			path := filepath.Join(dir, "snapshot."+ext)
			check(os.WriteFile(path, data, 0600))
			if restoreCmd([]string{"-data-dir", dir, path}) != 0 {
				t.Fatal("restore failed")
			}
			prior, err := os.ReadFile(filepath.Join(dir, "master.key.before-restore"))
			check(err)
			if !bytes.Equal(prior, key) {
				t.Fatal("previous key lost")
			}
			got, err := config.Load(dir)
			check(err)
			if got != cfg {
				t.Fatal("address changed")
			}
			for _, name := range []string{"cert.pem", "key.pem", "account.key"} {
				b, err := os.ReadFile(filepath.Join(dir, "tls", "acme", name))
				check(err)
				if string(b) != name {
					t.Fatal("changed certificate files")
				}
			}
			db, err := store.Open(ctx, target)
			check(err)
			defer db.Close()
			a, err := db.AdminByUsername(ctx, "original")
			check(err)
			if a.TOTPSecret != "otp" || a.PasswordHash != "old hash" {
				t.Fatal("credentials")
			}
			user, err := db.GetUserBySubToken(ctx, "token")
			check(err)
			if user.UUID != "uuid" || user.TrafficUsed != 120 || user.TrafficLimit != 500 || user.SpeedLimitMbps != 10 || user.AmneziaKey != "vpn://example" {
				t.Fatal("user data")
			}
			n, err := db.NodeByToken(ctx, "node-hash")
			check(err)
			in, err := db.GetInbound(ctx, ib.ID)
			check(err)
			if in.NodeID != n.ID || in.Settings.Reality.PrivateKey != "private" {
				t.Fatal("inbound data")
			}
			for k, want := range map[string]string{"telegram": "original bot", "routing": "original routing"} {
				var got string
				_, err := db.GetSetting(ctx, k, &got)
				check(err)
				if got != want {
					t.Fatal(k)
				}
			}
		})
	}
}
