package asks

import (
	"path/filepath"
	"strings"

	identity "github.com/openabstractions/abstraction-identity"
	rwire "github.com/openabstractions/abstraction-rights/go/abstraction/rights/api"
)

// Identity owns the script-host evidence and its reviewed lists (identity
// ID-I1, TD83); this package keeps the prompt sentence (ASK-A8) and the
// answerer rule that consumes the evidence (ASK-R7).

// ScriptHost reports whether originalName, a program's signed
// OriginalFilename as recorded with its publisher (ASK-A6), names a program
// on either section of identity's reviewed list (identity.ScriptHostProgram).
// The comparison ignores case.
//
// Deprecated: use ScriptHostSubject, the one rule the prompt's sentence,
// level and icon read (ASK-A8). ScriptHost is removed in the asks
// application window (W2-02a; vocabulary D30).
func ScriptHost(originalName string) bool {
	return identity.ScriptHostProgram("", identity.Code{Trusted: true, OriginalName: originalName})
}

// ScriptHostSentence is the one sentence a question adds beside its trusted
// publisher when its recorded program is a shared interpreter (ASK-A8), or
// "" otherwise: the same ScriptHostSubject rule the prompt's level and icon
// read, so a program that runs foreign code without being a shared
// interpreter, such as stock OpenCode, gets none. The host is named by the
// recorded description, else its original file name, else the program's
// file name.
func ScriptHostSentence(program string, publisher Publisher) string {
	if !publisher.Trusted || !ScriptHostSubject(rwire.Subject{Program: program}, publisher) {
		return ""
	}
	host := publisher.Description
	if host == "" {
		host = publisher.OriginalName
	}
	if host == "" {
		host = filepath.Base(program)
	}
	return host + " runs scripts; its publisher covers " + host + " and the script it runs is unverified."
}

// ScriptHostName is the name a question gives a script host it names by
// its file: Bash for bash.exe, Python for python3.12.
func ScriptHostName(program string) string { return scriptHostName(program, Publisher{}) }

// ScriptHostFileName reports whether a program's file name, or its path with
// either separator, names a shared interpreter on identity's reviewed list
// on any platform (identity.SharedInterpreterFileName).
func ScriptHostFileName(program string) bool {
	return identity.SharedInterpreterFileName(program)
}

// ScriptHostPackage reports whether an MSIX package family name,
// <Name>_<PublisherId>, is a reviewed shared interpreter's
// (identity.SharedInterpreterPackage).
func ScriptHostPackage(family string) bool {
	return identity.SharedInterpreterPackage(family)
}

// ScriptHostSubject is the one script-host rule for a decision subject
// (ASK-A8, ASK-R7; rights RIGHTS-R22's default exclusion; architect ruling
// 40): identity.ScriptHostProgram for the program the subject names, an
// interpreter or a shared command-line client, with evidence, the publisher a
// receiving peer or a question recorded, as its code. Such a
// program never answers, never enrolls and receives no account-wide
// default. A program that runs foreign code without being a shared
// interpreter, such as stock OpenCode, keeps its defaults; the answerer
// rule refuses it (AnswererRule, ASK-R7).
func ScriptHostSubject(subject rwire.Subject, evidence Publisher) bool {
	return identity.ScriptHostProgram(subject.Program, evidence.code())
}

// code is the publisher evidence as identity reads it: its original file
// name counts only beside a trusted signature.
func (p Publisher) code() identity.Code {
	return identity.Code{Subject: p.Subject, Trusted: p.Trusted, Description: p.Description, OriginalName: p.OriginalName}
}

// ScriptHostWarning is the script-host warning (architect ruling 40,
// 2026-11-24): the question and the sentence that a first-use question, a
// lasting rule on the Permissions page and a key minted for the program show
// when they let a script host use the person's models. A script host is a
// program on identity's reviewed list, an interpreter or a shared
// command-line client (ScriptHostSubject): every script it runs, later ones
// included, acts as it. ok is false for any other program.
func ScriptHostWarning(program string, publisher Publisher) (question, sentence string, ok bool) {
	if !ScriptHostSubject(rwire.Subject{Program: program}, publisher) {
		return "", "", false
	}
	host := scriptHostName(program, publisher)
	return "Allow any script that runs " + host + " to use your models?",
		"This covers every " + host + " script, including ones you run later.", true
}

