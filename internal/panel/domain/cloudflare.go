package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Cloudflare struct {
	ZoneID, Token string
}

var cfID = regexp.MustCompile("^[a-f0-9]{32}$")
var cfToken = regexp.MustCompile("^[A-Za-z0-9_.-]{20,256}$")

func (c Cloudflare) Valid() bool { return cfID.MatchString(c.ZoneID) && cfToken.MatchString(c.Token) }

func ValidName(name string) bool {
	if len(name) > 237 || !strings.Contains(name, ".") || net.ParseIP(name) != nil {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if !duckNameRe.MatchString(label) || strings.HasSuffix(label, "-") {
			return false
		}
	}
	return true
}

var cfHTTP = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type cfRecord struct {
	ID      string
	Name    string
	Type    string
	Content string
	Proxied bool
}

// Never expose response bodies, request headers or transport errors to the UI.
func (c Cloudflare) call(ctx context.Context, method, path string, body, out any) error {
	if !c.Valid() {
		return errors.New("Cloudflare: invalid zone ID or API token")
	}
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.cloudflare.com/client/v4/zones/"+c.ZoneID+path, &buf)
	if err != nil {
		return errors.New("Cloudflare: invalid request")
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := cfHTTP.Do(req)
	if err != nil {
		return errors.New("Cloudflare: connection failed")
	}
	defer res.Body.Close()
	var envelope struct {
		Success bool
		Result  json.RawMessage
		Errors  []struct{ Code int }
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&envelope)
	if err != nil || res.StatusCode/100 != 2 || !envelope.Success {
		code := 0
		if len(envelope.Errors) > 0 {
			code = envelope.Errors[0].Code
		}
		return fmt.Errorf("Cloudflare: HTTP %d (code %d)", res.StatusCode, code)
	}
	if out != nil && (len(envelope.Result) == 0 || string(envelope.Result) == "null" || json.Unmarshal(envelope.Result, out) != nil) {
		return errors.New("Cloudflare: invalid response")
	}
	return nil
}

// Use an IPv4 connection independent of the authenticated DNS API.
var traceHTTP = &http.Client{Timeout: 10 * time.Second, CheckRedirect: cfHTTP.CheckRedirect, Transport: &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
}, DisableKeepAlives: true}}

func externalIPv4(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://www.cloudflare.com/cdn-cgi/trace", nil)
	if err != nil {
		return "", err
	}
	res, err := traceHTTP.Do(req)
	if err != nil {
		return "", errors.New("Cloudflare: IPv4 lookup failed")
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	if err == nil && res.StatusCode == 200 {
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(line, "ip="); ok {
				if ip, e := netip.ParseAddr(strings.TrimSpace(v)); e == nil && ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() {
					return ip.String(), nil
				}
			}
		}
	}
	return "", errors.New("Cloudflare: no public IPv4 detected")
}

func (c Cloudflare) checkZone(ctx context.Context, name string) error {
	var zone struct{ Name string }
	if err := c.call(ctx, "GET", "", nil, &zone); err != nil {
		return err
	}
	if !ValidName(name) || zone.Name == "" || (name != zone.Name && !strings.HasSuffix(name, "."+zone.Name)) {
		return errors.New("Cloudflare: domain outside selected zone")
	}
	return nil
}

var ErrExisting = errors.New("Cloudflare: existing A record requires confirmation")

func (c Cloudflare) Sync(ctx context.Context, name, ip, id string, proxied, adopt bool) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if err := c.checkZone(ctx, name); err != nil {
		return "", "", err
	}
	if ip == "" {
		var err error
		ip, err = externalIPv4(ctx)
		if err != nil {
			return "", "", err
		}
	}
	var records []cfRecord
	if err := c.call(ctx, "GET", "/dns_records?type=A&name="+url.QueryEscape(name)+"&per_page=5", nil, &records); err != nil {
		return "", "", err
	}
	if len(records) > 1 {
		return "", "", errors.New("Cloudflare: multiple A records for this name")
	}
	body := map[string]any{"content": ip, "proxied": proxied}
	method, path := "POST", "/dns_records"
	if len(records) == 1 {
		r := records[0]
		if !cfID.MatchString(r.ID) || r.Name != name || r.Type != "A" {
			return "", "", errors.New("Cloudflare: unexpected record")
		}
		if r.ID != id && !adopt {
			return "", "", ErrExisting
		}
		if r.Content == ip && r.Proxied == proxied {
			return r.ID, ip, nil
		}
		method, path = "PATCH", path+"/"+r.ID
		if proxied {
			body["ttl"] = 1
		}
	} else {
		body["name"], body["type"], body["ttl"] = name, "A", 1
	}
	var result cfRecord
	if err := c.call(ctx, method, path, body, &result); err != nil {
		return "", "", err
	}
	if !cfID.MatchString(result.ID) || result.Name != name || result.Type != "A" || result.Content != ip || result.Proxied != proxied {
		return "", "", errors.New("Cloudflare: A record not confirmed")
	}
	return result.ID, ip, nil
}

func (c Cloudflare) present(ctx context.Context, name, value string) (func(context.Context) error, error) {
	var r cfRecord
	if err := c.call(ctx, "POST", "/dns_records", map[string]any{"type": "TXT", "name": "_acme-challenge." + name, "content": value, "ttl": 60}, &r); err != nil {
		return nil, err
	}
	if !cfID.MatchString(r.ID) || r.Type != "TXT" || r.Name != "_acme-challenge."+name {
		return nil, errors.New("Cloudflare: unexpected TXT record")
	}
	return func(ctx context.Context) error { return c.call(ctx, "DELETE", "/dns_records/"+r.ID, nil, nil) }, nil
}
