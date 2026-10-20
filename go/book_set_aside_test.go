package asks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openabstractions/abstraction-identity/listen"
)

// A record of an unknown key in the middle of the Book is set aside: the
// other questions read and answer, the set-aside record decides nothing,
// and the write that follows carries its bytes back unchanged.
func TestOneBadRecordIsSetAside(t *testing.T) {
	b, _ := ordinaryBook(t)
	raw, err := os.ReadFile(filepath.Join("testdata", "published", "0.9.1-preview.4", "permissions.json"))
	if err != nil {
		t.Fatal(err)
	}
	raw = []byte(strings.ReplaceAll(string(raw), "FIXTURE-ACCOUNT", b.owner))
	var f map[string]json.RawMessage
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	var asks []json.RawMessage
	if err := json.Unmarshal(f["asks"], &asks); err != nil || len(asks) < 2 {
		t.Fatal(err)
	}
	var pending struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(asks[0], &pending)
	bad := json.RawMessage(`{"id":"0123456789abcdef0123456789abcdef","key":"a.later.version","asked":"2026-10-05T08:00:00Z","asker":"runtime","option":"allow","yes":true,"answered":"2026-10-05T08:00:00Z","future_field":{"x":1}}`)
	// Splice it in after the first record, keeping the file's own order.
	at := bytes.Index(raw, asks[0]) + len(asks[0])
	written := append(append(append([]byte{}, raw[:at]...), append([]byte(","), bad...)...), raw[at:]...)
	if err := os.WriteFile(b.path, written, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadApplicationBook(b.path)
	if err != nil {
		t.Fatalf("the Book with one unreadable record: %v", err)
	}
	loaded.now = b.now
	if _, found, err := loaded.ApplicationRecord("0123456789abcdef0123456789abcdef"); found || err != nil {
		t.Fatalf("the set-aside record reads: %v %v", found, err)
	}
	if _, _, err := loaded.AnswerApplication(pending.ID, "allow"); err != nil {
		t.Fatalf("answering the waiting question beside it: %v", err)
	}
	after, err := os.ReadFile(b.path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(after, bad) {
		t.Fatalf("the write lost the set-aside record's bytes:\n%s", after)
	}
	if i, j := bytes.Index(after, []byte(pending.ID)), bytes.Index(after, bad); i < 0 || j < i {
		t.Fatal("the set-aside record moved from its place after the first record")
	}
	if answered, found, err := loaded.ApplicationRecord(pending.ID); err != nil || !found || answered.Option != "allow" {
		t.Fatalf("the answered question: %+v %v %v", answered, found, err)
	}
}

// decidesNothing reports whether the Book bytes cannot decide through the
// state they were edited to carry: the whole file is refused, or a record
// is set aside.
func decidesNothing(data []byte) bool {
	f, err := decodeApplication(data)
	return err != nil || len(f.setAside)+len(f.setAsideAdmissions)+len(f.setAsideChoices) > 0
}

// A Book whose permissions name another account is refused as a whole and
// stays where it is, byte for byte: the account check is the boundary
// between users, and the read renames nothing.
func TestAnotherAccountsBookStaysWhereItIs(t *testing.T) {
	b, _ := ordinaryBook(t)
	raw, err := os.ReadFile(filepath.Join("testdata", "published", "0.9.1-preview.4", "permissions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("FIXTURE-ACCOUNT")) {
		t.Fatal("the corpus Book names no account")
	}
	raw = bytes.ReplaceAll(raw, []byte("FIXTURE-ACCOUNT"), []byte(b.owner+"-another"))
	if err := os.WriteFile(b.path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadApplicationBook(b.path); err == nil {
		t.Fatal("another account's Book loaded")
	}
	after, err := os.ReadFile(b.path)
	if err != nil || !bytes.Equal(after, raw) {
		t.Fatalf("another account's Book changed: %v", err)
	}
	kept, _ := filepath.Glob(b.path + ".unreadable-*")
	if len(kept) != 0 {
		t.Fatalf("another account's Book was renamed: %v", kept)
	}
}

func askReach(t *testing.T, b *Book, requestKey, host string) Record {
	t.Helper()
	r, _, err := b.AskApplication("app-scope", "test app", requestKey, "download.reach", map[string]string{"host": host}, listen.Seen{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func reachOption(t *testing.T) string {
	t.Helper()
	q, ok := Find("download.reach")
	if !ok || len(q.OptionNames()) == 0 {
		t.Fatal("download.reach has no options")
	}
	return q.OptionNames()[0]
}

// spliceList puts entry first in the named top-level list of the Book.
func spliceList(t *testing.T, data []byte, list, entry string) []byte {
	t.Helper()
	mark := []byte(`"` + list + `":[`)
	if !bytes.Contains(data, mark) {
		t.Fatalf("the Book holds no %s", list)
	}
	return bytes.Replace(data, mark, append(append([]byte{}, mark...), []byte(entry+",")...), 1)
}

// An admission and a choice this version cannot use are set aside like a
// record: the rest of the Book reads and answers, every write carries their
// bytes, and the request key of an admission that names a set-aside record
// admits a new question.
func TestOneBadAdmissionOrChoiceIsSetAside(t *testing.T) {
	b, _ := ordinaryBook(t)
	waiting := askReach(t, b, "req-1", "example.com")
	choice := admitChoice(t, b, ordinaryRequest(b.clock(), "choice-1"))
	data, err := os.ReadFile(b.path)
	if err != nil {
		t.Fatal(err)
	}
	const asideID = "0123456789abcdef0123456789abcdef"
	badRecord := `{"id":"` + asideID + `","key":"a.later.version","asked":"2026-10-05T08:00:00Z","asker":"runtime"}`
	fingerprint := strings.Repeat("ab", 32)
	namesAside := `{"scope":"app-scope","key":"req-aside","fingerprint":"` + fingerprint + `","id":"` + asideID + `"}`
	badAdmission := `{"scope":"app-scope","key":"req-bad","fingerprint":"` + fingerprint + `","id":"x","later_field":1}`
	badChoice := `{"scope":"app-scope","reference":{"key":"choice-bad"},"fingerprint":"` + fingerprint + `","id":"choice-bad","later_field":1}`
	data = spliceList(t, data, "asks", badRecord)
	data = spliceList(t, data, "admissions", badAdmission+","+namesAside)
	data = spliceList(t, data, "choices", badChoice)
	if err := os.WriteFile(b.path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadApplicationBook(b.path)
	if err != nil {
		t.Fatalf("the Book with one bad admission and one bad choice: %v", err)
	}
	loaded.now = b.now
	if r, found, err := loaded.ChoiceRecord(choice.ID); err != nil || !found || r.ID != choice.ID {
		t.Fatalf("the readable choice beside the bad one: %+v %v %v", r, found, err)
	}
	if _, _, err := loaded.AnswerApplication(waiting.ID, reachOption(t)); err != nil {
		t.Fatalf("answering the waiting question: %v", err)
	}
	fresh, outcome, err := loaded.AskApplication("app-scope", "test app", "req-aside", "download.reach", map[string]string{"host": "other.example"}, listen.Seen{})
	if err != nil || fresh.ID == asideID || !fresh.Pending() {
		t.Fatalf("the key of an admission naming a set-aside record: %+v %q %v", fresh, outcome, err)
	}
	after, err := os.ReadFile(b.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{badRecord, badAdmission, namesAside, badChoice} {
		if !bytes.Contains(after, []byte(kept)) {
			t.Fatalf("the write lost a set-aside entry %s:\n%s", kept, after)
		}
	}
	if _, err := LoadApplicationBook(b.path); err != nil {
		t.Fatalf("the Book as written again: %v", err)
	}
}

// Of two admissions of one request key, the one whose record was answered
// later stands, wherever it is in the file; the other and its record decide
// nothing.
func TestDuplicateRequestKeyKeepsTheLaterAnswer(t *testing.T) {
	b, now := ordinaryBook(t)
	earlier := askReach(t, b, "req-a", "first.example")
	later := askReach(t, b, "req-b", "second.example")
	*now = now.Add(time.Minute)
	if _, _, err := b.AnswerApplication(earlier.ID, reachOption(t)); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	if _, _, err := b.AnswerApplication(later.ID, reachOption(t)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(b.path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(data, []byte(`"key":"req-b"`)) != 1 {
		t.Fatal("the Book does not hold one admission of req-b")
	}
	data = bytes.Replace(data, []byte(`"key":"req-b"`), []byte(`"key":"req-a"`), 1)
	if err := os.WriteFile(b.path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadApplicationBook(b.path)
	if err != nil {
		t.Fatalf("the Book with a duplicate request key: %v", err)
	}
	loaded.now = b.now
	if _, found, err := loaded.ApplicationRecord(earlier.ID); found || err != nil {
		t.Fatalf("the earlier answer still reads: %v %v", found, err)
	}
	if r, found, err := loaded.ApplicationRecord(later.ID); !found || err != nil || r.Option != reachOption(t) {
		t.Fatalf("the later answer: %+v %v %v", r, found, err)
	}
}

// A Book holding its limit in set-aside records still admits a new
// question: the oldest set-aside record moves, byte for byte, to the side
// file beside the Book.
func TestSetAsideRecordsNeverFillTheBook(t *testing.T) {
	b, dir := ownBook(t)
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
	loaded, err := openedBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	loaded.now = b.now
	if r, _, err := loaded.AskApplication("app-scope", "test app", "req-2", "download.reach", map[string]string{"host": "other.example"}, listen.Seen{}); err != nil || !r.Pending() {
		t.Fatalf("a new question beside a full set-aside Book: %+v %v", r, err)
	}
	side, err := os.ReadFile(b.path + ".set-aside")
	if err != nil || string(side) != aside[0]+"\n" {
		t.Fatalf("the side file: %q %v", side, err)
	}
	after, err := os.ReadFile(b.path)
	if err != nil || bytes.Contains(after, []byte(aside[0])) || !bytes.Contains(after, []byte(aside[1])) {
		t.Fatalf("the Book after the move: %v", err)
	}
}
