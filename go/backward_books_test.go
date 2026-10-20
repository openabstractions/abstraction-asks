package asks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/openabstractions/abstraction-asks/go/catalogue"
	"github.com/openabstractions/abstraction-identity/listen"
	rights "github.com/openabstractions/abstraction-rights/go"
)

var backwardSlot = regexp.MustCompile(`\{([a-z]+)\}`)

// backwardBook is what one Book the current writer wrote carries: its
// question keys, the slots of each, and the record fields.
type backwardBook struct {
	Keys   []string            `json:"keys"`
	Slots  map[string][]string `json:"slots"`
	Fields []string            `json:"fields"`
}

// acceptedReaders is testdata/published/accepted.json: per published
// version, the Book file and profile it reads and what its real reader
// accepted of the Books the current writer writes.
type acceptedReaders struct {
	Versions map[string]struct {
		Commit  string              `json:"commit"`
		File    string              `json:"file"`
		Profile string              `json:"profile"`
		Keys    []string            `json:"keys"`
		Slots   map[string][]string `json:"slots"`
		Fields  []string            `json:"fields"`
		Refused map[string]string   `json:"refused"`
	} `json:"versions"`
}

// writeBackwardBooks writes, with the current writer, one Book for every
// catalogue key holding that key pending and answered, with its full slots,
// publisher evidence and the answer audit, and one Book of first-use
// permission records carrying the asker's image.
func writeBackwardBooks(t *testing.T) (map[string][]byte, map[string]backwardBook) {
	t.Helper()
	program := func(name string) string { return `C:\oa-test\` + strings.ReplaceAll(name, ".", "-") + `\app.exe` }
	publisher := Publisher{Subject: "CN=Fixture Publisher", Trusted: true, Description: "Fixture app", OriginalName: "app.exe"}
	books, shapes := map[string][]byte{}, map[string]backwardBook{}
	save := func(b *Book, name string) {
		raw, err := os.ReadFile(b.path)
		if err != nil {
			t.Fatal(err)
		}
		var f struct {
			Asks []map[string]json.RawMessage `json:"asks"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		shape := backwardBook{Slots: map[string][]string{}}
		for _, record := range f.Asks {
			var key string
			_ = json.Unmarshal(record["key"], &key)
			if !slices.Contains(shape.Keys, key) {
				shape.Keys = append(shape.Keys, key)
			}
			for field := range record {
				if !slices.Contains(shape.Fields, field) {
					shape.Fields = append(shape.Fields, field)
				}
			}
			var content struct {
				Slots map[string]string `json:"slots"`
			}
			_ = json.Unmarshal(record["content"], &content)
			for slot := range content.Slots {
				if !slices.Contains(shape.Slots[key], slot) {
					shape.Slots[key] = append(shape.Slots[key], slot)
				}
			}
		}
		sort.Strings(shape.Keys)
		sort.Strings(shape.Fields)
		for _, s := range shape.Slots {
			sort.Strings(s)
		}
		books[name] = []byte(strings.ReplaceAll(string(raw), b.owner, "FIXTURE-ACCOUNT"))
		shapes[name] = shape
	}
	for _, q := range catalogue.Questions {
		b, _ := ordinaryBook(t)
		slots := map[string]string{}
		for _, m := range backwardSlot.FindAllStringSubmatch(q.Text, -1) {
			if m[1] != "asker" {
				slots[m[1]] = "x" + m[1]
			}
		}
		if _, ok := slots["title"]; ok {
			slots["title"] = "Fixture app"
		}
		admitted := 0
		for i, state := range []string{"pending", "answered"} {
			s := maps2(slots)
			if q.About != "" {
				s[q.About] = program(q.Key + "-" + state)
			}
			switch q.Key {
			case ProgramReviewKey:
				s, _ = ProgramReviewSlots(ProgramReviewFacts{Targets: []ProgramReviewTarget{{Program: program("review-" + state), Revision: "revision", Image: strings.Repeat("a", 64), FileKey: "native-file", Spec: strings.Repeat("b", 64), Cause: "shipped:unrecorded", Supported: true}}})
			case SetupModelsKey:
				f := setupTestFacts()
				f.Occurrence = strings.Repeat(string(rune('a'+i)), 48)
				s, _ = SetupFactSlots(f)
			}
			r, _, err := b.AskApplicationFrom("runtime", "runtime", "backward-"+state, q.Key, s, listen.Seen{}, publisher)
			if err != nil || r.ID == "" {
				continue
			}
			admitted++
			if state == "answered" && len(r.Options) > 0 {
				if _, _, err := b.AnswerApplication(r.ID, r.Options[0]); err != nil {
					t.Fatalf("%s: answer %s: %v", q.Key, r.Options[0], err)
				}
			}
		}
		if admitted > 0 {
			save(b, "key-"+q.Key)
		}
	}
	b, _ := ordinaryBook(t)
	for i, option := range []string{"pending", "allow", "refuse"} {
		p, err := NewPermissionRequest(PermissionTarget{Account: b.owner, Program: program("permission-" + option), Action: "abstraction.model/lookup", Resource: "model:fixture"})
		if err != nil {
			t.Fatal(err)
		}
		image := &rights.AskerImage{Account: b.owner, Program: program("permission-" + option), Digest: strings.Repeat("c", 64), Size: 10, At: time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC).Format(rights.StampFormat)}
		withImage := publisher
		withImage.Image = image
		r, _, err := b.AskPermissionFrom("runtime", "runtime", "permission-"+option, p, listen.Seen{}, withImage)
		if err != nil || r.ID == "" {
			t.Fatalf("permission %s: %v", option, err)
		}
		if i > 0 {
			if _, _, err := b.AnswerApplication(r.ID, option); err != nil {
				t.Fatalf("permission %s: %v", option, err)
			}
		}
	}
	save(b, "permissions")
	if !slices.Contains(shapes["permissions"].Fields, "asker_image") {
		t.Fatalf("the first-use Book carries no asker_image: %v", shapes["permissions"].Fields)
	}
	return books, shapes
}

