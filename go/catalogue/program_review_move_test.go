package catalogue

import (
	"strings"
	"testing"
)

func moveReviewTarget() ProgramReviewTarget {
	return ProgramReviewTarget{Program: `D:\Apps\ComfyUI\oa-comfyui-connector.exe`, Revision: "revision", FileKey: "native-file",
		Spec: strings.Repeat("b", 64), Cause: programReviewMovePending, Supported: true, Title: "ComfyUI"}
}

// A move review names the app by its kept title and the folder of the copy
// that asked, offers Keep and Not now, and carries no image pin for a signed
// copy (ruling 2026-11-28 adopters-declared-only, amendment A).
func TestMoveProgramReviewWordsAndBounds(t *testing.T) {
	slots, err := ProgramReviewSlots(ProgramReviewFacts{Targets: []ProgramReviewTarget{moveReviewTarget()}})
	if err != nil {
		t.Fatal(err)
	}
	title, instruction, details, err := ProgramReviewPresentation(slots)
	if err != nil || title != `Use ComfyUI from D:\Apps\ComfyUI?` || instruction != "Use it only if you installed this copy yourself." ||
		details != `Program: D:\Apps\ComfyUI\oa-comfyui-connector.exe` {
		t.Fatalf("%q %q %q %v", title, instruction, details, err)
	}
	if options := ProgramReviewOptions(slots); len(options) != 2 || options[0] != "keep" || options[1] != "not_now" {
		t.Fatal(options)
	}
	if _, ok := ProgramReviewUnsigned(slots); ok {
		t.Fatal("a move review read as an unsigned change")
	}
	for name, change := range map[string]func(*ProgramReviewTarget){
		"no title":    func(v *ProgramReviewTarget) { v.Title = "" },
		"unsupported": func(v *ProgramReviewTarget) { v.Supported = false },
		"bad image":   func(v *ProgramReviewTarget) { v.Image = "pin" },
		"no spec":     func(v *ProgramReviewTarget) { v.Spec = "" },
	} {
		target := moveReviewTarget()
		change(&target)
		if _, err := ProgramReviewSlots(ProgramReviewFacts{Targets: []ProgramReviewTarget{target}}); err == nil {
			t.Error(name, "accepted")
		}
	}
	other := moveReviewTarget()
	other.Program = `D:\Z\z.exe`
	if _, err := ProgramReviewSlots(ProgramReviewFacts{Targets: []ProgramReviewTarget{moveReviewTarget(), other}}); err == nil {
		t.Error("a grouped move review accepted")
	}
}
