package asks

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/openabstractions/abstraction-identity/listen"
)

// notifiedBook writes the notified Book a published version wrote as the
// previous file of dir, for this account, and returns its bytes.
func notifiedBook(t *testing.T, dir, version string) []byte {
	t.Helper()
	owner, err := currentAccount()
	if err != nil {
		t.Fatal(err)
	}
	raw := publishedBook(t, filepath.Join("testdata", "published", version, "notified.json"), owner)
	if err := os.WriteFile(filepath.Join(dir, PreviousBookFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func ownState(t *testing.T, b *Book) book {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	f, err := b.readApplicationRaw()
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// The update from 0.9.0 and from .4 imports a Book that holds a notifier,
// a notification, an enrollment Keep and an Allow, every record of it.
func TestUpdateImportsANotifiedBook(t *testing.T) {
	for _, version := range []string{"0.9.0", "0.9.1-preview.4"} {
		t.Run(version, func(t *testing.T) {
			dir := t.TempDir()
			old := notifiedBook(t, dir, version)
			b, err := openedBook(dir)
			if err != nil {
				t.Fatal(err)
			}
			f := ownState(t, b)
			want, got := recordIDs(t, old), []string{}
			for _, r := range f.Asks {
				got = append(got, r.ID)
			}
			if len(want) != 2 || !slices.Equal(want, got) || len(f.Notifiers) != 1 || len(f.Notifications) != 1 {
				t.Fatalf("imported records %v of %v, %d notifiers, %d notifications", got, want, len(f.Notifiers), len(f.Notifications))
			}
			if f.Imported == nil || !f.Imported.Read {
				t.Fatalf("the mark does not say the previous file was read: %+v", f.Imported)
			}
		})
	}
}

// eighteenBook leaves dir as .18 left it after a refused import: an empty
// Book whose mark records the previous file without saying whether it was
// read, and one answer given since. It returns the Book and that answer's id.
func eighteenBook(t *testing.T, dir string) (*Book, string) {
	t.Helper()
	b, err := openedBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewPermissionRequest(PermissionTarget{Account: b.owner, Program: filepath.Join(dir, "since.exe"), Action: "abstraction.model/lookup", Resource: "model:since"})
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := b.AskPermissionFrom("runtime", "runtime", "since", p, listen.Seen{}, Publisher{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.AnswerApplication(r.ID, "allow"); err != nil {
		t.Fatal(err)
	}
	old := notifiedBook(t, dir, "0.9.1-preview.4")
	mark := markOf(old, true)
	mark.Epoch = "epoch-1"
	editBook(t, b, func(f *book) { f.Imported = mark })
	return b, r.ID
}

// editBook changes b's file as an earlier version of this reader wrote it.
func editBook(t *testing.T, b *Book, edit func(*book)) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.changeApplicationHeld(nil, func(f *book) error { edit(f); return nil }); err != nil {
		t.Fatal(err)
	}
}

func holds(f book, id string) bool {
	return slices.ContainsFunc(f.Asks, func(r *Record) bool { return r.ID == id })
}

// A Book .5 to .18 started empty from a refused import gets the previous
// file's records once, keeps what it holds, and never adds them again.
func TestEmptyBookGetsThePreviousAnswersOnce(t *testing.T) {
	dir := t.TempDir()
	b, since := eighteenBook(t, dir)
	old := recordIDs(t, notifiedBook(t, dir, "0.9.1-preview.4"))
	if err := follow(b, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	f := ownState(t, b)
	for _, id := range append(old, since) {
		if !holds(f, id) {
			t.Fatalf("record %s missing after the retry: %d records, mark %+v", id, len(f.Asks), f.Imported)
		}
	}
	if len(f.Notifiers) != 1 || len(f.Notifications) != 1 || f.Imported == nil || !f.Imported.Read || f.Imported.Epoch != "epoch-1" {
		t.Fatalf("notifiers %d, notifications %d, mark %+v", len(f.Notifiers), len(f.Notifications), f.Imported)
	}
	before, _ := os.ReadFile(filepath.Join(dir, BookFileName))
	if err := follow(b, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	if again := ownState(t, b); len(again.Asks) != len(f.Asks) {
		t.Fatalf("the second start changed the records: %d, then %d", len(f.Asks), len(again.Asks))
	}
	if after, _ := os.ReadFile(filepath.Join(dir, BookFileName)); !bytes.Equal(before, after) {
		t.Fatal("the second start rewrote the Book")
	}
}

// An answer this Book retired stays retired through the retry.
func TestRetryKeepsARetiredAnswerRetired(t *testing.T) {
	dir := t.TempDir()
	b, _ := eighteenBook(t, dir)
	old := recordIDs(t, notifiedBook(t, dir, "0.9.1-preview.4"))
	// The Book says the earlier read failed and holds the previous file's
	// Allow, retired because an older version ran since.
	prev, _, err := readPrevious(filepath.Join(dir, PreviousBookFileName))
	if err != nil {
		t.Fatal(err)
	}
	editBook(t, b, func(f *book) {
		for _, r := range prev.Asks {
			if r.ID == old[1] {
				f.Asks = append(f.Asks, r)
			}
		}
		f.RetiredAnswers = []string{old[1]}
		f.Imported.Unread = true
	})
	if err := follow(b, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	f := ownState(t, b)
	if !holds(f, old[0]) || holds(f, old[1]) {
		t.Fatalf("after the retry: %s held %v, retired %s held %v", old[0], holds(f, old[0]), old[1], holds(f, old[1]))
	}
}

// After a factory reset removes the Book family, nothing of it comes back.
func TestRetryAfterResetBringsNothingBack(t *testing.T) {
	dir := t.TempDir()
	eighteenBook(t, dir)
	files, _ := BookFiles(dir)
	for _, name := range files {
		os.Remove(name)
	}
	b, err := openedBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	if f := ownState(t, b); len(f.Asks) != 0 || len(f.Notifiers) != 0 {
		t.Fatalf("a reset Book holds %d records, %d notifiers", len(f.Asks), len(f.Notifiers))
	}
}

// With a changed rights epoch the Book of the earlier state is kept aside
// and the previous file, unchanged since it was recorded, adds nothing.
func TestRetryFollowsAChangedRightsEpoch(t *testing.T) {
	dir := t.TempDir()
	b, since := eighteenBook(t, dir)
	if err := follow(b, "epoch-2", nil); err != nil {
		t.Fatal(err)
	}
	f := ownState(t, b)
	if len(f.Asks) != 0 || holds(f, since) || f.Imported == nil || !f.Imported.Read {
		t.Fatalf("after the epoch change: %d records, mark %+v", len(f.Asks), f.Imported)
	}
	if err := follow(b, "epoch-2", nil); err != nil {
		t.Fatal(err)
	}
	if f := ownState(t, b); len(f.Asks) != 0 {
		t.Fatalf("a later start added %d records", len(f.Asks))
	}
}

// Every field of book has a rule for the retry; a new field fails here
// until the merge names it.
func TestRetryNamesEveryBookField(t *testing.T) {
	fields := reflect.TypeOf(book{})
	for i := 0; i < fields.NumField(); i++ {
		if previousMergeRule[fields.Field(i).Name] == "" {
			t.Errorf("the retry has no rule for book.%s", fields.Field(i).Name)
		}
	}
	if len(previousMergeRule) != fields.NumField() {
		t.Errorf("the retry names %d fields, book has %d", len(previousMergeRule), fields.NumField())
	}
}

// A record of the previous file this reader cannot use is carried byte for
// byte by the retry, as by an import.
func TestRetryCarriesSetAsideRecords(t *testing.T) {
	dir := t.TempDir()
	b, _ := eighteenBook(t, dir)
	path := filepath.Join(dir, PreviousBookFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	unreadable := `{"id":"0123456789abcdef0123456789abcdef","key":"later.kind","later":true}`
	raw = bytes.Replace(raw, []byte(`{"asks":[`), []byte(`{"asks":[`+unreadable+`,`), 1)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	mark := markOf(raw, true)
	mark.Epoch = "epoch-1"
	editBook(t, b, func(f *book) { f.Imported = mark })
	if err := follow(b, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(dir, BookFileName))
	if err != nil || !bytes.Contains(after, []byte(unreadable)) {
		t.Fatalf("the set-aside record was not carried: %v", err)
	}
}
