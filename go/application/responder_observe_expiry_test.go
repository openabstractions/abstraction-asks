package application

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	waitwire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/responderwait"
	"github.com/openabstractions/abstraction-asks/go/client"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
)

func TestResponderObserveWakesOnlyAtAnAuthorizedChoiceExpiry(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("native Program fixture; no XPC proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	parked, stopParked := context.WithCancel(t.Context())
	defer stopParked()
	b, path := book(t)
	endpoint := listen.Endpoint(fmt.Sprintf("responder-expiry-%d-%d", os.Getpid(), serial.Add(1)))
	ready := make(chan struct{})
	h, err := ListenWithResponderObservation(endpoint, b, func(func()) func() {
		close(ready)
		return func() {}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.EnableResponder(func(context.Context, *identity.Peer, asks.Record, string, string) (ResponderEffect, error) {
		return nil, ErrResponderForbidden
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.EnableResponderWait(func(context.Context, *identity.Peer) (bool, error) {
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.EnableChoiceResponder(func(_ context.Context, _ *identity.Peer, choice asks.ChoiceCandidate) (ChoiceResponderEffect, error) {
		if choice.Record.Request.RequestRef.Key == "visible-expiry" {
			return nil, nil
		}
		return nil, ErrResponderForbidden
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- h.Serve(ctx) }()
	defer func() {
		h.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("responder observation did not start")
	}
	self, err := identity.Self()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	transport := listen.FrameClient{Endpoint: endpoint, Timeout: 3 * time.Second,
		Server: &listen.ServerExpectation{Principal: self, Program: program}}
	session, err := transport.OpenSession(parked)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	parkTransport := &responderObserveTestTransport{ctx: ctx, parked: parked, FrameSession: session}
	responder := waitwire.NewResponderWaitClient(parkTransport)
	app := client.NewChoiceWithTransport(transport)
	share := func(key string, expiry time.Time) string {
		t.Helper()
		request := outputChoice(key)
		request.PendingUntilMs = expiry.UnixMilli()
		got, err := app.ShareContext(ctx, request, []string{"keep"})
		if err != nil || got.Outcome != wire.ChoiceOutcomePending || got.ID == "" {
			t.Fatalf("share %s: %+v %v", key, got, err)
		}
		return got.ID
	}
	now := time.Now().Truncate(time.Millisecond)
	hiddenExpiry, visibleExpiry := now.Add(3*time.Second), now.Add(6*time.Second)
	share("hidden-expiry", hiddenExpiry)
	visible := share("visible-expiry", visibleExpiry)
	choices := wire.NewQuestionResponderClient(transport.WithContext(ctx))
	page, err := choices.ListChoices("", 64)
	if err != nil || page.Outcome != wire.OperatorPageOutcomePage || len(page.Choices) != 1 || page.Choices[0].ID != visible {
		t.Fatalf("initial ListChoices: %+v %v", page, err)
	}
	seed, err := responder.Observe("", 0)
	if err != nil || seed.Outcome != waitwire.OutcomePage || seed.Next == "" {
		t.Fatalf("seed: %+v %v", seed, err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		got waitwire.WaitingChange
		err error
	}
	reply := make(chan answer, 1)
	go func() {
		got, err := responder.Observe(seed.Next, 30000)
		reply <- answer{got, err}
	}()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for b.ChangeGate().Waiting() == 0 || parkTransport.encoded.Load() != 1 {
		select {
		case got := <-reply:
			t.Fatalf("answered before parking: %+v", got)
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("did not enter the parked Observe")
		}
	}
	if !time.Now().Before(hiddenExpiry) {
		t.Fatal("the denied choice expired before the test parked")
	}
	// No Book operation or Rights edit runs between entering the park and
	// receiving this reply. The earlier denied expiry must stay silent.
	select {
	case got := <-reply:
		if got.err != nil || got.got.Outcome != waitwire.OutcomePage || got.got.Next == "" || got.got.Next == seed.Next || time.Now().Before(visibleExpiry) {
			t.Fatalf("expected the authorized expiry to move the cursor: %+v, due %v", got, visibleExpiry)
		}
	case <-ctx.Done():
		t.Fatal("the authorized choice expired without waking Observe")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("Observe modified the Book while projecting expiry: %v", err)
	}
	if parkTransport.sent.Load() != 2 || parkTransport.received.Load() != 2 {
		t.Fatalf("seed and expiry should use two replies: sent=%d received=%d", parkTransport.sent.Load(), parkTransport.received.Load())
	}
}
