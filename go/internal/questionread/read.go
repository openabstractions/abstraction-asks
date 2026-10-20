// Package questionread checks the question records a runtime's answer carries.
// The operator client and the typed permission reads share it, so a question
// the list shows is one the question window can show.
package questionread

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-asks/go/catalogue"
)

// CheckQuestion refuses a question read that contradicts itself or answers
// another id.
func CheckQuestion(result wire.OperatorQuestion, id string) error {
	found := result.Outcome == wire.OperatorQuestionOutcomeFound
	program := result.ProgramDescription != "" || result.ProgramOriginalName != ""
	if found != (result.Record != nil) || !found && (result.Publisher != "" || result.PublisherTrusted || result.AnsweredBy != nil || program) ||
		program && !result.PublisherTrusted ||
		found && result.Record.Option == "" && result.AnsweredBy != nil || result.AnsweredBy != nil && !result.AnsweredBy.Known() {
		return errors.New("asks: malformed question read")
	}
	if r := result.Record; r != nil && (!ValidRecord(*r) || r.ID != id) {
		return errors.New("asks: mismatched question read")
	}
	return nil
}

// Word reports a printable id or option of at most 128 bytes.
func Word(s string) bool {
	return len(s) > 0 && len(s) <= 128 && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// retainedFactsQuestion reports a question whose record carries no text: its
// readers build the sentence from the facts the service retained with it.
func retainedFactsQuestion(key string) bool {
	return key == catalogue.ProgramReviewKey || key == catalogue.SetupModelsKey
}

// ValidRecord reports a complete question record, open or answered.
func ValidRecord(r wire.RecordMetadata) bool {
	if !Word(r.ID) || r.Asker == "" || r.Key == "" || r.Text == "" && !retainedFactsQuestion(r.Key) || len(r.Options) == 0 {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, r.Asked); err != nil {
		return false
	}
	if r.Option == "" {
		return r.Answered == "" && !r.Yes && !r.Kept
	}
	if _, err := time.Parse(time.RFC3339Nano, r.Answered); err != nil {
		return false
	}
	for _, option := range r.Options {
		if r.Option == option {
			return true
		}
	}
	return false
}
