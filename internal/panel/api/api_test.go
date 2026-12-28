package api_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"panel/internal/agent"
	"panel/internal/panel/api"
	"panel/internal/panel/auth"
	"panel/internal/panel/config"
	"panel/internal/panel/journal"
	"panel/internal/panel/service"
	"panel/internal/panel/stealth"
	"panel/internal/panel/store"
)

const (
	base    = "TestBasePath123"
	subPath = "TestSubPath456"
)

type client struct {
	t      *testing.T
	url    string // panel prefix
	server string // server root
	http   *http.Client
	store  *store.Store
}

func newClient(t *testing.T) *client {
	return newClientWithVersion(t, nil)
}

func newClientWithVersion(t *testing.T, version func(int64) string) *client {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dataDir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	panelCfg, _, err := config.LoadOrCreate(dataDir)
	if err != nil {
		t.Fatal(err)
	}

	h := api.New(api.Deps{
		XrayVersion: version,
		Panel:       api.PanelConfig{DataDir: dataDir, Current: panelCfg},
		BasePath:    base,
		Auth:        auth.NewService(st),
		Users:       service.NewUsers(st, nil),
		Inbounds:    service.NewInbounds(st, nil, 1),
		Events:      service.NewEvents(st),
		Routing:     service.NewRouting(st, service.NewEvents(st), t.TempDir(), nil, nil, slog.Default()),
		Domains:     service.NewDomains(st, service.NewEvents(st), t.TempDir(), slog.Default()),
		Telegram:    service.NewNotifier(st, service.NewEvents(st), t.TempDir(), "test", slog.Default()),
		Journal:     journal.NewHub(st),
		Store:       st,
		Agent:       agent.New(),
		Web: fstest.MapFS{
			"index.html":      {Data: []byte("<html><head><title>x</title></head></html>")},
			"assets/app-1.js": {Data: []byte("console.log(1)")},
		},
		PublicHost: "203.0.113.5",
		SubBaseURL: "https://203.0.113.5:4000/" + subPath + "/",
	})
	sub := api.NewSubscription(api.SubscriptionDeps{XrayVersion: version, SubPath: subPath, Store: st, Events: service.NewEvents(st), PublicHost: "203.0.113.5", Decoy: config.DecoyNotFound})
	srv := httptest.NewServer(stealth.Gate(config.DecoyNotFound, map[string]http.Handler{base: h, subPath: sub}))
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return &client{t: t, url: srv.URL + "/" + base, server: srv.URL, http: &http.Client{Jar: jar}, store: st}
}

// freePort returns a TCP port that is free right now.
func freePort(t *testing.T, excluded ...int) int {
	t.Helper()
	// The API test stores inbounds without starting a listener, so Linux can
	// hand out an already configured port again. Keep rejected ports bound.
	for {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		port := l.Addr().(*net.TCPAddr).Port
		if !slices.Contains(excluded, port) {
			return port
		}
	}
}

