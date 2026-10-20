package asks

import (
	"path/filepath"
	"reflect"
	"testing"

	rwire "github.com/openabstractions/abstraction-rights/go/abstraction/rights/api"
)

// TestCloneTypedPermissionIsDeepAndEqual: the generated-codec copy equals
// the original, shares no slice or pointer with it, and a value the codec
// refuses is an error.
func TestCloneTypedPermissionIsDeepAndEqual(t *testing.T) {
	b, err := LoadApplicationBook(filepath.Join(t.TempDir(), "book.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := typedFixture(b, false, true)
	clone, err := CloneTypedPermission(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(clone, p) {
		t.Fatalf("clone differs:\n%+v\n%+v", clone, p)
	}
	clone.Effect.Selections[0].Permission.Action = "changed"
	clone.Effect.Selections[0].Selector.Target[0] = 'X'
	clone.Effect.Bundle.Selections[0].Permission.Action = "changed"
	clone.Display.Selections[0].Operation = "changed"
	if p.Effect.Selections[0].Permission.Action == "changed" || p.Effect.Selections[0].Selector.Target[0] == 'X' ||
		p.Effect.Bundle.Selections[0].Permission.Action == "changed" || p.Display.Selections[0].Operation == "changed" {
		t.Fatal("the clone shares memory with the original")
	}
	broken := p
	broken.Effect.Selections = []rwire.PermissionSelection{{Selector: rwire.ResourceSelector{Kind: rwire.ResourceSelectorKind(99)}}}
	if _, err := CloneTypedPermission(broken); err == nil {
		t.Fatal("a value the codec refuses was cloned")
	}
}
