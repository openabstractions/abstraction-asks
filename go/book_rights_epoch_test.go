package asks

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	cas "github.com/openabstractions/abstraction-cas/go"
	"time"

	"github.com/openabstractions/abstraction-identity/listen"
)

func keptCopies(t *testing.T, dir string) []string {
	t.Helper()
	kept, err := filepath.Glob(filepath.Join(dir, BookFileName+unreadableInfix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	return kept
}

// A reset under an older version makes a new rights state: back on this
// version, no old Allow has effect, no old refusal decides, no old question
// appears, and the question the older version asked after its reset is
// imported.
func TestResetUnderAnOlderVersionEmptiesTheBook(t *testing.T) {
	b, dir := ownBook(t)
	if err := follow(b, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	allowed := askReach(t, b, "req-allow", "allow.example")
	refused := askReach(t, b, "req-never", "never.example")
	pending := askReach(t, b, "req-pending", "pending.example")
	if _, _, err := b.AnswerApplication(allowed.ID, "allow"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.AnswerApplication(refused.ID, "never"); err != nil {
		t.Fatal(err)
	}
	// The .4 reset moves asks/application.json and rights/decisions.json
	// (its fixedSettingsPaths) and leaves application-14.json; .4 then asks
	// one new question in its own file.
	asked := previewBook(t, dir)
	reopened, err := OpenApplicationBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	reopened.now = func() time.Time { return time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC) }
	if err := follow(reopened, "epoch-after-reset", nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{allowed.ID, refused.ID, pending.ID} {
		if _, found, err := reopened.ApplicationRecord(id); found || err != nil {
			t.Fatalf("record %s from before the reset: %v %v", id, found, err)
		}
	}
	for _, id := range recordIDs(t, asked) {
		if _, found, err := reopened.ApplicationRecord(id); !found || err != nil {
			t.Fatalf("the question asked after the reset, %s: %v %v", id, found, err)
		}
	}
	if len(keptCopies(t, dir)) != 1 {
		t.Fatalf("the Book from before the reset is not kept: %v", keptCopies(t, dir))
	}
	again, _, err := reopened.AskApplication("app-scope", "test app", "req-allow", "download.reach", map[string]string{"host": "allow.example"}, listen.Seen{})
	if err != nil || !again.Pending() {
		t.Fatalf("the question is not asked again: %+v %v", again, err)
	}
}

// OA's own repair of the decisions file moves no Book file: the old file is
// unchanged since the Book recorded it, so the Book starts empty and the
// old file is not imported again. A restore that brings the old epoch back
// sets nothing aside.
func TestRepairedRightsDoNotImportTheOldBookAgain(t *testing.T) {
	dir := t.TempDir()
	old := previewBook(t, dir)
	b, err := OpenApplicationBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	b.now = func() time.Time { return time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC) }
	if err := follow(b, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, BookFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := follow(b, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(filepath.Join(dir, BookFileName)); err != nil || !bytes.Equal(after, before) || len(keptCopies(t, dir)) != 0 {
		t.Fatalf("the same epoch changed the Book: %v %v", err, keptCopies(t, dir))
	}
	if err := follow(b, "epoch-repaired", nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range recordIDs(t, old) {
		if _, found, err := b.ApplicationRecord(id); found || err != nil {
			t.Fatalf("the old Book came back after the repair, %s: %v %v", id, found, err)
		}
	}
	if len(keptCopies(t, dir)) != 1 {
		t.Fatalf("kept copies: %v", keptCopies(t, dir))
	}
	if after, err := os.ReadFile(filepath.Join(dir, PreviousBookFileName)); err != nil || !bytes.Equal(after, old) {
		t.Fatalf("the previous file changed: %v", err)
	}
}

// An epoch that cannot be read sets nothing aside and records nothing: the
// Book takes no question at that start, and the next start reads again.
func TestUnreadableEpochSetsNothingAside(t *testing.T) {
	b, dir := ownBook(t)
	if err := follow(b, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	waiting := askReach(t, b, "req-1", "example.com")
	before, err := os.ReadFile(filepath.Join(dir, BookFileName))
	if err != nil {
		t.Fatal(err)
	}
	next, err := OpenApplicationBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	next.now = b.now
	if err := follow(next, "", errors.New("the decisions file could not be read")); err == nil {
		t.Fatal(err)
	}
	if _, _, err := next.AskApplication("app-scope", "test app", "req-2", "download.reach", map[string]string{"host": "other.example"}, listen.Seen{}); !errors.Is(err, errRightsStateUnknown) {
		t.Fatalf("a question at a start without the rights epoch: %v", err)
	}
	if after, err := os.ReadFile(filepath.Join(dir, BookFileName)); err != nil || !bytes.Equal(after, before) || len(keptCopies(t, dir)) != 0 {
		t.Fatalf("an unreadable epoch changed the Book: %v %v", err, keptCopies(t, dir))
	}
	last, err := OpenApplicationBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	last.now = b.now
	if err := follow(last, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	if r, found, err := last.ApplicationRecord(waiting.ID); !found || err != nil || !r.Pending() {
		t.Fatalf("the next start: %+v %v %v", r, found, err)
	}
}

// A Book of a later profile in this version's file is refused and left
// exactly as it is.
func TestALaterVersionsBookIsLeftAsItIs(t *testing.T) {
	dir := t.TempDir()
	later := []byte(`{"asks":[],"profile":"asks-application@15"}`)
	path := filepath.Join(dir, BookFileName)
	if err := os.WriteFile(path, later, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenApplicationBook(dir); err == nil {
		t.Fatal("a later version's Book loaded")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, later) || len(keptCopies(t, dir)) != 0 {
		t.Fatalf("a later version's Book changed: %v %v", err, keptCopies(t, dir))
	}
}

// reopen opens dir's Book again at b's clock, as the next start does.
func reopen(t *testing.T, b *Book, dir string) *Book {
	t.Helper()
	next, err := OpenApplicationBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	next.now = b.now
	return next
}

// An answered Allow of an older rights epoch decides nothing at a start
// whose first epoch read fails, nor after the comparison finds a new epoch.
// A waiting question of the same epoch is shown and answered once the
// comparison is through.
func TestAnAllowOfAnOlderEpochGrantsNothing(t *testing.T) {
	b, dir := ownBook(t)
	if err := follow(b, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	allowed := askReach(t, b, "req-1", "example.com")
	if _, _, err := b.AnswerApplication(allowed.ID, reachOption(t)); err != nil {
		t.Fatal(err)
	}
	waiting := askReach(t, b, "req-2", "other.example")
	unread := errors.New("the decisions file could not be read")

	same := reopen(t, b, dir)
	if err := follow(same, "", unread); err == nil {
		t.Fatal(err)
	}
	if _, _, err := same.ApplicationRecord(allowed.ID); !errors.Is(err, errRightsStateUnknown) {
		t.Fatalf("an Allow decided before the comparison: %v", err)
	}
	if err := follow(same, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	if r, found, err := same.ApplicationRecord(allowed.ID); err != nil || !found || r.ID != allowed.ID {
		t.Fatalf("the same epoch lost the answer: %v %v", found, err)
	}
	if _, _, err := same.AnswerApplication(waiting.ID, reachOption(t)); err != nil {
		t.Fatalf("a waiting question could not be answered after the comparison: %v", err)
	}

	other := reopen(t, b, dir)
	if err := follow(other, "", unread); err == nil {
		t.Fatal(err)
	}
	if _, _, err := other.ApplicationRecord(allowed.ID); !errors.Is(err, errRightsStateUnknown) {
		t.Fatalf("an Allow decided before the comparison: %v", err)
	}
	if err := follow(other, "epoch-2", nil); err != nil {
		t.Fatal(err)
	}
	if _, found, err := other.ApplicationRecord(allowed.ID); found || err != nil {
		t.Fatalf("an Allow of the older epoch decides: %v %v", found, err)
	}
}

// A Book that keeps changing while it is kept aside for a new epoch decides
// nothing at that start.
func TestABookChangingUnderTheEpochComparisonDecidesNothing(t *testing.T) {
	b, dir := ownBook(t)
	if err := follow(b, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	allowed := askReach(t, b, "req-1", "example.com")
	if _, _, err := b.AnswerApplication(allowed.ID, reachOption(t)); err != nil {
		t.Fatal(err)
	}
	calls := 0
	setAsideBook = func(string, int64, func([]byte) bool, time.Time) (string, error) {
		calls++
		return "", cas.ErrChanged
	}
	t.Cleanup(func() { setAsideBook = cas.SetAside })
	next := reopen(t, b, dir)
	if err := follow(next, "epoch-2", nil); err == nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("the Book was kept aside %d times, want one retry", calls)
	}
	if _, _, err := next.ApplicationRecord(allowed.ID); !errors.Is(err, errRightsStateUnknown) {
		t.Fatalf("an Allow decided while the Book kept changing: %v", err)
	}
}

// Each step of the opening sequence failing once leaves the Book deciding
// nothing, and the next good run leaves it as a run that never failed.
func TestEachFailedOpeningStepDecidesNothing(t *testing.T) {
	steps := []string{"epoch", "compare", "set aside", "import", "retire", "withdraw", "record"}
	for _, step := range steps {
		t.Run(step, func(t *testing.T) {
			// A Book of an earlier epoch and a changed previous file pass
			// every step.
			b, dir := ownBook(t)
			lost := askReach(t, b, "req-lost", "lost.example")
			if _, _, err := b.AnswerApplication(lost.ID, reachOption(t)); err != nil {
				t.Fatal(err)
			}
			asked := previewBook(t, dir)
			failed := errors.New("the step failed")
			openingStep = func(s string) error {
				if s == step {
					return failed
				}
				return nil
			}
			t.Cleanup(func() { openingStep = func(string) error { return nil } })
			next := reopen(t, b, dir)
			if err := follow(next, "epoch-2", nil); !errors.Is(err, failed) {
				t.Fatalf("the failed step: %v", err)
			}
			if _, _, err := next.ApplicationRecord(lost.ID); !errors.Is(err, errRightsStateUnknown) {
				t.Fatalf("an answer decided after a failed opening: %v", err)
			}
			if _, _, err := next.AskApplication("app-scope", "test app", "req-new", "download.reach", map[string]string{"host": "new.example"}, listen.Seen{}); !errors.Is(err, errRightsStateUnknown) {
				t.Fatalf("a question after a failed opening: %v", err)
			}
			openingStep = func(string) error { return nil }
			if err := follow(next, "epoch-2", nil); err != nil {
				t.Fatal(err)
			}
			if _, found, err := next.ApplicationRecord(lost.ID); found || err != nil {
				t.Fatalf("an answer of the earlier epoch decides: %v %v", found, err)
			}
			for _, id := range recordIDs(t, asked) {
				if _, found, err := next.ApplicationRecord(id); !found || err != nil {
					t.Fatalf("the changed previous Book was not imported, %s: %v %v", id, found, err)
				}
			}
		})
	}
}

// An epoch that moves during the comparison twice leaves the Book deciding
// nothing; once is run again.
func TestAnEpochThatMovesDuringTheOpening(t *testing.T) {
	b, dir := ownBook(t)
	reads := 0
	moving := func(times int) func() (string, error) {
		reads = 0
		return func() (string, error) {
			reads++
			if reads <= times {
				return fmt.Sprintf("epoch-%d", reads), nil
			}
			return "epoch-settled", nil
		}
	}
	next := reopen(t, b, dir)
	next.mu.Lock()
	next.rightsUnknown = true
	next.mu.Unlock()
	if _, err := next.OpenAfterRights(moving(3), everyReceipt); !errors.Is(err, errEpochMoved) {
		t.Fatalf("an epoch that kept moving: %v", err)
	}
	if _, err := next.OpenAfterRights(moving(1), everyReceipt); err != nil {
		t.Fatalf("an epoch that moved once: %v", err)
	}
	if _, _, err := next.AskApplication("app-scope", "test app", "req-new", "download.reach", map[string]string{"host": "new.example"}, listen.Seen{}); err != nil {
		t.Fatal(err)
	}
}
