package application

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-asks/go/client"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
)

const testBox = "box:opencode/0123456789abcdef"

// serveConfigured starts a host on b after configure enabled its hooks.
func serveConfigured(t *testing.T, b *asks.Book, configure func(*Host)) string {
	t.Helper()
	if runtime.GOOS == "darwin" {
		t.Skip("Program process/path evidence is not implemented on macOS")
	}
	endpoint := listen.Endpoint(fmt.Sprintf("asks-box-%d-%d", os.Getpid(), serial.Add(1)))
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
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(2 * time.Second):
			t.Error("host did not drain")
		}
	})
	return endpoint
}

// A responder whose host check admits every question is still never offered,
// and never answers, a first-use question whose target is a box: only the
// person answers for a box (ASK-B1, ASK-R3, ASK-R5).
func TestResponderSkipsAQuestionAboutABox(t *testing.T) {
	b, _ := book(t)
	owner, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	plain, _, err := b.AskApplication("runtime-only", "runtime", "plain", asks.FirstUseKey, map[string]string{"program": filepath.Join(t.TempDir(), "target.exe"), "action": "abstraction.model/lookup", "resource": "hf"}, listen.Seen{})
	if err != nil {
		t.Fatal(err)
	}
	permission, err := asks.NewPermissionRequest(asks.PermissionTarget{Account: owner.Uid, Program: "box:opencode", Action: "abstraction.model/lookup", Resource: "hf"})
	if err != nil {
		t.Fatal(err)
	}
	display := asks.BoxDisplay{Subject: testBox, App: "OpenCode", Folder: "site", Workspace: filepath.Join(t.TempDir(), "site")}
	boxed, outcome, err := b.AskPermissionFromBox("runtime-only", "boxed", permission, listen.Seen{}, asks.Publisher{}, display)
	if err != nil || outcome != "pending" || boxed.Asker != "OpenCode in site" || !asks.PersonOnly(boxed) || asks.PersonOnly(plain) {
		t.Fatalf("the box's question %+v %s %v", boxed, outcome, err)
	}
	endpoint := serveConfigured(t, b, func(h *Host) {
		if err := h.EnableResponder(func(context.Context, *identity.Peer, asks.Record, string, string) (ResponderEffect, error) {
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
	})
	responder := client.NewResponderWithTransport(listen.FrameClient{Endpoint: endpoint})
	page, err := responder.ListAnswerableContext(t.Context(), "", 16)
	if err != nil || page.Outcome != wire.OperatorPageOutcomePage {
		t.Fatal(page, err)
	}
	listed := map[string]bool{}
	for _, r := range page.Records {
		listed[r.ID] = true
	}
	if !listed[plain.ID] || listed[boxed.ID] {
		t.Fatalf("listed %v, want %s and never %s", listed, plain.ID, boxed.ID)
	}
	if got, err := responder.AnswerContext(t.Context(), boxed.ID, "allow"); err != nil || got.Outcome != wire.OperatorDecisionOutcomeForbidden {
		t.Fatalf("a responder answered the box's question %+v %v", got, err)
	}
	if record, found, err := b.ApplicationRecord(boxed.ID); err != nil || !found || !record.Pending() {
		t.Fatalf("the box's question after a responder's answer %+v %v %v", record, found, err)
	}
}

// A question about a box is admitted only with the host's box resolver, for
// the box it resolves, and pins the display the resolver read (ASK-B1).
func TestAQuestionAboutABoxNeedsTheHostsRecordedBox(t *testing.T) {
	folder := t.TempDir()
	ask := func(endpoint, key, subject string) wire.QuestionObservation {
		t.Helper()
		got, err := client.NewWithTransport(listen.FrameClient{Endpoint: endpoint}).AskContext(t.Context(), wire.ApplicationQuestion{RequestKey: key, Key: asks.BoxFolderChangeKey, Slots: map[string]string{"box": subject, "folder": folder}})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// Without a resolver, no question about a box is admitted.
	unconfigured, _ := book(t)
	if got := ask(serveConfigured(t, unconfigured, func(*Host) {}), "none", testBox); got.Outcome != wire.ObservationOutcomeForbidden {
		t.Fatalf("a host without a box resolver admitted %+v", got)
	}
	b, _ := book(t)
	display := asks.BoxDisplay{Subject: testBox, App: "OpenCode", Folder: "site", Workspace: filepath.Join(folder, "site")}
	endpoint := serveConfigured(t, b, func(h *Host) {
		if err := h.EnableBoxQuestions(func(_ context.Context, _ *identity.Peer, subject string) (asks.BoxDisplay, error) {
			switch subject {
			case testBox, "box:opencode/fedcba9876543210":
				// The second names another box than asked: refused too.
				return display, nil
			}
			return asks.BoxDisplay{}, errors.New("no such box")
		}); err != nil {
			t.Fatal(err)
		}
	})
	for i, refused := range []string{"box:opencode/1111111111111111", "box:opencode/fedcba9876543210", "box:opencode", filepath.Join(folder, "not-a-box")} {
		if got := ask(endpoint, fmt.Sprintf("refused-%d", i), refused); got.Outcome != wire.ObservationOutcomeForbidden {
			t.Fatalf("a question about %q %+v", refused, got)
		}
	}
	got := ask(endpoint, "recorded", testBox)
	if got.Outcome != wire.ObservationOutcomePending || got.Answer == nil {
		t.Fatalf("a question about the recorded box %+v", got)
	}
	record, found, err := b.ApplicationRecord(got.Answer.ID)
	if err != nil || !found || record.Content == nil {
		t.Fatalf("record %+v %v %v", record, found, err)
	}
	pinned, ok := asks.BoxDisplayOf(record.Content.Slots)
	if !ok || pinned != display || record.Content.Slots["box"] != testBox || !asks.PersonOnly(record) {
		t.Fatalf("pinned %+v (%v) in %+v", pinned, ok, record.Content.Slots)
	}
	if record.AskerProgram == "" || record.Asker != asks.AskerDisplay(record.AskerProgram) {
		t.Fatalf("the asker %q of %q is not the launcher's own display (ASK-A2)", record.Asker, record.AskerProgram)
	}
}
