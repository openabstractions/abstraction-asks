package application

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	waitwire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/responderwait"
	"github.com/openabstractions/abstraction-asks/go/client"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
)

func TestResponderObserveTracksAuthorizedChoicesAndIgnoresDeniedRows(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("native Program fixture; no XPC proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	b, _ := book(t)
	endpoint := listen.Endpoint(fmt.Sprintf("responder-views-%d-%d", os.Getpid(), serial.Add(1)))
	ready := make(chan func(), 1)
	h, err := ListenWithResponderObservation(endpoint, b, func(changed func()) func() {
		ready <- changed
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
	var optionalLists atomic.Bool
	if err := h.EnableResponderAdmission(func(context.Context, *identity.Peer) error {
		if !optionalLists.Load() {
			return ErrResponderForbidden
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.EnableChoiceResponder(func(_ context.Context, _ *identity.Peer, choice asks.ChoiceCandidate) (ChoiceResponderEffect, error) {
		if choice.Record.Request.RequestRef.Key == "visible-choice" {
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
	var rightsChanged func()
	select {
	case rightsChanged = <-ready:
	case <-ctx.Done():
		t.Fatal("responder host failed to start")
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
	ordinary := waitwire.NewResponderWaitClient(transport.WithContext(ctx))
	seed, err := ordinary.Observe("", 0)
	if err != nil || seed.Outcome != waitwire.OutcomePage || seed.Next == "" {
		t.Fatalf("seed: %+v %v", seed, err)
	}
	assertNoWaitingQuestions := func() {
		t.Helper()
		page, err := ordinary.ListWaiting("", 64)
		if err != nil || page.Outcome != waitwire.OutcomePage || len(page.IDs) != 0 {
			t.Fatalf("ListWaiting changed: %+v %v", page, err)
		}
	}
	assertNoWaitingQuestions()
	session, err := transport.OpenSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	parkTransport := &responderObserveTestTransport{ctx: t.Context(), parked: t.Context(), FrameSession: session}
	parked := waitwire.NewResponderWaitClient(parkTransport)
	type observation struct {
		out waitwire.WaitingChange
		err error
	}
	reply := make(chan observation, 1)
	go func() {
		out, err := parked.Observe(seed.Next, 30000)
		reply <- observation{out, err}
	}()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for b.ChangeGate().Waiting() == 0 || parkTransport.encoded.Load() != 1 {
		select {
		case got := <-reply:
			t.Fatalf("before parking: %+v", got)
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("did not park")
		}
	}
	app := client.NewChoiceWithTransport(transport)
	share := func(key string) string {
		t.Helper()
		got, err := app.ShareContext(ctx, outputChoice(key), []string{"keep"})
		if err != nil || got.Outcome != wire.ChoiceOutcomePending || got.ID == "" {
			t.Fatalf("share %s: %+v %v", key, got, err)
		}
		return got.ID
	}
	share("denied-choice")
	reader := wire.NewQuestionResponderClient(transport.WithContext(ctx))
	if got, err := reader.ListChoices("", 64); err != nil || got.Outcome != wire.OperatorPageOutcomeForbidden {
		t.Fatalf("denied ListChoices: %+v %v", got, err)
	}
	if got, err := ordinary.Observe(seed.Next, 0); err != nil || got.Outcome != waitwire.OutcomePage || got.Next != seed.Next {
		t.Fatalf("denied edit changed the cursor: %+v %v", got, err)
	}
	optionalLists.Store(true)
	rightsChanged()
	if got, err := ordinary.Observe(seed.Next, 0); err != nil || got.Outcome != waitwire.OutcomePage || got.Next != seed.Next {
		t.Fatalf("granting an empty view changed the cursor: %+v %v", got, err)
	}
	visible := share("visible-choice")
	assertNoWaitingQuestions()
	choices, err := reader.ListChoices("", 64)
	if err != nil || choices.Outcome != wire.OperatorPageOutcomePage || len(choices.Choices) != 1 || choices.Choices[0].ID != visible {
		t.Fatalf("ListChoices: %+v %v", choices, err)
	}
	expected, err := ordinary.Observe(seed.Next, 0)
	if err != nil || expected.Outcome != waitwire.OutcomePage || expected.Next == seed.Next || expected.Next == "" {
		t.Fatalf("current choice cursor: %+v %v", expected, err)
	}
	select {
	case got := <-reply:
		if got.err != nil || got.out != expected {
			t.Fatalf("parked observer did not wake for the authorized choice: %+v, want %+v", got, expected)
		}
	case <-ctx.Done():
		t.Fatal("authorized ListChoices change did not wake the parked observer")
	}
}
