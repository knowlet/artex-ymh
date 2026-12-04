package llmpool

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
)

func TestStreamFaultOpensBreakerWithoutReplayingPartialOutput(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		attempts int
	}{
		{"invalid_key", errors.New("provider: status 401: invalid key"), 1},
		{"unavailable", errors.New("provider: status 503: unavailable"), softTripAfter},
		{"connection_reset", errors.New("connection reset by peer"), softTripAfter},
		{"call_deadline", fmt.Errorf("call timeout: %w", context.DeadlineExceeded), softTripAfter},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			primary := &fakeProv{
				events: [][]llm.StreamEvent{{{Type: llm.SETextDelta, Text: "partial"}}},
				errs:   []error{tc.err},
			}
			backup := okProv("backup", "next request")
			health := NewRegistry(nil, nil)
			pool := New([]*Member{member(1, "primary", 10, primary), member(2, "backup", 5, backup)}, health)

			for attempt := 1; attempt <= tc.attempts; attempt++ {
				text, err := drain(pool.Stream(context.Background(), llm.CompletionRequest{}))
				if text != "partial" || !errors.Is(err, tc.err) {
					t.Fatalf("attempt %d: got %q / %v, want original partial output and error", attempt, text, err)
				}
				if backup.calls != 0 {
					t.Fatalf("replayed a partially delivered request on backup (%d calls)", backup.calls)
				}
				st := health.Get(1)
				if attempt < tc.attempts {
					if st.Fails != attempt || st.Trips != 0 || st.Open() {
						t.Fatalf("attempt %d: transient failure accounting = %+v", attempt, st)
					}
				} else if st.Trips != 1 || !st.Open() {
					t.Fatalf("breaker did not open after %d failures: %+v", attempt, st)
				}
			}

			before := health.Get(1)
			text, err := drain(pool.Stream(context.Background(), llm.CompletionRequest{}))
			if err != nil || text != "next request" || primary.calls != tc.attempts || backup.calls != 1 {
				t.Fatalf("next request did not skip the failed profile: text=%q err=%v calls=%d/%d", text, err, primary.calls, backup.calls)
			}
			if health.Get(1) != before {
				t.Fatal("backup success cleared the primary's breaker")
			}
		})
	}
}

func TestStreamFaultRemainsRecordedWhenConsumerContinues(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		fails int
	}{
		{"hard_failure", errors.New("provider: status 401: invalid key"), 0},
		{"transient_failure", errors.New("provider: status 503: unavailable"), softTripAfter - 1},
		{"call_deadline", context.DeadlineExceeded, softTripAfter - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			primary := &fakeProv{
				events: [][]llm.StreamEvent{{{Type: llm.SETextDelta, Text: "partial"}}},
				errs:   []error{tc.err},
			}
			backup := okProv("backup", "next request")
			health := NewRegistry(nil, nil)
			health.Restore(1, State{Fails: tc.fails})
			pool := New([]*Member{member(1, "primary", 10, primary), member(2, "backup", 5, backup)}, health)
			text, failures := "", 0
			for ev, err := range pool.Stream(context.Background(), llm.CompletionRequest{}) {
				if err != nil {
					if !errors.Is(err, tc.err) {
						t.Fatalf("error = %v, want original %v", err, tc.err)
					}
					failures++
					// Keep consuming instead of breaking on error: the pool itself
					// must terminate the failed stream without marking it healthy.
					continue
				}
				if ev.Type == llm.SETextDelta {
					text += ev.Text
				}
			}
			if text != "partial" || failures != 1 || backup.calls != 0 {
				t.Fatalf("terminal stream delivery: text=%q errors=%d backup calls=%d", text, failures, backup.calls)
			}
			if st := health.Get(1); st.Trips != 1 || !st.Open() {
				t.Fatalf("continuing consumer erased the provider fault: %+v", st)
			}
			text, err := drain(pool.Stream(context.Background(), llm.CompletionRequest{}))
			if err != nil || text != "next request" || primary.calls != 1 || backup.calls != 1 {
				t.Fatalf("next request did not avoid failed provider: text=%q err=%v calls=%d/%d", text, err, primary.calls, backup.calls)
			}
		})
	}
}

