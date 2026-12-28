package domain

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestCloudflareRecords(t *testing.T) {
	ctx := t.Context()
	c := Cloudflare{ZoneID: strings.Repeat("a", 32), Token: "MixedCase-Token_123456789"}
	const name = "vpn.example.org"
	const ip = "192.0.2.1"
	id := strings.Repeat("b", 32)
	txt := strings.Repeat("c", 32)
	var records []cfRecord
	records = []cfRecord{}
	var writes []string
	fail := false
	old := cfHTTP
	defer func() { cfHTTP = old }()
	cfHTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.cloudflare.com" || req.Header.Get("Authorization") != "Bearer "+c.Token {
			t.Fatal("unexpected request")
		}
		path := strings.TrimPrefix(req.URL.Path, "/client/v4/zones/"+c.ZoneID)
		var result any
		if req.Method != "GET" {
			writes = append(writes, req.Method+path)
		}
		switch req.Method + path {
		case "GET":
			result = map[string]string{"name": "example.org"}
		case "GET/dns_records":
			if req.URL.Query().Get("name") != name || req.URL.Query().Get("type") != "A" {
				t.Fatal("unscoped lookup")
			}
			result = records
		case "POST/dns_records", "PATCH/dns_records/" + id:
			var r cfRecord
			if err := json.NewDecoder(req.Body).Decode(&r); err != nil {
				t.Fatal(err)
			}
			if r.Type == "TXT" {
				if r.Name != "_acme-challenge."+name || r.Content != "proof" {
					t.Fatal(r)
				}
				r.ID = txt
			} else {
				if req.Method == "PATCH" {
					r.Name, r.Type = name, "A"
				}
				r.ID = id
				records = []cfRecord{r}
			}
			result = r
		case "DELETE/dns_records/" + txt:
			result = map[string]string{"id": txt}
		default:
			t.Fatal("unexpected operation", req.Method, path)
		}
		b, _ := json.Marshal(map[string]any{"success": !fail, "result": result, "errors": []any{map[string]any{"code": 1000, "message": c.Token}}})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
	})}
	if _, _, err := c.Sync(ctx, "evilexample.org", ip, "", false, false); err == nil {
		t.Fatal("accepted wrong zone")
	}
	got, _, err := c.Sync(ctx, name, ip, "", false, false)
	if err != nil || got != id {
		t.Fatal(got, err)
	}
	if _, _, err = c.Sync(ctx, name, ip, id, false, false); err != nil || len(writes) != 1 {
		t.Fatal("unnecessary update", writes, err)
	}
	if _, _, err = c.Sync(ctx, name, ip, "", true, false); !errors.Is(err, ErrExisting) {
		t.Fatal("unconfirmed takeover", err)
	}
	if _, _, err = c.Sync(ctx, name, ip, "", true, true); err != nil || !records[0].Proxied {
		t.Fatal(err)
	}
	records = append(records, records[0])
	if _, _, err = c.Sync(ctx, name, ip, id, false, true); err == nil {
		t.Fatal("ambiguous record")
	}
	cleanup, err := c.present(ctx, name, "proof")
	if err != nil {
		t.Fatal(err)
	}
	if err = cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 4 || writes[3] != "DELETE/dns_records/"+txt {
		t.Fatal(writes)
	}
	fail = true
	if err = c.checkZone(ctx, name); err == nil || strings.Contains(err.Error(), c.Token) {
		t.Fatal("provider error not sanitized")
	}
}

func TestCloudflareDynamicIPv4(t *testing.T) {
	oldAPI, oldTrace := cfHTTP, traceHTTP
	defer func() { cfHTTP, traceHTTP = oldAPI, oldTrace }()
	const name = "vpn.example.org"
	id := strings.Repeat("c", 32)
	c := Cloudflare{ZoneID: strings.Repeat("a", 32), Token: "MixedCase-Token_123456789"}
	ip := "192.0.2.10"
	current := cfRecord{ID: id, Name: name, Type: "A", Content: ip}
	patches := 0
	traceHTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "www.cloudflare.com" || req.Header.Get("Authorization") != "" {
			t.Fatal("trace request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("fl=test\nip=" + ip + "\n"))}, nil
	})}
	cfHTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		var result any
		switch {
		case req.Method == "GET" && strings.HasSuffix(req.URL.Path, c.ZoneID):
			result = map[string]string{"name": "example.org"}
		case req.Method == "GET":
			result = []cfRecord{current}
		case req.Method == "PATCH" && strings.HasSuffix(req.URL.Path, "/"+id):
			patches++
			if err := json.NewDecoder(req.Body).Decode(&current); err != nil {
				t.Fatal(err)
			}
			result = current
		default:
			t.Fatal("unexpected DNS write")
		}
		b, _ := json.Marshal(map[string]any{"success": true, "result": result})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
	})}
	sync := func() error { _, _, err := c.Sync(t.Context(), name, "", id, false, false); return err }
	if err := sync(); err != nil || patches != 0 {
		t.Fatal("unnecessary update", err)
	}
	ip = "192.0.2.11"
	if err := sync(); err != nil || patches != 1 || current.Content != ip {
		t.Fatal("address not updated", err)
	}
	for _, ip = range []string{"127.0.0.1", "10.0.0.1", "::1", "invalid"} {
		if err := sync(); err == nil || patches != 1 {
			t.Fatal("invalid address published", ip)
		}
	}
}
