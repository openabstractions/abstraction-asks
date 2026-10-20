package catalogue

import (
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"
)

// BoxFolderChangeKey is the question a box asks when it needs one more
// folder, or OA's own launcher asks for its box: its slots are the box's
// subject, box:<app>/<workspace id>, which the service fills in for a box
// asking for itself, and the folder's absolute path (box admission ruling of
// 2026-11-23, §4). Only the person answers it (ASK-B1).
const BoxFolderChangeKey = "box.folder.change"

// The slots a runtime pins on a question about a box when it admits it. Each
// name carries a dot, which no catalogue placeholder has, and Ask refuses
// every slot a question does not declare (ASK-A2).
const (
	boxSubjectSlot   = "box.subject"
	boxAppSlot       = "box.app"
	boxFolderSlot    = "box.folder"
	boxWorkspaceSlot = "box.workspace"
)

// maxBoxApp bounds a box's app title in runes, as a registered title is
// shortened for a notice.
const maxBoxApp = 80

// BoxDisplay is how a person reads a box, which the runtime resolves from the
// box's record under its box root when it admits a question about the box and
// pins in the occurrence's retained slots (ASK-B1). Nothing the box sends
// names it.
type BoxDisplay struct {
	// Subject is the box, box:<app>/<workspace id>.
	Subject string
	// App is the app's person-facing title: its registered or catalogue
	// title, else its name.
	App string
	// Folder is the workspace's name: the last element of its path, with its
	// parent when another box of the app has a workspace of that name. Empty
	// when the box's record could not be read.
	Folder string
	// Workspace is the workspace's full path, empty with Folder.
	Workspace string
}

// Name is the box as every surface shows it: "OpenCode in site", or the app
// alone when its record could not be read.
func (d BoxDisplay) Name() string {
	if d.Folder == "" {
		return d.App
	}
	return d.App + " in " + d.Folder
}

// Working is the popup's one body sentence, "OpenCode is working in site.",
// and empty when the box's folder is unknown.
func (d BoxDisplay) Working() string {
	if d.Folder == "" {
		return ""
	}
	return d.App + " is working in " + d.Folder + "."
}

// FirstUseScope is where a first-use answer about the box applies: every box
// of its app (RIGHTS-B1).
func (d BoxDisplay) FirstUseScope() string {
	return "Applies to " + d.App + " in every folder it works in."
}

// FolderScope is where a folder answer applies: this box alone, until the
// person removes it (sandboxing ruling O4). The workspace is named by its
// parent and its own name.
func (d BoxDisplay) FolderScope() string {
	where := d.Folder
	if d.Workspace != "" {
		where = filepath.Base(d.Workspace)
		if parent := filepath.Base(filepath.Dir(d.Workspace)); parent != "" && filepath.Dir(d.Workspace) != filepath.Dir(filepath.Dir(d.Workspace)) {
			where = parent + string(filepath.Separator) + where
		}
	}
	if where == "" {
		return "Applies to " + d.App + " in this folder until you remove it."
	}
	return "Applies to " + d.App + " in " + where + " until you remove it."
}

// AppSubject is box:<app>, the subject of every box of the display's app.
func (d BoxDisplay) AppSubject() string {
	app, _, _ := strings.Cut(strings.TrimPrefix(d.Subject, "box:"), "/")
	return "box:" + app
}

// Slots are the display's pinned slots. A workspace longer than a slot holds
// is left out with its folder name, and the box then reads as its app alone.
func (d BoxDisplay) Slots() map[string]string {
	out := map[string]string{boxSubjectSlot: d.Subject, boxAppSlot: d.App}
	if d.Folder != "" && validQuestionSlot(d.Folder) && validQuestionSlot(d.Workspace) {
		out[boxFolderSlot], out[boxWorkspaceSlot] = d.Folder, d.Workspace
	}
	return out
}

// SplitBoxDisplay separates the pinned box display from an occurrence's
// slots. pinned reports whether any pinned slot is present, and ok whether
// they form one display: a box subject that names one box, an app title, and
// a folder name and workspace path together or neither. rest holds the other
// slots.
func SplitBoxDisplay(slots map[string]string) (d BoxDisplay, rest map[string]string, pinned, ok bool) {
	rest = map[string]string{}
	for name, value := range slots {
		switch name {
		case boxSubjectSlot:
			d.Subject, pinned = value, true
		case boxAppSlot:
			d.App, pinned = value, true
		case boxFolderSlot:
			d.Folder, pinned = value, true
		case boxWorkspaceSlot:
			d.Workspace, pinned = value, true
		default:
			rest[name] = value
		}
	}
	if !pinned {
		return BoxDisplay{}, rest, false, false
	}
	app, workspace, found := strings.Cut(strings.TrimPrefix(d.Subject, "box:"), "/")
	ok = strings.HasPrefix(d.Subject, "box:") && found && app != "" && workspace != "" && validQuestionSlot(d.Subject) &&
		d.App != "" && utf8.RuneCountInString(d.App) <= maxBoxApp && validQuestionSlot(d.App) &&
		(d.Folder == "") == (d.Workspace == "") && validQuestionSlot(d.Folder) && validQuestionSlot(d.Workspace) &&
		(d.Workspace == "" || filepath.IsAbs(d.Workspace))
	return d, rest, true, ok
}

// BoxDisplayOf reads the pinned box display of an occurrence's slots. ok is
// false when none is pinned or the pinned slots do not form one.
func BoxDisplayOf(slots map[string]string) (BoxDisplay, bool) {
	d, _, pinned, ok := SplitBoxDisplay(slots)
	return d, pinned && ok
}

// AboutBox reports whether the catalogue question key names a box in its
// "box" slot: a question that gives a box something. Only the person
// answers it (ASK-B1, ASK-R6).
func AboutBox(key string) bool {
	q, ok := Find(key)
	if !ok {
		return false
	}
	if q.About == "box" {
		return true
	}
	for _, m := range slotRE.FindAllStringSubmatch(q.Text, -1) {
		if m[1] == "box" {
			return true
		}
	}
	return false
}

// userHome is the person's home folder as the operating system records it,
// which a folder question names its folder relative to. Windows answers the
// process token's profile folder; other platforms answer the account database
// entry for the real user ID. Neither reads the environment. The catalogue is
// a pure owner (ASK-O14) that facade clients import, so it reads the record
// with the standard library and leaves the storage layout to providers.
var userHome = func() (string, error) {
	var u *user.User
	var err error
	if runtime.GOOS == "windows" {
		u, err = user.Current()
	} else {
		u, err = user.LookupId(strconv.Itoa(os.Getuid()))
	}
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

// homeRelative is folder relative to the person's home where it lies in it
// (Documents\notes), else the whole path.
func homeRelative(folder string) string {
	home, err := userHome()
	if err != nil || home == "" {
		return folder
	}
	rel, err := filepath.Rel(filepath.Clean(home), filepath.Clean(folder))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return folder
	}
	return rel
}
