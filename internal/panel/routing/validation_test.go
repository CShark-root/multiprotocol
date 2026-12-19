package routing

import "testing"

func TestDNSValidation(t *testing.T) {
	for _, s := range []string{"https://user@host/path", "https://dns.test:0", "https://dns.test:65536", "https://dns.test:", "https://dns.test/#foo", "fe80::1%eth0", "http://dns.test"} {
		if _, err := ParseCustomDNS(s); err == nil {
			t.Error(s)
		}
	}
	for _, s := range []string{"2001:db8::1", "2001:db8::1/64"} {
		d := Defaults()
		d.DNS.Extra = []DNSExtra{{Server: "yandex", Domains: []string{s}}}
		if _, err := Normalize(d, nil); err == nil {
			t.Error(s)
		}
	}
}
func TestNormalizeIPv6AndRegexp(t *testing.T) {
	for in, want := range map[string]string{"2001:db8::1/64": "2001:db8::/64", "regexp:^a:b$": "regexp:^a:b$"} {
		if got, ok := NormalizeMatch(in); !ok || got != want {
			t.Error(in, got)
		}
	}
	if _, ok := NormalizeMatch("regexp:"); ok {
		t.Error("empty regexp")
	}
}