// scriptHostQuestion reports whether a first-use record lets a script host
// use the person's models: one of its permission's targets completes on a
// model server for a program ScriptHostSubject reads as a script host, with
// the publisher evidence the record holds (ASK-A6). Only the person answers
// it (PersonOnly), and it shows ScriptHostWarning. A first-use record kept
// without its permission, as an older book profile keeps one until its next
// edit, is read from its key, about and text, as PermissionForRecord reads it.
func scriptHostQuestion(record Record) bool {
	evidence := Publisher{Subject: record.Publisher, Trusted: record.PublisherTrusted,
		Description: record.ProgramDescription, OriginalName: record.ProgramOriginalName}
	if record.Permission == nil {
		program, action, _, ok := FirstUse(record.Key, record.About, record.Text)
		return ok && action == completeAction && ScriptHostSubject(rwire.Subject{Program: program}, evidence)
	}
	for _, target := range record.Permission.Targets {
		if target.Action == completeAction && ScriptHostSubject(rwire.Subject{Program: target.Program}, evidence) {
			return true
		}
	}
	return false
}

// completeAction is inference.ActionComplete, the permission to use a model
// server, spelled as its owner spells it.
const completeAction = "abstraction.inference/complete"

// scriptHostNames are the names the warning gives the common script hosts,
// keyed on the file-name stem identity reads (python3.12.exe reads python).
// Any other host is named by its stem.
var scriptHostNames = map[string]string{
	"python": "Python", "pythonw": "Python", "pypy": "PyPy", "node": "Node.js", "nodejs": "Node.js",
	"bun": "Bun", "deno": "Deno", "java": "Java", "javaw": "Java", "dotnet": ".NET",
	"powershell": "PowerShell", "pwsh": "PowerShell", "cmd": "Command Prompt",
	"wscript": "Windows Script Host", "cscript": "Windows Script Host", "mshta": "HTML Application host",
	"bash": "Bash", "sh": "sh", "zsh": "zsh", "fish": "fish", "git": "Git", "wsl": "WSL",
	"perl": "Perl", "ruby": "Ruby", "php": "PHP", "lua": "Lua", "julia": "Julia", "rscript": "R",
	"osascript": "AppleScript", "curl": "curl", "wget": "wget",
}

// scriptHostPackageNames name the reviewed MSIX script hosts by the prefix of
// their package name.
var scriptHostPackageNames = []struct{ prefix, name string }{
	{"PythonSoftwareFoundation.Python.", "Python"},
	{"Microsoft.PowerShell", "PowerShell"},
	{"MicrosoftCorporationII.WindowsSubsystemForLinux", "WSL"},
	{"CanonicalGroupLimited.Ubuntu", "WSL"},
	{"TheDebianProject.DebianGNULinux", "WSL"},
}

// scriptHostName is the name the script-host warning gives a host: from its
// trusted signed original file name, else its file name, by the stem
// identity reads (lower case, no ".exe" or ".dll", no trailing version), as
// scriptHostNames spells it or the stem itself.
func scriptHostName(program string, publisher Publisher) string {
	if family, ok := strings.CutPrefix(program, identity.PackagedProgramPrefix); ok {
		for _, p := range scriptHostPackageNames {
			if strings.HasPrefix(family, p.prefix) {
				return p.name
			}
		}
		name, _, _ := strings.Cut(family, "_")
		return name
	}
	source := program
	if publisher.Trusted && publisher.OriginalName != "" {
		source = publisher.OriginalName
	}
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(source, `\`, "/")))
	base = strings.TrimSuffix(strings.TrimSuffix(base, ".exe"), ".dll")
	stem := strings.TrimRight(base, "0123456789.")
	if stem == "" {
		stem = base
	}
	if name, ok := scriptHostNames[stem]; ok {
		return name
	}
	if name, ok := scriptHostNames[base]; ok {
		return name
	}
	return stem
}
