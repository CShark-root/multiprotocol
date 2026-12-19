package api

import (
	"testing"
	"time"
)

func TestRateLimiterWindow(t *testing.T) {
	l := newRateLimiter(1, time.Minute)
	start := time.Unix(100, 0)
	end := start.Add(time.Minute)
	if !l.allow("a", start) || l.allow("a", start) || !l.blocked("a", start) {
		t.Fatal("limit not enforced")
	}
	if !l.allow("b", start.Add(time.Second)) || l.blocked("a", end) {
		t.Fatal("independent windows expected")
	}
	if !l.allow("c", end) || l.hits["a"] != nil || !l.blocked("b", end) || !l.allow("a", end) {
		t.Fatal("incorrect expiry or cleanup")
	}
}
