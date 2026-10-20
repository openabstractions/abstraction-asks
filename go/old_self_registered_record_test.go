package asks

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/openabstractions/abstraction-identity/listen"
)

// oldSelfRegisteredBook writes a Book holding a self-registration question
// in the form 0.9.0 and its previews recorded: the profile, key, options,
// text and retained slots those versions wrote.
func oldSelfRegisteredBook(t *testing.T, answered string) (*Book, string) {
	t.Helper()
	b, _ := ordinaryBook(t)
	program := choiceActorPath(t, "old-app.exe")
	r, _, err := b.AskApplication("runtime", "runtime", "old", SelfRegisteredNoRequestsKey, map[string]string{"program": program, "title": "Old app"}, listen.Seen{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := b.readApplication()
	if err != nil {
		t.Fatal(err)
	}
	// 0.9.0 wrote its Book under asks-application@13.
	f.Profile = contentApplicationProfile
	for _, record := range f.Asks {
		record.Key = SelfRegisteredKey
		record.Text = "Let Old app work with OpenAbstractions?"
		record.Options = []string{"keep", "remove"}
		if answered != "" {
			record.Option = answered
			record.Answered = record.Asked
			record.Yes = answered == "keep"
			record.AnsweredBy = AnsweredByOperator
		}
	}
	raw, _ := json.Marshal(f)
	if err := os.WriteFile(b.path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return b, r.ID
}

// A question 0.9.0 or its previews left waiting still reads after the
// update, and the start can retire it; an answered one stays readable.
func TestAnOldSelfRegisteredQuestionStillLoads(t *testing.T) {
	b, id := oldSelfRegisteredBook(t, "")
	read, found, err := b.ApplicationRecord(id)
	if err != nil || !found || !read.Pending() || read.Text != "Let Old app work with OpenAbstractions?" {
		t.Fatalf("the waiting 0.9.0 question: %+v %v %v", read, found, err)
	}
	if _, _, err := b.RetirePendingApplicationAuthorized(id, func() error { return nil }); err != nil {
		t.Fatalf("retiring the 0.9.0 question: %v", err)
	}
	// Answered after the update, it records the answer.
	b, id = oldSelfRegisteredBook(t, "")
	if _, outcome, err := b.AnswerApplication(id, "keep"); err != nil || outcome != "answered" {
		t.Fatalf("answering the 0.9.0 question: %s %v", outcome, err)
	}
	if read, _, err := b.ApplicationRecord(id); err != nil || read.Option != "keep" {
		t.Fatalf("the answered 0.9.0 question: %+v %v", read, err)
	}
	for _, option := range []string{"keep", "remove"} {
		b, id := oldSelfRegisteredBook(t, option)
		if read, found, err := b.ApplicationRecord(id); err != nil || !found || read.Option != option {
			t.Fatalf("the answered 0.9.0 question (%s): %+v %v %v", option, read, found, err)
		}
	}
}
