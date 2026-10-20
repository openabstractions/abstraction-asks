package application

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	waitwire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/responderwait"
	"github.com/openabstractions/abstraction-identity/listen"
	watch "github.com/openabstractions/abstraction-watch/go"
)

type responderWaitDigest [sha256.Size]byte

func (h *Host) signResponderWait(tag, scope string, payload []byte) responderWaitDigest {
	mac := hmac.New(sha256.New, h.presentationKey[:])
	mac.Write([]byte("asks/responder-wait/" + tag + "\x00" + h.operatorEpoch + "\x00" + scope + "\x00"))
	mac.Write(payload)
	return responderWaitDigest(mac.Sum(nil))
}

func (h *Host) responderWaitCursor(scope, revision string, set responderWaitDigest) string {
	var token [3 * sha256.Size]byte
	revisionTag := h.signResponderWait("revision", scope, []byte(revision))
	copy(token[:sha256.Size], set[:])
	copy(token[sha256.Size:], revisionTag[:])
	tag := h.signResponderWait("cursor", scope, token[:2*sha256.Size])
	copy(token[2*sha256.Size:], tag[:])
	return base64.RawURLEncoding.EncodeToString(token[:])
}

func (h *Host) readResponderWaitCursor(scope, value string) (responderWaitDigest, bool) {
	if value == "" {
		return responderWaitDigest{}, true
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || len(raw) != 3*sha256.Size {
		return responderWaitDigest{}, false
	}
	tag := h.signResponderWait("cursor", scope, raw[:2*sha256.Size])
	if !hmac.Equal(raw[2*sha256.Size:], tag[:]) {
		return responderWaitDigest{}, false
	}
	return responderWaitDigest(raw[:sha256.Size]), true
}

type responderObservationViews struct {
	Waiting    []string
	Answerable []wire.RecordMetadata
	Choices    []wire.AnswerableChoice
}

func (r *responderWaitReceiver) observeSelection(scope string) (responderWaitDigest, string, time.Time, error) {
	snapshot, err := r.host.book.ResponderObservation()
	if err != nil {
		return responderWaitDigest{}, "", time.Time{}, err
	}
	var views responderObservationViews
	var expiry time.Time
	noteExpiry := func(at time.Time) {
		if !at.IsZero() && (expiry.IsZero() || at.Before(expiry)) {
			expiry = at
		}
	}
	visibleQuestions := make(map[string]bool)
	for _, question := range r.observedQuestions(snapshot.Questions, true) {
		if snapshot.LiveWaits[question.ID] {
			views.Waiting = append(views.Waiting, question.ID)
			visibleQuestions[question.ID] = true
		}
	}
	views.Answerable = r.observedQuestions(snapshot.Questions, false)
	for _, question := range views.Answerable {
		visibleQuestions[question.ID] = true
	}
	for _, question := range snapshot.Questions {
		if visibleQuestions[question.Record.ID] {
			noteExpiry(r.host.book.PendingUntil(question.Record))
		}
	}
	if snapshot.ChoicesAvailable {
		views.Choices = r.observedChoices(snapshot.Choices)
		for _, choice := range views.Choices {
			noteExpiry(time.UnixMilli(choice.PendingUntilMs))
		}
	}
	slices.Sort(views.Waiting)
	slices.SortFunc(views.Answerable, func(a, b wire.RecordMetadata) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(views.Choices, func(a, b wire.AnswerableChoice) int { return strings.Compare(a.ID, b.ID) })
	data, err := json.Marshal(views)
	if err != nil {
		return responderWaitDigest{}, "", time.Time{}, err
	}
	return r.host.signResponderWait("set", scope, data), snapshot.Revision, expiry, nil
}

func (r *responderWaitReceiver) observedQuestions(entries []asks.ScopedApplicationRecord, waiting bool) []wire.RecordMetadata {
	if r.checkCaller(waiting) != nil {
		return nil
	}
	var rows []wire.RecordMetadata
	var selected []asks.ScopedApplicationRecord
	for _, entry := range entries {
		options, err := r.answerableOptions(entry)
		if err != nil {
			return nil
		}
		if len(options) == 0 {
			continue
		}
		meta := responderMetadata(entry.Record)
		meta.Options = options
		data, err := json.Marshal(meta)
		if err != nil || len(data)+1024+32*len(options) > (256<<10)-2048 {
			return nil
		}
		rows = append(rows, meta)
		selected = append(selected, entry)
	}
	for i, entry := range selected {
		for _, option := range rows[i].Options {
			if _, err := r.authorize(entry.Record, entry.Scope, option); err != nil {
				return nil
			}
		}
	}
	if r.checkCaller(waiting) != nil {
		return nil
	}
	return rows
}

func (r *responderWaitReceiver) observedChoices(candidates []asks.ChoiceCandidate) []wire.AnswerableChoice {
	if r.host.choiceResponder == nil || r.checkCaller(false) != nil {
		return nil
	}
	var rows []wire.AnswerableChoice
	var selected []asks.ChoiceCandidate
	for _, candidate := range candidates {
		if _, err := r.authorizeChoice(candidate); err != nil {
			if errors.Is(err, ErrResponderForbidden) {
				continue
			}
			return nil
		}
		choice := answerableChoice(candidate)
		data, err := json.Marshal(choice)
		if err != nil || len(data)+1024 > (256<<10)-2048 {
			return nil
		}
		rows = append(rows, choice)
		selected = append(selected, candidate)
	}
	for _, candidate := range selected {
		if _, err := r.authorizeChoice(candidate); err != nil {
			return nil
		}
	}
	if r.checkCaller(false) != nil {
		return nil
	}
	return rows
}

func responderWaitFailure(err error) waitwire.WaitingChange {
	if errors.Is(err, ErrResponderForbidden) {
		return waitwire.WaitingChange{Outcome: waitwire.OutcomeForbidden}
	}
	return waitwire.WaitingChange{Outcome: waitwire.OutcomeUnavailable}
}

func (r *responderWaitReceiver) Observe(cursor string, waitMs int64) (waitwire.WaitingChange, error) {
	scope, _, err := r.scope()
	if err != nil || r.host.responder == nil || r.host.responderWait == nil {
		return waitwire.WaitingChange{Outcome: waitwire.OutcomeForbidden}, nil
	}
	if len(cursor) > 256 || !utf8.ValidString(cursor) || waitMs < 0 || waitMs > watch.MaxWait.Milliseconds() {
		return waitwire.WaitingChange{Outcome: waitwire.OutcomeInvalid}, nil
	}
	previous, known := r.host.readResponderWaitCursor(scope, cursor)
	lifetime := r.ctx
	wait := time.Duration(waitMs) * time.Millisecond
	capacity := true
	if cursor == "" || !known {
		wait = 0
	}
	if _, parked := watch.ParkedWaitBudget(lifetime, wait); parked {
		// Leave room for ordinary calls while this endpoint serves
		// undated observations.
		select {
		case r.host.responderParked <- struct{}{}:
			defer func() { <-r.host.responderParked }()
		default:
			// Still run the ordinary caller check before answering a refusal.
			wait, capacity = 0, false
		}
	}
	var result waitwire.WaitingChange
	var expiry time.Time
	outcome, err := r.host.book.ChangeGate().Wait(lifetime, wait, watch.Probe{
		Read: func() (bool, error) {
			r.ctx = lifetime
			if err := r.prepare(true); err != nil {
				if r.preparationRefused(err) {
					return false, ErrResponderForbidden
				}
				return false, errors.New("asks: responder observation preparation unavailable")
			}
			if err := r.checkCaller(true); err != nil {
				return false, err
			}
			if !known {
				result = waitwire.WaitingChange{Outcome: waitwire.OutcomeGap}
				return true, nil
			}
			set, revision, nextExpiry, err := r.observeSelection(scope)
			if err != nil {
				return false, err
			}
			expiry = nextExpiry
			if cursor != "" && set == previous {
				if !capacity {
					result = waitwire.WaitingChange{Outcome: waitwire.OutcomeUnavailable}
					return true, nil
				}
				// An unrelated Book edit must neither change this token nor
				// make the delegated observer answer.
				result = waitwire.WaitingChange{Outcome: waitwire.OutcomePage, Next: cursor}
				return false, nil
			}
			result = waitwire.WaitingChange{Outcome: waitwire.OutcomePage, Next: r.host.responderWaitCursor(scope, revision, set)}
			return true, nil
		},
		Recheck:  func() error { return r.checkCaller(true) },
		Deadline: func() time.Time { return expiry },
	})
	if err != nil {
		return responderWaitFailure(err), nil
	}
	if outcome == watch.Busy || outcome == watch.Failed {
		return waitwire.WaitingChange{Outcome: waitwire.OutcomeUnavailable}, nil
	}
	return result, nil
}

func (h *Host) exchangeParkedResponderWait(call *listen.FramedCall, contract string) error {
	dispatch := &waitwire.ResponderWaitDispatcher{HandlerFor: func(ctx context.Context) waitwire.ResponderWait {
		return &responderWaitReceiver{responderReceiver{receiver: receiver{host: h, call: call}, ctx: ctx}}
	}}
	if contract != dispatch.ServiceContract() || h.responderChanges == nil {
		return waitwire.DispatchError("unknown_field")
	}
	reply, err := dispatch.ExchangeParkedFrame(call.Frame, func(timeoutMs *int64) (context.Context, context.CancelFunc, error) {
		end, err := call.AdmitParkedObservation(h.ctx, timeoutMs, 35*time.Second)
		if err != nil {
			return nil, nil, err
		}
		var ctx context.Context
		var cancel context.CancelFunc
		if end.IsZero() {
			ctx, cancel = context.WithCancel(call.WaitContext())
		} else {
			ctx, cancel = context.WithDeadline(call.WaitContext(), end)
		}
		return watch.WithParkedWait(ctx, time.Time{}), cancel, nil
	})
	if err == nil {
		err = call.Reply(reply)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	return err
}
