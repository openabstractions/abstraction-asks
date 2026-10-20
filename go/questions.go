package asks

import (
	"errors"
	"github.com/openabstractions/abstraction-asks/go/catalogue"
	"slices"
	"time"
)

type Option = catalogue.Option
type Question struct {
	Key     string
	Text    string
	About   string
	Options []Option
	// Closed offers exactly Options, without the Never every other catalogue
	// question adds.
	Closed bool
	// RuntimeBound marks a question whose answer acts only through state held
	// in the memory of the runtime that admitted it (ASK-S1: the protected
	// operation's ticket). A runtime that has just bound its endpoints
	// withdraws every pending one (Book.WithdrawRuntimeBound), so none is
	// answered after the state it was bound to is gone.
	RuntimeBound bool
}

var ErrUnknownQuestion = catalogue.ErrUnknownQuestion
var ErrUnknownOption = catalogue.ErrUnknownOption
var ErrBadSlot = catalogue.ErrBadSlot
var Never = catalogue.Never
var Questions = func() []Question {
	out := make([]Question, len(catalogue.Questions))
	for i, q := range catalogue.Questions {
		out[i] = Question(q)
	}
	return out
}()

const maxSlot = catalogue.MaxSlot

func validQuestionSlot(value string) bool { return catalogue.ValidQuestionSlot(value) }

const SelfRegisteredKey = catalogue.SelfRegisteredKey

// SelfRegisteredNoRequestsKey is catalogue.SelfRegisteredNoRequestsKey.
const SelfRegisteredNoRequestsKey = catalogue.SelfRegisteredNoRequestsKey

// SelfRegisteredSeparator is catalogue.SelfRegisteredSeparator.
const SelfRegisteredSeparator = catalogue.SelfRegisteredSeparator

// SelfRegisteredListHeader heads the requests of an app's question.
func SelfRegisteredListHeader(title string) string { return catalogue.SelfRegisteredListHeader(title) }

// SelfRegisteredLine is one request of an app's question in its Details.
func SelfRegisteredLine(words, purpose string) string {
	return catalogue.SelfRegisteredLine(words, purpose)
}

// IsSelfRegistered is catalogue.IsSelfRegistered.
func IsSelfRegistered(key string) bool { return catalogue.IsSelfRegistered(key) }

const AgentEnrollmentKey = catalogue.AgentEnrollmentKey
const AgentUpdateKey = catalogue.AgentUpdateKey
const SetupModelsKey = catalogue.SetupModelsKey
const ProgramReviewKey = catalogue.ProgramReviewKey

type ProgramReviewFacts = catalogue.ProgramReviewFacts
type ProgramReviewTarget = catalogue.ProgramReviewTarget

func ProgramReviewSlots(f ProgramReviewFacts) (map[string]string, error) {
	return catalogue.ProgramReviewSlots(f)
}
func ProgramReviewFactsFromSlots(slots map[string]string) (ProgramReviewFacts, error) {
	return catalogue.ProgramReviewFactsFromSlots(slots)
}
func ProgramReviewOptions(slots map[string]string) []string {
	return catalogue.ProgramReviewOptions(slots)
}

// ProgramReviewUnsignedChanged is catalogue.ProgramReviewUnsignedChanged.
const ProgramReviewUnsignedChanged = catalogue.ProgramReviewUnsignedChanged

func ProgramReviewUnsigned(slots map[string]string) (string, bool) {
	return catalogue.ProgramReviewUnsigned(slots)
}
func ProgramReviewPresentation(slots map[string]string) (title, instruction, details string, err error) {
	return catalogue.ProgramReviewPresentation(slots)
}

const FirstUseKey = catalogue.FirstUseKey
const SystemSecurityLogKey = catalogue.SystemSecurityLogKey
const PairingKey = catalogue.PairingKey
const PairedRunModelsKey = catalogue.PairedRunModelsKey
const ApplicationCommandOnceKey = catalogue.ApplicationCommandOnceKey
const RightsChangeKey = catalogue.RightsChangeKey

// MessagesFullToolsKey is the runtime's person-only S5 promotion question.
const MessagesFullToolsKey = catalogue.MessagesFullToolsKey

// EngineInstallKey is the runtime's person-only engine install question.
const EngineInstallKey = catalogue.EngineInstallKey

func Find(key string) (Question, bool) { q, ok := catalogue.Find(key); return Question(q), ok }

// retired reports whether key names a retired question, which no program may
// ask; Find still reads it for retained records.
func retired(key string) bool { return catalogue.Retired(key) }

// refusal is the question's first option that gives nothing and is not kept.
func (q Question) refusal() (Option, bool) {
	for _, o := range q.Options {
		if !o.Yes && !o.Kept {
			return o, true
		}
	}
	return Option{}, false
}
func SelfRegistered(key, about, text string) (string, string, bool) {
	return catalogue.SelfRegistered(key, about, text)
}
func FirstUse(key, about, text string) (string, string, string, bool) {
	return catalogue.FirstUse(key, about, text)
}
func RuntimeOnlyKey(key string) bool                 { return catalogue.RuntimeOnlyKey(key) }
func (q Question) Option(name string) (Option, bool) { return catalogue.Question(q).Option(name) }
func (q Question) OptionNames() []string             { return catalogue.Question(q).OptionNames() }
func (q Question) Render(a Ask) (string, error) {
	return catalogue.Question(q).Render(catalogue.Ask{Asker: a.Asker, Key: a.Key, Slots: a.Slots})
}
func (q Question) Summary(about string) string { return catalogue.Question(q).Summary(about) }

