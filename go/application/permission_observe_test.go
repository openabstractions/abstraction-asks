package application

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	identity "github.com/openabstractions/abstraction-identity"
	rwire "github.com/openabstractions/abstraction-rights/go/abstraction/rights/api"
)

// ASK-A15: permission@1 Observe holds an answered Allow until the host reads
// its rule standing, wakes on the change that lands it, and returns a Refuse
// as recorded.
func TestPermissionObserveHoldsAllowUntilEnforced(t *testing.T) {
	b, _ := book(t)
	var landed atomic.Bool
	observe := func(context.Context, *identity.Peer, asks.Record) (wire.PermissionObservation, error) {
		if landed.Load() {
			return wire.PermissionObservation{Outcome: wire.PermissionOutcomePermitted, PolicyRevision: "landed-1"}, nil
		}
		return wire.PermissionObservation{Outcome: wire.PermissionOutcomePending}, nil
	}
	_, app, operator, _, _ := liveTyped(t, b, prepareFixture, observe)
	ctx := t.Context()
	request := func(key, name string) string {
		selection := rwire.PermissionSelection{Permission: rwire.PermissionKey{Action: "abstraction.credentials/read", ResourceProfile: "abstraction.credentials/named@1"}, Selector: rwire.ResourceSelector{Kind: rwire.ResourceSelectorKindOne, Target: []byte(`{"name":"` + name + `"}`)}}
		out, err := app.RequestContext(ctx, wire.PermissionIntent{RequestKey: key, Selection: &selection})
		if err != nil || out.Answer == nil {
			t.Fatal(out, err)
		}
		return out.Answer.ID
	}
	allowed := request("allow-key", "allowed")
	if _, err := operator.AnswerPermissionIfPendingContext(ctx, allowed, "allow"); err != nil {
		t.Fatal(err)
	}
	held, err := app.ObserveContext(ctx, "allow-key", 0)
	if err != nil || held.Outcome != wire.PermissionOutcomePending || held.Answer == nil || !held.Answer.Pending {
		t.Fatal("an Allow whose rule is not standing was reported", held, err)
	}
	out := make(chan wire.PermissionObservation, 1)
	go func() {
		r, err := app.ObserveContext(ctx, "allow-key", 30000)
		if err != nil {
			t.Error(err)
		}
		out <- r
	}()
	for b.Gate().Waiting() == 0 {
		if ctx.Err() != nil {
			t.Fatal("the observation did not wait")
		}
		time.Sleep(time.Millisecond)
	}
	landed.Store(true)
	b.Gate().Advance()
	if r := <-out; r.Outcome != wire.PermissionOutcomePermitted || r.PolicyRevision != "landed-1" {
		t.Fatal(r)
	}
	refused := request("refuse-key", "refused")
	if _, err := operator.AnswerPermissionIfPendingContext(ctx, refused, "refuse"); err != nil {
		t.Fatal(err)
	}
	if r, err := app.ObserveContext(ctx, "refuse-key", 0); err != nil || r.Outcome != wire.PermissionOutcomeAnswered || r.Answer == nil || r.Answer.Option != "refuse" {
		t.Fatal(r, err)
	}
}

func TestPermissionObserveKeepsExplicitHostRefusalOnlyForAllow(t *testing.T) {
	selection := rwire.PermissionSelection{
		Permission: rwire.PermissionKey{Action: "abstraction.credentials/read", ResourceProfile: "abstraction.credentials/named@1"},
		Selector:   rwire.ResourceSelector{Kind: rwire.ResourceSelectorKindOne, Target: []byte(`{"name":"fixture"}`)},
	}
	for _, state := range []string{"pending", "refuse", "allow"} {
		t.Run(state, func(t *testing.T) {
			b, _ := book(t)
			var calls atomic.Int32
			observe := func(_ context.Context, _ *identity.Peer, record asks.Record) (wire.PermissionObservation, error) {
				calls.Add(1)
				return wire.PermissionObservation{Outcome: wire.PermissionOutcomeForbidden,
					Answer: &wire.Answer{ID: record.ID}, PolicyRevision: "private-fixture-revision"}, nil
			}
			_, app, operator, _, _ := liveTyped(t, b, prepareFixture, observe)
			key := "owned-" + state
			request, err := app.RequestContext(t.Context(), wire.PermissionIntent{RequestKey: key, Selection: &selection})
			if err != nil || request.Outcome != wire.PermissionOutcomePending || request.Answer == nil {
				t.Fatal(request, err)
			}
			if state != "pending" {
				if answer, err := operator.AnswerPermissionIfPendingContext(t.Context(), request.Answer.ID, state); err != nil || answer.Outcome != wire.OperatorDecisionOutcomeAnswered {
					t.Fatal(answer, err)
				}
			}
			if state != "allow" {
				before := calls.Load()
				got, err := app.ObserveContext(t.Context(), key, 0)
				if err != nil || calls.Load() != before || got.Answer == nil || got.Answer.ID != request.Answer.ID {
					t.Fatal(got, err, calls.Load(), before)
				}
				if state == "pending" && (got.Outcome != wire.PermissionOutcomePending || !got.Answer.Pending) ||
					state == "refuse" && (got.Outcome != wire.PermissionOutcomeAnswered || got.Answer.Option != "refuse") {
					t.Fatal(got)
				}
				return
			}
			before, revision, err := b.ApplicationHistoryScoped()
			if err != nil {
				t.Fatal(err)
			}
			page, err := operator.ListPermissionsContext(t.Context(), "", 64)
			if err != nil || page.Outcome != wire.OperatorPageOutcomePage {
				t.Fatal(page, err)
			}
			budget := time.Duration(permissionRefusalWaitMS/4) * time.Millisecond
			ctx, cancel := context.WithTimeout(t.Context(), budget)
			defer cancel()
			got, err := app.ObserveContext(ctx, key, permissionRefusalWaitMS)
			want := wire.PermissionObservation{Outcome: wire.PermissionOutcomeForbidden}
			if err != nil || !reflect.DeepEqual(got, want) || calls.Load() != 1 || b.LiveQuestionWaiters(request.Answer.ID) != 0 {
				t.Fatal(got, err, calls.Load())
			}
			after, current, err := b.ApplicationHistoryScoped()
			if err != nil || current != revision || !reflect.DeepEqual(after, before) {
				t.Fatal("observation changed the Book", err)
			}
			pageAfter, err := operator.ListPermissionsContext(t.Context(), "", 64)
			if err != nil || !reflect.DeepEqual(pageAfter, page) {
				t.Fatal("observation changed the operator list", pageAfter, err)
			}
		})
	}
}
