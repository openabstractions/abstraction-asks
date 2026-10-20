package application

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
)

func allowAnyOperator(context.Context, *identity.Peer) error { return nil }

// waiting counts the open questions of a listing, as the Panel's navigation
// does.
func waiting(page wire.OperatorPage) int {
	n := 0
	for _, r := range page.Records {
		if r.Option == "" {
			n++
		}
	}
	return n
}

// An open program review, whose record carries no text, stands beside an
// open enrollment question. Both are listed, two wait, and the enrollment
// can be answered.
func TestOperatorListsAProgramReviewBesideOtherQuestions(t *testing.T) {
	b, _ := book(t)
	slots, err := asks.ProgramReviewSlots(asks.ProgramReviewFacts{Targets: []asks.ProgramReviewTarget{{Program: `C:\fixture\plug.exe`, Title: "Fixture plug", Revision: "revision", Image: strings.Repeat("a", 64), FileKey: "native-file", Spec: strings.Repeat("b", 64), Cause: asks.ProgramReviewUnsignedChanged, Supported: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.AskApplication("runtime", "runtime", "review", asks.ProgramReviewKey, slots, listen.Seen{}); err != nil {
		t.Fatal(err)
	}
	enrollment, _, err := b.AskApplication("runtime", "runtime", "agent-enrollment:fixture", asks.AgentEnrollmentKey, map[string]string{"program": `C:\fixture\plug.exe`, "title": "Fixture plug"}, listen.Seen{})
	if err != nil {
		t.Fatal(err)
	}
	_, _, op, _ := liveOperator(t, b, allowAnyOperator)
	ctx := t.Context()
	page, err := op.ListQuestionsContext(ctx, "", 64)
	if err != nil || page.Outcome != wire.OperatorPageOutcomePage || len(page.Records) != 2 || !page.Complete {
		t.Fatalf("listing %+v %v, want both questions", page, err)
	}
	if n := waiting(page); n != 2 {
		t.Fatalf("%d questions wait, want 2", n)
	}
	answer, err := op.AnswerQuestionContext(ctx, enrollment.ID, "keep")
	if err != nil || answer.Outcome != wire.OperatorDecisionOutcomeAnswered {
		t.Fatalf("answer %+v %v", answer, err)
	}
}

// A record that cannot be read is left out; the records around it are
// listed and the page stays complete.
func TestOperatorListLeavesOutOneUnreadableRecord(t *testing.T) {
	b, path := book(t)
	var ids []string
	for _, host := range []string{"first.example", "second.example", "third.example"} {
		r, _, err := b.AskApplication("runtime", "runtime", host, "download.reach", map[string]string{"host": host}, listen.Seen{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The middle record's text is emptied in place; the file stays canonical.
	blank := regexp.MustCompile(`"text":"[^"]*second\.example[^"]*"`)
	if len(blank.FindAll(raw, -1)) != 1 {
		t.Fatalf("the second record's text is not found once in %s", raw)
	}
	raw = blank.ReplaceAll(raw, []byte(`"text":""`))
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	reloaded, err := asks.LoadApplicationBook(path)
	if err != nil {
		t.Fatal(err)
	}
	_, _, op, _ := liveOperator(t, reloaded, allowAnyOperator)
	page, err := op.ListQuestionsContext(t.Context(), "", 64)
	if err != nil || page.Outcome != wire.OperatorPageOutcomePage || !page.Complete {
		t.Fatalf("listing %+v %v", page, err)
	}
	var listed []string
	for _, r := range page.Records {
		listed = append(listed, r.ID)
	}
	if len(listed) != 2 || listed[0] != ids[0] || listed[1] != ids[2] {
		t.Fatalf("listed %v, want %s and %s", listed, ids[0], ids[2])
	}
}
