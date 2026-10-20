package asks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every Book a published version wrote, one per question key it asks, loads
// whole after the update: each record reads, and a waiting one can be retired.
func TestCorpusBooksLoadWhole(t *testing.T) {
	books, err := filepath.Glob(filepath.Join("testdata", "published", "*", "*.json"))
	if err != nil || len(books) < 30 {
		t.Fatalf("published Books: %d %v", len(books), err)
	}
	for _, path := range books {
		t.Run(filepath.Base(filepath.Dir(path))+"/"+filepath.Base(path), func(t *testing.T) {
			b, _ := ordinaryBook(t)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			raw = []byte(strings.ReplaceAll(string(raw), "FIXTURE-ACCOUNT", b.owner))
			var written struct {
				Asks []struct {
					ID string `json:"id"`
				} `json:"asks"`
			}
			if err := json.Unmarshal(raw, &written); err != nil || len(written.Asks) == 0 {
				t.Fatalf("corpus Book: %v", err)
			}
			if err := os.WriteFile(b.path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			loaded, err := LoadApplicationBook(b.path)
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			// The corpus was written on the generator's fixed clock; read it
			// on that clock, so a waiting record is still waiting.
			loaded.now = b.now
			for _, w := range written.Asks {
				record, found, err := loaded.ApplicationRecord(w.ID)
				if err != nil || !found {
					t.Fatalf("record %s: found %v, %v", w.ID, found, err)
				}
				if record.Pending() {
					if _, _, err := loaded.RetirePendingApplicationAuthorized(w.ID, func() error { return nil }); err != nil {
						t.Fatalf("retire %s (%s): %v", w.ID, record.Key, err)
					}
				}
			}
		})
	}
}