func TestInboundsAndSubscription(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})

	port := freePort(t)
	c.expect(400, "POST", "/api/inbounds", map[string]any{"remark": "x", "transport": "quic", "port": port, "target": "www.microsoft.com"})
	c.expect(400, "POST", "/api/inbounds", map[string]any{"remark": "x", "transport": "xhttp", "port": port, "target": "not a host"})
	c.expect(400, "POST", "/api/inbounds", map[string]any{"remark": "x", "transport": "xhttp", "port": 1, "target": "www.microsoft.com"})

	ib := c.expect(201, "POST", "/api/inbounds", map[string]any{"remark": "Основной", "transport": "xhttp", "port": port, "target": "www.microsoft.com"})
	if ib["publicKey"] == "" || ib["shortId"] == "" || ib["xhttpPath"] == "" || ib["serverName"] != "www.microsoft.com" || ib["target"] != "www.microsoft.com:443" {
		t.Fatalf("defaults not filled: %v", ib)
	}
	if _, leaked := ib["privateKey"]; leaked {
		t.Fatal("private key must never be returned")
	}
	c.expect(400, "POST", "/api/inbounds", map[string]any{"remark": "dup", "transport": "tcp", "port": port, "target": "www.microsoft.com"})

	// Expert settings round-trip; invalid ones are rejected with the field.
	ex := c.expect(201, "POST", "/api/inbounds", map[string]any{
		"remark": "expert", "transport": "xhttp", "port": freePort(t, port), "target": "www.microsoft.com", "xhttpMode": "packet-up",
		"expert": map[string]any{
			"reality": map[string]any{"xver": 1, "mldsa65": true, "shortIds": []string{"", "abcd"}},
			"xhttp":   map[string]any{"paddingBytes": "100-1000", "uplinkHttpMethod": "get", "headers": map[string]string{"X-A": "1"}},
		},
	})
	e := ex["expert"].(map[string]any)
	if e["reality"].(map[string]any)["mldsa65"] != true || e["xhttp"].(map[string]any)["uplinkHttpMethod"] != "GET" {
		t.Fatalf("expert round-trip: %v", e)
	}
	bad := c.expect(400, "POST", "/api/inbounds", map[string]any{
		"remark": "bad", "transport": "xhttp", "port": freePort(t, port, int(ex["port"].(float64))), "target": "www.microsoft.com",
		"expert": map[string]any{"xhttp": map[string]any{"uplinkHttpMethod": "GET"}}, // GET needs packet-up
	})
	if bad["error"].(map[string]any)["field"] != "uplinkHttpMethod" {
		t.Fatalf("expected uplinkHttpMethod error: %v", bad)
	}
	c.expect(204, "DELETE", "/api/inbounds/"+itoa(int(ex["id"].(float64))), nil)

	ibPath := "/api/inbounds/" + itoa(int(ib["id"].(float64)))
	upd := c.expect(200, "PUT", ibPath, map[string]any{"remark": "Main", "transport": "xhttp", "port": port, "target": "www.apple.com", "xhttpPath": ib["xhttpPath"]})
	if upd["publicKey"] != ib["publicKey"] || upd["serverName"] != "www.apple.com" {
		t.Fatalf("keys must survive updates: %v", upd)
	}

	// Hysteria2 listens on UDP, so it may share the port number with Reality.
	hy := c.expect(201, "POST", "/api/inbounds", map[string]any{"remark": "Hy2", "protocol": "hysteria2", "port": port, "obfs": true})
	if hy["network"] != "udp" || hy["serverName"] != "www.bing.com" || hy["obfs"] != true || hy["certPin"] == "" {
		t.Fatalf("hysteria defaults not filled: %v", hy)
	}
	for _, secret := range []string{"obfsPassword", "keyPem", "certPem"} {
		if _, leaked := hy[secret]; leaked {
			t.Fatalf("%s must never be returned", secret)
		}
	}
	c.expect(400, "POST", "/api/inbounds", map[string]any{"remark": "Hy2 dup", "protocol": "hysteria2", "port": port})
	c.expect(400, "POST", "/api/inbounds", map[string]any{"remark": "bad", "protocol": "hysteria2", "port": freePort(t), "masquerade": "http://plain.example.com"})

	u := c.expect(201, "POST", "/api/users", map[string]any{"name": "phone"})
	links := c.expect(200, "GET", "/api/users/"+itoa(int(u["id"].(float64)))+"/links", nil)
	list := links["links"].([]any)
	preview := links["preview"].([]any)
	if len(preview) != 2 || links["status"] != "active" {
		t.Fatalf("unexpected subscription preview: %v", preview)
	}
	for i, item := range preview {
		row := item.(map[string]any)
		if row["links"] != true || row["mihomo"] != true || row["singbox"] != (i == 1) ||
			row["inboundId"] != list[i].(map[string]any)["inboundId"] || row["url"] != nil {
			t.Fatalf("unexpected preview for XHTTP/Hy2: %v", row)
		}
	}
	if len(list) != 2 || !strings.HasPrefix(list[0].(map[string]any)["url"].(string), "vless://") ||
		!strings.HasPrefix(list[1].(map[string]any)["url"].(string), "hysteria2://") {
		t.Fatalf("unexpected links: %v", links)
	}
	subURL := links["subscriptionUrl"].(string)
	if !strings.HasPrefix(subURL, "https://203.0.113.5:4000/"+subPath+"/") {
		t.Fatalf("bad subscription url %q", subURL)
	}
	token := subURL[strings.LastIndex(subURL, "/")+1:]

	resp, err := http.Get(c.server + "/" + subPath + "/" + token)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	decoded, err := base64.StdEncoding.DecodeString(string(body))
	if resp.StatusCode != 200 || err != nil || !strings.Contains(string(decoded), "type=xhttp") || !strings.Contains(string(decoded), "hysteria2://") {
		t.Fatalf("subscription: %d %q (%v)", resp.StatusCode, decoded, err)
	}
	if resp.Header.Get("Subscription-Userinfo") == "" {
		t.Fatal("missing subscription-userinfo header")
	}
	for _, bad := range []string{"/" + subPath + "/AAAAAAAAAAAAAAAAAAAAAAAAAA", "/" + subPath + "/x", "/" + subPath + "/"} {
		resp, err := http.Get(c.server + bad)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("%s: unknown tokens must look like any other miss, got %d", bad, resp.StatusCode)
		}
	}

	userPath := "/api/users/" + itoa(int(u["id"].(float64)))
	for _, state := range []struct {
		enabled bool
		expires string
		code    int
	}{
		{false, "", 404}, {true, "2000-01-01T00:00:00Z", 404}, {true, "", 200},
	} {
		input := map[string]any{"name": "phone", "enabled": state.enabled}
		if state.expires != "" {
			input["expireAt"] = state.expires
		}
		c.expect(200, "PUT", userPath, input)
		p := c.expect(200, "GET", userPath+"/links", nil)
		if available := len(p["preview"].([]any)) > 0; available != (state.code == 200) {
			t.Fatalf("preview availability does not match subscription status %d", state.code)
		}
		for _, format := range []string{"links", "singbox", "clash"} {
			resp, err := http.Get(c.server + "/" + subPath + "/" + token + "?format=" + format)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != state.code || resp.Header.Get("Cache-Control") != "no-store" || (state.code == 404 && resp.Header.Get("Subscription-Userinfo") != "") {
				t.Fatalf("format %s: got %d, want %d", format, resp.StatusCode, state.code)
			}
		}
	}
	c.expect(204, "DELETE", ibPath, nil)
	if l := c.expect(200, "GET", "/api/users/"+itoa(int(u["id"].(float64)))+"/links", nil); len(l["links"].([]any)) != 1 {
		t.Fatalf("the VLESS link must disappear with its inbound: %v", l)
	}
}

