package warp

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"os/exec"
	"panel/internal/panel/compile"
	"panel/internal/panel/routing"
	"path/filepath"
	"strings"
	"testing"
)

type fakeCloudflare func(*http.Request) (*http.Response, error)

func (f fakeCloudflare) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestMasqueRegistration(t *testing.T) {
	old := client
	defer func() { client = old }()
	for _, fail := range []bool{false, true} {
		peer, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		pub, err := x509.MarshalPKIXPublicKey(&peer.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		var enrolled string
		var deleted bool
		client = &http.Client{Transport: fakeCloudflare(func(req *http.Request) (*http.Response, error) {
			var body map[string]any
			if req.Body != nil {
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
			}
			if req.Method != "POST" && req.Header.Get("Authorization") != "Bearer test-secret-token" {
				t.Fatal("missing device token")
			}
			r := regResponse{ID: "new-device", Token: "test-secret-token"}
			switch req.Method {
			case "POST":
				if body["tunnel_type"] != "wireguard" {
					t.Fatal("bootstrap")
				}
			case "PATCH":
				if body["tunnel_type"] != "masque" || body["key_type"] != "secp256r1" || body["warp_enabled"] != true {
					t.Fatal("invalid enrollment")
				}
				enrolled = body["key"].(string)
				if !fail {
					r.Config.Interface.Addresses.V4 = "172.16.0.2"
					r.Config.Interface.Addresses.V6 = "2606:4700:110::2"
					if err := json.Unmarshal([]byte(`[{"endpoint":{"v4":"162.159.198.2:0"}}]`), &r.Config.Peers); err != nil {
						t.Fatal(err)
					}
					r.Config.Peers[0].PublicKey = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub}))
				}
			case "DELETE":
				deleted = true
			default:
				t.Fatal(req.Method)
			}
			data, _ := json.Marshal(r)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
		})}
		a, err := RegisterMasque(t.Context())
		if fail {
			if err == nil || a != nil || !deleted {
				t.Fatal("failed enrollment was not cleaned up")
			}
			continue
		}
		if err != nil || a == nil || deleted || a.Endpoint != "162.159.198.2:443" {
			t.Fatal("register", err)
		}
		der, err := base64.StdEncoding.DecodeString(a.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		k, err := x509.ParseECPrivateKey(der)
		if err != nil {
			t.Fatal(err)
		}
		pk, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
		if base64.StdEncoding.EncodeToString(pk) != enrolled {
			t.Fatal("unrelated device keys")
		}
		rt := compile.Routing{Warp: a, Final: routing.WARP, Bridge: routing.Bridge{Port: 39123, User: "test", Password: "test"}}
		b, err := compile.Xray(nil, nil, "127.0.0.1:39124", rt)
		if err != nil || !strings.Contains(string(b), `"protocol": "masque"`) || strings.Contains(string(b), "wireguard") || strings.Contains(string(b), a.Token) {
			t.Fatal("unexpected MASQUE outbound", err)
		}
		if xr := os.Getenv("TEST_XRAY"); xr != "" {
			p := filepath.Join(t.TempDir(), "warp.json")
			if err = os.WriteFile(p, b, 0600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.CommandContext(t.Context(), xr, "run", "-test", "-c", p).CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
		}
	}
}
