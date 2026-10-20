package asks

import (
	"os/user"
	"path/filepath"
	"testing"

	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-identity/listen"
)

// A first-use question about a box targets box:<app>, shows the box as
// "<app> in <folder>", and keeps its pinned display across a reload. A
// display for another app's box, and pinned slots on a question that names no
// box, are refused (ASK-B1, ASK-O16).
func TestAFirstUseQuestionAboutABoxPinsItsDisplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "application.json")
	b, err := LoadApplicationBook(path)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	permission, err := NewPermissionRequest(PermissionTarget{Account: owner.Uid, Program: "box:opencode", Action: "abstraction.model/lookup", Resource: "hf"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewPermissionRequest(PermissionTarget{Account: owner.Uid, Program: "box:opencode/0123456789abcdef", Action: "abstraction.model/lookup", Resource: "hf"}); err == nil {
		t.Fatal("one box became a first-use target; only its app, box:<app>, is one")
	}
	workspace := filepath.Join(t.TempDir(), "Projects", "site")
	// The folder name uses this platform's separator, as FolderScope does.
	folder := filepath.Join("Projects", "site")
	display := BoxDisplay{Subject: "box:opencode/0123456789abcdef", App: "OpenCode", Folder: folder, Workspace: workspace}
	other := display
	other.Subject = "box:claude/0123456789abcdef"
	if _, outcome, err := b.AskPermissionFromBox("runtime", "other", permission, listen.Seen{}, Publisher{}, other); err != nil || outcome != "invalid" {
		t.Fatalf("another app's box %s %v", outcome, err)
	}
	record, outcome, err := b.AskPermissionFromBox("runtime", "boxed", permission, listen.Seen{}, Publisher{}, display)
	if err != nil || outcome != "pending" || record.Asker != "OpenCode in "+folder || record.About != "box:opencode" {
		t.Fatalf("admission %+v %s %v", record, outcome, err)
	}
	reloaded, err := LoadApplicationBook(path)
	if err != nil {
		t.Fatal(err)
	}
	again, found, err := reloaded.ApplicationRecord(record.ID)
	if err != nil || !found || again.Content == nil {
		t.Fatalf("reload %+v %v %v", again, found, err)
	}
	if pinned, ok := BoxDisplayOf(again.Content.Slots); !ok || pinned != display || !PersonOnly(again) {
		t.Fatalf("pinned after reload %+v %v", pinned, ok)
	}
	if got, ok := PermissionForRecord(owner.Uid, again); !ok || got.Targets[0].Program != "box:opencode" {
		t.Fatalf("permission %+v %v", got, ok)
	}
	if ValidCatalogueContent("download.reach", "example.com", wire.CatalogueContent{Slots: map[string]string{"host": "example.com", "box.subject": display.Subject, "box.app": "OpenCode"}}) {
		t.Fatal("a question that names no box carried a pinned display")
	}
	if display.Working() != "OpenCode is working in "+folder+"." || display.FirstUseScope() != "Applies to OpenCode in every folder it works in." ||
		display.FolderScope() != "Applies to OpenCode in "+folder+" until you remove it." {
		t.Fatalf("display words %q %q %q", display.Working(), display.FirstUseScope(), display.FolderScope())
	}
	if (BoxDisplay{Subject: display.Subject, App: "OpenCode"}).Name() != "OpenCode" {
		t.Fatal("an unreadable record shows the app alone")
	}
}
