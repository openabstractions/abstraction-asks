package application

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"testing"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	waitwire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/responderwait"
	"github.com/openabstractions/abstraction-asks/go/client"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
)

func TestResponderIdentityRefusalPrecedesPreparation(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("Program process/path evidence is not implemented on macOS")
	}
	b, _ := book(t)
	endpoint := listen.Endpoint(fmt.Sprintf("responder-refusal-%d-%d", os.Getpid(), serial.Add(1)))
	h, err := Listen(endpoint, b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	var prepared atomic.Int64
	if err := h.EnableResponderPreparation(func(ctx context.Context) (context.Context, error) {
		prepared.Add(1)
		return ctx, errors.New("test: application roles refresh failed")
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.EnableResponderAdmission(func(context.Context, *identity.Peer) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := h.EnableResponder(func(context.Context, *identity.Peer, asks.Record, string, string) (ResponderEffect, error) {
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.EnableResponderWait(func(context.Context, *identity.Peer) (bool, error) { return true, nil }); err != nil {
		t.Fatal(err)
	}
	var refused atomic.Bool
	refused.Store(true)
	if err := h.EnableResponderRefusal(func(peer *identity.Peer, _ bool) bool { return peer != nil && refused.Load() }); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- h.Serve(t.Context()) }()
	t.Cleanup(func() {
		_ = h.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	frame := listen.FrameClient{Endpoint: endpoint}
	list := func() wire.OperatorPageOutcome {
		page, err := client.NewResponderWithTransport(frame).ListAnswerableContext(t.Context(), "", 8)
		if err != nil {
			t.Fatal(err)
		}
		return page.Outcome
	}
	waiting, err := client.NewResponderWaitWithTransport(frame).ListWaitingContext(t.Context(), "", 1)
	if err != nil || waiting.Outcome != waitwire.OutcomeForbidden {
		t.Fatal("a connector's enrollment read", waiting, err)
	}
	if got := list(); got != wire.OperatorPageOutcomeForbidden || prepared.Load() != 0 {
		t.Fatal("a connector reached the roles refresh", got, prepared.Load())
	}
	refused.Store(false)
	if got := list(); got != wire.OperatorPageOutcomeUnavailable || prepared.Load() == 0 {
		t.Fatal("another caller skipped the roles refresh", got, prepared.Load())
	}
}