func (c *client) do(method, path, contentType string, body any) (int, []byte) {
	c.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.url+path, r)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func (c *client) json(method, path string, body any) (int, []byte) {
	return c.do(method, path, "application/json", body)
}

func (c *client) expect(status int, method, path string, body any) map[string]any {
	c.t.Helper()
	got, out := c.json(method, path, body)
	if got != status {
		c.t.Fatalf("%s %s: status %d, want %d: %s", method, path, got, status, out)
	}
	var m map[string]any
	json.Unmarshal(out, &m)
	return m
}

func TestAuthAndUsersFlow(t *testing.T) {
	c := newClient(t)

	if st := c.expect(200, "GET", "/api/auth/state", nil); st["setupRequired"] != true {
		t.Fatalf("fresh panel must require setup: %v", st)
	}
	c.expect(401, "GET", "/api/users", nil)

	weak := c.expect(400, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "short"})
	if weak["error"].(map[string]any)["field"] != "password" {
		t.Fatalf("expected password validation error: %v", weak)
	}
	c.expect(400, "POST", "/api/auth/setup", map[string]any{"username": "admin", "password": "x", "extra": 1})

	creds := map[string]string{"username": "admin", "password": "a-long-enough-password"}
	c.expect(200, "POST", "/api/auth/setup", creds)
	c.expect(409, "POST", "/api/auth/setup", creds)
	if st := c.expect(200, "GET", "/api/auth/state", nil); st["authenticated"] != true {
		t.Fatalf("setup must log the admin in: %v", st)
	}

	u := c.expect(201, "POST", "/api/users", map[string]any{"name": "phone", "trafficLimit": 1 << 30})
	if u["status"] != "active" || u["subToken"] == "" {
		t.Fatalf("unexpected new user: %v", u)
	}
	c.expect(409, "POST", "/api/users", map[string]any{"name": "PHONE"})
	c.expect(400, "POST", "/api/users", map[string]any{"name": "bad name; DROP TABLE users"})

	id := int(u["id"].(float64))
	path := "/api/users/" + itoa(id)
	upd := c.expect(200, "PUT", path, map[string]any{"name": "phone", "enabled": false})
	if upd["status"] != "disabled" {
		t.Fatalf("expected disabled status: %v", upd)
	}
	past := c.expect(200, "PUT", path, map[string]any{"name": "phone", "expireAt": "2000-01-01T00:00:00Z"})
	if past["status"] != "disabled" {
		t.Fatal("omitting enabled must preserve the disabled state")
	}
	past = c.expect(200, "PUT", path+"/enabled", map[string]bool{"enabled": true})
	if past["status"] != "expired" {
		t.Fatalf("expected expired status: %v", past)
	}

	if code, body := c.json("GET", "/api/users", nil); code != 200 || !strings.Contains(string(body), `"phone"`) {
		t.Fatalf("list users: %d %s", code, body)
	}
	c.expect(204, "DELETE", path, nil)
	c.expect(404, "GET", path, nil)

	c.expect(204, "POST", "/api/auth/logout", nil)
	c.expect(401, "GET", "/api/users", nil)
	c.expect(401, "POST", "/api/auth/login", map[string]string{"username": "admin", "password": "wrong-password"})
	c.expect(401, "POST", "/api/auth/login", map[string]string{"username": "nobody", "password": "wrong-password"})
	c.expect(200, "POST", "/api/auth/login", creds)
	c.expect(200, "GET", "/api/system", nil)
}

