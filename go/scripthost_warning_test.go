package asks

import (
	"runtime"
	"testing"
)

// Ruling 40 (2026-11-24): the script-host warning names the host as the
// person knows it, from the trusted signed name first, and only a script
// host gets one.
func TestScriptHostWarningNamesTheHost(t *testing.T) {
	question, sentence, ok := ScriptHostWarning(`C:\Python312\python.exe`, Publisher{Subject: "Python Software Foundation", Trusted: true, Description: "Python", OriginalName: "python.exe"})
	if !ok || question != "Allow any script that runs Python to use your models?" || sentence != "This covers every Python script, including ones you run later." {
		t.Fatalf("python.exe: %q %q %t", question, sentence, ok)
	}
	// The trusted original name names a renamed copy; the description
	// ("The curl executable") is not the name.
	question, sentence, ok = ScriptHostWarning(`C:\tools\fetch.exe`, Publisher{Subject: "Microsoft Windows", Trusted: true, Description: "The curl executable", OriginalName: "curl.exe"})
	if !ok || question != "Allow any script that runs curl to use your models?" || sentence != "This covers every curl script, including ones you run later." {
		t.Fatalf("renamed curl.exe: %q %q %t", question, sentence, ok)
	}
	for program, want := range map[string]string{
		"/usr/bin/python3.12": "Python", "/usr/bin/wget": "wget", `C:\nodejs\node.exe`: "Node.js",
		`C:\Program Files\PowerShell\7\pwsh.exe`: "PowerShell", "/usr/bin/gawk": "gawk",
		"msix:PythonSoftwareFoundation.Python.3.12_qbz5n2kfra8p0": "Python",
	} {
		if got := scriptHostName(program, Publisher{}); got != want {
			t.Errorf("scriptHostName(%q) = %q, want %q", program, got, want)
		}
	}
	if q, s, ok := ScriptHostWarning(`C:\Program Files\Editor\editor.exe`, Publisher{Subject: "Editor Inc", Trusted: true, OriginalName: "editor.exe"}); ok || q != "" || s != "" {
		t.Fatalf("an ordinary signed program got a warning: %q %q", q, s)
	}
}

// Ruling 40: a first-use question that lets a script host complete on a
// model server is the person's alone; the same host's other questions, and an
// ordinary program's complete question, keep their tier.
func TestScriptHostModelQuestionIsPersonOnly(t *testing.T) {
	record := func(program, action string, publisher Publisher) Record {
		p, err := NewPermissionRequest(PermissionTarget{Account: "S-1-5-21-1", Program: program, Action: action, Resource: "host:ollama"})
		if err != nil {
			t.Fatal(err)
		}
		return Record{Key: FirstUseKey, Permission: &p, Publisher: publisher.Subject, PublisherTrusted: publisher.Trusted,
			ProgramDescription: publisher.Description, ProgramOriginalName: publisher.OriginalName}
	}
	curl := Publisher{Subject: "Microsoft Windows", Trusted: true, Description: "The curl executable", OriginalName: "curl.exe"}
	// A permission target names a program by this platform's absolute path.
	python, curlPath, fetch, editor := `C:\Python312\python.exe`, `C:\Windows\System32\curl.exe`, `C:\tools\fetch.exe`, `C:\Program Files\Editor\editor.exe`
	if runtime.GOOS != "windows" {
		python, curlPath, fetch, editor = "/usr/bin/python3.12", "/usr/bin/curl", "/usr/local/bin/fetch", "/opt/editor/editor"
	}
	for name, c := range map[string]struct {
		r    Record
		want bool
	}{
		"python":        {record(python, completeAction, Publisher{}), true},
		"curl":          {record(curlPath, completeAction, curl), true},
		"renamed curl":  {record(fetch, completeAction, curl), true},
		"python lookup": {record(python, "abstraction.model/lookup", Publisher{}), false},
		"signed editor": {record(editor, completeAction, Publisher{Subject: "Editor Inc", Trusted: true, OriginalName: "editor.exe"}), false},
		"no permission": {Record{Key: FirstUseKey}, false},
		// A record an older book profile kept without its permission.
		"legacy python":    {Record{Key: FirstUseKey, About: python, Text: python + " wants to " + completeAction + " on host:ollama"}, true},
		"legacy lookup":    {Record{Key: FirstUseKey, About: python, Text: python + " wants to abstraction.model/lookup on hf"}, false},
		"untrusted rename": {record(fetch, completeAction, Publisher{Subject: "x", OriginalName: "curl.exe"}), false},
	} {
		if got := scriptHostQuestion(c.r); got != c.want {
			t.Errorf("%s: scriptHostQuestion %t, want %t", name, got, c.want)
		}
		if got := PersonOnly(c.r); got != c.want {
			t.Errorf("%s: PersonOnly %t, want %t", name, got, c.want)
		}
	}
}
