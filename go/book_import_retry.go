package asks

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	cas "github.com/openabstractions/abstraction-cas/go"
)

// readPrevious reads the previous Book file with this version's reader.
// It returns the Book read, the file's mark, and the cause when the file
// is present and cannot be used; an absent file reads as an empty Book.
func readPrevious(previous string) (book, *importMark, error) {
	data, err := cas.ReadLimit(previous, MaxApplicationFileBytes)
	if errors.Is(err, os.ErrNotExist) || err == nil && data == nil {
		f, _ := decodeApplication(nil)
		mark := markOf(nil, false)
		mark.Read = true
		return f, mark, nil
	}
	if err != nil {
		f, _ := decodeApplication(nil)
		return f, &importMark{Unread: true}, err
	}
	mark := markOf(data, true)
	f, err := decodeApplication(data)
	if err == nil {
		owner, ownerErr := currentAccount()
		err = errors.Join(ownerErr, (&Book{path: previous, application: true, owner: owner}).validatePermissionAccounts(f))
	}
	if err != nil {
		empty, _ := decodeApplication(nil)
		mark.Unread = true
		return empty, mark, err
	}
	mark.Read = true
	return f, mark, nil
}

// warnPreviousUnreadable reports a previous Book file this start could not
// use, with its name and cause.
func warnPreviousUnreadable(previous string, err error) {
	slog.Warn("asks: the previous Book could not be read; it is left as it is and is read again at the next start", "file", previous, "error", err)
}

// retryImportHeld reads the previous Book file once more when this Book
// says the earlier read failed, or carries no statement about it and holds
// none of the previous file's records. Records, admissions, choices,
// notifications, notifiers and retained answers this Book lacks are added
// by id; what this Book holds wins, and an answer this Book retired stays
// retired. The mark then records the file as read, so the step never runs
// again. One atomic write; the previous file is not changed. The caller
// holds b.mu.
func (b *Book) retryImportHeld(receipted func(id string) (bool, error)) error {
	f, err := b.readApplicationRaw()
	if err != nil {
		return err
	}
	m := f.Imported
	if m != nil && (m.Read || m.Absent && !m.Unread) {
		return nil
	}
	previous := filepath.Join(filepath.Dir(b.path), PreviousBookFileName)
	prev, mark, readErr := readPrevious(previous)
	if readErr != nil {
		warnPreviousUnreadable(previous, readErr)
		if m != nil && m.Unread {
			return nil
		}
		return b.changeApplicationHeld(nil, func(f *book) error {
			if f.Imported == nil {
				f.Imported = mark
			} else {
				f.Imported.Unread = true
			}
			return nil
		})
	}
	statement := m != nil && m.Unread
	all := prev
	if err := b.keepStanding(&prev, receipted); err != nil {
		slog.Warn("asks: the previous Book is read again at the next start: the current state of its answers could not be read", "file", previous, "error", err)
		return nil
	}
	added := 0
	err = b.changeApplicationHeld(nil, func(f *book) error {
		added = 0
		if f.Imported != nil && f.Imported.Read {
			return nil
		}
		if statement || !f.holdsAnyRecordOf(all) {
			added = f.mergePrevious(prev)
			// The added set-aside entries move to the side file past the
			// Book's limit, as at any write.
			b.keepRoom(f)
		}
		epoch := ""
		if f.Imported != nil {
			epoch = f.Imported.Epoch
		}
		next := *mark
		next.Epoch = epoch
		f.Imported = &next
		return nil
	})
	if err != nil {
		slog.Warn("asks: the records of the previous Book could not be added", "file", previous, "error", err)
		return nil
	}
	if added > 0 {
		slog.Warn("asks: the Book took the records of the previous Book that an earlier start could not read", "file", previous, "added", added)
	}
	return nil
}

// keepStanding leaves in prev only what the retry may add: no pending
// record or choice, and an answer that gives something (an allow, a keep,
// a paired allow) only while current state still names it, by its receipt
// in the rights state or by a registry mark that names it as its question.
// A read that fails returns its error and nothing is added.
func (b *Book) keepStanding(prev *book, receipted func(id string) (bool, error)) error {
	marked := b.retryMarks
	var kept []*Record
	for _, r := range prev.Asks {
		if r.Pending() {
			continue
		}
		if r.Yes {
			standing := false
			if receipted != nil {
				held, err := receipted(r.ID)
				if err != nil {
					return err
				}
				standing = held
			}
			if !standing && marked != nil {
				named, err := marked(r.ID)
				if err != nil {
					return err
				}
				standing = named
			}
			if !standing {
				continue
			}
		}
		kept = append(kept, r)
	}
	prev.Asks = kept
	prev.Choices = slices.DeleteFunc(slices.Clone(prev.Choices), func(c choiceAdmission) bool {
		return c.Record == nil || c.Record.State == wire.ChoiceStatePending
	})
	return nil
}

// SetRetryMarks gives the Book the registry's reading of the questions its
// marks name; the import retry adds an answered Keep only when a mark names
// it.
func (b *Book) SetRetryMarks(marked func(id string) (bool, error)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.retryMarks = marked
}

// holdsAnyRecordOf reports whether f holds, sets aside or retired a record
// of prev: then the earlier import read the previous file.
func (f *book) holdsAnyRecordOf(prev book) bool {
	held := f.recordIDs()
	for _, r := range prev.Asks {
		if held[r.ID] {
			return true
		}
	}
	for _, r := range prev.setAside {
		if held[r.id] {
			return true
		}
	}
	for _, c := range prev.Choices {
		if slices.ContainsFunc(f.Choices, func(o choiceAdmission) bool { return o.ID == c.ID }) {
			return true
		}
	}
	for _, n := range prev.Notifications {
		if slices.ContainsFunc(f.Notifications, func(o notificationAdmission) bool { return o.ID == n.ID }) {
			return true
		}
	}
	for _, a := range prev.Answers {
		if slices.ContainsFunc(f.Answers, func(o retainedAnswer) bool { return o.ID == a.ID }) {
			return true
		}
	}
	return false
}

