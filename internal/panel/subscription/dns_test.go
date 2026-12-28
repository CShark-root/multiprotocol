package subscription

import (
	"bytes"
	"os"
	"os/exec"
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
	"path/filepath"
	"testing"
)

func TestFakeDNSProfiles(t *testing.T) {
	ibs := []store.Inbound{{ID: 1, Enabled: true, Protocol: "vmess", Transport: "tcp", Port: 443, Remark: "test"}}
	u := store.User{ID: 1, UUID: "11111111-2222-4333-8444-555555555555"}
	for _, build := range []func([]store.Inbound, store.User, string, string, bool) ([]byte, error){SingBoxProfile, MihomoProfile} {
		for _, mode := range []string{routing.ClientAll, routing.ClientBlockedOnly, routing.ClientRuDirect} {
			b, err := build(ibs, u, "vpn.example.org", mode, true)
			if err != nil || bytes.Contains(b, []byte("198.18.0.")) != (mode == routing.ClientAll) {
				t.Fatal(mode, err)
			}
			if mode != routing.ClientAll {
				continue
			}
			if bin := os.Getenv("PANEL_TEST_MIHOMO"); bin != "" && bytes.Contains(b, []byte("fake-ip-range")) {
				dir := t.TempDir()
				if geo := os.Getenv("PANEL_TEST_GEOIP"); geo != "" {
					if err := os.Symlink(geo, filepath.Join(dir, "geoip.dat")); err != nil {
						t.Fatal(err)
					}
				}
				p := filepath.Join(dir, "client.json")
				if err := os.WriteFile(p, b, 0600); err != nil {
					t.Fatal(err)
				}
				if out, err := exec.Command(bin, "-t", "-d", dir, "-f", p).CombinedOutput(); err != nil {
					t.Fatalf("%v %s", err, out)
				}
			}
			if bin := os.Getenv("PANEL_TEST_SINGBOX"); bin != "" && bytes.Contains(b, []byte("dns-fake")) {
				p := filepath.Join(t.TempDir(), "client.json")
				if err := os.WriteFile(p, b, 0600); err != nil {
					t.Fatal(err)
				}
				if out, err := exec.Command(bin, "check", "-c", p).CombinedOutput(); err != nil {
					t.Fatalf("%v %s", err, out)
				}
			}
		}
	}
}