func TestUserGroupIsolation(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	const secret = "vpn://example-private-config-12345678"
	for i := range 24 {
		name := "group-" + itoa(i)
		input := map[string]any{"name": name, "enabled": false, "trafficLimit": 100, "speedLimitMbps": 20, "quotaAction": "throttle", "throttledSpeedMbps": 3, "amneziaKey": secret}
		u := c.expect(201, "POST", "/api/users", input)
		path := "/api/users/" + itoa(int(u["id"].(float64)))
		delete(input, "enabled")
		input["note"] = "edited"
		if got := c.expect(200, "PUT", path, input); got["enabled"] != false {
			t.Fatal("implicit reactivation")
		}
		if i%2 == 0 {
			c.expect(200, "PUT", path+"/enabled", map[string]bool{"enabled": true})
		}
		if err := c.store.AddTraffic(t.Context(), map[int64]int64{int64(u["id"].(float64)): 100}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if i%3 == 0 {
			c.expect(200, "POST", path+"/reset-traffic", nil)
		}
	}
	code, body := c.json("GET", "/api/users", nil)
	var users []store.User
	if code != 200 || json.Unmarshal(body, &users) != nil || len(users) != 24 {
		t.Fatal("group listing")
	}
	for _, u := range users {
		var i int
		if _, err := fmt.Sscanf(u.Name, "group-%d", &i); err != nil {
			t.Fatal(err)
		}
		if u.Enabled != (i%2 == 0) || (u.TrafficUsed == 0) != (i%3 == 0) || u.SpeedLimitMbps != 20 || u.ThrottledSpeedMbps != 3 || u.AmneziaKey != secret {
			t.Fatalf("wrong state for %d", i)
		}
	}
	if err := c.store.AddAudit(t.Context(), store.AuditEntry{TargetType: "user", Action: "user.update", Diff: map[string]string{"AmneziaKey": secret}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	records, err := c.store.ListAudit(t.Context(), 0, 500)
	if err != nil || len(records) < 24 {
		t.Fatal("audit missing")
	}
	for _, r := range records {
		if bytes.Contains(r.Diff, []byte(secret)) {
			t.Fatal("credential in audit")
		}
	}
}

func TestUserExpiryRange(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	u := c.expect(201, "POST", "/api/users", map[string]string{"name": "expiry", "expireAt": "9999-12-31T23:59:59Z"})
	path := "/api/users/" + itoa(int(u["id"].(float64)))
	c.expect(400, "POST", path+"/extend", map[string]int{"days": 1})
	if c.expect(200, "GET", path, nil)["expireAt"] != u["expireAt"] {
		t.Fatal("expiry changed")
	}
}

func TestTestKitPreservesExistingUser(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	u := c.expect(201, "POST", "/api/users", map[string]string{"name": "test-kit"})
	c.expect(201, "POST", "/api/inbounds/test-kit", map[string]any{})
	c.expect(200, "DELETE", "/api/inbounds/test-kit", nil)
	c.expect(200, "GET", "/api/users/"+itoa(int(u["id"].(float64))), nil)
}

func TestTestKit(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})

	kit := c.expect(201, "POST", "/api/inbounds/test-kit", map[string]any{})
	if kit["inbounds"].(float64) != 12 { // 11 + VLESS на ядре sing-box
		t.Fatalf("test kit: %v", kit)
	}
	c.expect(409, "POST", "/api/inbounds/test-kit", map[string]any{})

	code, body := c.json("GET", "/api/inbounds", nil)
	var list []map[string]any
	json.Unmarshal(body, &list)
	if code != 200 || len(list) != 12 {
		t.Fatalf("inbounds after test kit: %d %d", code, len(list))
	}
	ports := map[string]bool{}
	for _, ib := range list {
		key := ib["network"].(string) + "/" + itoa(int(ib["port"].(float64)))
		if ports[key] {
			t.Fatalf("port collision %s", key)
		}
		ports[key] = true
	}

	code, body = c.json("GET", "/api/users", nil)
	var users []map[string]any
	json.Unmarshal(body, &users)
	if code != 200 || len(users) != 1 || users[0]["name"] != "test-kit" {
		t.Fatalf("test-kit user: %s", body)
	}
	links := c.expect(200, "GET", "/api/users/"+itoa(int(users[0]["id"].(float64)))+"/links", nil)
	withURL := 0
	for _, l := range links["links"].([]any) {
		if l.(map[string]any)["url"] != "" {
			withURL++
		}
	}
	if withURL != 11 { // all but ShadowTLS
		t.Fatalf("links with a share URL: %d", withURL)
	}

	if !strings.HasSuffix(links["singboxUrl"].(string), "?format=singbox") {
		t.Fatalf("singboxUrl: %v", links["singboxUrl"])
	}
	// SubBaseURL points at the public address; fetch through the test server.
	token := links["subscriptionUrl"].(string)
	token = token[strings.LastIndex(token, "/")+1:]
	resp, err := http.Get(c.server + "/" + subPath + "/" + token + "?format=singbox")
	if err != nil {
		t.Fatal(err)
	}
	var sb map[string]any
	err = json.NewDecoder(resp.Body).Decode(&sb)
	resp.Body.Close()
	if err != nil || resp.Header.Get("Content-Type") != "application/json; charset=utf-8" || sb["outbounds"] == nil {
		t.Fatalf("sing-box subscription: %v %v", err, sb)
	}

	del := c.expect(200, "DELETE", "/api/inbounds/test-kit", nil)
	if del["inbounds"].(float64) != 12 {
		t.Fatalf("delete test kit: %v", del)
	}
	if code, body := c.json("GET", "/api/users", nil); code != 200 || string(body) != "[]\n" {
		t.Fatalf("test-kit user must be removed: %s", body)
	}
}

func TestJournalEndpoints(t *testing.T) {
	c := newClient(t)
	c.expect(401, "GET", "/api/logs", nil)
	creds := map[string]string{"username": "admin", "password": "a-long-enough-password"}
	c.expect(200, "POST", "/api/auth/setup", creds)
	c.expect(201, "POST", "/api/users", map[string]any{"name": "phone"})
	c.expect(204, "POST", "/api/auth/logout", nil)
	c.expect(401, "POST", "/api/auth/login", map[string]string{"username": "admin", "password": "wrong-password"})
	c.expect(200, "POST", "/api/auth/login", creds)

	code, body := c.json("GET", "/api/events", nil)
	var events []map[string]any
	json.Unmarshal(body, &events)
	if code != 200 || len(events) != 2 || events[0]["type"] != "auth.login" || events[1]["type"] != "auth.failed" {
		t.Fatalf("events: %d %s", code, body)
	}
	if events[1]["data"].(map[string]any)["username"] != "admin" {
		t.Fatalf("failed login must record the attempted name: %v", events[1])
	}

	code, body = c.json("GET", "/api/audit", nil)
	var audit []map[string]any
	json.Unmarshal(body, &audit)
	if code != 200 || len(audit) != 1 || audit[0]["action"] != "user.create" || audit[0]["admin"] != "admin" {
		t.Fatalf("audit: %d %s", code, body)
	}
	if code, _ := c.json("GET", "/api/logs?level=warn&q=x", nil); code != 200 {
		t.Fatalf("logs: %d", code)
	}
}

// totpNow computes the current RFC 6238 code for a base32 secret, offset by
// steps (the server accepts one step either way, each step only once).
func totpNow(secret string, steps int64) string {
	key, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(time.Now().Unix()/30+steps))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[off:off+4])&0x7fffffff)%1_000_000)
}

