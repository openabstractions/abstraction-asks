package application

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
)

// waitForWaiter returns once an operator observation waits on b's change gate.
func waitForWaiter(t *testing.T, b *asks.Book) {
	t.Helper()
	for b.ChangeGate().Waiting() == 0 {
		if t.Context().Err() != nil {
			t.Fatal("no observation started waiting")
		}
		time.Sleep(time.Millisecond)
	}
}

type observed struct {
	changes wire.OccurrenceChangePage
	err     error
	at      time.Time
}

// ASK-O18: a waiting operator observation wakes on admission and on answer,
// each as one change, with no list call; refusals and gaps carry nothing.
func TestOperatorObserveReportsAdmissionAnswerAndEnforced(t *testing.T) {
	b, _ := book(t)
	var denied atomic.Bool
	_, app, op, _ := liveOperator(t, b, func(context.Context, *identity.Peer) error {
		if denied.Load() {
			return ErrOperatorForbidden
		}
		return nil
	})
	ctx := t.Context()
	present, err := op.ObserveContext(ctx, "", 0)
	if err != nil || present.Outcome != wire.OperatorPageOutcomePage || len(present.Changes) != 0 || present.Next == "" {
		t.Fatal(present, err)
	}
	// The whole test's remaining time is the wait; a wake ends it early.
	wait := int64(30000)
	if deadline, ok := t.Deadline(); ok {
		wait = min(wait, time.Until(deadline).Milliseconds()/2)
	}
	follow := func(cursor string) <-chan observed {
		out := make(chan observed, 1)
		go func() {
			r, err := op.ObserveContext(ctx, cursor, wait)
			out <- observed{r, err, time.Now()}
		}()
		waitForWaiter(t, b)
		return out
	}
	waiting := follow(present.Next)
	asked, err := app.AskContext(ctx, question())
	if err != nil || asked.Answer == nil {
		t.Fatal(asked, err)
	}
	admittedAt := time.Now()
	got := <-waiting
	if got.err != nil || len(got.changes.Changes) != 1 {
		t.Fatal(got.changes, got.err)
	}
	change := got.changes.Changes[0]
	if change.ID != asked.Answer.ID || change.Kind != wire.OccurrenceKindQuestion || change.State != wire.OccurrenceStatePending {
		t.Fatal(change)
	}
	t.Logf("admission reached the waiting operator %v after Ask returned", got.at.Sub(admittedAt))
	if latency := got.at.Sub(admittedAt); latency > time.Duration(wait)*time.Millisecond/2 {
		t.Fatalf("the admission arrived at the wait's end (%v), not on the change", latency)
	}
	record, found, err := b.ApplicationRecord(asked.Answer.ID)
	if err != nil || !found {
		t.Fatal(found, err)
	}
	waiting = follow(got.changes.Next)
	if decision, err := op.AnswerQuestionContext(ctx, record.ID, record.Options[0]); err != nil || decision.Outcome != wire.OperatorDecisionOutcomeAnswered {
		t.Fatal(decision, err)
	}
	got = <-waiting
	if got.err != nil || len(got.changes.Changes) != 1 || got.changes.Changes[0].State != wire.OccurrenceStateAnswered {
		t.Fatal(got.changes, got.err)
	}
	// The answer to a question with no rights effect never awaits enforcement.
	if awaiting := b.AwaitingEnforcement(); len(awaiting) != 0 {
		t.Fatal("an answer with no rights effect awaits enforcement", awaiting)
	}
	again, err := op.ObserveContext(ctx, got.changes.Next, 0)
	if err != nil || again.Outcome != wire.OperatorPageOutcomePage || len(again.Changes) != 0 || again.Next != got.changes.Next {
		t.Fatal("an idle cursor moved", again, err)
	}
	if gap, err := op.ObserveContext(ctx, "changes:not-a-cursor", 0); err != nil || gap.Outcome != wire.OperatorPageOutcomeGap || len(gap.Changes) != 0 {
		t.Fatal(gap, err)
	}
	if invalid, err := op.ObserveContext(ctx, "", -1); err == nil {
		t.Fatal("a negative wait was sent", invalid)
	}
	denied.Store(true)
	if refused, err := op.ObserveContext(ctx, got.changes.Next, 0); err != nil || refused.Outcome != wire.OperatorPageOutcomeForbidden || refused.Next != "" {
		t.Fatal(refused, err)
	}
}

