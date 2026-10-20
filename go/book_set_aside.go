package asks

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"sync"

	cas "github.com/openabstractions/abstraction-cas/go"
)

// setAsideRecord is one record of the Book this version cannot read: its
// bytes as written, the id of the readable record before it ("" for the
// start), and what the read found.
type setAsideRecord struct {
	raw   json.RawMessage
	after string
	id    string
	key   string
	cause string
}

func newSetAsideRecord(raw json.RawMessage, after string, problem error) setAsideRecord {
	var named struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	_ = json.Unmarshal(raw, &named)
	return setAsideRecord{raw: append(json.RawMessage(nil), raw...), after: after, id: named.ID, key: named.Key, cause: problem.Error()}
}

// bookPlain is book without its encoder, for the wire shapes below.
type bookPlain book

// bookWire is the file's shape with each record kept as its own bytes;
// asks comes first, where book writes it.
type bookWire struct {
	Asks []json.RawMessage `json:"asks"`
	*bookPlain
}

// MarshalJSON writes the readable records with each set-aside record back
// in its place, byte for byte.
func (f book) MarshalJSON() ([]byte, error) {
	plain := f
	if len(f.setAsideAdmissions) > 0 && len(plain.Admissions) == 0 {
		plain.Admissions = make([]applicationAdmission, 1) // holds the key's place
	}
	if len(f.setAsideChoices) > 0 && len(plain.Choices) == 0 {
		plain.Choices = make([]choiceAdmission, 1)
	}
	data, err := plain.marshalRecords()
	if err == nil && len(f.setAsideAdmissions) > 0 {
		var list []byte
		if list, err = interleave(f.Admissions, f.setAsideAdmissions); err == nil {
			data, err = replaceTopLevel(data, "admissions", list)
		}
	}
	if err == nil && len(f.setAsideChoices) > 0 {
		var list []byte
		if list, err = interleave(f.Choices, f.setAsideChoices); err == nil {
			data, err = replaceTopLevel(data, "choices", list)
		}
	}
	return data, err
}

// marshalRecords writes the Book with each set-aside record back in its
// place among the records.
func (f book) marshalRecords() ([]byte, error) {
	if len(f.setAside) == 0 {
		return json.Marshal((*bookPlain)(&f))
	}
	present := make(map[string]bool, len(f.Asks))
	for _, r := range f.Asks {
		if r != nil {
			present[r.ID] = true
		}
	}
	raws := make([]json.RawMessage, 0, len(f.Asks)+len(f.setAside))
	follow := func(after string) {
		for _, s := range f.setAside {
			if s.after == after {
				raws = append(raws, s.raw)
			}
		}
	}
	follow("")
	for _, r := range f.Asks {
		raw, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		raws = append(raws, raw)
		if r != nil {
			follow(r.ID)
		}
	}
	for _, s := range f.setAside {
		if s.after != "" && !present[s.after] {
			raws = append(raws, s.raw)
		}
	}
	return json.Marshal(bookWire{bookPlain: (*bookPlain)(&f), Asks: raws})
}

var setAsideLogged sync.Map

// logSetAside writes one line per set-aside record and process.
func logSetAside(f book) {
	for _, s := range f.setAside {
		if _, seen := setAsideLogged.LoadOrStore(s.id+"\x00"+s.cause, true); !seen {
			log.Printf("asks: a Book record is set aside and decides nothing: id %q, key %q: %s", s.id, s.key, s.cause)
		}
	}
	for list, entries := range map[string][]setAsideEntry{"admission": f.setAsideAdmissions, "choice": f.setAsideChoices} {
		for _, s := range entries {
			if _, seen := setAsideLogged.LoadOrStore(list+"\x00"+string(s.raw)+"\x00"+s.cause, true); !seen {
				log.Printf("asks: a Book %s is set aside and decides nothing: %s: %s", list, s.cause, s.raw)
			}
		}
	}
}

// capacityRefusal is ErrApplicationCapacity with one log line naming how
// many of the counted records are set aside.
func (f *book) capacityRefusal() error {
	log.Printf("asks: the Book holds its limit of %d records, %d of them set aside; the question is refused", MaxApplicationAdmissions, len(f.setAside))
	return ErrApplicationCapacity
}

// setAsideEntry is one entry of a book-level list (admissions, choices)
// this version cannot use: its bytes as written, how many readable entries
// of the list stood before it, and what the read found.
type setAsideEntry struct {
	raw   json.RawMessage
	at    int
	cause string
}

