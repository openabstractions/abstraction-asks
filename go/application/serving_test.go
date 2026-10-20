package application

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-asks/go/client"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
)

// servedHost starts a host on b after configure, before Serve.
func servedHost(t *testing.T, b *asks.Book, configure func(*Host)) (*Host, string) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		t.Skip("Program process/path evidence is not implemented on macOS")
	}
	endpoint := listen.Endpoint(fmt.Sprintf("asks-serving-%d-%d", os.Getpid(), serial.Add(1)))
	h, err := Listen(endpoint, b)
	if err != nil {
		t.Fatal(err)
	}
	configure(h)
	done := make(chan error, 1)
	go func() { done <- h.Serve(context.Background()) }()
	t.Cleanup(func() {
		h.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("host did not drain")
		}
	})
	return h, endpoint
}

// An operator answer to an ordinary choice passes the operator answer check
// as every other operator answer does (ASK-O17). An operator program the
// check refuses reads and dismisses, and its answer is forbidden and
// records nothing.
func TestOperatorAnswerChoicePassesTheAnswerCheck(t *testing.T) {
	b, _ := book(t)
	var person atomic.Bool
	_, endpoint := servedHost(t, b, func(h *Host) {
		if err := h.EnableOperator(func(context.Context, *identity.Peer) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if err := h.EnableOperatorAnswers(func(context.Context, *identity.Peer) error {
			if person.Load() {
				return nil
			}
			return ErrOperatorForbidden
		}); err != nil {
			t.Fatal(err)
		}
	})
	ctx := context.Background()
	c := client.NewChoiceWithTransport(listen.FrameClient{Endpoint: endpoint})
	op := client.NewOperatorWithTransport(listen.FrameClient{Endpoint: endpoint})
	first, err := c.AskContext(ctx, customChoice("answer-check"))
	if err != nil || first.Outcome != wire.ChoiceOutcomePending {
		t.Fatal(first, err)
	}
	for _, answer := range []func() (client.ChoiceDecision, error){
		func() (client.ChoiceDecision, error) { return op.AnswerChoiceContext(ctx, first.ID, "keep") },
		func() (client.ChoiceDecision, error) { return op.ReconcileChoiceAnswerContext(ctx, first.ID, "keep") },
	} {
		if r, err := answer(); err != nil || r.Outcome != wire.ChoiceDecisionOutcomeForbidden {
			t.Fatalf("an operator the answer check refuses answered: %+v %v", r, err)
		}
	}
	if read, err := op.ReadChoiceContext(ctx, first.ID); err != nil || read.Record == nil || read.Record.Answer != nil {
		t.Fatalf("the refused answer recorded something: %+v %v", read, err)
	}
	if r, err := op.DismissChoiceContext(ctx, first.ID); err != nil || r.Outcome != wire.ChoiceDecisionOutcomeDismissed {
		t.Fatalf("the operator could not dismiss: %+v %v", r, err)
	}
	second, err := c.AskContext(ctx, customChoice("answer-check-person"))
	if err != nil || second.Outcome != wire.ChoiceOutcomePending {
		t.Fatal(second, err)
	}
	person.Store(true)
	if r, err := op.AnswerChoiceContext(ctx, second.ID, "keep"); err != nil || r.Outcome != wire.ChoiceDecisionOutcomeAnswered {
		t.Fatalf("the person's answer: %+v %v", r, err)
	}
}

// selfPeer binds this process over a real connection.
func selfPeer(t *testing.T) *identity.Peer {
	t.Helper()
	if runtime.GOOS == "darwin" {
		t.Skip("Program process/path evidence is not implemented on macOS")
	}
	endpoint := listen.Endpoint(fmt.Sprintf("asks-self-peer-%d-%d", os.Getpid(), serial.Add(1)))
	l, err := listen.ListenFramed(endpoint, listen.Program)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	bound := make(chan *identity.Peer, 1)
	failed := make(chan error, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			failed <- err
			return
		}
		defer conn.Close()
		call, err := listen.ReceiveFramed(context.Background(), conn, listen.Program, 1<<10)
		if err != nil {
			failed <- err
			return
		}
		defer call.Close()
		peer, err := call.Peer()
		if err != nil {
			failed <- err
			return
		}
		bound <- peer
	}()
	conn, err := listen.Dial(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := listen.WriteFrameTo(conn, []byte("{}"), 1<<10); err != nil {
		t.Fatal(err)
	}
	select {
	case peer := <-bound:
		return peer
	case err := <-failed:
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		t.Fatal(errors.New("no peer bound"))
	}
	return nil
}

// The runtime's own owner scope is the serving process's alone
// (EnableServingScope, architect ruling 2026-11-27): another process of the
// same executable derives the image scope, and a native subject bound from
// that executable reaches no legacy record in the reserved scope.
func TestServingScopeKeepsTheRuntimeScopeToTheServingProcess(t *testing.T) {
	b, _ := book(t)
	peer := selfPeer(t)
	owned, path, err := callerScope(peer, mustOwner(t))
	if err != nil {
		t.Fatal(err)
	}
	var serving atomic.Bool
	h, _ := servedHost(t, b, func(h *Host) {
		if err := h.EnableServingScope(owned, func(*identity.Peer) bool { return serving.Load() }); err != nil {
			t.Fatal(err)
		}
	})
	subject, verdict := identity.AdmitOwner(peer, identity.Need{User: listen.Program.User}, mustOwner(t))
	if verdict != identity.OwnerAdmitted {
		t.Fatal(verdict)
	}
	image := asks.ApplicationImageScope(subject.AccountKind, subject.Account, path)
	if image == owned {
		t.Fatal("the image scope is the owner scope")
	}
	if scope, _, err := h.peerScope(peer); err != nil || scope != image {
		t.Fatalf("another process of the runtime's image read scope %q %v", scope, err)
	}
	serving.Store(true)
	if scope, _, err := h.peerScope(peer); err != nil || scope != owned {
		t.Fatalf("the serving process read scope %q %v", scope, err)
	}
	if b.ReservedOwnerScope() != owned {
		t.Fatal("the Book reserved no owner scope")
	}

	// The runtime's own notification, posted in its scope in process.
	now := time.Now()
	ref := wire.RequestRef{Key: "runtime-notice", ReplayUntilMs: now.Add(time.Hour).UnixMilli()}
	q := wire.NotificationRequest{RequestRef: ref, Title: "Waiting", Body: "fixture", Delivery: wire.NotificationDeliveryNow,
		ExpiresMs: now.Add(30 * time.Minute).UnixMilli(), Actions: []wire.NotificationAction{}}
	if posted, _, err := b.PostNotificationFrom(owned, path, q, listen.Seen{}, asks.Publisher{}, func() error { return nil }); err != nil || posted.Outcome != wire.NotificationOutcomePosted {
		t.Fatal(posted, err)
	}
	native, err := (&receiver{host: h}).nativeBookForPeer(peer)
	if err != nil {
		t.Fatal(err)
	}
	if observed, err := native.ObserveNotification(ref); err != nil || observed.Outcome != wire.NotificationOutcomeUnknown {
		t.Fatalf("a native binding of the runtime's image observed the runtime's notification: %+v %v", observed, err)
	}
	if observed, err := b.ObserveNotification(owned, ref); err != nil || observed.Outcome != wire.NotificationOutcomePosted {
		t.Fatalf("the runtime's own observation: %+v %v", observed, err)
	}
}

func mustOwner(t *testing.T) string {
	t.Helper()
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	return u.Uid
}
