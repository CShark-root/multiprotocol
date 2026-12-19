package api

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"panel/internal/panel/journal"
)

func TestLogStreamEndsOnPanelStop(t *testing.T) {
	stopping := make(chan struct{})
	s := server{Deps: Deps{Journal: journal.NewHub(nil), Stopping: stopping}}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, "GET", "/logs", nil)
	w := httptest.NewRecorder()
	close(stopping)
	s.streamLogs(w, r)
	if !w.Flushed || ctx.Err() != nil {
		t.Fatal("stream did not finish promptly on shutdown")
	}
}
