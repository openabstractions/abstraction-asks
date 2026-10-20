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

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-asks/go/client"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
	rwire "github.com/openabstractions/abstraction-rights/go/abstraction/rights/api"
)

func waitForResponderBookPin(ctx context.Context, locked <-chan struct{}, pinDone <-chan error) (workerFinished bool, err error) {
	select {
	case <-locked:
		return false, nil
	case err := <-pinDone:
		if err == nil {
			err = errors.New("fixture worker exited before pinning the Book")
		}
		return true, err
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func TestResponderBookPinWaitReportsEarlyExit(t *testing.T) {
	want := errors.New("fixture Book read failed")
	pinDone := make(chan error, 1)
	pinDone <- want
	finished, err := waitForResponderBookPin(t.Context(), make(chan struct{}), pinDone)
	if !finished || !errors.Is(err, want) {
		t.Fatalf("early worker result: finished=%t, err=%v", finished, err)
	}
}

func TestResponderAdmissionBeforeBookAndBeforeReply(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("native Program fixture; no XPC proof")
	}
	b, _ := book(t)
	record, _, err := b.AskApplication("fixture-scope", "fixture", "admission", asks.FirstUseKey, map[string]string{
		"program": filepath.Join(t.TempDir(), "target.exe"), "action": "abstraction.model/lookup", "resource": "hf",
	}, listen.Seen{})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := listen.Endpoint(fmt.Sprintf("responder-admission-%d-%d", os.Getpid(), serial.Add(1)))
	h, err := Listen(endpoint, b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	type preparedKey struct{}
	var preparationFails, callerFactsUnavailable atomic.Bool
	var refuseAt, checks, waitChecks, recordChecks, requests atomic.Int64
	prepare := func(ctx context.Context) (context.Context, error) {
		if preparationFails.Load() {
			return ctx, ErrResponderForbidden
		}
		return context.WithValue(ctx, preparedKey{}, true), nil
	}
	admit := func(ctx context.Context, peer *identity.Peer) error {
		if ctx.Value(preparedKey{}) != true || peer == nil {
			return errors.New("test: admission missing prepared context or native caller")
		}
		if checks.Add(1) >= refuseAt.Load() {
			if callerFactsUnavailable.Load() {
				return errors.New("test: caller facts unavailable")
			}
			return ErrResponderForbidden
		}
		return ctx.Err()
	}
	if err := h.EnableResponderPreparation(prepare); err != nil {
		t.Fatal(err)
	}
	if err := h.EnableResponderAdmission(admit); err != nil {
		t.Fatal(err)
	}
	if err := h.EnableResponder(func(context.Context, *identity.Peer, asks.Record, string, string) (ResponderEffect, error) {
		recordChecks.Add(1)
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.EnableResponderWait(func(ctx context.Context, peer *identity.Peer) (bool, error) {
		if ctx.Value(preparedKey{}) != true || peer == nil {
			return false, errors.New("test: waiting missing prepared context or native caller")
		}
		return waitChecks.Add(1) < refuseAt.Load(), nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.EnableChoiceResponder(func(context.Context, *identity.Peer, asks.ChoiceCandidate) (ChoiceResponderEffect, error) {
		recordChecks.Add(1)
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.EnableAnsweringRequest(func(context.Context, *identity.Peer) rwire.Decision {
		requests.Add(1)
		return rwire.Decision{Outcome: rwire.DecisionOutcomeNotGranted}
	}); err != nil {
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
	c := client.NewResponderWithTransport(frame)
	w := client.NewResponderWaitWithTransport(frame)
	ctx := t.Context()
	shared, err := client.NewChoiceWithTransport(frame).ShareContext(ctx, outputChoice("caller-check"), []string{"keep"})
	if err != nil || shared.Outcome != wire.ChoiceOutcomePending {
		t.Fatal(shared, err)
	}
	checkList := func(t *testing.T, cursor, outcome string) {
		t.Helper()
		page, err := c.ListAnswerableContext(ctx, cursor, 8)
		if err != nil || page.Outcome.String() != outcome || len(page.Records) != 0 || page.Next != "" || page.Complete {
			t.Fatalf("list: %+v %v, want %s and no payload", page, err, outcome)
		}
		choices, err := c.ListChoicesContext(ctx, cursor, 8)
		if err != nil || choices.Outcome.String() != outcome || len(choices.Choices) != 0 || choices.Next != "" || choices.Complete {
			t.Fatalf("choices: %+v %v, want %s and no payload", choices, err, outcome)
		}
		waiting, err := w.ListWaitingContext(ctx, cursor, 8)
		if err != nil || waiting.Outcome.String() != outcome || len(waiting.IDs) != 0 || waiting.Next != "" || waiting.Complete {
			t.Fatalf("waiting: %+v %v, want %s and no payload", waiting, err, outcome)
		}
	}
	checkAnswer := func(t *testing.T, id, outcome string) {
		t.Helper()
		answer, err := c.AnswerContext(ctx, id, "allow")
		if err != nil || answer.Outcome.String() != outcome || answer.Record != nil || answer.Effect != wire.ResponderEffectOutcomeNone || answer.TargetOutcome != "" {
			t.Fatalf("answer: %+v %v, want %s and no payload", answer, err, outcome)
		}
		choice, err := c.AnswerChoiceContext(ctx, id, "keep")
		if err != nil || choice.Outcome.String() != outcome || choice.Record != nil {
			t.Fatalf("choice: %+v %v, want %s and no payload", choice, err, outcome)
		}
	}

	t.Run("first refusal without Book lock", func(t *testing.T) {
		refuseAt.Store(1)
		locked, release := make(chan struct{}), make(chan struct{})
		pinDone := make(chan error, 1)
		pinCtx, cancelPin := context.WithCancel(t.Context())
		defer cancelPin()
		if deadline, ok := t.Deadline(); ok {
			var cancelDeadline context.CancelFunc
			pinCtx, cancelDeadline = context.WithDeadline(pinCtx, deadline)
			defer cancelDeadline()
		}
		go func() {
			found, err := b.WithApplicationRecordContext(pinCtx, record.ID, func(asks.Record, string, []string) error {
				close(locked)
				<-release
				return nil
			})
			if !found && err == nil {
				err = errors.New("fixture record went missing before pinning the Book")
			}
			pinDone <- err
		}()
		workerFinished := false
		defer func() {
			close(release)
			if !workerFinished {
				if err := <-pinDone; err != nil {
					t.Error(err)
				}
			}
		}()
		var pinErr error
		workerFinished, pinErr = waitForResponderBookPin(pinCtx, locked, pinDone)
		if pinErr != nil {
			cancelPin()
			t.Fatalf("fixture did not pin the Book: %v", pinErr)
		}
		checkList(t, "", "forbidden")
		checkAnswer(t, record.ID, "forbidden")
		checkAnswer(t, "unknown-id", "forbidden")
		if choice, err := c.AnswerChoiceContext(ctx, shared.ID, "keep"); err != nil || choice.Outcome != wire.ChoiceDecisionOutcomeForbidden || choice.Record != nil {
			t.Fatal("first check tried to reach the pinned known choice", choice, err)
		}
		got, err := c.RequestAnsweringContext(ctx)
		if err != nil || got != (rwire.Decision{Outcome: rwire.DecisionOutcomeForbidden}) {
			t.Fatal(got, err)
		}
		if checks.Load() != 8 || waitChecks.Load() != 1 || recordChecks.Load() != 0 || requests.Load() != 0 {
			t.Fatal("wrong admission, wait-only, record or request path", checks.Load(), waitChecks.Load(), recordChecks.Load(), requests.Load())
		}
		// Use the generated client directly so validation reaches the receiver.
		raw := wire.NewQuestionResponderClient(frame.WithContext(ctx))
		if choice, err := raw.AnswerChoice(shared.ID, " "); err != nil || choice.Outcome != wire.ChoiceDecisionOutcomeInvalid ||
			choice.Record != nil || checks.Load() != 8 || recordChecks.Load() != 0 || requests.Load() != 0 {
			t.Fatal("an invalid option reached admission or the pinned Book", choice, err, checks.Load(), recordChecks.Load(), requests.Load())
		}
		callerFactsUnavailable.Store(true)
		choice, err := raw.AnswerChoice(shared.ID, "keep")
		callerFactsUnavailable.Store(false)
		if err != nil || choice.Outcome != wire.ChoiceDecisionOutcomeUnavailable || choice.Record != nil ||
			checks.Load() != 9 || recordChecks.Load() != 0 || requests.Load() != 0 {
			t.Fatal("unavailable caller facts reached the pinned Book", choice, err, checks.Load(), recordChecks.Load(), requests.Load())
		}
		preparationFails.Store(true)
		checkList(t, "", "unavailable")
		checkAnswer(t, record.ID, "unavailable")
		got, err = c.RequestAnsweringContext(ctx)
		if err != nil || got.Outcome != rwire.DecisionOutcomeUnavailable || checks.Load() != 9 || waitChecks.Load() != 1 {
			t.Fatal("preparation failure reached caller admission", got, err, checks.Load(), waitChecks.Load())
		}
		preparationFails.Store(false)
		refuseAt.Store(2)
		checks.Store(0)
		got, err = c.RequestAnsweringContext(ctx)
		if err != nil || got.Outcome != rwire.DecisionOutcomeNotGranted || checks.Load() != 1 || requests.Load() != 1 {
			t.Fatal("an admitted enrollment request tried to read the pinned Book", got, err, checks.Load(), requests.Load())
		}
		requests.Store(0)
	})

	t.Run("last refusal without record callback", func(t *testing.T) {
		refuseAt.Store(2)
		// Each call passes its first check. A cursor gap, unknown answer or
		// empty choice page must still go through its final caller check.
		checks.Store(0)
		page, err := c.ListAnswerableContext(ctx, "other-epoch", 8)
		if err != nil || page.Outcome != wire.OperatorPageOutcomeForbidden || page.Next != "" || page.Complete || checks.Load() != 2 {
			t.Fatal(page, err, checks.Load())
		}
		checks.Store(0)
		choices, err := c.ListChoicesContext(ctx, "", 8)
		if err != nil || choices.Outcome != wire.OperatorPageOutcomeForbidden || len(choices.Choices) != 0 || choices.Complete || checks.Load() != 2 {
			t.Fatal(choices, err, checks.Load())
		}
		checks.Store(0)
		answer, err := c.AnswerContext(ctx, "unknown-id", "allow")
		if err != nil || answer.Outcome != wire.OperatorDecisionOutcomeForbidden || answer.Record != nil || checks.Load() != 2 {
			t.Fatal(answer, err, checks.Load())
		}
		checks.Store(0)
		choice, err := c.AnswerChoiceContext(ctx, "unknown-id", "keep")
		if err != nil || choice.Outcome != wire.ChoiceDecisionOutcomeForbidden || choice.Record != nil || checks.Load() != 2 {
			t.Fatal(choice, err, checks.Load())
		}
		waitChecks.Store(0)
		waiting, err := w.ListWaitingContext(ctx, "", 8)
		if err != nil || waiting.Outcome != client.OutcomeForbidden || len(waiting.IDs) != 0 || waiting.Complete || waitChecks.Load() != 2 {
			t.Fatal(waiting, err, waitChecks.Load())
		}
		if requests.Load() != 0 {
			t.Fatal("caller refusal requested enrollment")
		}
	})

	t.Run("recorded answer and ordinary request", func(t *testing.T) {
		checks.Store(0)
		got, err := c.AnswerContext(ctx, record.ID, "allow")
		if err != nil || got.Outcome != wire.OperatorDecisionOutcomeAnswered || got.Record == nil || checks.Load() != 1 {
			t.Fatal(got, err, checks.Load())
		}
		checks.Store(0)
		got, err = c.AnswerContext(ctx, record.ID, "allow")
		if err != nil || got.Outcome != wire.OperatorDecisionOutcomeAnswered || got.Record == nil || checks.Load() != 1 {
			t.Fatal(got, err, checks.Load())
		}
		checks.Store(0)
		decision, err := c.RequestAnsweringContext(ctx)
		if err != nil || decision.Outcome != rwire.DecisionOutcomeNotGranted || requests.Load() != 1 || checks.Load() != 1 {
			t.Fatal(decision, err, requests.Load(), checks.Load())
		}
	})
}
