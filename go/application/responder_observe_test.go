package application

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/responderwait"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
)

// RESPONDER-OBSERVE requires 65 seconds of silence after native admission,
// crossing two ordinary 30-second re-arms before the test publishes a question.
const responderObserveQuietSpan = 65 * time.Second

type responderObserveTestTransport struct {
	ctx, parked context.Context
	*listen.FrameSession
	encoded, sent, received atomic.Int32
}

func (s *responderObserveTestTransport) ExchangeFrame(frame []byte) ([]byte, error) {
	s.sent.Add(1)
	reply, err := s.ExchangeFrameContext(s.ctx, frame)
	if len(reply) != 0 {
		s.received.Add(1)
	}
	return reply, err
}

// ExchangeFrameTimed counts a call that carries its caller's timeout_ms.
func (s *responderObserveTestTransport) ExchangeFrameTimed(frame []byte, timed func(int64) ([]byte, error)) ([]byte, error) {
	s.sent.Add(1)
	reply, err := s.ExchangeFrameTimedContext(s.ctx, frame, timed)
	if len(reply) != 0 {
		s.received.Add(1)
	}
	return reply, err
}

func (s *responderObserveTestTransport) ExchangeFrameParked(frame []byte, _ func(int64) ([]byte, error), park func(*int64) ([]byte, error)) ([]byte, bool, error) {
	reply, expired, err := s.ExchangeFrameParkedContext(s.parked, frame, func(int64) ([]byte, error) {
		return nil, errors.New("native responder did not negotiate parking")
	}, func(ms *int64) ([]byte, error) {
		if ms != nil {
			return nil, errors.New("undated responder Observe acquired a wire deadline")
		}
		encoded, err := park(ms)
		if err == nil {
			s.encoded.Add(1)
			s.sent.Add(1)
		}
		return encoded, err
	})
	if len(reply) != 0 {
		s.received.Add(1)
	}
	return reply, expired, err
}

func TestResponderObserveCursorBindsEpochAndScope(t *testing.T) {
	first := &Host{operatorEpoch: "old epoch", presentationKey: [32]byte{1}}
	next := &Host{operatorEpoch: "new epoch", presentationKey: first.presentationKey}
	set := responderWaitDigest{2}
	token := first.responderWaitCursor("scope", "revision", set)
	if got, ok := first.readResponderWaitCursor("scope", token); !ok || got != set {
		t.Fatal("current caller and epoch lost the set")
	}
	if _, ok := first.readResponderWaitCursor("different scope", token); ok {
		t.Fatal("another caller reused the cursor")
	}
	if _, ok := next.readResponderWaitCursor("scope", token); ok {
		t.Fatal("a different runtime epoch accepted the cursor")
	}
}

