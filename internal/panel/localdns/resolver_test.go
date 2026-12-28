package localdns

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"panel/internal/panel/geo"
	"panel/internal/panel/routing"
)

func TestLocalDNS(t *testing.T) {
	var calls atomic.Int32
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		var m dns.Message
		if m.Unpack(b) != nil || len(m.Questions) != 1 {
			t.Error("bad question")
			return
		}
		q := m.Questions[0]
		if q.Name.String() == "error.test." {
			w.WriteHeader(503)
			return
		}
		m.Response = true
		m.Answers = []dns.Resource{{Header: dns.ResourceHeader{Name: q.Name, Class: q.Class, Type: q.Type, TTL: 120}, Body: &dns.AResource{A: [4]byte{192, 0, 2, 1}}}}
		if q.Name.String() == "alias.test." {
			m.Answers[0].Body = &dns.CNAMEResource{CNAME: dns.MustNewName("ads.test.")}
		}
		b, _ = m.Pack()
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(b)
	}))
	defer mock.Close()
	old := upstream
	upstream = mock.Client()
	defer func() { upstream = old }()
	var server Server
	defer server.Close()
	settings := routing.DNSSettings{Upstream: "google", Local: true, Filter: "geo", Deny: []string{"ads.test"}, Allow: []string{"ok.ads.test"}}
	previousURL := routing.DNSUpstreams["google"]
	routing.DNSUpstreams["google"] = mock.URL
	defer func() { routing.DNSUpstreams["google"] = previousURL }()
	ads := geo.Site{Domains: []geo.Domain{{Kind: geo.KindSuffix, Value: "tracking.test"}}}
	port, err := server.Configure(settings, ads)
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	var id uint16
	query := func(name string, code dns.RCode) {
		t.Helper()
		id++
		m := dns.Message{Header: dns.Header{ID: id}, Questions: []dns.Question{{Name: dns.MustNewName(name + "."), Type: dns.TypeA, Class: dns.ClassINET}}}
		b, err := m.Pack()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...)); err != nil {
			t.Fatal(err)
		}
		var size uint16
		if err = binary.Read(c, binary.BigEndian, &size); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, size)
		var got dns.Message
		if _, err = io.ReadFull(c, buf); err != nil || got.Unpack(buf) != nil || got.ID != id || got.RCode != code {
			t.Fatal(name, err, got)
		}
	}
	query("abc.ads.test", dns.RCodeNameError)
	query("sub.tracking.test", dns.RCodeNameError)
	if calls.Load() != 0 {
		t.Fatal("blocked name went upstream")
	}
	query("ok.ads.test", 0)
	query("ok.ads.test", 0)
	query("notads.test", 0)
	query("alias.test", dns.RCodeNameError)
	query("error.test", dns.RCodeServerFailure)
	if stats := server.Stats(); stats.Blocked != 3 || stats.Hits != 1 || stats.Failures != 1 || calls.Load() != 4 {
		t.Fatal(stats, calls.Load())
	}
	settings.Allow = nil
	if next, err := server.Configure(settings, ads); err != nil || next != port {
		t.Fatal(next, err)
	}
	query("ok.ads.test", dns.RCodeNameError)
	server.Close()
	if server.Stats().Active {
		t.Fatal("still active")
	}
}