func TestCallerAndRequestFailuresPreserveProviderHealth(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		context func() (context.Context, context.CancelFunc)
	}{
		{"bad_request", errors.New("provider: status 400: invalid request"), nil},
		{"cancellation_error", context.Canceled, nil},
		{"canceled_caller", errors.New("connection reset by peer"), func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		}},
		{"caller_deadline", context.DeadlineExceeded, func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), time.Unix(1, 0))
		}},
	}
	for _, tc := range cases {
		for _, mode := range []string{"stream", "partial_stream", "complete"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				ctx := context.Background()
				if tc.context != nil {
					var cancel context.CancelFunc
					ctx, cancel = tc.context()
					defer cancel()
				}
				primary := &fakeProv{errs: []error{tc.err}}
				if mode == "partial_stream" {
					primary.events = [][]llm.StreamEvent{{{Type: llm.SETextDelta, Text: "partial"}}}
				}
				backup := okProv("backup", "must not run")
				health := NewRegistry(nil, nil)
				prior := State{Fails: 2, Trips: 1, OpenUntil: time.Unix(1, 0), LastError: "previous failure", LastAt: time.Unix(2, 0)}
				health.Restore(1, prior)
				pool := New([]*Member{member(1, "primary", 10, primary), member(2, "backup", 5, backup)}, health)
				var err error
				if mode == "complete" {
					_, _, _, err = pool.Complete(ctx, llm.CompletionRequest{})
				} else {
					_, err = drain(pool.Stream(ctx, llm.CompletionRequest{}))
				}
				if !errors.Is(err, tc.err) {
					t.Fatalf("error = %v, want original %v", err, tc.err)
				}
				if got := health.Get(1); got != prior {
					t.Fatalf("caller/request failure changed provider health: got %+v want %+v", got, prior)
				}
				if backup.calls != 0 {
					t.Fatalf("caller/request failure triggered %d backup calls", backup.calls)
				}
			})
		}
	}
}

func TestSuccessfulRequestsClearProviderHealth(t *testing.T) {
	for _, mode := range []string{"stream", "complete"} {
		t.Run(mode, func(t *testing.T) {
			health := NewRegistry(nil, nil)
			health.Restore(1, State{Fails: 2, Trips: 1, OpenUntil: time.Unix(1, 0), LastError: "previous failure"})
			pool := New([]*Member{member(1, "primary", 10, okProv("primary", "recovered"))}, health)
			var text string
			var err error
			if mode == "complete" {
				var msg llm.Message
				msg, _, _, err = pool.Complete(context.Background(), llm.CompletionRequest{})
				text = msg.Text()
			} else {
				text, err = drain(pool.Stream(context.Background(), llm.CompletionRequest{}))
			}
			if err != nil || text != "recovered" {
				t.Fatalf("got %q / %v, want successful response", text, err)
			}
			if got := health.Get(1); got != (State{}) {
				t.Fatalf("successful completion left stale health: %+v", got)
			}
		})
	}
}

func TestInterruptedConsumptionDoesNotClearProviderHealth(t *testing.T) {
	for _, mode := range []string{"stop_reading", "cancel_while_reading", "complete_with_canceled_context"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			health := NewRegistry(nil, nil)
			prior := State{Fails: 2, LastError: "previous failure"}
			health.Restore(1, prior)
			// This provider completes without an error even if its context was
			// canceled; that must not erase an earlier provider failure.
			pool := New([]*Member{member(1, "primary", 10, okProv("primary", "partial"))}, health)
			if mode == "complete_with_canceled_context" {
				cancel()
				_, _, _, _ = pool.Complete(ctx, llm.CompletionRequest{})
			} else {
				for range pool.Stream(ctx, llm.CompletionRequest{}) {
					if mode == "stop_reading" {
						break
					}
					cancel()
				}
			}
			if got := health.Get(1); got != prior {
				t.Fatalf("interrupted request changed provider health: got %+v want %+v", got, prior)
			}
		})
	}
}
