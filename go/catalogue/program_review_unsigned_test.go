package catalogue

import (
	"strings"
	"testing"
)

func unsignedReviewTarget() ProgramReviewTarget {
	return ProgramReviewTarget{Program: `C:\Users\person\OAComfy\launch-helper.exe`, Revision: "revision", FileKey: "native-file",
		Image: strings.Repeat("a", 64), Spec: strings.Repeat("b", 64), Cause: ProgramReviewUnsignedChanged, Supported: true, Title: "ComfyUI"}
}

// The review of a changed unsigned program asks whether the app may keep its
// permissions, offers Allow and Don't allow, and shows the folder and the
// sentence about the unverifiable signature in the details.
func TestUnsignedProgramReviewWordsAndOptions(t *testing.T) {
	slots, err := ProgramReviewSlots(ProgramReviewFacts{Targets: []ProgramReviewTarget{unsignedReviewTarget()}})
	if err != nil {
		t.Fatal(err)
	}
	title, instruction, details, err := ProgramReviewPresentation(slots)
	if err != nil || title != "ComfyUI was changed. Let it keep its permissions?" || instruction != "" ||
		details != `Folder: C:\Users\person\OAComfy`+"\nOpenAbstractions cannot check who made the new version" {
		t.Fatalf("%q %q %q %v", title, instruction, details, err)
	}
	if options := ProgramReviewOptions(slots); len(options) != 2 || options[0] != "keep" || options[1] != "not_now" {
		t.Fatal(options)
	}
	if name, ok := ProgramReviewUnsigned(slots); !ok || name != "ComfyUI" {
		t.Fatal(name, ok)
	}
	if strings.Contains(title+instruction, strings.Repeat("a", 64)) {
		t.Fatal("the review's visible words show the image hash")
	}
}

// An unsigned review is one supported program with a title. Any titled
// review names a supported program, and untitled shipped reviews keep their
// encoding.
func TestUnsignedProgramReviewFactsAreBounded(t *testing.T) {
	shipped := ProgramReviewTarget{Program: `C:\fixture\provider.exe`, Revision: "revision", FileKey: "fixture-native-file", Image: strings.Repeat("a", 64), Spec: strings.Repeat("b", 64), Cause: "shipped:hash-mismatch", Supported: true}
	for name, targets := range map[string][]ProgramReviewTarget{
		"no title":                     {func() ProgramReviewTarget { v := unsignedReviewTarget(); v.Title = ""; return v }()},
		"unsupported":                  {func() ProgramReviewTarget { v := unsignedReviewTarget(); v.Supported = false; return v }()},
		"title on unsupported shipped": {func() ProgramReviewTarget { v := shipped; v.Supported = false; v.Title = "Provider"; return v }()},
		"grouped":                      {shipped, func() ProgramReviewTarget { v := unsignedReviewTarget(); v.Program = `C:\z.exe`; return v }()},
	} {
		if _, err := ProgramReviewSlots(ProgramReviewFacts{Targets: targets}); err == nil {
			t.Fatal(name, "accepted")
		}
	}
	slots, err := ProgramReviewSlots(ProgramReviewFacts{Targets: []ProgramReviewTarget{shipped}})
	if err != nil || strings.Contains(slots["target_01"], "title") {
		t.Fatal("a shipped review changed its encoding", slots, err)
	}
	if _, ok := ProgramReviewUnsigned(slots); ok {
		t.Fatal("a shipped review read as unsigned")
	}
	if title, _, _, _ := ProgramReviewPresentation(slots); title != "Use these changed programs?" {
		t.Fatal(title)
	}
}

// The same maker's script runner swapped in is named by its product, never
// as someone else; the slot needs the maker and excludes another signer.
func TestSameMakerScriptRunnerSentence(t *testing.T) {
	facts := ProgramReviewFacts{Targets: []ProgramReviewTarget{unsignedReviewTarget()}, MadeBy: "Example Ltd", NewProduct: "Example Shell"}
	slots, err := ProgramReviewSlots(facts)
	if err != nil {
		t.Fatal(err)
	}
	_, _, details, err := ProgramReviewPresentation(slots)
	if err != nil || details != `Folder: C:\Users\person\OAComfy`+"\nComfyUI was replaced by Example Ltd's Example Shell, a program that can run other scripts." {
		t.Fatalf("%q %v", details, err)
	}
	for _, bad := range []ProgramReviewFacts{
		{Targets: facts.Targets, NewProduct: "Example Shell"},
		{Targets: facts.Targets, MadeBy: "Example Ltd", NowSignedBy: "Other Inc", NewProduct: "Example Shell"},
	} {
		if _, err := ProgramReviewSlots(bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}
