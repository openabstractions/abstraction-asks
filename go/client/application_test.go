package client

import (
	"context"
	"errors"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-identity/listen"
	"testing"
	"time"
)

func TestObservationRefusesInventedAnswer(t *testing.T) {
	// Presence relationships are received through every generated RPC client and
	// dispatcher by the common IDL corpus. This helper retains answer content.
	for _, r := range []QuestionObservation{{Outcome: wire.ObservationOutcomePending, Answer: &wire.Answer{ID: "x", Pending: true, Yes: true}}, {Outcome: wire.ObservationOutcomeAnswered, Answer: &wire.Answer{ID: "x"}}, {Outcome: wire.ObservationOutcomeAnswered, Answer: &wire.Answer{ID: "x", Option: "allow", Pending: true}}} {
		if _, e := checked(r, nil); e == nil {
			t.Fatal("accepted", r)
		}
	}
	for _, r := range []QuestionObservation{{Outcome: wire.ObservationOutcomePending, Answer: &wire.Answer{ID: "x", Pending: true}}, {Outcome: wire.ObservationOutcomeAnswered, Answer: &wire.Answer{ID: "x", Option: "never", Kept: true}}, {Outcome: wire.ObservationOutcomeGone}} {
		if _, e := checked(r, nil); e != nil {
			t.Fatal(r, e)
		}
	}
}
func TestWaitingBudgetIsCallerConfigured(t *testing.T) {
	c := NewWithTransport(listen.FrameClient{Endpoint: "unused"})
	long := NewWithTransport(listen.FrameClient{Endpoint: "unused", Timeout: 31 * time.Second})
	if long.transport.Timeout != 31*time.Second || c.transport.Timeout != 0 {
		t.Fatal(long.transport.Timeout, c.transport.Timeout)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := c.AskContext(ctx, ApplicationQuestion{}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