func TestAccountSecurity(t *testing.T) {
	c := newClient(t)
	creds := map[string]string{"username": "admin", "password": "a-long-enough-password"}
	c.expect(200, "POST", "/api/auth/setup", creds)

	// A second browser session, to see it signed out by a password change.
	other := &client{t: t, url: c.url, server: c.server, http: &http.Client{Jar: mustJar()}}
	other.expect(200, "POST", "/api/auth/login", creds)
	if code, body := c.json("GET", "/api/account/sessions", nil); code != 200 || strings.Count(string(body), `"id"`) != 2 {
		t.Fatalf("sessions: %d %s", code, body)
	}

	c.expect(403, "POST", "/api/account/password", map[string]string{"current": "nope", "next": "another-long-password"})
	c.expect(204, "POST", "/api/account/password", map[string]string{"current": creds["password"], "next": "another-long-password"})
	other.expect(401, "GET", "/api/users", nil) // signed out everywhere else
	c.expect(200, "GET", "/api/users", nil)     // but not here
	creds["password"] = "another-long-password"

	// Two-factor authentication.
	setup := c.expect(200, "POST", "/api/account/totp/setup", map[string]any{})
	secret := setup["secret"].(string)
	c.expect(403, "POST", "/api/account/totp/enable", map[string]string{"secret": secret, "code": "invalid", "password": creds["password"]})
	other.expect(200, "POST", "/api/auth/login", creds)
	enableCode := totpNow(secret, 0)
	c.expect(403, "POST", "/api/account/totp/enable", map[string]string{"secret": secret, "code": enableCode})
	c.expect(204, "POST", "/api/account/totp/enable", map[string]string{"secret": secret, "code": enableCode, "password": creds["password"]})
	c.expect(409, "POST", "/api/account/totp/setup", map[string]any{})
	other.expect(401, "GET", "/api/users", nil)
	c.expect(409, "POST", "/api/account/totp/enable", map[string]string{"secret": secret, "code": totpNow(secret, 1), "password": creds["password"]})
	if a := c.expect(200, "GET", "/api/account", nil); a["totpEnabled"] != true {
		t.Fatalf("account: %v", a)
	}
	c.expect(204, "POST", "/api/auth/logout", nil)
	if e := c.expect(401, "POST", "/api/auth/login", creds); e["error"].(map[string]any)["code"] != "totp_required" {
		t.Fatalf("login without code: %v", e)
	}
	withCode := map[string]string{"username": "admin", "password": creds["password"], "code": enableCode}
	c.expect(401, "POST", "/api/auth/login", withCode) // already used to enable: no replay
	withCode["code"] = totpNow(secret, 1)
	c.expect(200, "POST", "/api/auth/login", withCode)
	c.expect(403, "POST", "/api/account/totp/disable", map[string]string{"password": creds["password"], "code": "123456"})

	// Panel address settings need the password and validate everything.
	ps := c.expect(200, "GET", "/api/settings/panel", nil)
	s := ps["settings"].(map[string]any)
	if ps["pending"] != false || ps["restartSupported"] != false {
		t.Fatalf("panel settings: %v", ps)
	}
	s["password"] = "wrong"
	c.expect(403, "PUT", "/api/settings/panel", s)
	s["password"], s["publicHost"] = creds["password"], "vpn.example.com"
	s["subPath"] = s["basePath"]
	c.expect(400, "PUT", "/api/settings/panel", s) // the two secret paths must differ
	s["subPath"] = "AnotherSecretPath99"
	saved := c.expect(200, "PUT", "/api/settings/panel", s)
	if saved["pending"] != true {
		t.Fatalf("a saved change must be pending until restart: %v", saved)
	}
	c.expect(409, "POST", "/api/settings/restart", map[string]any{})
}

