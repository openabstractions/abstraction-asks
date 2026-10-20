package catalogue

import (
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuestionPopupChoices(t *testing.T) {
	for _, test := range []struct {
		key                  string
		labels               map[string]string
		defaultOption, close string
	}{
		{"content.replace", map[string]string{"once": "Allow"}, "", "Not now"},
		{"download.reach", map[string]string{"allow": "Allow", "refuse": "Not now"}, "refuse", ""},
		{BoxFolderChangeKey, map[string]string{"allow": "Allow", "refuse": "Don't allow"}, "refuse", ""},
	} {
		t.Run(test.key, func(t *testing.T) {
			got, ok := QuestionPopupChoices(test.key)
			if !ok || !maps.Equal(got.Labels, test.labels) || got.DefaultOption != test.defaultOption || got.CloseLabel != test.close {
				t.Fatalf("popup choice policy = %+v, found %v", got, ok)
			}
			question, found := Find(test.key)
			if !found {
				t.Fatal("popup policy has no catalogue question")
			}
			for option := range got.Labels {
				if _, found := question.Option(option); !found {
					t.Fatalf("popup policy names an unrecorded option %q", option)
				}
			}
		})
	}
	if _, ok := QuestionPopupChoices("rights.register"); ok {
		t.Fatal("ordinary catalogue questions must retain the presenter's fallback")
	}
}

// Each popup reads as one question naming the app and the action; codes,
// expiry, paths and replacements stay behind Show details (architect popup
// ruling 2026-11-10, rows 7 and 24 to 26; ruling 2026-11-22,
// popup-style-and-asks).
func TestQuestionPresentationHeadingsKeepValuesInDetails(t *testing.T) {
	request := map[string]string{"code": "c0ffee/1234", "until": "2026-11-10T12:00:00Z"}
	with := func(extra map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range request {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	for _, c := range []struct {
		key, heading, body string
		slots              map[string]string
		details            []string
	}{
		{SystemSecurityLogKey, "Allow OpenCode to read one page of the Windows Security log?", "Windows asks for administrator approval next.",
			with(nil), []string{"Request: c0ffee/1234", "Expires: 2026-11-10T12:00:00Z"}},
		{"content.replace", "Allow OpenCode to replace the saved note once?", "",
			with(map[string]string{"target": "the saved note", "replacement": "the new note"}), []string{"Replacement: the new note", "Request: c0ffee/1234"}},
		{"download.reach", "Allow OpenCode to download from example.com?", "", map[string]string{"host": "example.com"}, nil},
		{"rights.register", "Allow OpenCode to use these permissions?", "", map[string]string{"rights": "abstraction.jobs/submit"}, []string{"Permissions: abstraction.jobs/submit"}},
		{ApplicationCommandOnceKey, "Allow OpenCode to open ComfyUI this once?", "",
			with(map[string]string{"operation": "Open ComfyUI", "operationmore": "", "program": `C:\oc\opencode.exe`, "command": "open"}), []string{`Program: C:\oc\opencode.exe`, "Command: open"}},
	} {
		view, ok := QuestionPresentation(c.key, "OpenCode", c.slots)
		if !ok || view.Heading != c.heading || view.Body != c.body {
			t.Fatalf("%s: %+v %v", c.key, view, ok)
		}
		for _, want := range c.details {
			if !strings.Contains(view.Details, want) {
				t.Fatalf("%s details lack %q: %q", c.key, want, view.Details)
			}
		}
		for _, slot := range []string{"code", "until", "folder", "program", "replacement"} {
			if value := c.slots[slot]; value != "" && strings.Contains(view.Heading+view.Body, value) {
				t.Fatalf("%s shows its %s outside its details", c.key, slot)
			}
		}
	}
	if _, ok := QuestionPresentation(FirstUseKey, "OpenCode", map[string]string{"program": "x"}); ok {
		t.Fatal("a question without popup words was worded")
	}
	if _, ok := QuestionPresentation(SystemSecurityLogKey, "OpenCode", map[string]string{"code": "x"}); ok {
		t.Fatal("a question missing a slot was worded")
	}
	if got := folderName(`C:\`); got != `C:\` {
		t.Fatal(got)
	}
}

// The box folder popup asks one question naming the app and the folder as
// the person's home names it, keeps the working sentence as its body, and
// answers with Allow and Don't allow (ruling 31(a) of 2026-11-24).
func TestTheBoxFolderPopupAsksAQuestionNamingTheAppAndFolder(t *testing.T) {
	home := t.TempDir()
	saved := userHome
	userHome = func() (string, error) { return home, nil }
	t.Cleanup(func() { userHome = saved })
	folder := filepath.Join(home, "Projects", "site")
	display := BoxDisplay{Subject: "box:opencode/0123456789abcdef", App: "OpenCode", Folder: "site", Workspace: folder}
	slots := display.Slots()
	slots["box"], slots["folder"] = display.Subject, folder
	view, ok := QuestionPresentation(BoxFolderChangeKey, "openabstractions.exe", slots)
	if !ok {
		t.Fatal("the box folder question was not worded")
	}
	if want := "Allow OpenCode to change files in " + filepath.Join("Projects", "site") + "?"; view.Heading != want {
		t.Fatalf("heading %q, want %q", view.Heading, want)
	}
	if view.Body != "OpenCode is working in site." || !strings.Contains(view.Details, "Folder: "+folder) {
		t.Fatalf("body %q details %q", view.Body, view.Details)
	}
	policy, _ := QuestionPopupChoices(BoxFolderChangeKey)
	if policy.Labels["allow"] != "Allow" || policy.Labels["refuse"] != "Don't allow" || policy.DefaultOption != "refuse" {
		t.Fatalf("buttons %+v", policy)
	}
}

// The production home lookup answers the account's recorded profile folder:
// a folder under it is worded relative to it, and the environment's HOME and
// USERPROFILE do not move it.
func TestBoxFolderQuestionNamesFoldersUnderTheRecordedHome(t *testing.T) {
	home, err := userHome()
	if err != nil || !filepath.IsAbs(home) {
		t.Fatalf("recorded home %q: %v", home, err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	if again, err := userHome(); err != nil || again != home {
		t.Fatalf("home moved with the environment: %q (%v), want %q", again, err, home)
	}
	if got, want := homeRelative(filepath.Join(home, "Documents", "notes")), filepath.Join("Documents", "notes"); got != want {
		t.Fatalf("homeRelative = %q, want %q", got, want)
	}
}