func TestResponderObserveWaitsForLiveQuestionAndRights(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("native Program fixture; no XPC proof")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if deadline, ok := t.Deadline(); ok {
		bounded, stop := context.WithDeadline(ctx, deadline)
		defer stop()
		ctx = bounded
	}
	parked, stopParked := context.WithCancel(t.Context())
	defer stopParked()
	b, _ := book(t)
	record, _, err := b.AskApplication("runtime-only", "runtime", "waiting", asks.FirstUseKey,
		map[string]string{"program": filepath.Join(t.TempDir(), "target.exe"), "action": "abstraction.model/lookup", "resource": "hf"}, listen.Seen{})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := listen.Endpoint(fmt.Sprintf("responder-observe-%d-%d", os.Getpid(), serial.Add(1)))
	rightsChange := make(chan func(), 1)
	h, err := ListenWithResponderObservation(endpoint, b, func(changed func()) func() {
		rightsChange <- changed
		return func() {}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.EnableResponder(func(_ context.Context, _ *identity.Peer, candidate asks.Record, _, _ string) (ResponderEffect, error) {
		if candidate.ID == record.ID {
			return nil, nil
		}
		return nil, ErrResponderForbidden
	}); err != nil {
		t.Fatal(err)
	}
	var enrolled atomic.Bool
	enrolled.Store(true)
	if err := h.EnableResponderWait(func(context.Context, *identity.Peer) (bool, error) {
		return enrolled.Load(), nil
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
	var changeRights func()
	select {
	case changeRights = <-rightsChange:
	case <-ctx.Done():
		t.Fatal("responder host failed to subscribe to Rights")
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
	session, err := transport.OpenSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	frames := &responderObserveTestTransport{ctx: ctx, parked: parked, FrameSession: session}
	client := wire.NewResponderWaitClient(frames)
	seed, err := client.Observe("", 0)
	if err != nil || seed.Outcome != wire.OutcomePage || seed.Next == "" {
		t.Fatalf("seed: %+v %v", seed, err)
	}
	foreign := h.responderWaitCursor("another scope", "revision", responderWaitDigest{})
	if got, err := client.Observe(foreign, 0); err != nil || got.Outcome != wire.OutcomeGap || got.Next != "" {
		t.Fatalf("foreign cursor: %+v %v", got, err)
	}
	if _, outcome, err := b.AskApplication("runtime-only", "runtime", "unrelated", asks.FirstUseKey,
		map[string]string{"program": filepath.Join(t.TempDir(), "target.exe"), "action": "abstraction.model/lookup", "resource": "hf"}, listen.Seen{}); err != nil || outcome != "pending" {
		t.Fatalf("unrelated Book edit: %q %v", outcome, err)
	}
	if got, err := client.Observe(seed.Next, 0); err != nil || got.Outcome != wire.OutcomePage || got.Next != seed.Next {
		t.Fatalf("unrelated edit changed the responder cursor: %+v %v", got, err)
	}
	type result struct {
		value wire.WaitingChange
		err   error
	}
	park := func(cursor string) <-chan result {
		t.Helper()
		nextEncode := frames.encoded.Load() + 1
		reply := make(chan result, 1)
		go func() {
			got, err := client.Observe(cursor, 30000)
			reply <- result{got, err}
		}()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for b.ChangeGate().Waiting() == 0 || frames.encoded.Load() != nextEncode {
			select {
			case got := <-reply:
				t.Fatalf("ended before entering the native park: %+v", got)
			case <-ticker.C:
			case <-ctx.Done():
				t.Fatal("responder did not park")
			}
		}
		return reply
	}
	read := func(reply <-chan result) wire.WaitingChange {
		t.Helper()
		select {
		case got := <-reply:
			if got.err != nil {
				t.Fatal(got.err)
			}
			return got.value
		case <-ctx.Done():
			t.Fatal("responder did not wake")
			return wire.WaitingChange{}
		}
	}
	sentBefore, receivedBefore := frames.sent.Load(), frames.received.Load()
	first := park(seed.Next)
	quiet := time.NewTimer(responderObserveQuietSpan)
	defer quiet.Stop()
	select {
	case got := <-first:
		t.Fatalf("responder answered during the quiet window: %+v", got)
	case <-quiet.C:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if sent, received, waiting := frames.sent.Load()-sentBefore, frames.received.Load()-receivedBefore, b.ChangeGate().Waiting(); sent != 1 || received != 0 || waiting != 1 {
		t.Fatalf("quiet window did not preserve the original native request: sent=%d received=%d waiting=%d", sent, received, waiting)
	}
	_, release := b.ObserveQuestionWait(record.ID)
	defer release()
	live := read(first)
	if frames.sent.Load()-sentBefore != 1 || frames.received.Load()-receivedBefore != 1 {
		t.Fatal("live question did not answer the original native request")
	}
	if live.Outcome != wire.OutcomePage || live.Next == "" || live.Next == seed.Next {
		t.Fatalf("live change: %+v", live)
	}
	page, err := client.ListWaiting("", 64)
	if err != nil || page.Outcome != wire.OutcomePage || len(page.IDs) != 1 || page.IDs[0] != record.ID {
		t.Fatalf("live list: %+v %v", page, err)
	}
	second := park(live.Next)
	enrolled.Store(false)
	changeRights()
	if refused := read(second); refused.Outcome != wire.OutcomeForbidden || refused.Next != "" {
		t.Fatalf("revocation: %+v", refused)
	}
	if refused, err := client.Observe("", 0); err != nil || refused.Outcome != wire.OutcomeForbidden || refused.Next != "" {
		t.Fatalf("current refusal: %+v %v", refused, err)
	}
}
