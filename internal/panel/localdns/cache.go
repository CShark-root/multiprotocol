package localdns

import (
	"container/list"
	"sync"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
)

const cacheLimit = 10000
const maxStale = 30 * time.Minute

type cached struct {
	q    dns.Question
	data []byte
	at   time.Time
	ttl  uint32
	next time.Time
	uses int
}
type pending struct {
	done chan struct{}
	msg  dns.Message
	err  error
}
type responseCache struct {
	sync.Mutex
	items      map[dns.Question]*list.Element
	lru        list.List
	flights    map[dns.Question]*pending
	background int
}

func (c *responseCache) size() int { c.Lock(); defer c.Unlock(); return len(c.items) }

func (c *responseCache) store(q dns.Question, m dns.Message, err error) {
	if err != nil {
		return
	}
	if old := c.items[q]; old != nil {
		delete(c.items, q)
		c.lru.Remove(old)
	}
	if m.RCode != dns.RCodeSuccess || m.Truncated || len(m.Answers) == 0 {
		return
	}
	ttl := uint32(300)
	for _, rr := range m.Answers {
		ttl = min(ttl, rr.Header.TTL)
	}
	if ttl == 0 {
		return
	}
	m.Authorities = nil
	m.Additionals = nil
	data, e := m.Pack()
	if e != nil || len(data) > 4096 {
		return
	}
	if c.items == nil {
		c.items = make(map[dns.Question]*list.Element)
	}
	if len(c.items) >= cacheLimit {
		old := c.lru.Back()
		delete(c.items, old.Value.(*cached).q)
		c.lru.Remove(old)
	}
	c.items[q] = c.lru.PushFront(&cached{q: q, data: data, at: time.Now(), ttl: ttl})
}

func (r *resolver) fetch(q dns.Question, p *pending, background bool) {
	p.msg, p.err = r.query(q)
	c := &r.cache
	c.Lock()
	if !r.config.DisableCache {
		c.store(q, p.msg, p.err)
	}
	if background {
		c.background--
	}
	delete(c.flights, q)
	close(p.done)
	c.Unlock()
}

func (r *resolver) lookup(q dns.Question) (dns.Message, string, error) {
	c := &r.cache
	c.Lock()
	if c.flights == nil {
		c.flights = make(map[dns.Question]*pending)
	}
	p := c.flights[q]
	var stale dns.Message
	var until time.Time
	if el := c.items[q]; el != nil {
		hit := el.Value.(*cached)
		age := time.Since(hit.at)
		life := time.Duration(hit.ttl) * time.Second
		var m dns.Message
		if age < life && m.Unpack(hit.data) == nil {
			c.lru.MoveToFront(el)
			hit.uses++
			// Only prefetch popular names near expiry. Bound parallel refreshes.
			if hit.uses >= 3 && life >= 10*time.Second && life-age <= life/10 && p == nil && c.background < 8 && time.Now().After(hit.next) {
				hit.next = time.Now().Add(5 * time.Second)
				p = &pending{done: make(chan struct{})}
				c.flights[q] = p
				c.background++
				go r.fetch(q, p, true)
			}
			c.Unlock()
			for i := range m.Answers {
				m.Answers[i].Header.TTL -= uint32(age / time.Second)
			}
			r.hits.Add(1)
			return m, "cache", nil
		}
		if r.config.Stale && age < life+maxStale && stale.Unpack(hit.data) == nil {
			until = hit.at.Add(life + maxStale)
		}
	}
	leader := p == nil
	if leader {
		p = &pending{done: make(chan struct{})}
		c.flights[q] = p
	}
	c.Unlock()
	if leader {
		r.fetch(q, p, false)
	} else {
		<-p.done
	}
	if p.err != nil && time.Until(until) >= time.Second {
		for i := range stale.Answers {
			stale.Answers[i].Header.TTL = min(10, uint32(time.Until(until)/time.Second))
		}
		r.staleHits.Add(1)
		return stale, "stale", nil
	}
	return p.msg, "upstream", p.err
}

func (r *resolver) resolve(q dns.Question, id uint16) dns.Message {
	r.queries.Add(1)
	reply := dns.Message{Header: dns.Header{ID: id, Response: true, RecursionDesired: true, RecursionAvailable: true}, Questions: []dns.Question{q}}
	if q.Class != dns.ClassINET || (q.Type != dns.TypeA && q.Type != dns.TypeAAAA && q.Type != dns.Type(65)) {
		reply.RCode = dns.RCodeRefused
		return reply
	}
	name := q.Name.String()
	reason := r.reason(name)
	defer func() { r.daily.record(time.Now(), reason) }()
	if r.config.QueryLog {
		defer func() { r.journal.record(name, reason) }()
	}
	if !blocked(reason) {
		m, source, err := r.lookup(q)
		if err != nil {
			r.failures.Add(1)
			reply.RCode = dns.RCodeServerFailure
			reason = "error"
			return reply
		}
		// Check aliases even on cached answers so a newly loaded block list
		// applies immediately. An explicit exception also permits its aliases.
		if reason != "allow" {
			for _, rr := range m.Answers {
				if cn, ok := rr.Body.(*dns.CNAMEResource); ok {
					if rule := r.reason(cn.CNAME.String()); blocked(rule) {
						reason = rule
						break
					}
				}
			}
		}
		if !blocked(reason) {
			reason = source
			if m.RCode == dns.RCodeNameError {
				reason = "nxdomain"
			}
			m.ID = id
			return m
		}
	}
	r.blocked.Add(1)
	reply.RCode = dns.RCodeNameError
	return reply
}
