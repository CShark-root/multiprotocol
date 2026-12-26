package api_test

import "testing"

func TestDNSCheckAdminOnly(t *testing.T) {
	c := newClient(t)
	const path = "/api/routing/dns/check"
	c.expect(401, "POST", path, map[string]string{})
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	c.expect(400, "POST", path, map[string]string{"domain": "example.org", "type": "A", "url": "https://example.org"})
	c.expect(400, "POST", path, map[string]string{"domain": "example.org", "type": "TXT"})
	c.expect(400, "POST", path, map[string]string{"domain": "https://example.org/home", "type": "AAAA"})
}