// ASK-O18: authority withdrawn during a wait ends it with forbidden and no
// changes.
func TestOperatorObserveRechecksAfterWaking(t *testing.T) {
	b, _ := book(t)
	var denied atomic.Bool
	_, app, op, _ := liveOperator(t, b, func(context.Context, *identity.Peer) error {
		if denied.Load() {
			return ErrOperatorForbidden
		}
		return nil
	})
	ctx := t.Context()
	present, err := op.ObserveContext(ctx, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	out := make(chan wire.OccurrenceChangePage, 1)
	go func() {
		r, _ := op.ObserveContext(ctx, present.Next, 30000)
		out <- r
	}()
	waitForWaiter(t, b)
	denied.Store(true)
	if _, err := app.AskContext(ctx, question()); err != nil {
		t.Fatal(err)
	}
	if r := <-out; r.Outcome != wire.OperatorPageOutcomeForbidden || len(r.Changes) != 0 {
		t.Fatal("a withdrawn operator read changes", r)
	}
}

// ASK-O18, ASK-N7: notification observation returns the present with its
// presentation tokens, then each action as it lands.
func TestNotificationOperatorObserve(t *testing.T) {
	b, _ := book(t)
	f := liveNotifications(t, b, true)
	ctx := t.Context()
	posted, err := f.poster.PostContext(ctx, liveRequest("finished"))
	if err != nil || posted.Outcome != wire.NotificationOutcomePosted {
		t.Fatal(posted, err)
	}
	present, err := f.operator.ObserveContext(ctx, "", 0)
	if err != nil || present.Outcome != wire.OperatorPageOutcomePage || len(present.Records) != 1 || present.Records[0].ID != posted.ID || present.Records[0].Presentation == "" {
		t.Fatal(present, err)
	}
	out := make(chan wire.NotificationChangePage, 1)
	go func() {
		r, _ := f.operator.ObserveContext(ctx, present.Next, 30000)
		out <- r
	}()
	waitForWaiter(t, b)
	if acted, err := f.operator.ActContext(ctx, posted.ID, "load", present.Records[0].Presentation); err != nil || acted.Outcome != wire.NotificationDecisionOutcomeActed {
		t.Fatal(acted, err)
	}
	got := <-out
	if got.Outcome != wire.OperatorPageOutcomePage || len(got.Records) != 1 || got.Records[0].State != wire.NotificationStateActed {
		t.Fatal(got)
	}
	if after, err := f.operator.ObserveContext(ctx, "", 0); err != nil || len(after.Records) != 0 {
		t.Fatal("an acted notification is in the present", after, err)
	}
	if gap, err := f.operator.ObserveContext(ctx, present.Next+"+0", 0); err != nil || gap.Outcome != wire.OperatorPageOutcomeGap {
		t.Fatal(gap, err)
	}
}

// ASK-O18, ASK-N7: a present larger than one reply continues after the last
// id it returned, so a notification that leaves the present between replies
// shifts no other one out of it.
func TestNotificationObservePresentContinuesAfterRemoval(t *testing.T) {
	b, _ := book(t)
	f := liveNotifications(t, b, true)
	ctx := t.Context()
	now := time.Now()
	body := strings.Repeat("b", 240)
	posted := map[string]bool{}
	// Forty programs, each at its bound of live notifications, give a
	// present of two replies.
	for p := range 40 {
		program := filepath.Join(t.TempDir(), fmt.Sprintf("poster-%d.exe", p))
		for n := range asks.MaxLiveNotifications {
			q := wire.NotificationRequest{
				RequestRef: wire.RequestRef{Key: fmt.Sprintf("n-%d", n), ReplayUntilMs: now.Add(time.Hour).UnixMilli()},
				Title:      "Download finished",
				Body:       body,
				ExpiresMs:  now.Add(10 * time.Minute).UnixMilli(),
				Delivery:   wire.NotificationDeliveryNow,
			}
			r, _, err := b.PostNotificationFrom(fmt.Sprintf("scope-%d", p), program, q, listen.Seen{}, asks.Publisher{}, nil)
			if err != nil || r.Outcome != wire.NotificationOutcomePosted || r.ID == "" {
				t.Fatal(p, n, r, err)
			}
			posted[r.ID] = true
		}
	}
	first, err := f.operator.ObserveContext(ctx, "", 0)
	if err != nil || first.Outcome != wire.OperatorPageOutcomePage || len(first.Records) == 0 || len(first.Records) > 64 || len(first.Records) >= len(posted) {
		t.Fatal("the present fit one reply", len(first.Records), err)
	}
	seen := map[string]bool{}
	for _, r := range first.Records {
		seen[r.ID] = true
	}
	// The first record leaves the present before the continuation is read.
	if dismissed, err := f.operator.DismissContext(ctx, first.Records[0].ID); err != nil || dismissed.Outcome != wire.NotificationDecisionOutcomeDismissed {
		t.Fatal(dismissed, err)
	}
	if !strings.Contains(first.Next, "+") {
		t.Fatal("the present's first reply ended the present", len(first.Records), len(posted), first.Next)
	}
	for cursor := first.Next; strings.Contains(cursor, "+"); {
		page, err := f.operator.ObserveContext(ctx, cursor, 0)
		if err != nil || page.Outcome != wire.OperatorPageOutcomePage || page.Next == cursor {
			t.Fatal(page.Outcome, page.Next, err)
		}
		for _, r := range page.Records {
			seen[r.ID] = true
		}
		cursor = page.Next
	}
	for id := range posted {
		if !seen[id] {
			t.Fatal("a posted notification never reached the operator", id)
		}
	}
	if gap, err := f.operator.ObserveContext(ctx, first.Next[:strings.LastIndex(first.Next, "+")]+"+NOT-AN-ID", 0); err != nil || gap.Outcome != wire.OperatorPageOutcomeGap {
		t.Fatal(gap, err)
	}
}
