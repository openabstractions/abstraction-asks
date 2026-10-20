package asks

import (
	"path/filepath"
	"testing"
	"time"

	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-identity/listen"
)

func allKinds(OccurrenceKind) bool { return true }

// ASK-O18: the change log records admission, answer, enforcement and
// withdrawal in commit order; the present lists pending occurrences; a cursor
// from another epoch or older than the log is a gap.
func TestChangeLogRecordsAdmissionAnswerEnforcedAndWithdrawal(t *testing.T) {
	b, err := LoadApplicationBook(filepath.Join(t.TempDir(), "book.json"))
	if err != nil {
		t.Fatal(err)
	}
	signalled := 0
	b.OnAwaitingEnforcement(func() { signalled++ })
	_, start, err := b.ChangesAfter(OccurrenceCursor{}, 64, allKinds)
	if err != nil {
		t.Fatal(err)
	}
	p := typedFixture(b, false, false)
	first, _, err := b.AskTypedPermissionFrom("owner", "app", "key", p, listen.Seen{}, Publisher{})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := b.AskTypedPermissionFrom("owner", "app", "second-key", typedFixture(b, true, false), listen.Seen{}, Publisher{})
	if err != nil {
		t.Fatal(err)
	}
	present, _, err := b.ChangesAfter(OccurrenceCursor{}, 64, allKinds)
	if err != nil || len(present) != 2 || present[0].State != statePending || present[0].Kind != wire.OccurrenceKindPermission {
		t.Fatalf("present %+v %v", present, err)
	}
	if _, _, err := b.AnswerTypedPermissionIfPendingAuthorized(first.ID, "allow", func(Record, string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if signalled != 1 {
		t.Fatalf("an Allow awaiting its rule signalled %d times", signalled)
	}
	if got := b.AwaitingEnforcement(); len(got) != 1 || got[0] != first.ID {
		t.Fatalf("awaiting %v", got)
	}
	if !b.NoteEnforced(first.ID) || b.NoteEnforced(first.ID) || b.NoteEnforced(second.ID) {
		t.Fatal("enforcement noted for an occurrence not awaiting it")
	}
	if _, err := b.WithdrawSettledPermission(second.ID, func(TypedPermission) bool { return true }); err != nil {
		t.Fatal(err)
	}
	changes, next, err := b.ChangesAfter(start, 64, allKinds)
	if err != nil {
		t.Fatal(err)
	}
	want := []OccurrenceChange{{Kind: wire.OccurrenceKindPermission, ID: first.ID, State: statePending}, {Kind: wire.OccurrenceKindPermission, ID: second.ID, State: statePending},
		{Kind: wire.OccurrenceKindPermission, ID: first.ID, State: stateAnswered}, {Kind: wire.OccurrenceKindPermission, ID: first.ID, State: stateEnforced},
		{Kind: wire.OccurrenceKindPermission, ID: second.ID, State: stateWithdrawn}}
	if len(changes) != len(want) {
		t.Fatalf("changes %+v", changes)
	}
	for i := range want {
		if changes[i].Kind != want[i].Kind || changes[i].ID != want[i].ID || changes[i].State != want[i].State {
			t.Fatalf("change %d = %+v, want %+v", i, changes[i], want[i])
		}
	}
	if more, again, err := b.ChangesAfter(next, 64, allKinds); err != nil || len(more) != 0 || again != next {
		t.Fatal("the head cursor read changes", more, again, err)
	}
	if _, _, err := b.ChangesAfter(OccurrenceCursor{Epoch: "other", Next: next.Next}, 64, allKinds); err != ErrOccurrenceGap {
		t.Fatal("another epoch read", err)
	}
	if _, _, err := b.ChangesAfter(OccurrenceCursor{Epoch: next.Epoch, Next: next.Next + 1}, 64, allKinds); err != ErrOccurrenceGap {
		t.Fatal("a cursor past the head read", err)
	}
	if parsed, ok := ParseOccurrenceCursor(next.String()); !ok || parsed != next {
		t.Fatal("cursor round trip", parsed, ok)
	}
}

// ASK-O18: an expiry that falls due is stored by ExpireDue and reaches the
// change log as expired.
func TestChangeLogRecordsExpiry(t *testing.T) {
	b, err := LoadApplicationBook(filepath.Join(t.TempDir(), "book.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	b.now = func() time.Time { return now }
	p := typedFixture(b, false, false)
	record, _, err := b.AskTypedPermissionFrom("owner", "app", "key", p, listen.Seen{}, Publisher{})
	if err != nil {
		t.Fatal(err)
	}
	_, start, err := b.ChangesAfter(OccurrenceCursor{}, 64, allKinds)
	if err != nil {
		t.Fatal(err)
	}
	due := b.NextDeadline()
	if due.IsZero() || !due.After(now) {
		t.Fatal("no deadline for a pending question", due)
	}
	if err := b.ExpireDue(); err != nil {
		t.Fatal(err)
	}
	if changes, _, _ := b.ChangesAfter(start, 64, allKinds); len(changes) != 0 {
		t.Fatal("expiry stored before its deadline", changes)
	}
	now = due
	if err := b.ExpireDue(); err != nil {
		t.Fatal(err)
	}
	changes, _, err := b.ChangesAfter(start, 64, allKinds)
	if err != nil || len(changes) != 1 || changes[0].ID != record.ID || changes[0].State != stateExpired {
		t.Fatalf("expiry changes %+v %v", changes, err)
	}
}