// WithdrawProgramReview retires one service-owned in-memory review occurrence.
// It has no IPC surface and accepts neither application-origin nor other keys.
// Answered history is retained; a withdrawn pending occurrence cannot answer.
func (b *Book) WithdrawProgramReview(id string) (bool, error) {
	if id == "" {
		return false, errors.New("asks: runtime review occurrence required")
	}
	record, outcome, err := b.retireApplicationSelected(id, nil, true, func(record Record) bool {
		q, ok := Find(record.Key)
		return record.Key == ProgramReviewKey && record.AskerProgram == "" && ok && q.RuntimeBound && RuntimeOnlyKey(q.Key)
	})
	return record.ID == id && outcome == "retired", err
}

// WithdrawProgramReviewPredecessor retires only the exact native PROGRAM
// question whose current directory approval the service rechecks atomically.
func (b *Book) WithdrawProgramReviewPredecessor(id, programSlot string, authorize func() error) (bool, error) {
	if id == "" || programSlot == "" || authorize == nil {
		return false, errors.New("asks: current program review custody required")
	}
	record, outcome, err := b.retireApplicationSelected(id, authorize, true, func(record Record) bool {
		q, ok := Find(record.Key)
		return ok && catalogue.IsSelfRegistered(record.Key) && RuntimeOnlyKey(q.Key) && record.AskerProgram == "" && record.Content != nil && record.About == programSlot && record.Content.Slots["program"] == programSlot
	})
	return record.ID == id && outcome == "retired", err
}

func (b *Book) WithdrawRuntimeBound() ([]Record, error) {
	if !b.application {
		return nil, errors.New("asks: application Book required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	// The own Book withdraws them in OpenAfterRights.
	if b.rightsUnknown {
		return nil, nil
	}
	withdrawn, err := b.withdrawRuntimeBoundHeld()
	if err != nil {
		return nil, err
	}
	for _, r := range withdrawn {
		b.settle(r.ID)
	}
	return withdrawn, nil
}

func (b *Book) withdrawRuntimeBoundHeld() ([]Record, error) {
	var withdrawn []Record
	unchanged := errors.New("asks: nothing runtime-bound pending")
	err := b.changeApplicationHeld(nil, func(f *book) error {
		kept := f.Asks[:0]
		for _, r := range f.Asks {
			if q, ok := Find(r.Key); ok && q.RuntimeBound && r.Pending() || catalogue.Retired(r.Key) && r.Pending() {
				withdrawn = append(withdrawn, *r)
				continue
			}
			kept = append(kept, r)
		}
		if len(withdrawn) == 0 {
			return unchanged
		}
		f.Asks = kept
		return nil
	})
	if errors.Is(err, unchanged) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return withdrawn, nil
}

// WithdrawPendingPermissions withdraws every open first-use permission
// question of account whose permission match selects, and returns them.
func (b *Book) WithdrawPendingPermissions(account string, match func(PermissionRequest) bool) ([]Record, error) {
	if !b.application || match == nil {
		return nil, errors.New("asks: application Book and match required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var withdrawn []Record
	unchanged := errors.New("asks: no matching permission question pending")
	err := b.changeApplication(func(f *book) error {
		kept := f.Asks[:0]
		for _, r := range f.Asks {
			if p, ok := PermissionForRecord(account, *r); ok && r.Pending() && match(p) {
				withdrawn = append(withdrawn, *r)
				continue
			}
			kept = append(kept, r)
		}
		if len(withdrawn) == 0 {
			return unchanged
		}
		f.Asks = kept
		f.Admissions = slices.DeleteFunc(f.Admissions, func(a applicationAdmission) bool {
			return slices.ContainsFunc(withdrawn, func(r Record) bool { return r.ID == a.ID })
		})
		return nil
	})
	if errors.Is(err, unchanged) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, r := range withdrawn {
		b.settle(r.ID)
	}
	return withdrawn, nil
}

// KeepProgramReviewAuthorized records the operator's keep on a runtime
// program review that the operator answered not_now, after the person gave
// the same yes elsewhere. A pending review is answered through the ordinary
// operator answer. Any other record, answer or option is left as it is and
// reports false. Trusted service admission is rechecked inside the edit.
func (b *Book) KeepProgramReviewAuthorized(id string, authorize func() error) (bool, error) {
	if !b.application {
		return false, errors.New("asks: application Book required")
	}
	if !ValidRequestKey(id) || authorize == nil {
		return false, errors.New("asks: runtime review occurrence required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	unchanged := errors.New("asks: review keeps its answer")
	err := b.changeApplication(func(f *book) error {
		i := f.index(id)
		if i < 0 {
			return unchanged
		}
		r := f.Asks[i]
		q, ok := Find(r.Key)
		if r.Key != ProgramReviewKey || r.AskerProgram != "" || !ok || !q.RuntimeBound || r.Pending() ||
			r.AnsweredBy != AnsweredByOperator || r.Option != "not_now" {
			return unchanged
		}
		o, ok := q.Option("keep")
		if !ok {
			return unchanged
		}
		if err := authorize(); err != nil {
			return err
		}
		r.Option, r.Yes, r.Kept, r.Answered, r.Answerer = o.Name, o.Yes, o.Kept, time.Now().UTC(), ""
		f.recordAnswer(questionAnswerEntry(*r), b.clock().UnixMilli(), r.Content)
		return nil
	})
	if errors.Is(err, unchanged) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	b.settle(id)
	return true, nil
}
