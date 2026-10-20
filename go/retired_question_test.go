package asks

import (
	"path/filepath"
	"testing"
	"time"

	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-identity/listen"
)

// retiredProjectKey is the project ask the previous release kept answers
// under; ruling 44.18 folds it into box.folder.change for one release.
const retiredProjectKey = "opencode.project.edit"

// keepRetired writes a record the previous release kept under the retired
// project ask about folder, as its Book file held it: pending when option is
// empty, else answered with option by the operator, or by answerer for the
// person when answerer is set.
func keepRetired(t *testing.T, b *Book, program, folder, option, answerer string) Record {
	t.Helper()
	q, ok := Find(retiredProjectKey)
	if !ok {
		t.Fatal("the retired question is unreadable")
	}
	slots := map[string]string{"folder": folder, "code": "c0ffee/1234", "until": "2026-11-20T12:00:00Z"}
	// The previous release's own wording, as its Book retained it.
	text := "OpenCode requests permission to read, run, create, edit and delete files throughout " + folder +
		", including its subfolders, until this sandbox session exits. Request c0ffee/1234 expires 2026-11-20T12:00:00Z."
	now := time.Now().UTC()
	r := Record{ID: random(16), Asker: AskerDisplay(program), AskerProgram: program, Key: q.Key, About: folder, Text: text,
		Options: q.OptionNames(), Asked: now, Content: &wire.CatalogueContent{Slots: slots}}
	if option != "" {
		o, ok := q.Option(option)
		if !ok {
			t.Fatalf("option %s", option)
		}
		r.Option, r.Yes, r.Kept, r.Answered, r.AnsweredBy = o.Name, o.Yes, o.Kept, now, AnsweredByOperator
		if answerer != "" {
			r.AnsweredBy, r.Answerer = AnsweredByResponder, answerer
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.changeApplication(func(f *book) error {
		f.Asks = append(f.Asks, &r)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

// TestRetiredProjectAskAppliesAsBoxFolderRefusal is ruling 44.18: a Book
// from the previous release with answers under the retired project ask
// loads; nobody can ask the retired key; a pending one is withdrawn at the
// runtime's start; and the person's kept "never" for a folder refuses
// box.folder.change about that folder for the app's boxes alone, shows in
// the answer history, and never allows anything.
func TestRetiredProjectAskAppliesAsBoxFolderRefusal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "application.json")
	b, err := LoadApplicationBook(path)
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(t.TempDir(), "oa.exe")
	refused := filepath.Join(t.TempDir(), "refused")
	once := filepath.Join(t.TempDir(), "once")
	delegated := filepath.Join(t.TempDir(), "delegated")
	never := keepRetired(t, b, program, refused, "never", "")
	keepRetired(t, b, program, once, "once", "")
	keepRetired(t, b, program, delegated, "never", filepath.Join(t.TempDir(), "assistant.exe"))
	pending := keepRetired(t, b, program, filepath.Join(t.TempDir(), "pending"), "", "")

	// The previous release's Book loads, and its records read.
	restarted, err := LoadApplicationBook(path)
	if err != nil {
		t.Fatalf("a Book with retired answers did not load: %v", err)
	}
	if r, found, err := restarted.ApplicationRecord(never.ID); err != nil || !found || r.Option != "never" || !r.Kept {
		t.Fatalf("kept answer %+v %v %v", r, found, err)
	}
	q, _ := Find(retiredProjectKey)
	if got := q.Summary(refused); got != "Asked to change files in refused" {
		t.Fatalf("retired summary %q", got)
	}
	withdrawn, err := restarted.WithdrawRuntimeBound()
	if err != nil || len(withdrawn) != 1 || withdrawn[0].ID != pending.ID {
		t.Fatalf("withdrew %+v %v, want the pending retired question", withdrawn, err)
	}

	// Nobody asks the retired key.
	if _, outcome, err := restarted.AskApplicationAs("runtime", program, "again", retiredProjectKey,
		map[string]string{"folder": refused, "code": "c0ffee/5678", "until": "later"}, listen.Seen{}, Publisher{}); err != nil || outcome != "invalid" {
		t.Fatalf("the retired question was admitted: %q %v", outcome, err)
	}

	// OA's launcher asks about a box through its native view, pinning the
	// box's display, as the runtime does.
	launcher := nativeBookView(t, restarted, "v1")
	box := BoxDisplay{Subject: "box:opencode/0123456789abcdef", App: "OpenCode", Folder: "site", Workspace: filepath.Join(t.TempDir(), "site")}
	ask := func(requestKey string, d BoxDisplay, folder string) (Record, string) {
		t.Helper()
		r, outcome, err := launcher.AskBoxApplicationAs(launcher.owner.Executable, requestKey, BoxFolderChangeKey,
			map[string]string{"box": d.Subject, "folder": folder}, listen.Seen{}, Publisher{}, d)
		if err != nil {
			t.Fatal(err)
		}
		return r, outcome
	}
	// The kept never refuses the folder to the app's box, as the person's refuse.
	r, outcome := ask("refused", box, refused)
	if outcome != "answered" || r.Option != "refuse" || r.Yes || r.Kept || r.AnsweredBy != AnsweredByOperator || r.Answerer != "" || r.Key != BoxFolderChangeKey {
		t.Fatalf("kept never did not refuse: %q %+v", outcome, r)
	}
	answers, _, _, err := restarted.AuditedAnswers()
	if err != nil {
		t.Fatal(err)
	}
	audited := false
	for _, a := range answers {
		audited = audited || a.ID == r.ID && a.Key == BoxFolderChangeKey && a.Option == "refuse"
	}
	if !audited {
		t.Fatalf("the applied refusal is not in the answer history: %+v", answers)
	}
	// A one-time answer kept nothing; an assistant's never was not the
	// person's; another app's box and another folder are asked.
	other := box
	other.Subject, other.App = "box:claude/0123456789abcdef", "Claude"
	for name, c := range map[string]struct {
		box    BoxDisplay
		folder string
	}{
		"once":      {box, once},
		"assistant": {box, delegated},
		"other app": {other, refused},
		"other dir": {box, filepath.Join(t.TempDir(), "other")},
	} {
		if r, outcome := ask(name, c.box, c.folder); outcome != "pending" || !r.Pending() {
			t.Fatalf("%s: %q %+v, want a pending question", name, outcome, r)
		}
	}
	// Forgetting the kept never asks the person again.
	if _, outcome, err := restarted.RetireApplicationAuthorized(never.ID, func() error { return nil }); err != nil || outcome != "retired" {
		t.Fatalf("forget: %q %v", outcome, err)
	}
	if r, outcome := ask("after forget", box, refused); outcome != "pending" || !r.Pending() {
		t.Fatalf("after forget: %q %+v", outcome, r)
	}
}
