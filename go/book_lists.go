package asks

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// readRecord is one record of the file as the reader found it: decoded, or
// set aside with its cause.
type readRecord struct {
	raw     json.RawMessage
	r       *Record
	problem error
}

var errLaterAnswerHoldsKey = errors.New("asks: a record answered later holds this request key")

func answeredAt(r *Record) time.Time {
	if r == nil {
		return time.Time{}
	}
	return r.Answered
}

// readAdmissions decodes each admission on its own. One that fails its
// checks, or names a set-aside record, is set aside and holds no key. Of
// two admissions of one request key the one whose record was answered
// later stands, wherever it is in the file; the other is set aside with
// the record only it names.
func (f *book) readAdmissions(records []readRecord, raws []json.RawMessage, native, shareHashes bool) {
	byID := map[string]*Record{}
	aside := map[string]bool{}
	for _, it := range records {
		if it.r != nil {
			byID[it.r.ID] = it.r
		} else {
			aside[newSetAsideRecord(it.raw, "", it.problem).id] = true
		}
	}
	type item struct {
		raw     json.RawMessage
		a       applicationAdmission
		problem error
	}
	items := make([]item, 0, len(raws))
	winner := map[string]int{}
	for _, raw := range raws {
		var a applicationAdmission
		problem := decodeRetainedJSON(raw, &a)
		if problem == nil {
			problem = admissionProblem(a, byID, aside, native, shareHashes)
		}
		if problem == nil && !canonicalRetainedJSON(raw, a) {
			problem = errors.New("asks: noncanonical application admission")
		}
		items = append(items, item{raw: raw, a: a, problem: problem})
		if problem != nil {
			continue
		}
		key := a.Scope + "\x00" + a.Key
		if w, held := winner[key]; !held || answeredAt(byID[a.ID]).After(answeredAt(byID[items[w].a.ID])) {
			winner[key] = len(items) - 1
		}
	}
	kept := map[string]bool{}
	for i := range items {
		if items[i].problem != nil {
			continue
		}
		if winner[items[i].a.Scope+"\x00"+items[i].a.Key] != i {
			items[i].problem = errLaterAnswerHoldsKey
		} else {
			kept[items[i].a.ID] = true
		}
	}
	for _, it := range items {
		if it.problem != errLaterAnswerHoldsKey || kept[it.a.ID] {
			continue
		}
		for j := range records {
			if records[j].r != nil && records[j].r.ID == it.a.ID {
				records[j].r, records[j].problem = nil, errLaterAnswerHoldsKey
			}
		}
	}
	for _, it := range items {
		if it.problem != nil {
			f.setAsideAdmissions = append(f.setAsideAdmissions, setAsideEntry{raw: append(json.RawMessage(nil), it.raw...), at: len(f.Admissions), cause: it.problem.Error()})
			continue
		}
		f.Admissions = append(f.Admissions, it.a)
	}
}

func admissionProblem(a applicationAdmission, byID map[string]*Record, aside map[string]bool, native, shareHashes bool) error {
	digest, decodeErr := hex.DecodeString(a.Fingerprint)
	if !ValidRequestKey(a.Scope) || !ValidRequestKey(a.Key) || decodeErr != nil || len(digest) != 32 || a.ID == "" {
		return errors.New("asks: invalid application admission")
	}
	r, retained := byID[a.ID]
	if aside[a.ID] && !retained {
		return errors.New("asks: the admission names a set-aside record")
	}
	if !shareHashes && a.ProgramHash != "" {
		return errors.New("asks: only version 10 carries program fingerprints")
	}
	if e := (&book{Admissions: []applicationAdmission{a}}).validateNativeOwners(native); e != nil {
		return e
	}
	if a.ProgramHash != "" && (!validChoiceHash(a.ProgramHash) || retained && a.ProgramHash != a.NativeOwner.programFingerprint(a.Scope, r)) {
		return errors.New("asks: invalid admission program fingerprint")
	}
	return nil
}

// placeRecords keeps the readable records and sets the rest aside, each
// after the readable record before it.
func (f *book) placeRecords(records []readRecord, present bool) {
	good := make([]*Record, 0, len(records))
	after := ""
	for _, it := range records {
		if it.r == nil {
			f.setAside = append(f.setAside, newSetAsideRecord(it.raw, after, it.problem))
			continue
		}
		good = append(good, it.r)
		after = it.r.ID
	}
	if present {
		f.Asks = good
	}
}

func choiceAnsweredMs(a choiceAdmission) int64 {
	if a.Record == nil || a.Record.Answer == nil {
		return 0
	}
	return a.Record.Answer.AnsweredMs
}

// readChoices decodes each choice on its own, as readAdmissions does
// admissions: one that fails its checks is set aside, and of two choices of
// one reference or one id the one answered later stands.
func (f *book) readChoices(raws []json.RawMessage, native, delegated, shareHashes bool) {
	type item struct {
		raw     json.RawMessage
		a       choiceAdmission
		problem error
	}
	items := make([]item, 0, len(raws))
	winner := map[string]int{}
	for _, raw := range raws {
		var a choiceAdmission
		problem := decodeRetainedJSON(raw, &a)
		if problem == nil && !delegated && (a.AskerProgram != "" || a.Shared != nil || a.Route != "") {
			problem = errors.New("asks: version 6 and earlier cannot carry shared choices")
		}
		if problem == nil && !shareHashes && a.ProgramHash != "" {
			problem = errors.New("asks: only version 10 carries program fingerprints")
		}
		if problem == nil {
			problem = (&book{Choices: []choiceAdmission{a}}).validateNativeOwners(native)
		}
		if problem == nil {
			problem = choiceEntryProblem(*f, a)
		}
		if problem == nil && !canonicalRetainedJSON(raw, a) {
			problem = errors.New("asks: noncanonical ordinary admission")
		}
		items = append(items, item{raw: raw, a: a, problem: problem})
		if problem != nil {
			continue
		}
		for _, key := range []string{"ref\x00" + a.Scope + "\x00" + choiceFingerprint(a.Reference), "id\x00" + a.ID} {
			if w, held := winner[key]; !held || choiceAnsweredMs(a) > choiceAnsweredMs(items[w].a) {
				winner[key] = len(items) - 1
			}
		}
	}
	for i, it := range items {
		if it.problem == nil && (winner["ref\x00"+it.a.Scope+"\x00"+choiceFingerprint(it.a.Reference)] != i || winner["id\x00"+it.a.ID] != i) {
			it.problem = errLaterAnswerHoldsKey
		}
		if it.problem != nil {
			f.setAsideChoices = append(f.setAsideChoices, setAsideEntry{raw: append(json.RawMessage(nil), it.raw...), at: len(f.Choices), cause: it.problem.Error()})
			continue
		}
		f.Choices = append(f.Choices, it.a)
	}
}