func maps2(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Every key, slot and record field the current writer emits is read by the
// real reader of every published version, unless the Book's file name and
// profile moved away from that version's. accepted.json holds what each
// reader accepted; scripts/asks_book_readers.py keeps it true by running
// the published readers. OA_BOOK_BACKWARD_OUT saves the Books and their
// shapes for that check.
func TestEveryCatalogueKeyIsReadByThePublishedReadersOrMoved(t *testing.T) {
	books, shapes := writeBackwardBooks(t)
	if out := os.Getenv("OA_BOOK_BACKWARD_OUT"); out != "" {
		for name, raw := range books {
			if err := os.WriteFile(filepath.Join(out, name+".json"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		manifest, _ := json.MarshalIndent(shapes, "", "  ")
		if err := os.WriteFile(filepath.Join(out, "shapes.json"), manifest, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "published", "accepted.json"))
	if err != nil {
		t.Fatal(err)
	}
	var accepted acceptedReaders
	if err := json.Unmarshal(raw, &accepted); err != nil || len(accepted.Versions) == 0 {
		t.Fatalf("accepted.json: %v", err)
	}
	for version, v := range accepted.Versions {
		if v.File != BookFileName || v.Profile != ApplicationProfile {
			continue // this version's file and profile moved away from that reader's
		}
		for name, shape := range shapes {
			for _, key := range shape.Keys {
				if !slices.Contains(v.Keys, key) {
					t.Errorf("%s: %s writes key %s, which the %s reader refuses", name, BookFileName, key, version)
				}
				for _, slot := range shape.Slots[key] {
					if !slices.Contains(v.Slots[key], slot) {
						t.Errorf("%s: key %s writes slot %s, which the %s reader refuses", name, key, slot, version)
					}
				}
			}
			for _, field := range shape.Fields {
				if !slices.Contains(v.Fields, field) {
					t.Errorf("%s: field %s, which the %s reader refuses", name, field, version)
				}
			}
		}
	}
}