// bookRead is the file's shape as the reader takes it: records,
// admissions and choices each kept as their own bytes.
type bookRead struct {
	Asks       []json.RawMessage `json:"asks"`
	Admissions []json.RawMessage `json:"admissions,omitempty"`
	Choices    []json.RawMessage `json:"choices,omitempty"`
	*bookPlain
}

// interleave writes a list's readable entries with each set-aside entry
// back in its place, byte for byte.
func interleave[T any](good []T, aside []setAsideEntry) ([]byte, error) {
	raws := make([]json.RawMessage, 0, len(good)+len(aside))
	k := 0
	for i := 0; i <= len(good); i++ {
		for k < len(aside) && aside[k].at <= i {
			raws = append(raws, aside[k].raw)
			k++
		}
		if i < len(good) {
			raw, err := json.Marshal(good[i])
			if err != nil {
				return nil, err
			}
			raws = append(raws, raw)
		}
	}
	for ; k < len(aside); k++ {
		raws = append(raws, aside[k].raw)
	}
	return json.Marshal(raws)
}

// replaceTopLevel swaps the value of one key of a compact JSON object.
func replaceTopLevel(data []byte, key string, value []byte) ([]byte, error) {
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		return nil, err
	}
	data = compact.Bytes()
	d := json.NewDecoder(bytes.NewReader(data))
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		// Compact JSON: the value starts right after the colon that follows
		// the key.
		start := d.InputOffset() + 1
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		if t == key {
			if start < 1 || data[start-1] != ':' {
				return nil, errors.New("asks: book encoding is not compact")
			}
			end := d.InputOffset()
			return append(append(append([]byte{}, data[:start]...), value...), data[end:]...), nil
		}
	}
	return nil, errors.New("asks: book list missing from its encoding")
}

// admissionCount counts the admissions the Book holds, set-aside ones too.
func (f *book) admissionCount() int { return len(f.Admissions) + len(f.setAsideAdmissions) }

// keepRoom moves the oldest set-aside records, admissions and choices of
// this version's own Book to the side file <name>.set-aside once the Book
// holds a limit, so entries this version cannot read never refuse every new
// question. The previous version's file is never touched. Each moved entry
// is one line of its bytes as written. A line the side file already holds
// is not written again, so an edit that fails and runs again adds nothing.
// The side file keeps within MaxApplicationFileBytes, the Book's own bound:
// past it the oldest lines go.
func (b *Book) keepRoom(f *book) {
	if !b.own {
		return
	}
	var moved [][]byte
	records, admissions, choices := 0, 0, 0
	for len(f.setAside) > records && len(f.Asks)+len(f.setAside)-records >= MaxApplicationAdmissions {
		moved = append(moved, f.setAside[records].raw)
		records++
	}
	for len(f.setAsideAdmissions) > admissions && f.admissionCount()-admissions >= MaxApplicationAdmissions {
		moved = append(moved, f.setAsideAdmissions[admissions].raw)
		admissions++
	}
	for len(f.setAsideChoices) > choices && len(f.Choices)+len(f.setAsideChoices)-choices >= MaxOrdinaryAdmissions {
		moved = append(moved, f.setAsideChoices[choices].raw)
		choices++
	}
	if len(moved) == 0 {
		return
	}
	side := b.path + sideFileSuffix
	err := cas.ChangeLimit(side, MaxApplicationFileBytes, func(cur []byte) ([]byte, error) {
		lines := bytes.SplitAfter(cur, []byte("\n"))
		if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
			lines = lines[:len(lines)-1]
		}
		held := make(map[string]bool, len(lines))
		for _, line := range lines {
			held[string(line)] = true
		}
		for _, raw := range moved {
			line := string(raw) + "\n"
			if !held[line] {
				lines, held[line] = append(lines, []byte(line)), true
			}
		}
		size := 0
		for _, line := range lines {
			size += len(line)
		}
		for len(lines) > 0 && size > MaxApplicationFileBytes {
			size -= len(lines[0])
			lines = lines[1:]
		}
		return bytes.Join(lines, nil), nil
	})
	if err != nil {
		log.Printf("asks: the oldest set-aside Book entries could not move to %s: %v", side, err)
		return
	}
	f.setAside = f.setAside[records:]
	f.setAsideAdmissions = f.setAsideAdmissions[admissions:]
	f.setAsideChoices = f.setAsideChoices[choices:]
	log.Printf("asks: the Book was at its limit; %d set-aside records, %d admissions and %d choices moved to %s", records, admissions, choices, side)
}
