package catalogue

import (
	"path/filepath"
	"strings"
	"testing"
)

// The self-registration question lists the manifest's requests one per
// line, the app's purposes as its own words, and offers Allow and Not now.
func TestSelfRegisteredQuestionListsTheManifestsRequests(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Editor")
	slots := map[string]string{"program": filepath.Join(folder, "editor.exe"), "title": "Editor",
		"requests": "use AI models; list available AI models", "purposes": "use AI models: to write captions"}
	a, text, err := ApplicationQuestion("editor.exe", SelfRegisteredKey, slots)
	if err != nil || a.Key != SelfRegisteredKey {
		t.Fatalf("admit: %v", err)
	}
	if program, title, ok := SelfRegistered(SelfRegisteredKey, slots["program"], text); !ok || title != "Editor" || program != slots["program"] {
		t.Fatalf("read back %q: %q %q %v", text, program, title, ok)
	}
	v, ok := QuestionPresentation(SelfRegisteredKey, "editor.exe", slots)
	if !ok || v.Heading != "Let Editor use OpenAbstractions?" {
		t.Fatalf("heading: %+v", v)
	}
	want := "Editor will be able to:\nuse AI models\nlist available AI models\n\nYou can turn it off on the Apps page in OpenAbstractions."
	if v.Body != want {
		t.Fatalf("body:\n%s\nwant:\n%s", v.Body, want)
	}
	if !strings.Contains(v.Details, "Editor will be able to:\nuse AI models: \u201cto write captions\u201d") || !strings.Contains(v.Details, "Folder: "+folder) {
		t.Fatalf("details: %q", v.Details)
	}
	choices, _ := QuestionPopupChoices(SelfRegisteredKey)
	if choices.Labels["keep"] != "Allow" || choices.Labels["not_now"] != "Not now" {
		t.Fatalf("buttons: %+v", choices)
	}
	q, _ := Find(SelfRegisteredKey)
	if names := strings.Join(q.OptionNames(), ","); names != "keep,not_now" {
		t.Fatalf("a new question offers %s", names)
	}
	if _, ok := q.Option("remove"); !ok {
		t.Fatal("an earlier release's Remove answer no longer reads")
	}
	bare := map[string]string{"program": slots["program"], "title": "Editor"}
	if _, _, err := ApplicationQuestion("editor.exe", SelfRegisteredNoRequestsKey, bare); err != nil {
		t.Fatalf("admit without requests: %v", err)
	}
	if v, ok := QuestionPresentation(SelfRegisteredNoRequestsKey, "editor.exe", bare); !ok || v.Body != "You can turn it off on the Apps page in OpenAbstractions." {
		t.Fatalf("body without requests: %+v", v)
	}
}

// An app's sentence cannot close the quotation marks around it.
func TestAnAppSentenceKeepsInsideItsQuotationMarks(t *testing.T) {
	got := SelfRegisteredLine("use AI models", `to write “captions”" and "more`)
	if got != "use AI models: \u201cto write \u2018captions\u2019' and 'more\u201d" {
		t.Fatalf("%q", got)
	}
	if got := SelfRegisteredLine("use AI models", " "); got != "use AI models" {
		t.Fatalf("a blank sentence: %q", got)
	}
}