func mustJar() http.CookieJar {
	j, _ := cookiejar.New(nil)
	return j
}

func TestWritesRequireJSON(t *testing.T) {
	c := newClient(t)
	if code, _ := c.do("POST", "/api/auth/setup", "application/x-www-form-urlencoded", nil); code != 415 {
		t.Fatalf("form POST must be rejected, got %d", code)
	}
	req, _ := http.NewRequest("POST", c.url+"/api/auth/login", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("cross-origin POST must be rejected, got %d", resp.StatusCode)
	}
}

func TestSPAServing(t *testing.T) {
	c := newClient(t)
	for _, p := range []string{"/", "/users", "/settings/security"} {
		code, body := c.do("GET", p, "", nil)
		if code != 200 || !strings.Contains(string(body), `<base href="/`+base+`/">`) {
			t.Fatalf("GET %s: %d %s", p, code, body)
		}
	}
	if code, _ := c.do("GET", "/assets/app-1.js", "", nil); code != 200 {
		t.Fatalf("asset: %d", code)
	}
	if code, _ := c.do("GET", "/assets/missing.js", "", nil); code != 404 {
		t.Fatalf("missing asset must 404, got %d", code)
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func TestUserStatsEndpoints(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	expire := time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339)
	u := c.expect(201, "POST", "/api/users", map[string]any{"name": "phone", "expireAt": expire})
	id := itoa(int(u["id"].(float64)))

	// An expired user is extended from today, not from the old date.
	got := c.expect(200, "POST", "/api/users/"+id+"/extend", map[string]int{"days": 30})
	at, _ := time.Parse(time.RFC3339, got["expireAt"].(string))
	if d := time.Until(at); d < 29*24*time.Hour || d > 31*24*time.Hour {
		t.Fatalf("extend: expireAt %v", at)
	}
	c.expect(400, "POST", "/api/users/"+id+"/extend", map[string]int{"days": 0})
	if got := c.expect(200, "POST", "/api/users/"+id+"/reset-traffic", nil); got["trafficUsed"].(float64) != 0 {
		t.Fatalf("reset: %v", got)
	}

	code, body := c.json("GET", "/api/users/"+id+"/traffic?days=7", nil)
	var days []map[string]any
	json.Unmarshal(body, &days)
	if code != 200 || len(days) != 7 || days[6]["day"] != time.Now().Format(time.DateOnly) {
		t.Fatalf("user traffic: %d %s", code, body)
	}
	c.expect(400, "GET", "/api/stats/traffic?days=999", nil)
	if code, body := c.json("GET", "/api/stats/traffic", nil); code != 200 || !strings.HasPrefix(string(body), "[") {
		t.Fatalf("traffic: %d %s", code, body)
	}
	if code, body := c.json("GET", "/api/online", nil); code != 200 || strings.TrimSpace(string(body)) != "[]" {
		t.Fatalf("online: %d %s", code, body)
	}
	c.expect(404, "GET", "/api/users/999/traffic", nil)

	code, body = c.json("GET", "/api/audit", nil)
	if !strings.Contains(string(body), "user.extend") || !strings.Contains(string(body), "user.reset_traffic") {
		t.Fatalf("audit: %d %s", code, body)
	}
}

func TestRoutingEndpoints(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	got := c.expect(200, "GET", "/api/routing", nil)
	if p := got["presets"].(map[string]any); p["blockPrivate"] != true || got["warp"].(map[string]any)["registered"] != false {
		t.Fatalf("defaults: %v", got)
	}
	body := map[string]any{
		"presets": map[string]any{"blockPrivate": true, "blockAds": true, "warpServices": []string{"openai"}},
		"rules":   []map[string]any{{"name": "ru", "enabled": true, "match": []string{"example.ru", "geoip:ru"}, "outbound": "direct"}},
		"warp":    map[string]any{"mode": "off"},
		"dns":     map[string]any{"upstream": "quad9", "strategy": "ipv4"},
		"geo":     map[string]any{"source": "runetfreedom", "autoUpdate": true},
	}
	got = c.expect(200, "PUT", "/api/routing", body)
	rule := got["rules"].([]any)[0].(map[string]any)
	if rule["match"].([]any)[0] != "domain:example.ru" || rule["support"].(map[string]any)["hysteria"] != "full" || rule["id"] == "" {
		t.Fatalf("saved rule: %v", rule)
	}
	// WARP cannot be switched on before it is registered.
	body["warp"] = map[string]any{"mode": "rules"}
	c.expect(400, "PUT", "/api/routing", body)
	body["warp"] = map[string]any{"mode": "off"}
	body["rules"] = []map[string]any{{"enabled": true, "outbound": "block"}}
	c.expect(400, "PUT", "/api/routing", body)
	// The device and bridge are never taken from the request.
	body["rules"] = []map[string]any{}
	body["bridge"] = map[string]any{"port": 1}
	c.expect(400, "PUT", "/api/routing", body)
	c.expect(409, "POST", "/api/routing/warp/license", map[string]string{"license": "abcdefgh-12345678"})
	if code, b := c.json("GET", "/api/routing/geo/codes?q=ru", nil); code != 200 || string(b) != "[]\n" && string(b) != "[]" {
		t.Fatalf("codes: %d %s", code, b)
	}
	code, b := c.json("GET", "/api/audit", nil)
	if !strings.Contains(string(b), "routing.update") {
		t.Fatalf("audit: %d %s", code, b)
	}
}

func TestServerActions(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	c.expect(204, "POST", "/api/system/restart-cores", nil)
	// The test server has no reboot hook; the password is checked first
	// only where rebooting is possible.
	c.expect(501, "POST", "/api/system/reboot", map[string]string{"password": "a-long-enough-password"})
}

func TestDomainEndpoints(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	got := c.expect(200, "GET", "/api/domain", nil)
	if got["hasToken"] != false || got["cert"] != nil || got["ipMode"] != "auto" {
		t.Fatalf("defaults: %v", got)
	}
	c.expect(400, "PUT", "/api/domain", map[string]any{"name": "my vpn", "token": "x", "ipMode": "auto"})
	c.expect(409, "POST", "/api/domain/issue", nil)
}

func TestAmneziaKey(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	c.expect(400, "POST", "/api/users", map[string]any{"name": "a", "amneziaKey": "https://not-a-key"})
	key := "vpn://AAAAeJyrVkrOz0vOz8lKBQAaoQRJ_test-key"
	u := c.expect(201, "POST", "/api/users", map[string]any{"name": "a", "amneziaKey": " " + key + "\n"})
	if u["amneziaKey"] != key {
		t.Fatalf("key: %v", u["amneziaKey"])
	}
	id := itoa(int(u["id"].(float64)))
	got := c.expect(200, "PUT", "/api/users/"+id, map[string]any{"name": "a", "enabled": false, "amneziaKey": key})
	if got["amneziaKey"] != key || got["enabled"] != false {
		t.Fatalf("after update: %v", got)
	}
	if st := c.expect(200, "GET", "/api/amnezia", nil); st["helper"] != false {
		t.Fatalf("no helper in tests: %v", st)
	}
}

func TestBackupDownload(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	c.expect(403, "POST", "/api/system/backup", map[string]string{"password": "wrong"})
	code, body := c.json("POST", "/api/system/backup", map[string]string{"password": "a-long-enough-password"})
	if code != 200 || len(body) < 100 || body[0] != 0x1f || body[1] != 0x8b {
		t.Fatalf("backup: %d, %d bytes", code, len(body))
	}
}

func TestRoutingHistory(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	body := func(ads bool) map[string]any {
		return map[string]any{"presets": map[string]any{"blockPrivate": true, "blockAds": ads}, "rules": []any{}, "warp": map[string]any{"mode": "off"},
			"dns": map[string]any{"upstream": "cloudflare", "strategy": "prefer4"}, "geo": map[string]any{"source": "loyalsoldier", "autoUpdate": true}}
	}
	c.expect(200, "PUT", "/api/routing", body(true))
	c.expect(200, "PUT", "/api/routing", body(true)) // no change, no version
	c.expect(200, "PUT", "/api/routing", body(false))
	code, b := c.json("GET", "/api/routing/history", nil)
	var hist []map[string]any
	json.Unmarshal(b, &hist)
	if code != 200 || len(hist) != 2 || hist[0]["changed"].([]any)[0] != "protection" {
		t.Fatalf("history: %d %s", code, b)
	}
	id, ok := hist[0]["id"].(string)
	if !ok || id == "" {
		t.Fatal("history entry has no id")
	}
	c.expect(409, "POST", "/api/routing/history/0/restore", nil)
	// Another tab saves a change after the admin opened the confirmation.
	other := body(false)
	other["presets"].(map[string]any)["blockSmtp"] = true
	c.expect(200, "PUT", "/api/routing", other)
	c.expect(409, "POST", "/api/routing/history/0/restore?id="+id, nil)
	unchanged := c.expect(200, "GET", "/api/routing", nil)
	if unchanged["presets"].(map[string]any)["blockSmtp"] != true {
		t.Fatal("stale confirmation modified routing")
	}
	got := c.expect(200, "POST", "/api/routing/history/1/restore?id="+id, nil)
	if got["presets"].(map[string]any)["blockAds"] != true {
		t.Fatalf("rollback: %v", got["presets"])
	}
	c.expect(404, "POST", "/api/routing/history/99/restore", nil)
}

func TestTrafficMinutesForDay(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	c.expect(200, "PUT", "/api/settings/traffic", map[string]bool{"detailed": true})
	u := c.expect(201, "POST", "/api/users", map[string]any{"name": "history"})
	id := int64(u["id"].(float64))
	day := time.Now().AddDate(0, 0, -1)
	at := time.Date(day.Year(), day.Month(), day.Day(), 12, 34, 0, 0, time.Local)
	if err := c.store.AddTrafficSample(context.Background(), map[int64]store.TrafficAmount{id: {Up: 20, Down: 100}}, at, true); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/users/%d/traffic/minutes?day=%s", id, at.Format(time.DateOnly))
	status, body := c.json("GET", path, nil)
	if status != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, status, body)
	}
	var rows []store.MinuteTraffic
	if err := json.Unmarshal(body, &rows); err != nil {
		t.Fatal(err)
	}
	first := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.Local)
	end := first.AddDate(0, 0, 1)
	if want := int(end.Sub(first) / time.Minute); len(rows) != want {
		t.Fatalf("got %d points, want %d", len(rows), want)
	}
	if rows[0].Minute != first.Unix() || rows[len(rows)-1].Minute != end.Add(-time.Minute).Unix() {
		t.Fatalf("wrong day bounds: %d..%d", rows[0].Minute, rows[len(rows)-1].Minute)
	}
	point := rows[at.Sub(first)/time.Minute]
	if point.Up != 20 || point.Down != 100 {
		t.Fatalf("wrong selected-day traffic: %+v", point)
	}
	c.expect(400, "GET", path+"x", nil)
	c.expect(400, "GET", fmt.Sprintf("/api/users/%d/traffic/minutes?day=%s", id, time.Now().AddDate(0, 0, 1).Format(time.DateOnly)), nil)
}

func TestSetUserEnabled(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	u := c.expect(201, "POST", "/api/users", map[string]any{"name": "phone"})
	path := "/api/users/" + itoa(int(u["id"].(float64)))
	c.expect(200, "PUT", path, map[string]any{"name": "phone", "note": "renewed", "trafficLimit": 123456})
	path += "/enabled"
	for _, enabled := range []bool{false, false, true} {
		got := c.expect(200, "PUT", path, map[string]bool{"enabled": enabled})
		if got["enabled"] != enabled || got["note"] != "renewed" || got["trafficLimit"] != float64(123456) {
			t.Fatal("unexpected user state after changing enabled")
		}
	}
	c.expect(400, "PUT", path, map[string]any{})
	c.expect(400, "PUT", path, map[string]any{"enabled": nil})
	c.expect(404, "PUT", "/api/users/9999/enabled", map[string]bool{"enabled": true})
}
