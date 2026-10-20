package asks

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openabstractions/abstraction-identity/listen"
)

func optionOf(t *testing.T, key string, yes bool) string {
	t.Helper()
	q, _ := Find(key)
	for _, o := range q.Options {
		if o.Yes == yes {
			return o.Name
		}
	}
	t.Fatalf("%s has no option with yes=%v", key, yes)
	return ""
}

// An older version wrote its own Book file since this Book recorded it:
// every answer that gives something and has lost its receipt is retired
// (it reads as no answer, its bytes stay, its question is asked again);
// an answer whose receipt stands and a refusal keep their effect.
func TestOlderVersionInBetweenRetiresUnappliedAnswers(t *testing.T) {
	b, dir := ownBook(t)
	now := time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	allow, refuse := optionOf(t, "download.reach", true), optionOf(t, "download.reach", false)
	kept := askReach(t, b, "req-kept", "kept.example")
	lost := askReach(t, b, "req-lost", "lost.example")
	refused := askReach(t, b, "req-refused", "refused.example")
	for id, option := range map[string]string{kept.ID: allow, lost.ID: allow, refused.ID: refuse} {
		if _, _, err := b.AnswerApplication(id, option); err != nil {
			t.Fatal(err)
		}
	}
	receipts := map[string]bool{kept.ID: true}
	receipted := func(id string) (bool, error) { return receipts[id], nil }
	// No older version ran: nothing is retired.
	if n, err := startAgain(b, "epoch-1", nil, receipted); err != nil || n != 0 {
		t.Fatalf("without an older version: %d %v", n, err)
	}
	if err := os.WriteFile(filepath.Join(dir, PreviousBookFileName), []byte(`{"asks":[],"profile":"asks-application@13"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := startAgain(b, "epoch-1", nil, receipted); err != nil || n != 1 {
		t.Fatalf("after an older version: %d %v", n, err)
	}
	if _, found, err := b.ApplicationRecord(lost.ID); found || err != nil {
		t.Fatalf("the answer without its receipt still reads: %v %v", found, err)
	}
	for _, id := range []string{kept.ID, refused.ID} {
		if r, found, err := b.ApplicationRecord(id); !found || err != nil || r.Pending() {
			t.Fatalf("answer %s lost its effect: %+v %v %v", id, r, found, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, BookFileName))
	if err != nil || !bytes.Contains(data, []byte(lost.ID)) {
		t.Fatalf("the retired record's bytes left the Book: %v", err)
	}
	again, outcome, err := b.AskApplication("app-scope", "test app", "req-lost", "download.reach", map[string]string{"host": "lost.example"}, listen.Seen{})
	if err != nil || again.ID == lost.ID || !again.Pending() || outcome != "pending" {
		t.Fatalf("the retired question asked again: %+v %q %v", again, outcome, err)
	}
	// The new state is recorded: the next start retires nothing more.
	if n, err := startAgain(b, "epoch-1", nil, receipted); err != nil || n != 0 {
		t.Fatalf("a second start: %d %v", n, err)
	}
	reopened, err := openedBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	reopened.now = b.now
	if _, found, err := reopened.ApplicationRecord(lost.ID); found || err != nil {
		t.Fatalf("the retirement did not last: %v %v", found, err)
	}
}

// An answer whose apply was interrupted under this version alone keeps its
// effect: the previous file is unchanged, and the finish at start still
// finds the answer.
func TestCrashWithoutAnOlderVersionStillFinishes(t *testing.T) {
	b, dir := ownBook(t)
	if err := os.WriteFile(filepath.Join(dir, PreviousBookFileName), []byte(`{"asks":[],"profile":"asks-application@13"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// The Book of this folder was created before the previous file existed;
	// record the file as it stands, as an update would have.
	if _, err := startAgain(b, "epoch-1", nil, func(string) (bool, error) { return false, nil }); err != nil {
		t.Fatal(err)
	}
	pending := askReach(t, b, "req-1", "example.com")
	if _, _, err := b.AnswerApplication(pending.ID, optionOf(t, "download.reach", true)); err != nil {
		t.Fatal(err)
	}
	reopened, err := openedBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	reopened.now = b.now
	if n, err := startAgain(reopened, "epoch-1", nil, func(string) (bool, error) { return false, nil }); err != nil || n != 0 {
		t.Fatalf("a start after a crash retired: %d %v", n, err)
	}
	if r, found, err := reopened.ApplicationRecord(pending.ID); !found || err != nil || !r.Yes {
		t.Fatalf("the interrupted answer: %+v %v %v", r, found, err)
	}
}
