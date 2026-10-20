package client

import (
	"context"
	"encoding/json"
	"errors"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	presenter "github.com/openabstractions/abstraction-asks/go/abstraction/asks/presenter"
	"github.com/openabstractions/abstraction-asks/go/catalogue"
	"github.com/openabstractions/abstraction-asks/go/typedpermission"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Operator struct{ transport listen.FrameClient }

// NewOperatorWithTransport retains the caller's endpoint, server trust and waiting limits.
func NewOperatorWithTransport(transport listen.FrameClient) *Operator {
	return &Operator{transport: transport.WithDefaults(5*time.Second, 1<<20)}
}
func (c *Operator) ListQuestionsContext(ctx context.Context, cursor string, limit int64) (wire.OperatorPage, error) {
	if err := ctx.Err(); err != nil {
		return wire.OperatorPage{}, err
	}
	if len(cursor) > 256 || !utf8.ValidString(cursor) || limit < 1 || limit > 64 {
		return wire.OperatorPage{}, errors.New("asks: invalid history range")
	}
	page, err := wire.NewQuestionOperatorClient(c.transport.WithContext(ctx)).ListQuestions(cursor, limit)
	if err != nil {
		return wire.OperatorPage{}, err
	}
	if page.Outcome != wire.OperatorPageOutcomePage {
		if len(page.Records) != 0 || page.Next != "" || page.Complete {
			return wire.OperatorPage{}, errors.New("asks: malformed history refusal")
		}
		return page, nil
	}
	if int64(len(page.Records)) > limit || len(page.Next) > 256 || page.Complete != (page.Next == "") || (!page.Complete && (len(page.Records) == 0 || page.Next == cursor)) {
		return wire.OperatorPage{}, errors.New("asks: malformed history page")
	}
	ids := map[string]bool{}
	// Reserve envelope/cursor and pretty-encoding overhead in addition to compact records.
	used := 2048
	// A record that cannot be read is left out with one log line; the other
	// records, the cursor and the page's completeness stay as the service
	// sent them.
	kept := make([]wire.RecordMetadata, 0, len(page.Records))
	for _, record := range page.Records {
		if !validOperatorRecord(record) || ids[record.ID] {
			why := "invalid"
			if ids[record.ID] {
				why = "repeated id"
			}
			slog.Warn("asks: a question record cannot be read; it is left out of the list", "id", record.ID, "key", record.Key, "cause", why)
			continue
		}
		data, e := json.Marshal(record)
		if e != nil {
			return wire.OperatorPage{}, e
		}
		used += len(data) + 1024 + 32*len(record.Options)
		if used > 256<<10 {
			return wire.OperatorPage{}, errors.New("asks: oversized history page")
		}
		ids[record.ID] = true
		kept = append(kept, record)
	}
	page.Records = kept
	return page, nil
}

// AnswerQuestionContext never retries. After a transport error, inspect history
// or explicitly retry the same ID/option; the decision may already be recorded.
func (c *Operator) AnswerQuestionContext(ctx context.Context, id, option string) (wire.OperatorDecision, error) {
	if err := ctx.Err(); err != nil {
		return wire.OperatorDecision{}, err
	}
	if !operatorWord(id) || !operatorWord(option) {
		return wire.OperatorDecision{}, errors.New("asks: invalid answer")
	}
	result, err := wire.NewQuestionOperatorClient(c.transport.WithContext(ctx)).AnswerQuestion(id, option)
	return checkedDecision(result, err, id, option)
}

// AnswerQuestionIfPendingContext records option only while the question is
// still pending (ASK-O8). An answered question is conflict, the same option
// included. It never retries: after a transport error, inspect history; an
// explicit retry of an answer that landed reads conflict.
func (c *Operator) AnswerQuestionIfPendingContext(ctx context.Context, id, option string) (wire.OperatorDecision, error) {
	if err := ctx.Err(); err != nil {
		return wire.OperatorDecision{}, err
	}
	if !operatorWord(id) || !operatorWord(option) {
		return wire.OperatorDecision{}, errors.New("asks: invalid answer")
	}
	result, err := wire.NewQuestionOperatorClient(c.transport.WithContext(ctx)).AnswerQuestionIfPending(id, option)
	return checkedDecision(result, err, id, option)
}

func checkedDecision(result wire.OperatorDecision, err error, id, option string) (wire.OperatorDecision, error) {
	if err != nil {
		return wire.OperatorDecision{}, err
	}
	if (result.Outcome == wire.OperatorDecisionOutcomeAnswered) != (result.Record != nil) {
		return wire.OperatorDecision{}, errors.New("asks: malformed operator result")
	}
	if r := result.Record; r != nil && (!validOperatorRecord(*r) || r.ID != id || r.Option != option) {
		return wire.OperatorDecision{}, errors.New("asks: mismatched operator answer")
	}
	return result, nil
}

// RetireQuestionContext never retries. After a transport error, inspect history
// or explicitly retry the same ID; retirement may already be recorded.
func (c *Operator) RetireQuestionContext(ctx context.Context, id string) (wire.OperatorRetirement, error) {
	if err := ctx.Err(); err != nil {
		return wire.OperatorRetirement{}, err
	}
	if !operatorWord(id) {
		return wire.OperatorRetirement{}, errors.New("asks: invalid retirement")
	}
	result, err := wire.NewQuestionOperatorClient(c.transport.WithContext(ctx)).RetireQuestion(id)
	if err != nil {
		return wire.OperatorRetirement{}, err
	}
	if r := result.Record; r != nil && (result.Outcome != wire.OperatorRetirementOutcomeRetired || !validOperatorRecord(*r) || r.ID != id) {
		return wire.OperatorRetirement{}, errors.New("asks: malformed operator retirement")
	}
	return result, nil
}

func (c *Operator) ReadAttributedQuestionContext(ctx context.Context, id string) (wire.AttributedQuestion, error) {
	if err := ctx.Err(); err != nil {
		return wire.AttributedQuestion{}, err
	}
	if !operatorWord(id) {
		return wire.AttributedQuestion{}, errors.New("asks: invalid question id")
	}
	result, err := wire.NewQuestionOperatorClient(c.transport.WithContext(ctx)).ReadAttributedQuestion(id)
	if err != nil {
		return wire.AttributedQuestion{}, err
	}
	if err := validateQuestionRead(result.Question, id); err != nil {
		return wire.AttributedQuestion{}, err
	}
	if result.Answerer != "" && (result.Question.AnsweredBy == nil || *result.Question.AnsweredBy != wire.AnswererResponder || !identity.ValidSubjectProgram(result.Answerer)) ||
		result.Question.Outcome != wire.OperatorQuestionOutcomeFound && result.Answerer != "" {
		return wire.AttributedQuestion{}, errors.New("asks: malformed attributed question")
	}
	return result, nil
}

func validateQuestionRead(result wire.OperatorQuestion, id string) error {
	found := result.Outcome == wire.OperatorQuestionOutcomeFound
	program := result.ProgramDescription != "" || result.ProgramOriginalName != ""
	if found != (result.Record != nil) || !found && (result.Publisher != "" || result.PublisherTrusted || result.AnsweredBy != nil || program) ||
		program && !result.PublisherTrusted ||
		found && result.Record.Option == "" && result.AnsweredBy != nil || result.AnsweredBy != nil && !result.AnsweredBy.Known() {
		return errors.New("asks: malformed question read")
	}
	if r := result.Record; r != nil && (!validOperatorRecord(*r) || r.ID != id) {
		return errors.New("asks: mismatched question read")
	}
	return nil
}

func validateDetails(result wire.QuestionDetails, id string) error {
	return typedpermission.CheckQuestionDetails(result, id, nativePermissionValidators())
}

// ReadQuestionAskerContext reads trusted occurrence details with
// the bound program that asked it (ASK-O11). The record's asker must be the
// program's derived display name; only found carries a program.
func (c *Operator) ReadQuestionAskerContext(ctx context.Context, id string) (wire.QuestionAsker, error) {
	if err := ctx.Err(); err != nil {
		return wire.QuestionAsker{}, err
	}
	if !operatorWord(id) {
		return wire.QuestionAsker{}, errors.New("asks: invalid question id")
	}
	result, err := wire.NewQuestionOperatorClient(c.transport.WithContext(ctx)).ReadQuestionAsker(id)
	if err != nil {
		return wire.QuestionAsker{}, err
	}
	if err := validateDetails(result.Details, id); err != nil {
		return wire.QuestionAsker{}, err
	}
	if err := validateAskerProgram(result.Details, result.Program); err != nil {
		return wire.QuestionAsker{}, err
	}
	return result, nil
}

// validateAskerProgram checks a reported asker program against the record it
// came with: a clean absolute path whose display name is the record's asker.
func validateAskerProgram(details wire.QuestionDetails, program string) error {
	return typedpermission.CheckAskerProgram(details, program, nativePermissionValidators())
}

func operatorWord(s string) bool {
	return len(s) > 0 && len(s) <= 128 && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// retainedFactsQuestion reports a question whose record carries no text: its
// readers build the sentence from the facts the service retained with it.
func retainedFactsQuestion(key string) bool {
	return key == catalogue.ProgramReviewKey || key == catalogue.SetupModelsKey
}

func validOperatorRecord(r wire.RecordMetadata) bool {
	if !operatorWord(r.ID) || r.Asker == "" || r.Key == "" || r.Text == "" && !retainedFactsQuestion(r.Key) || len(r.Options) == 0 {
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

type (
	OccurrenceChange       = wire.OccurrenceChange
	OccurrenceChangePage   = wire.OccurrenceChangePage
	OccurrenceKind         = wire.OccurrenceKind
	OccurrenceState        = wire.OccurrenceState
	NotificationChangePage = wire.NotificationChangePage
	LeaseObservation       = presenter.LeaseObservation
)

const (
	OccurrenceKindQuestion   = wire.OccurrenceKindQuestion
	OccurrenceKindPermission = wire.OccurrenceKindPermission
	OccurrenceKindChoice     = wire.OccurrenceKindChoice

	OccurrenceStatePending   = wire.OccurrenceStatePending
	OccurrenceStateAnswered  = wire.OccurrenceStateAnswered
	OccurrenceStateEnforced  = wire.OccurrenceStateEnforced
	OccurrenceStateWithdrawn = wire.OccurrenceStateWithdrawn
	OccurrenceStateExpired   = wire.OccurrenceStateExpired
)

// OccurrenceKindValues returns every member of OccurrenceKind in declaration order, in a new slice.
func OccurrenceKindValues() []OccurrenceKind { return wire.OccurrenceKindValues() }

// OccurrenceStateValues returns every member of OccurrenceState in declaration order, in a new slice.
func OccurrenceStateValues() []OccurrenceState { return wire.OccurrenceStateValues() }

func validObserve(cursor string, waitMS int64) bool {
	return len(cursor) <= 256 && utf8.ValidString(cursor) && waitMS >= 0 && waitMS <= 30000
}

// ObserveContext waits at most waitMS for changes after cursor to the
// questions, permissions and choices this operator lists (ASK-O18). An empty
// cursor reads every pending occurrence. An earlier service answers
// unknown_method.
func (c *Operator) ObserveContext(ctx context.Context, cursor string, waitMS int64) (OccurrenceChangePage, error) {
	if err := ctx.Err(); err != nil {
		return OccurrenceChangePage{}, err
	}
	if !validObserve(cursor, waitMS) {
		return OccurrenceChangePage{}, errors.New("asks: invalid observation")
	}
	result, err := wire.NewQuestionOperatorClient(c.transport.WithWait(time.Duration(waitMS)*time.Millisecond).WithContext(ctx)).Observe(cursor, waitMS)
	if err != nil {
		return OccurrenceChangePage{}, err
	}
	if result.Outcome != wire.OperatorPageOutcomePage && (len(result.Changes) != 0 || result.Next != "") ||
		result.Outcome == wire.OperatorPageOutcomePage && result.Next == "" {
		return OccurrenceChangePage{}, errors.New("asks: malformed question changes")
	}
	return result, nil
}

// ObserveContext waits at most waitMS for notification changes after cursor
// (ASK-O18). An empty cursor reads every scheduled and posted notification.
func (c *NotificationOperator) ObserveContext(ctx context.Context, cursor string, waitMS int64) (NotificationChangePage, error) {
	if err := ctx.Err(); err != nil {
		return NotificationChangePage{}, err
	}
	if !validObserve(cursor, waitMS) {
		return NotificationChangePage{}, errors.New("asks: invalid observation")
	}
	result, err := wire.NewNotificationOperatorClient(c.transport.WithWait(time.Duration(waitMS)*time.Millisecond).WithContext(ctx)).Observe(cursor, waitMS)
	if err != nil {
		return NotificationChangePage{}, err
	}
	if result.Outcome != wire.OperatorPageOutcomePage && (len(result.Records) != 0 || len(result.Removed) != 0 || result.Next != "") ||
		result.Outcome == wire.OperatorPageOutcomePage && result.Next == "" {
		return NotificationChangePage{}, errors.New("asks: malformed notification changes")
	}
	return result, nil
}

// ObserveLeaseContext waits at most waitMS while another lease holds this
// session's presentation slot (presenter@1). lease names the occurrence the
// caller will claim, or is empty.
func (c *Operator) ObserveLeaseContext(ctx context.Context, lease, cursor string, waitMS int64) (LeaseObservation, error) {
	if err := ctx.Err(); err != nil {
		return LeaseObservation{}, err
	}
	if len(lease) > 128 || len(cursor) > 128 || waitMS < 0 || waitMS > 30000 {
		return LeaseObservation{}, errors.New("asks: invalid lease observation")
	}
	return presenter.NewPresenterClient(c.transport.WithWait(time.Duration(waitMS)*time.Millisecond).WithContext(ctx)).ObserveLease(lease, cursor, waitMS)
}
