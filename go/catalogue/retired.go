package catalogue

import "strings"

// retiredQuestion is a catalogue question no program asks any more. Find
// still reads it, so a Book loads, lists and forgets the records retained
// under it. A Book refuses to admit it, withdraws its pending records, and
// lets a kept refusal under it answer the question that replaced it.
type retiredQuestion struct {
	Question
	// ReplacedBy is the question a kept refusal applies to.
	ReplacedBy string
}

func findRetired(key string) (retiredQuestion, bool) {
	for _, r := range retiredQuestions {
		if r.Key == key {
			return r, true
		}
	}
	return retiredQuestion{}, false
}

// Retired reports whether key names a retired question, which no program
// may ask.
func Retired(key string) bool {
	_, ok := findRetired(key)
	return ok
}

// RetiredRefusal reports whether a kept refusal retained under retiredKey
// refuses the question key about the box whose subject is box. It holds only
// for a retired question replaced by key whose app, the first element of
// retiredKey, owns box.
func RetiredRefusal(retiredKey, key, box string) bool {
	r, ok := findRetired(retiredKey)
	if !ok || r.ReplacedBy != key {
		return false
	}
	owner, _, _ := strings.Cut(r.Key, ".")
	rest, found := strings.CutPrefix(box, "box:")
	app, _, one := strings.Cut(rest, "/")
	return found && one && owner != "" && app == owner
}

// replacedSummary is the summary of the question that replaced a retired key.
func replacedSummary(key string) (questionSummary, bool) {
	r, ok := findRetired(key)
	if !ok {
		return questionSummary{}, false
	}
	s, ok := questionSummaries[r.ReplacedBy]
	return s, ok
}
