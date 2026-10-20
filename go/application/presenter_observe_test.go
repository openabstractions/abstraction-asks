package application

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/presenter"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
)

// ASK-O18: ObserveLease waits while a lease holds the session's slot and
// returns released on its release, and stale once the named occurrence is
// answered.
func TestObserveLeaseWaitsForRelease(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fixture requires Windows process creation evidence")
	}
	b, _ := book(t)
	endpoint := listen.Endpoint(fmt.Sprintf("asks-presenter-observe-%d-%d", os.Getpid(), serial.Add(1)))
	h, err := Listen(endpoint, b)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.EnableOperator(func(context.Context, *identity.Peer) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := h.EnablePresenter(func(peer *identity.Peer) (string, bool) {
		proc, err := peer.Process.AtLeast(identity.ProofKernel)
		return "fixture-session", err == nil && proc.PID > 0
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- h.Serve(context.Background()) }()
	defer func() {
		h.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	rec, outcome, err := b.AskApplicationAs("scope", filepath.Join(t.TempDir(), "opencode.exe"), "12345678901234567890",
		asks.ApplicationCommandOnceKey, map[string]string{"program": "OpenCode", "operation": "Open ComfyUI",
			"operationmore": "", "command": "open", "code": "12345678901234567890",
			"until": time.Now().Add(time.Minute).UTC().Format(time.RFC3339)}, listen.Seen{}, asks.Publisher{})
	if err != nil || outcome != "pending" {
		t.Fatal(outcome, err)
	}
	c := wire.NewPresenterClient(listen.FrameClient{Endpoint: endpoint, MaxFrame: MaxFrameBytes})
	free, err := c.ObserveLease("", "", 0)
	if err != nil || free.Outcome != wire.LeaseOutcomeReleased || free.Next == "" {
		t.Fatal(free, err)
	}
	claim, err := c.Claim("")
	if err != nil || claim.Outcome != wire.LeaseOutcomeHeld {
		t.Fatal(claim, err)
	}
	held, err := c.ObserveLease("", "", 0)
	if err != nil || held.Outcome != wire.LeaseOutcomeBusy {
		t.Fatal(held, err)
	}
	out := make(chan wire.LeaseObservation, 1)
	go func() {
		r, _ := c.ObserveLease(rec.ID, held.Next, 9000)
		out <- r
	}()
	waitForWaiter(t, b)
	if released, err := c.Release(claim.Token, false); err != nil || released.Outcome != wire.LeaseOutcomeReleased {
		t.Fatal(released, err)
	}
	if r := <-out; r.Outcome != wire.LeaseOutcomeReleased || r.Next == held.Next {
		t.Fatal("the release did not end the wait", r)
	}
	if answered, outcome, err := b.AnswerApplication(rec.ID, rec.Options[len(rec.Options)-1]); err != nil || outcome != "answered" || answered.Pending() {
		t.Fatal(answered, outcome, err)
	}
	if stale, err := c.ObserveLease(rec.ID, "", 0); err != nil || stale.Outcome != wire.LeaseOutcomeStale {
		t.Fatal(stale, err)
	}
	if invalid, err := c.ObserveLease("", "not a cursor", 0); err != nil || invalid.Outcome != wire.LeaseOutcomeInvalid {
		t.Fatal(invalid, err)
	}
}
