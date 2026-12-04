package server

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMCPHealthStartupSkipsServerDisabledWhileQueued(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := &Server{m: startupMCPHealthPG(t), ctx: ctx}
	var fail atomic.Bool
	var firstRequests, queuedRequests atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	first := mcpHealthFixture(t, &fail, &firstRequests, func() {
		enteredOnce.Do(func() { close(entered) })
		select {
		case <-release:
		case <-ctx.Done():
		}
	})
	firstConfig := saveHealthFixture(t, s, first.URL)
	queued := mcpHealthFixture(t, &fail, &queuedRequests, nil)
	queuedConfig := saveHealthFixture(t, s, queued.URL)
	done := make(chan struct{})
	go func() {
		s.checkMCPHealthOnStartup()
		close(done)
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first startup check did not reach tools/list")
	}
	// The startup loop has already captured both enabled configurations, but is
	// waiting on the first server. Disabling the second must prevent any dial.
	queuedConfig.Enabled = false
	if _, err := s.m.pg.SaveMCP(queuedConfig); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("startup checks did not finish")
	}
	if queuedRequests.Load() != 0 {
		t.Fatalf("contacted the disabled queued server %d times", queuedRequests.Load())
	}
	if got := readHealthFixture(t, s, queuedConfig.ID); got.Health != nil || len(got.Tools) != 0 {
		t.Fatal("disabled queued server acquired an observation or tool cache")
	}
	if got := readHealthFixture(t, s, firstConfig.ID); firstRequests.Load() == 0 || got.Health == nil || !got.Health.OK {
		t.Fatal("first startup check did not complete successfully")
	}
}
