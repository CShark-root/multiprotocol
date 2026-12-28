package localdns

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
)

type provider struct {
	name, url string
	wins      atomic.Uint64
	failures  atomic.Uint32
	retryAt   atomic.Int64
}

// A valid negative response is an answer too. Never let a transient
// SERVFAIL, HTTP error or a truncated packet win the race.
func (r *resolver) query(q dns.Question) (dns.Message, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	type result struct {
		p   *provider
		m   dns.Message
		err error
	}
	ch := make(chan result, len(r.providers))
	start := func(p *provider) {
		go func() {
			m, err := p.query(ctx, q)
			if err == nil && (m.Truncated || m.RCode != dns.RCodeSuccess && m.RCode != dns.RCodeNameError) {
				err = errors.New("invalid DNS response")
			}
			if err == nil {
				p.failures.Store(0)
				p.retryAt.Store(0)
			} else if !errors.Is(ctx.Err(), context.Canceled) && p.failures.Add(1) >= 3 {
				p.retryAt.Store(time.Now().Add(30 * time.Second).Unix())
			}
			ch <- result{p, m, err}
		}()
	}
	var backup []*provider
	active := 0
	now := time.Now().Unix()
	for i := range r.providers {
		p := &r.providers[i]
		if p.retryAt.Load() > now {
			backup = append(backup, p)
			continue
		}
		start(p)
		active++
	}
	// A failing provider becomes a standby. Give healthy servers a head
	// start, but still retry standbys if the others fail or stall.
	var delay <-chan time.Time
	if len(backup) > 0 && active > 0 {
		timer := time.NewTimer(750 * time.Millisecond)
		defer timer.Stop()
		delay = timer.C
	}
	for active > 0 || len(backup) > 0 {
		if active == 0 || delay == nil && len(backup) > 0 {
			for _, p := range backup {
				start(p)
				active++
			}
			backup = nil
			delay = nil
		}
		select {
		case <-delay:
			delay = nil
		case <-ctx.Done():
			return dns.Message{}, ctx.Err()
		case out := <-ch:
			active--
			if out.err == nil {
				out.p.wins.Add(1)
				return out.m, nil
			}
		}
	}
	return dns.Message{}, errors.New("no usable DNS response")
}
