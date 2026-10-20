package asks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every waiting record a published version left is answered with each of
// its options, retired and expired by today's code, each from a fresh copy
// of its Book, through the operator's answer path that writes the audit.
func TestPublishedBooksAnswerEveryWaitingRecord(t *testing.T) {
	books, err := filepath.Glob(filepath.Join("testdata", "published", "*", "*.json"))
	if err != nil || len(books) < 30 {
		t.Fatalf("published Books: %d %v", len(books), err)
	}
	open := func(t *testing.T, path string) (*Book, *time.Time) {
		t.Helper()
		b, clock := ordinaryBook(t)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(b.path, []byte(strings.ReplaceAll(string(raw), "FIXTURE-ACCOUNT", b.owner)), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadApplicationBook(b.path)
		if err != nil {
			t.Fatal(err)
		}
		loaded.now = b.now
		return loaded, clock
	}
	answered := 0
	for _, path := range books {
		name := filepath.Base(filepath.Dir(path)) + "/" + filepath.Base(path)
		first, _ := open(t, path)
		history, _, err := first.ApplicationHistory()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, record := range history {
			if !record.Pending() {
				continue
			}
			for _, option := range record.Options {
				t.Run(name+"/"+record.Key+"/"+option, func(t *testing.T) {
					b, _ := open(t, path)
					got, outcome, err := b.AnswerApplication(record.ID, option)
					if err != nil || got.Option != option {
						t.Fatalf("answer %s: %+v %s %v", option, got, outcome, err)
					}
					if again, found, err := b.ApplicationRecord(record.ID); err != nil || !found || again.Option != option {
						t.Fatalf("the answer does not read back: %+v %v %v", again, found, err)
					}
					answered++
				})
			}
			t.Run(name+"/"+record.Key+"/retired", func(t *testing.T) {
				b, _ := open(t, path)
				if _, outcome, err := b.RetirePendingApplicationAuthorized(record.ID, func() error { return nil }); err != nil {
					t.Fatalf("retire: %s %v", outcome, err)
				}
			})
			t.Run(name+"/"+record.Key+"/expired", func(t *testing.T) {
				b, clock := open(t, path)
				*clock = clock.Add(400 * 24 * time.Hour)
				if err := b.ExpireDue(); err != nil {
					t.Fatalf("expire: %v", err)
				}
				if _, _, err := b.ApplicationHistory(); err != nil {
					t.Fatalf("the Book after expiry: %v", err)
				}
			})
		}
	}
	if answered == 0 {
		t.Fatal("no waiting record was answered")
	}
}
