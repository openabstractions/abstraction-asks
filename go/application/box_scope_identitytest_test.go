//go:build oa_identitytest

package application

import (
	"os"
	"os/user"
	"path/filepath"
	"testing"

	asks "github.com/openabstractions/abstraction-asks/go"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/identitytest"
	"github.com/openabstractions/abstraction-identity/listen"
)

// TestBoxedAskersNeverShareTheImagesQuestions: one image runs outside every
// box and in two boxes of one app. The image keeps its exact pre-box scope
// and its legacy question; each box asks under its own subject, sees neither
// the image's question nor the other box's, and its record names the box and
// survives the book's reload (identity ID-O1).
func TestBoxedAskersNeverShareTheImagesQuestions(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	image := filepath.Join(dir, "node.exe")
	if err := os.WriteFile(image, []byte("inert"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := asks.LoadApplicationBook(filepath.Join(dir, "book.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := &receiver{host: &Host{book: b, owner: account.Uid}}
	user := func(box string) identity.User {
		u := identity.User{Kind: "windows", SID: account.Uid}
		if box != "" {
			u.Container = identity.Container{Kind: "appcontainer", ID: "S-1-15-2-1-2-3-4-5-6-7", Box: box}
		}
		return u
	}
	subjects := []string{"", "box:node-app/0123456789abcdef", "box:node-app/fedcba9876543210"}
	peers := identitytest.New(t, identitytest.Facts{User: user(""), Path: image},
		identitytest.Facts{User: user("node-app/0123456789abcdef"), Path: image},
		identitytest.Facts{User: user("node-app/fedcba9876543210"), Path: image})
	scopes := map[string]bool{}
	for i, peer := range peers {
		scope, program, err := callerScope(peer, account.Uid)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 && (scope != asks.ApplicationOwnerProgramScope("windows", account.Uid, image) || program != filepath.Clean(image)) {
			t.Fatalf("the unboxed scope changed: %s %s", scope, program)
		}
		if i > 0 && program != subjects[i] {
			t.Fatalf("box %d is scoped by %q, want %s", i, program, subjects[i])
		}
		if scopes[scope] {
			t.Fatalf("caller %d shares a scope", i)
		}
		scopes[scope] = true
	}
	// The image outside a box asked before boxes existed: a legacy row.
	legacyScope, observed, _ := callerScope(peers[0], account.Uid)
	legacy, outcome, err := b.AskApplicationAs(legacyScope, observed, "shared-key", "download.reach", map[string]string{"host": "legacy.example"}, listen.Seen{}, asks.Publisher{})
	if err != nil || outcome != "pending" {
		t.Fatal(outcome, err)
	}
	ids := map[string]bool{legacy.ID: true}
	for i, peer := range peers[1:] {
		view, err := r.nativeBookForPeer(peer)
		if err != nil {
			t.Fatalf("box %d was refused: %v", i+1, err)
		}
		if _, outcome, err := view.ObserveApplication("shared-key"); err != nil || outcome == "pending" {
			t.Fatalf("box %d saw another's question: %q %v", i+1, outcome, err)
		}
		_, program, _ := callerScope(peer, account.Uid)
		record, outcome, err := view.AskApplicationAs(program, "shared-key", "download.reach", map[string]string{"host": "example.com"}, listen.Seen{}, asks.Publisher{})
		if err != nil || outcome != "pending" || ids[record.ID] {
			t.Fatalf("box %d did not get its own question: %+v %q %v", i+1, record, outcome, err)
		}
		if record.AskerProgram != subjects[i+1] || record.Asker != "node-app" {
			t.Fatalf("box %d's question names %q (%q)", i+1, record.AskerProgram, record.Asker)
		}
		ids[record.ID] = true
	}
	if _, err := asks.LoadApplicationBook(filepath.Join(dir, "book.json")); err != nil {
		t.Fatalf("a book holding boxes' questions does not load: %v", err)
	}
	view, err := r.nativeBookForPeer(peers[0])
	if err != nil {
		t.Fatal(err)
	}
	if record, outcome, err := view.ObserveApplication("shared-key"); err != nil || outcome != "pending" || record.ID != legacy.ID {
		t.Fatalf("the image lost its own question: %+v %q %v", record, outcome, err)
	}
}