func (f *book) recordIDs() map[string]bool {
	held := map[string]bool{}
	for _, r := range f.Asks {
		held[r.ID] = true
	}
	for _, r := range f.setAside {
		held[r.id] = true
	}
	for _, id := range f.RetiredAnswers {
		held[id] = true
	}
	return held
}

// previousMergeRule names every field of book and how the retry treats the
// previous file's value of it. A test refuses a field of book this list
// does not name.
var previousMergeRule = map[string]string{
	"dropped":            "not merged: never written; the read already logged each dropped row",
	"setAside":           "merged by id, or by bytes for a record without one, and carried byte for byte",
	"setAsideAdmissions": "merged by bytes and carried byte for byte",
	"setAsideChoices":    "merged by bytes and carried byte for byte",
	"Asks":               "merged by id; this Book's record and its retired ids win",
	"Profile":            "not merged: the write sets this version's profile",
	"Admissions":         "merged for the records the retry added, unless this Book has the id or the scope and key",
	"Choices":            "merged by id and by scope and reference; retired ids stay out",
	"ChoiceTimeMs":       "merged as the later of the two",
	"Delegated":          "not merged: the read moves it into Answers and leaves it empty",
	"DelegatedSinceMs":   "not merged: the read moves it into AnswersSinceMs and leaves it zero",
	"Answers":            "merged by id, oldest first, within the audit bound",
	"AnswersSinceMs":     "merged as the later of the two",
	"Notifications":      "merged by id and by scope and reference",
	"Notifiers":          "merged by program",
	"Imported":           "not merged: the retry records the previous file as read",
	"RetiredAnswers":     "not merged: an older profile carries none; this Book's list stays",
}

// mergePrevious adds the entries of prev that f lacks and returns how many
// it added. An entry is lacking when neither its id nor its scope and key
// or reference is in f.
func (f *book) mergePrevious(prev book) int {
	added := 0
	held := f.recordIDs()
	taken := map[string]bool{}
	for _, r := range prev.Asks {
		if !held[r.ID] {
			f.Asks = append(f.Asks, r)
			held[r.ID], taken[r.ID] = true, true
			added++
		}
	}
	for _, a := range prev.Admissions {
		if !taken[a.ID] || slices.ContainsFunc(f.Admissions, func(o applicationAdmission) bool {
			return o.ID == a.ID || o.Scope == a.Scope && o.Key == a.Key
		}) {
			continue
		}
		f.Admissions = append(f.Admissions, a)
		added++
	}
	for _, c := range prev.Choices {
		if slices.ContainsFunc(f.Choices, func(o choiceAdmission) bool {
			return o.ID == c.ID || o.Scope == c.Scope && o.Reference == c.Reference
		}) || slices.Contains(f.RetiredAnswers, c.ID) {
			continue
		}
		f.Choices = append(f.Choices, c)
		added++
	}
	for _, n := range prev.Notifications {
		if slices.ContainsFunc(f.Notifications, func(o notificationAdmission) bool {
			return o.ID == n.ID || o.Scope == n.Scope && o.Reference == n.Reference
		}) {
			continue
		}
		f.Notifications = append(f.Notifications, n)
		added++
	}
	for _, n := range prev.Notifiers {
		if slices.ContainsFunc(f.Notifiers, func(o notifier) bool { return o.Program == n.Program }) {
			continue
		}
		f.Notifiers = append(f.Notifiers, n)
		added++
	}
	for _, a := range prev.Answers {
		if slices.ContainsFunc(f.Answers, func(o retainedAnswer) bool { return o.ID == a.ID }) {
			continue
		}
		f.Answers = append(f.Answers, a)
		added++
	}
	for _, r := range prev.setAside {
		if r.id != "" && held[r.id] || r.id == "" && slices.ContainsFunc(f.setAside, func(o setAsideRecord) bool { return bytes.Equal(o.raw, r.raw) }) {
			continue
		}
		f.setAside = append(f.setAside, r)
		if r.id != "" {
			held[r.id] = true
		}
		added++
	}
	mergeEntries := func(into *[]setAsideEntry, from []setAsideEntry, end int) {
		for _, e := range from {
			if slices.ContainsFunc(*into, func(o setAsideEntry) bool { return bytes.Equal(o.raw, e.raw) }) {
				continue
			}
			e.at = end
			*into = append(*into, e)
			added++
		}
	}
	mergeEntries(&f.setAsideAdmissions, prev.setAsideAdmissions, len(f.Admissions))
	mergeEntries(&f.setAsideChoices, prev.setAsideChoices, len(f.Choices))
	slices.SortStableFunc(f.Answers, func(a, b retainedAnswer) int {
		switch {
		case a.AnsweredMs < b.AnsweredMs:
			return -1
		case a.AnsweredMs > b.AnsweredMs:
			return 1
		}
		return 0
	})
	for len(f.Answers) > MaxDelegatedAnswers {
		f.AnswersSinceMs = max(f.AnswersSinceMs, f.Answers[0].AnsweredMs)
		f.Answers = slices.Delete(f.Answers, 0, 1)
	}
	f.ChoiceTimeMs = max(f.ChoiceTimeMs, prev.ChoiceTimeMs)
	f.AnswersSinceMs = max(f.AnswersSinceMs, prev.AnswersSinceMs)
	return added
}
