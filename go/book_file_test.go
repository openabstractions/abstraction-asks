package asks

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openabstractions/abstraction-identity/listen"
)

// ownBook opens this version's Book in a new folder, on a fixed clock.
func ownBook(t *testing.T) (*Book, string) {
	t.Helper()
	dir := t.TempDir()
	b, err := OpenApplicationBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	if err := follow(b, "epoch-1", nil); err != nil {
		t.Fatal(err)
	}
	return b, dir
}

func everyReceipt(string) (bool, error) { return true, nil }

// startAgain runs b's opening sequence as the next start does, at epoch,
// with receipted naming the answers whose receipt stands, and returns the
// number of answers it retired.
func startAgain(b *Book, epoch string, readErr error, receipted func(string) (bool, error)) (int, error) {
	b.mu.Lock()
	b.rightsUnknown = true
	before, _ := b.readApplicationRaw()
	b.mu.Unlock()
	if _, err := b.OpenAfterRights(func() (string, error) { return epoch, readErr }, receipted); err != nil {
		return 0, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	after, err := b.readApplicationRaw()
	return len(after.RetiredAnswers) - len(before.RetiredAnswers), err
}

// follow runs b's opening sequence at epoch with every receipt standing.
func follow(b *Book, epoch string, readErr error) error {
	_, err := startAgain(b, epoch, readErr, everyReceipt)
	return err
}

// previewBook writes the .4 corpus Book as the previous file of dir, for
// this account.
func previewBook(t *testing.T, dir string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "published", "0.9.1-preview.4", "permissions.json"))
	if err != nil {
		t.Fatal(err)
	}
	owner, err := currentAccount()
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.ReplaceAll(raw, []byte("FIXTURE-ACCOUNT"), []byte(owner))
	if err := os.WriteFile(filepath.Join(dir, PreviousBookFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func recordIDs(t *testing.T, data []byte) []string {
	t.Helper()
	var f struct {
		Asks []struct {
			ID string `json:"id"`
		} `json:"asks"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range f.Asks {
		ids = append(ids, r.ID)
	}
	return ids
}

// The first start of this version creates its own Book from the previous
// file, which stays byte for byte as the older version wrote it; a later
// start reads the new file and imports nothing again.
func TestUpdateMovesTheBookAndLeavesTheOldFile(t *testing.T) {
	dir := t.TempDir()
	old := previewBook(t, dir)
	b, err := openedBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(filepath.Join(dir, PreviousBookFileName)); err != nil || !bytes.Equal(after, old) {
		t.Fatalf("the previous file changed: %v", err)
	}
	created, err := os.ReadFile(filepath.Join(dir, BookFileName))
	if err != nil {
		t.Fatal(err)
	}
	want, got := recordIDs(t, old), recordIDs(t, created)
	if len(want) == 0 || strings.Join(want, ",") != strings.Join(got, ",") {
		t.Fatalf("the new Book holds %v, the previous %v", got, want)
	}
	var f book
	if err := json.Unmarshal(created, &f); err != nil || f.Profile != ApplicationProfile {
		t.Fatalf("the new Book's profile: %q %v", f.Profile, err)
	}
	sum := sha256.Sum256(old)
	if f.Imported == nil || f.Imported.SHA256 != hex.EncodeToString(sum[:]) || f.Imported.Size != int64(len(old)) {
		t.Fatalf("the import mark: %+v", f.Imported)
	}
	// The corpus was asked at 2026-10-05T08:00:00Z; its questions are read
	// at that time, before they expire.
	b.now = func() time.Time { return time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC) }
	for _, id := range want {
		if _, found, err := b.ApplicationRecord(id); err != nil || !found {
			t.Fatalf("record %s after the update: %v %v", id, found, err)
		}
	}
	// An older version writes its own file in between: nothing is imported again.
	if err := os.WriteFile(filepath.Join(dir, PreviousBookFileName), []byte(`{"asks":[],"profile":"asks-application@13"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenApplicationBook(dir); err != nil {
		t.Fatal(err)
	}
	if again, err := os.ReadFile(filepath.Join(dir, BookFileName)); err != nil || !bytes.Equal(again, created) {
		t.Fatalf("a later start changed the new Book: %v", err)
	}
}

// This version's own Book that does not read as a whole is kept beside
// itself and the Book starts empty; the previous file is not imported again
// and stays as it is.
func TestUnreadableBookStartsEmptyAndIsKept(t *testing.T) {
	dir := t.TempDir()
	old := previewBook(t, dir)
	damaged := []byte(`{"asks":[`)
	if err := os.WriteFile(filepath.Join(dir, BookFileName), damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := openedBook(dir)
	if err != nil {
		t.Fatalf("the start with an unreadable Book: %v", err)
	}
	for _, id := range recordIDs(t, old) {
		if _, found, err := b.ApplicationRecord(id); err != nil || found {
			t.Fatalf("record %s of the previous file came back: %v %v", id, found, err)
		}
	}
	kept, _ := filepath.Glob(filepath.Join(dir, BookFileName+".bad-*"))
	if len(kept) != 1 {
		t.Fatalf("kept copies: %v", kept)
	}
	if raw, err := os.ReadFile(kept[0]); err != nil || !bytes.Equal(raw, damaged) {
		t.Fatalf("the kept copy: %q %v", raw, err)
	}
	if after, err := os.ReadFile(filepath.Join(dir, PreviousBookFileName)); err != nil || !bytes.Equal(after, old) {
		t.Fatalf("the previous file changed: %v", err)
	}
	files, err := BookFiles(dir)
	if err != nil || !containsPath(files, kept[0]) {
		t.Fatalf("the Book family misses the kept copy: %v %v", files, err)
	}
}

// A previous file this reader cannot use gives an empty Book and is left
// exactly as it is: only this version's own file is ever renamed.
func TestUnreadablePreviousBookIsLeftAsItIs(t *testing.T) {
	dir := t.TempDir()
	damaged := []byte(`{"profile":"asks-application@99","asks":[]}`)
	previous := filepath.Join(dir, PreviousBookFileName)
	if err := os.WriteFile(previous, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenApplicationBook(dir); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(previous); err != nil || !bytes.Equal(after, damaged) {
		t.Fatalf("the previous file changed: %v", err)
	}
	if kept, _ := filepath.Glob(previous + ".*"); len(kept) != 0 {
		t.Fatalf("the previous file was renamed: %v", kept)
	}
}

func containsPath(files []string, path string) bool {
	for _, f := range files {
		if f == path {
			return true
		}
	}
	return false
}

// The previous version's file is never trimmed: at its limit a question is
// refused, and the file stays byte for byte.
func TestPreviousBookStaysWhenTheLimitIsReached(t *testing.T) {
	b, _ := ordinaryBook(t)
	askReach(t, b, "req-1", "example.com")
	data, err := os.ReadFile(b.path)
	if err != nil {
		t.Fatal(err)
	}
	var aside []string
	for i := 0; len(aside)+1 < MaxApplicationAdmissions; i++ {
		aside = append(aside, fmt.Sprintf(`{"id":"%032x","key":"a.later.version","asked":"2026-10-05T08:00:00Z","asker":"runtime"}`, i))
	}
	data = spliceList(t, data, "asks", strings.Join(aside, ","))
	if err := os.WriteFile(b.path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadApplicationBook(b.path)
	if err != nil {
		t.Fatal(err)
	}
	loaded.now = b.now
	if _, _, err := loaded.AskApplication("app-scope", "test app", "req-2", "download.reach", map[string]string{"host": "other.example"}, listen.Seen{}); err == nil {
		t.Fatal("a full file of another version took a question")
	}
	if after, err := os.ReadFile(b.path); err != nil || !bytes.Equal(after, data) {
		t.Fatalf("the file of another version changed: %v", err)
	}
	if _, err := os.Stat(b.path + sideFileSuffix); !os.IsNotExist(err) {
		t.Fatalf("a side file was written for another version's file: %v", err)
	}
}

// Moving the same set-aside entries twice, as an edit that fails and runs
// again does, writes each line to the side file once.
func TestSideFileHoldsEachEntryOnce(t *testing.T) {
	b, _ := ownBook(t)
	f := book{}
	for i := 0; i < MaxApplicationAdmissions; i++ {
		f.setAside = append(f.setAside, setAsideRecord{raw: json.RawMessage(fmt.Sprintf(`{"id":"%032x"}`, i))})
	}
	first, second := f, f
	b.keepRoom(&first)
	b.keepRoom(&second)
	side, err := os.ReadFile(b.path + sideFileSuffix)
	if err != nil || string(side) != fmt.Sprintf(`{"id":"%032x"}`, 0)+"\n" {
		t.Fatalf("the side file: %q %v", side, err)
	}
}

// A Book formatted with line breaks reads as the same Book, and a write
// keeps every entry, set-aside ones included.
func TestAnIndentedBookLoadsAndLosesNothing(t *testing.T) {
	b, _ := ordinaryBook(t)
	waiting := askReach(t, b, "req-1", "example.com")
	data, err := os.ReadFile(b.path)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := strings.Repeat("ab", 32)
	badRecord := `{"id":"0123456789abcdef0123456789abcdef","key":"a.later.version","asked":"2026-10-05T08:00:00Z","asker":"runtime"}`
	badAdmission := `{"scope":"app-scope","key":"req-bad","fingerprint":"` + fingerprint + `","id":"x","later_field":1}`
	data = spliceList(t, data, "asks", badRecord)
	data = spliceList(t, data, "admissions", badAdmission)
	var indented bytes.Buffer
	if err := json.Indent(&indented, data, "", "  "); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.path, indented.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadApplicationBook(b.path)
	if err != nil {
		t.Fatalf("the indented Book: %v", err)
	}
	loaded.now = b.now
	if _, _, err := loaded.AnswerApplication(waiting.ID, reachOption(t)); err != nil {
		t.Fatalf("answering in the indented Book: %v", err)
	}
	after, err := os.ReadFile(b.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{badRecord, badAdmission, waiting.ID} {
		if !bytes.Contains(after, []byte(kept)) {
			t.Fatalf("the write lost %s", kept)
		}
	}
}

// A set-aside record that was an Allow grants nothing: the app that asks
// again gets a new question that waits for the person, and the old answer
// reads as no answer.
func TestASetAsideAllowGrantsNothingTwice(t *testing.T) {
	b, now := ordinaryBook(t)
	allowed := askReach(t, b, "req-1", "example.com")
	*now = now.Add(time.Minute)
	if _, _, err := b.AnswerApplication(allowed.ID, reachOption(t)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(b.path)
	if err != nil {
		t.Fatal(err)
	}
	mark := []byte(`{"id":"` + allowed.ID + `"`)
	if !bytes.Contains(data, mark) {
		t.Fatal("the Book does not hold the answered record")
	}
	data = bytes.Replace(data, mark, append(append([]byte{}, mark...), []byte(`,"later_field":1`)...), 1)
	if err := os.WriteFile(b.path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadApplicationBook(b.path)
	if err != nil {
		t.Fatal(err)
	}
	loaded.now = b.now
	if _, found, err := loaded.ApplicationRecord(allowed.ID); found || err != nil {
		t.Fatalf("the set-aside Allow reads: %v %v", found, err)
	}
	again, outcome, err := loaded.AskApplication("app-scope", "test app", "req-1", "download.reach", map[string]string{"host": "example.com"}, listen.Seen{})
	if err != nil || again.ID == allowed.ID || !again.Pending() || again.Yes || outcome != "pending" {
		t.Fatalf("the repeated request: %+v %q %v", again, outcome, err)
	}
}

// A start that stops right after the import's one write leaves the whole
// new Book: the next start reads every record of it, imports nothing again
// and leaves no partial file beside it.
func TestAStopRightAfterTheImportWriteKeepsTheWholeBook(t *testing.T) {
	dir := t.TempDir()
	old := previewBook(t, dir)
	path := filepath.Join(dir, BookFileName)
	if err := createFromPrevious(path, filepath.Join(dir, PreviousBookFileName)); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != PreviousBookFileName && name != BookFileName && !strings.HasSuffix(name, ".lock") {
			t.Fatalf("the write left %s beside the Book", name)
		}
	}
	if _, err := OpenApplicationBook(dir); err != nil {
		t.Fatal(err)
	}
	if again, err := os.ReadFile(path); err != nil || !bytes.Equal(again, written) {
		t.Fatalf("the next start imported the Book again: %v", err)
	}
	b, err := openedBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range recordIDs(t, old) {
		if _, found, err := b.ApplicationRecord(id); err != nil || !found {
			t.Fatalf("record %s after the stop: %v %v", id, found, err)
		}
	}
}

// openedBook opens dir's Book and runs its opening sequence at the epoch
// ownBook records, as a start does.
func openedBook(dir string) (*Book, error) {
	b, err := OpenApplicationBook(dir)
	if err != nil {
		return b, err
	}
	now := time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	return b, follow(b, "epoch-1", nil)
}
