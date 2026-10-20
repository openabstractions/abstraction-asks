package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-asks/go/client"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
	rwire "github.com/openabstractions/abstraction-rights/go/abstraction/rights/api"
)

// sharedHost serves one Book with a permissive operator and the given
// ordinary-choice answerer check (ASK-R9). The same test binary is requester,
// operator and responder; the runtime's party rule is not under test here.
func sharedHost(t *testing.T, b *asks.Book, authorize AuthorizeChoiceResponder, configure ...func(*Host)) string {
	t.Helper()
	if runtime.GOOS == "darwin" {
		t.Skip("Program process/path evidence is not implemented on macOS")
	}
	endpoint := listen.Endpoint(fmt.Sprintf("asks-shared-%d-%d", os.Getpid(), serial.Add(1)))
	h, err := Listen(endpoint, b)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.EnableOperator(func(context.Context, *identity.Peer) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if authorize != nil {
		if err := h.EnableChoiceResponder(authorize); err != nil {
			t.Fatal(err)
		}
		if err := h.EnableNotifications(func(context.Context, *identity.Peer) error { return nil }, func(context.Context, string) error { return nil }, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, configureHost := range configure {
		configureHost(h)
	}
	done := make(chan error, 1)
	go func() { done <- h.Serve(context.Background()) }()
	t.Cleanup(func() {
		h.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(2 * time.Second):
			t.Error("shared choice host did not drain")
		}
	})
	return endpoint
}

func TestOffSharedChoiceResponderKeepsAdmissionAndTerminalOrder(t *testing.T) {
	b, path := book(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	responderProgram := identity.CanonicalProgramPath(filepath.Clean(exe))
	var callerChecks, recordChecks, requests, refuseAt atomic.Int64
	var unavailable, enrolled atomic.Bool
	endpoint := sharedHost(t, b, func(context.Context, *identity.Peer, asks.ChoiceCandidate) (ChoiceResponderEffect, error) {
		recordChecks.Add(1)
		return nil, ErrResponderForbidden
	}, func(h *Host) {
		if err := h.EnableResponderAdmission(func(_ context.Context, peer *identity.Peer) error {
			program, err := choiceActorFromPeer(peer)
			if err != nil || program != responderProgram {
				t.Errorf("bound responder %q differs from retained answer actor %q: %v", program, responderProgram, err)
				return ErrResponderForbidden
			}
			call := callerChecks.Add(1)
			if call == refuseAt.Load() {
				if unavailable.Load() {
					return errors.New("test: caller facts unavailable")
				}
				return ErrResponderForbidden
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := h.EnableAnsweringRequest(func(_ context.Context, peer *identity.Peer) rwire.Decision {
			if peer == nil {
				t.Error("enrollment request lacks its bound peer")
			}
			requests.Add(1)
			if enrolled.Load() {
				return rwire.Decision{Outcome: rwire.DecisionOutcomePermitted}
			}
			return rwire.Decision{Outcome: rwire.DecisionOutcomeNotGranted}
		}); err != nil {
			t.Fatal(err)
		}
	})
	ctx := t.Context()
	frame := listen.FrameClient{Endpoint: endpoint}
	app, op := client.NewChoiceWithTransport(frame), client.NewOperatorWithTransport(frame)
	responder := wire.NewQuestionResponderClient(frame.WithContext(ctx))
	share := func(q wire.ChoiceRequest) string {
		t.Helper()
		r, err := app.ShareContext(ctx, q, []string{"keep"})
		if err != nil || r.Outcome != wire.ChoiceOutcomePending || r.ID == "" {
			t.Fatalf("share %s: %+v %v", q.RequestRef.Key, r, err)
		}
		return r.ID
	}
	pending := share(outputChoice("q72-pending"))
	answered := share(outputChoice("q72-answered"))
	if got, err := op.AnswerChoiceContext(ctx, answered, "keep"); err != nil || got.Outcome != wire.ChoiceDecisionOutcomeAnswered {
		t.Fatal(got, err)
	}
	replay := share(outputChoice("q72-replay"))
	// Retain the answer of the same native responder using the Book's trusted
	// fixture callback. All subsequent requests use the current IPC receiver.
	saved, recorded, err := b.AnswerSharedChoice(replay, "keep", responderProgram, func(asks.ChoiceCandidate) error { return nil })
	if err != nil || !recorded || saved.Record == nil || saved.Record.Answer == nil || saved.Record.Answer.AnsweredBy != responderProgram {
		t.Fatalf("seed same-responder replay: %+v %t %v", saved, recorded, err)
	}
	dismissed := share(outputChoice("q72-dismissed"))
	if got, err := op.DismissChoiceContext(ctx, dismissed); err != nil || got.Outcome != wire.ChoiceDecisionOutcomeDismissed {
		t.Fatal(got, err)
	}
	ackRequest := outputChoice("q72-gone")
	gone := share(ackRequest)
	got, err := app.AnswerContext(ctx, ackRequest.RequestRef, "keep")
	if err != nil || got.Outcome != wire.ChoiceDecisionOutcomeAnswered || got.Record == nil || got.Record.Answer == nil {
		t.Fatal(got, err)
	}
	if ack, err := app.AcknowledgeContext(ctx, ackRequest.RequestRef, *got.Record.Answer); err != nil || ack.Outcome != wire.ChoiceAckOutcomeAcknowledged {
		t.Fatal(ack, err)
	}
	readBook := func(t *testing.T) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	// Give both real admissions a full IPC budget before their common deadline.
	// The replay deadline collects one choice while the other remains expired.
	deadline := time.Now().Add(listen.DefaultFrameTimeout)
	expiringRequest := outputChoice("q72-expiring")
	expiringRequest.PendingUntilMs = deadline.UnixMilli()
	expired := share(expiringRequest)
	collectingRequest := outputChoice("q72-collecting")
	collectingRequest.PendingUntilMs = deadline.UnixMilli()
	collectingRequest.RequestRef.ReplayUntilMs = deadline.UnixMilli()
	collected := share(collectingRequest)
	beforeExpiry := readBook(t)
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if answer, err := responder.AnswerChoice(expired, "keep"); err != nil || answer.Outcome != wire.ChoiceDecisionOutcomeExpired || answer.Record != nil ||
		callerChecks.Load() != 2 || recordChecks.Load() != 0 || requests.Load() != 0 {
		t.Fatalf("expiry through the receiver: %+v %v, caller/record/enrollment checks %d/%d/%d",
			answer, err, callerChecks.Load(), recordChecks.Load(), requests.Load())
	}
	before := readBook(t)
	if bytes.Equal(beforeExpiry, before) {
		t.Fatal("the normal expired reply did not persist Book upkeep")
	}
	if choice, found, err := b.ChoiceAttributed(expired); err != nil || !found || choice.Record.State != wire.ChoiceStateExpired ||
		choice.Record.Answer != nil || choice.Record.Request.PendingUntilMs != expiringRequest.PendingUntilMs {
		t.Fatalf("wrong retained expiry: %+v %t %v", choice, found, err)
	}
	if _, found, err := b.ChoiceAttributed(collected); err != nil || found || !bytes.Equal(before, readBook(t)) {
		t.Fatalf("the receiver did not collect the replay-expired choice: %t %v", found, err)
	}
	bookFields := func(t *testing.T, data []byte) (int64, map[string]json.RawMessage) {
		t.Helper()
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatalf("decode saved Book: %v", err)
		}
		var floor int64
		if err := json.Unmarshal(fields["choice_time_ms"], &floor); err != nil || floor <= 0 {
			t.Fatalf("invalid saved choice time floor %d: %v", floor, err)
		}
		delete(fields, "choice_time_ms")
		return floor, fields
	}
	cases := []struct {
		name, id, option string
		outcome          wire.ChoiceDecisionOutcome
		checks, records  int64
	}{
		{"invalid id", "\t", "keep", wire.ChoiceDecisionOutcomeInvalid, 0, 0},
		{"invalid option", pending, " ", wire.ChoiceDecisionOutcomeInvalid, 0, 0},
		{"pending", pending, "keep", wire.ChoiceDecisionOutcomeForbidden, 1, 1},
		{"answered", answered, "keep", wire.ChoiceDecisionOutcomeForbidden, 1, 1},
		{"same responder replay", replay, "keep", wire.ChoiceDecisionOutcomeForbidden, 1, 1},
		{"dismissed", dismissed, "keep", wire.ChoiceDecisionOutcomeForbidden, 1, 1},
		{"reserved pending option", pending, "replace", wire.ChoiceDecisionOutcomeForbidden, 2, 0},
		{"reserved answered option", answered, "replace", wire.ChoiceDecisionOutcomeForbidden, 2, 0},
		{"reserved dismissed option", dismissed, "replace", wire.ChoiceDecisionOutcomeForbidden, 2, 0},
		{"acknowledged", gone, "keep", wire.ChoiceDecisionOutcomeGone, 2, 0},
		{"expired", expired, "keep", wire.ChoiceDecisionOutcomeExpired, 2, 0},
		{"collected after replay deadline", collected, "keep", wire.ChoiceDecisionOutcomeUnknown, 2, 0},
		{"absent", "q72-no-occurrence", "keep", wire.ChoiceDecisionOutcomeUnknown, 2, 0},
	}
	callers := []struct {
		name        string
		refuseAt    int64
		enrolled    bool
		unavailable bool
	}{
		{name: "unenrolled"},
		{name: "enrolled", enrolled: true},
		{name: "caller refused", refuseAt: 1},
		{name: "caller facts unavailable", refuseAt: 1, unavailable: true},
		{name: "caller refused on recheck", refuseAt: 2},
		{name: "caller facts unavailable on recheck", refuseAt: 2, unavailable: true},
	}
	for _, caller := range callers {
		t.Run(caller.name, func(t *testing.T) {
			refuseAt.Store(caller.refuseAt)
			unavailable.Store(caller.unavailable)
			enrolled.Store(caller.enrolled)
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					callerChecks.Store(0)
					recordChecks.Store(0)
					requests.Store(0)
					want, checks, records := tc.outcome, tc.checks, tc.records
					if caller.refuseAt != 0 && checks >= caller.refuseAt {
						want, checks, records = wire.ChoiceDecisionOutcomeForbidden, caller.refuseAt, 0
						if caller.unavailable {
							want = wire.ChoiceDecisionOutcomeUnavailable
						}
					}
					before := readBook(t)
					started := time.Now().UnixMilli()
					got, err := responder.AnswerChoice(tc.id, tc.option)
					finished := time.Now().UnixMilli()
					if err != nil || got.Outcome != want || got.Record != nil {
						t.Fatalf("answer: %+v %v, want %s without a record", got, err, want)
					}
					if callerChecks.Load() != checks || recordChecks.Load() != records || requests.Load() != records {
						t.Fatalf("caller/record/enrollment checks %d/%d/%d, want %d/%d/%d",
							callerChecks.Load(), recordChecks.Load(), requests.Load(), checks, records, records)
					}
					after := readBook(t)
					// The expired Book edit saves the time floor before the final caller check.
					if tc.outcome == wire.ChoiceDecisionOutcomeExpired && checks == 2 {
						oldFloor, oldFields := bookFields(t, before)
						newFloor, newFields := bookFields(t, after)
						if newFloor < max(oldFloor, started) || newFloor > max(oldFloor, finished) {
							t.Fatalf("saved choice time floor %d outside the call: prior=%d start=%d end=%d", newFloor, oldFloor, started, finished)
						}
						if !reflect.DeepEqual(oldFields, newFields) {
							t.Fatal("expired answer changed saved Book fields besides the time floor")
						}
					} else if !bytes.Equal(before, after) {
						t.Fatal("answer changed the saved Book")
					}
				})
			}
		})
	}
}

func outputChoice(key string) wire.ChoiceRequest {
	now := time.Now()
	return wire.ChoiceRequest{RequestRef: wire.RequestRef{Key: key, ReplayUntilMs: now.Add(time.Hour).UnixMilli()}, Title: "The output already exists",
		Options:        []wire.ChoiceOption{{ID: "replace", Label: "Replace"}, {ID: "keep", Label: "Keep"}, {ID: "cancel", Label: "Cancel"}},
		PendingUntilMs: now.Add(time.Minute).UnixMilli()}
}

// The gap of research/release-0.4.0/planned/ordinary-agent-delegation.md §3:
// an enrolled answerer could neither see nor answer an ordinary choice. A
// shared choice now reaches it with only its shared options, and the answer
// is recorded with its route and an audit entry acknowledgement keeps.
func TestEnrolledAnswererAnswersSharedChoice(t *testing.T) {
	b, path := book(t)
	var renewed atomic.Int64
	var refuse atomic.Bool
	endpoint := sharedHost(t, b, func(_ context.Context, _ *identity.Peer, c asks.ChoiceCandidate) (ChoiceResponderEffect, error) {
		if refuse.Load() {
			return nil, ErrResponderForbidden
		}
		if c.AskerProgram == "" || len(c.Shared) == 0 {
			return nil, errors.New("candidate lacks requester program or shared options")
		}
		return func(context.Context) { renewed.Add(1) }, nil
	})
	ctx := context.Background()
	app, responder, op := client.NewChoiceWithTransport(listen.FrameClient{Endpoint: endpoint}), client.NewResponderWithTransport(listen.FrameClient{Endpoint: endpoint}), client.NewOperatorWithTransport(listen.FrameClient{Endpoint: endpoint})
	shared, unshared := outputChoice("shared"), outputChoice("unshared")
	pending, err := app.ShareContext(ctx, shared, []string{"keep", "cancel"})
	if err != nil || pending.Outcome != wire.ChoiceOutcomePending {
		t.Fatal(pending, err)
	}
	other, err := app.AskContext(ctx, unshared)
	if err != nil || other.Outcome != wire.ChoiceOutcomePending {
		t.Fatal(other, err)
	}
	// The same reference cannot change between shared and unshared.
	if conflict, err := app.AskContext(ctx, shared); err != nil || conflict.Outcome != wire.ChoiceOutcomeConflict {
		t.Fatal("sharing is part of the immutable request", conflict, err)
	}
	if conflict, err := app.ShareContext(ctx, shared, []string{"keep"}); err != nil || conflict.Outcome != wire.ChoiceOutcomeConflict {
		t.Fatal("shared options are part of the immutable request", conflict, err)
	}
	page, err := responder.ListChoicesContext(ctx, "", 16)
	if err != nil || page.Outcome != wire.OperatorPageOutcomePage || len(page.Choices) != 1 || !page.Complete {
		t.Fatalf("answerable page %+v %v", page, err)
	}
	listed := page.Choices[0]
	if listed.ID != pending.ID || listed.Title != shared.Title || len(listed.Options) != 2 || listed.Options[0].ID != "keep" || listed.Options[1].ID != "cancel" {
		t.Fatalf("listed choice %+v", listed)
	}
	if denied, err := responder.AnswerChoiceContext(ctx, other.ID, "keep"); err != nil || denied.Outcome != wire.ChoiceDecisionOutcomeForbidden || denied.Record != nil {
		t.Fatal("an unshared choice was answerable", denied, err)
	}
	if denied, err := responder.AnswerChoiceContext(ctx, pending.ID, "replace"); err != nil || denied.Outcome != wire.ChoiceDecisionOutcomeForbidden {
		t.Fatal("a reserved option was answerable", denied, err)
	}
	answered, err := responder.AnswerChoiceContext(ctx, pending.ID, "keep")
	exe, exeErr := os.Executable()
	if err != nil || exeErr != nil || answered.Outcome != wire.ChoiceDecisionOutcomeAnswered || answered.Record.Answer.Option != "keep" ||
		answered.Record.Answer.AnsweredBy != identity.CanonicalProgramPath(filepath.Clean(exe)) || renewed.Load() != 1 {
		t.Fatal(answered, err, exeErr, renewed.Load())
	}
	if replay, err := responder.AnswerChoiceContext(ctx, pending.ID, "keep"); err != nil || replay.Outcome != wire.ChoiceDecisionOutcomeAnswered || replay.Record.Answer.AnsweredMs != answered.Record.Answer.AnsweredMs || renewed.Load() != 1 {
		t.Fatal("a lost reply must replay without renewing again", replay, err)
	}
	notices, _, err := b.NotificationHistory()
	if err != nil || len(notices) != 1 || notices[0].Request.Title != "Answered for you" {
		t.Fatal("shared answer needs one service notification", notices, err)
	}
	if conflict, err := responder.AnswerChoiceContext(ctx, pending.ID, "cancel"); err != nil || conflict.Outcome != wire.ChoiceDecisionOutcomeConflict {
		t.Fatal(conflict, err)
	}
	if mine, err := app.AnswerContext(ctx, shared.RequestRef, "replace"); err != nil || mine.Outcome != wire.ChoiceDecisionOutcomeConflict {
		t.Fatal("the first recorded answer wins", mine, err)
	}
	observed, err := app.ObserveContext(ctx, shared.RequestRef, 0)
	if err != nil || observed.Outcome != wire.ChoiceOutcomeAnswered || *observed.Answer != *answered.Record.Answer {
		t.Fatal(observed, err)
	}
	details, err := op.ReadChoiceDetailsContext(ctx, pending.ID)
	if err != nil || details.Choice.Outcome != wire.OperatorQuestionOutcomeFound || details.AnsweredVia == nil || *details.AnsweredVia != wire.ChoiceRouteResponder ||
		!identity.SameSubjectProgram(details.AskerProgram, exe) || !slices.Equal(details.AssistantOptions, []string{"keep", "cancel"}) {
		t.Fatalf("details %+v %v", details, err)
	}
	if again, err := responder.ListChoicesContext(ctx, "", 16); err != nil || len(again.Choices) != 0 {
		t.Fatal("an answered choice stays listed", again, err)
	}
	if ack, err := app.AcknowledgeContext(ctx, shared.RequestRef, *observed.Answer); err != nil || ack.Outcome != wire.ChoiceAckOutcomeAcknowledged {
		t.Fatal(ack, err)
	}
	restarted, err := asks.LoadApplicationBook(path)
	if err != nil {
		t.Fatal(err)
	}
	opAfter := client.NewOperatorWithTransport(listen.FrameClient{Endpoint: sharedHost(t, restarted, nil)})
	audit, err := opAfter.ListAnswersContext(ctx, "", 16)
	if err != nil || audit.Outcome != wire.OperatorPageOutcomePage || len(audit.Answers) != 1 || audit.CompleteSinceMs != 0 {
		t.Fatalf("audit %+v %v", audit, err)
	}
	entry := audit.Answers[0]
	if entry.ID != pending.ID || entry.Option != "keep" || entry.Label != "Keep" || entry.Title != shared.Title ||
		!identity.SameSubjectProgram(entry.Answerer, exe) || !identity.SameSubjectProgram(entry.AskerProgram, exe) || entry.AnsweredMs != answered.Record.Answer.AnsweredMs {
		t.Fatalf("audit entry %+v", entry)
	}
	// A revoked answerer sees nothing and cannot answer.
	refuse.Store(true)
	if _, err := app.ShareContext(ctx, outputChoice("after-stop"), []string{"keep"}); err != nil {
		t.Fatal(err)
	}
	if none, err := responder.ListChoicesContext(ctx, "", 16); err != nil || none.Outcome != wire.OperatorPageOutcomePage || len(none.Choices) != 0 {
		t.Fatal("a refused answerer saw a choice", none, err)
	}
}

func TestSharedChoiceRefusalsWithoutAnswerer(t *testing.T) {
	b, _ := book(t)
	endpoint := sharedHost(t, b, nil)
	ctx := context.Background()
	app, responder := client.NewChoiceWithTransport(listen.FrameClient{Endpoint: endpoint}), client.NewResponderWithTransport(listen.FrameClient{Endpoint: endpoint})
	pending, err := app.ShareContext(ctx, outputChoice("no-answerer"), []string{"keep"})
	if err != nil || pending.Outcome != wire.ChoiceOutcomePending {
		t.Fatal(pending, err)
	}
	if page, err := responder.ListChoicesContext(ctx, "", 16); err != nil || page.Outcome != wire.OperatorPageOutcomeForbidden || len(page.Choices) != 0 {
		t.Fatal("no configured answerer check must refuse", page, err)
	}
	if denied, err := responder.AnswerChoiceContext(ctx, pending.ID, "keep"); err != nil || denied.Outcome != wire.ChoiceDecisionOutcomeForbidden {
		t.Fatal(denied, err)
	}
	// Enter the receiver directly: SDK preflight must not mask its admission
	// or turn the service's explicit invalid result into a transport error.
	raw := wire.NewChoiceApplicationClient(listen.FrameClient{Endpoint: endpoint}.WithContext(ctx))
	before, revision, err := b.SharedChoices()
	if err != nil {
		t.Fatal(err)
	}
	for i, bad := range [][]string{nil, {}, {"absent"}, {"keep", "keep"}, {"keep", "cancel", "replace", "keep"}} {
		result, err := raw.ShareChoice(outputChoice(fmt.Sprintf("bad-%d", i)), bad)
		if err != nil || result.Outcome != wire.ChoiceOutcomeInvalid || result.ID != "" || result.Answer != nil {
			t.Fatalf("shared options %q: %+v, %v", bad, result, err)
		}
	}
	after, afterRevision, err := b.SharedChoices()
	if err != nil || len(after) != len(before) || afterRevision != revision {
		t.Fatal("invalid sharing changed the Book", after, afterRevision, revision, err)
	}
}
