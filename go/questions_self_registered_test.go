package asks

import "testing"

// The self-registration question renders the registering program's path as
// its About slot, and SelfRegistered reads program and title back from it.
func TestSelfRegisteredReadsProgramAndTitle(t *testing.T) {
	q, ok := Find(SelfRegisteredNoRequestsKey)
	if !ok {
		t.Fatal("no self-registration question")
	}
	program := `C:\Apps\Editor\editor.exe`
	text, err := q.Render(Ask{Key: SelfRegisteredNoRequestsKey, Slots: map[string]string{"program": program, "title": "Editor. Keep it? Pro"}})
	if err != nil {
		t.Fatal(err)
	}
	if text != "Let Editor. Keep it? Pro use OpenAbstractions? You can turn it off on the Apps page in OpenAbstractions." {
		t.Fatalf("registration wording invents its actor: %q", text)
	}
	got, title, ok := SelfRegistered(SelfRegisteredNoRequestsKey, program, text)
	if !ok || got != program || title != "Editor. Keep it? Pro" {
		t.Fatalf("SelfRegistered(%q) = %q %q %t", text, got, title, ok)
	}
	retained := "Let Editor. Keep it? Pro work with OpenAbstractions?"
	if got, title, ok := SelfRegistered(SelfRegisteredKey, program, retained); !ok || got != program || title != "Editor. Keep it? Pro" {
		t.Fatalf("retained question %q = %q %q %t", retained, got, title, ok)
	}
	historical := program + " added itself to OpenAbstractions as Historical Editor. Keep it?"
	if got, title, ok := SelfRegistered(SelfRegisteredKey, program, historical); !ok || got != program || title != "Historical Editor" {
		t.Fatal("retained historical question became unreadable")
	}
	for _, c := range []struct{ key, about, text string }{
		{FirstUseKey, program, text},
		{SelfRegisteredKey, "", text},
		{SelfRegisteredKey, program, "Let  work with OpenAbstractions?"},
		{SelfRegisteredKey, program, program + " added itself to OpenAbstractions as . Keep it?"},
		{SelfRegisteredKey, program, program + " was added to OpenAbstractions as . Keep it?"},
		{SelfRegisteredKey, `C:\Other\editor.exe`, historical},
	} {
		if _, _, ok := SelfRegistered(c.key, c.about, c.text); ok {
			t.Errorf("SelfRegistered(%q, %q, %q) read a question", c.key, c.about, c.text)
		}
	}
}
