package asks

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/openabstractions/abstraction-identity/listen"
)

func nothingStands(string) (bool, error) { return false, nil }

// The retry adds an answer that gives something only while current state
// names it: an Allow and a Keep whose receipt is gone and that no mark
// names stay out, and the retry does not run again.
func TestRetryAddsNoAnswerCurrentStateNoLongerNames(t *testing.T) {
	dir := t.TempDir()
	b, since := eighteenBook(t, dir)
	old := recordIDs(t, notifiedBook(t, dir, "0.9.1-preview.4"))
	if _, err := startAgain(b, "epoch-1", nil, nothingStands); err != nil {
		t.Fatal(err)
	}
	f := ownState(t, b)
	for _, id := range old {
		if holds(f, id) {
			t.Fatalf("the retry added %s, which current state no longer names", id)
		}
	}
	if !holds(f, since) || f.Imported == nil || !f.Imported.Read {
		t.Fatalf("after the retry: since held %v, mark %+v", holds(f, since), f.Imported)
	}
	// A Keep a registry mark names comes back.
	b2, _ := eighteenBook(t, t.TempDir())
	b2.SetRetryMarks(func(id string) (bool, error) { return id == old[0], nil })
	if _, err := startAgain(b2, "epoch-1", nil, nothingStands); err != nil {
		t.Fatal(err)
	}
	if f := ownState(t, b2); !holds(f, old[0]) || holds(f, old[1]) {
		t.Fatalf("the marked Keep %v, the unreceipted Allow %v", holds(f, old[0]), holds(f, old[1]))
	}
}

// Registry marks that cannot be read leave the previous file unread, and the
// next start that reads them brings the marked Keep back.
func TestRetryWaitsForReadableMarks(t *testing.T) {
	dir := t.TempDir()
	b, _ := eighteenBook(t, dir)
	old := recordIDs(t, notifiedBook(t, dir, "0.9.1-preview.4"))
	b.SetRetryMarks(func(string) (bool, error) { return false, errors.New("no registry") })
	if _, err := startAgain(b, "epoch-1", nil, nothingStands); err != nil {
		t.Fatal(err)
	}
	if f := ownState(t, b); holds(f, old[0]) || f.Imported == nil || f.Imported.Read {
		t.Fatalf("after unreadable marks: held %v, mark %+v", holds(f, old[0]), f.Imported)
	}
	b.SetRetryMarks(func(id string) (bool, error) { return id == old[0], nil })
	if _, err := startAgain(b, "epoch-1", nil, nothingStands); err != nil {
		t.Fatal(err)
	}
	if f := ownState(t, b); !holds(f, old[0]) || !f.Imported.Read {
		t.Fatalf("after readable marks: held %v, mark %+v", holds(f, old[0]), f.Imported)
	}
}

// A question the previous file still holds pending does not return.
func TestRetryAddsNoPendingQuestion(t *testing.T) {
	dir := t.TempDir()
	b, _ := eighteenBook(t, dir)
	old, err := LoadApplicationBook(filepath.Join(dir, PreviousBookFileName))
	if err != nil {
		t.Fatal(err)
	}
	old.now = b.now
	pending, _, err := old.AskApplication("runtime", "runtime", "gen-pending", "download.reach", map[string]string{"host": "example.com"}, listen.Seen{})
	if err != nil || !pending.Pending() {
		t.Fatalf("pending fixture: %+v %v", pending, err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, PreviousBookFileName))
	if err != nil {
		t.Fatal(err)
	}
	mark := markOf(raw, true)
	mark.Epoch = "epoch-1"
	editBook(t, b, func(f *book) { f.Imported = mark })
	if err := follow(b, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	if f := ownState(t, b); holds(f, pending.ID) || len(f.Asks) < 2 {
		t.Fatalf("after the retry: the pending question held %v, %d records", holds(f, pending.ID), len(f.Asks))
	}
}
