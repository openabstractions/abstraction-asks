package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
)

// ResponderEffect completes the separate resource-rule effect of a recorded
// choice. The effect is invoked after the Book edit releases its lock.
type ResponderEffect func(context.Context, func() error, bool) (wire.ResponderEffectOutcome, string)

// AuthorizeResponder is trusted host composition. It examines the current
// service-owned record and admission scope, and may return a guarded effect.
// The receiving peer is rebound on each call and before the Book edit.
type AuthorizeResponder func(context.Context, *identity.Peer, asks.Record, string, string) (ResponderEffect, error)

// ErrResponderForbidden is the answerer rule's refusal (asks.ErrAnswererForbidden).
var ErrResponderForbidden = asks.ErrAnswererForbidden

func (h *Host) EnableResponder(authorize AuthorizeResponder) error {
	h.lifecycle.Lock()
	defer h.lifecycle.Unlock()
	if h.serving || h.ctx.Err() != nil || authorize == nil {
		return errors.New("asks: configure responder before Serve with authorization")
	}
	h.responder = authorize
	return nil
}

// EnableResponderPreparation configures the outer eligibility refresh before
// Serve. It runs once after native caller admission, before any responder Book
// read/edit. Its returned operation context reaches every inner authorization
// and effect. Nil configuration leaves existing hosts unchanged.
func (h *Host) EnableResponderPreparation(prepare func(context.Context) (context.Context, error)) error {
	h.lifecycle.Lock()
	defer h.lifecycle.Unlock()
	if h.serving || h.ctx.Err() != nil || prepare == nil {
		return errors.New("asks: configure responder preparation before Serve")
	}
	h.responderPreparation = prepare
	return nil
}

// EnableResponderAdmission sets the caller check before Serve. It runs after
// preparation, before any responder Book read or edit. Responder-wait uses its
// own enrollment check. Hosts may leave responder admission unset.
func (h *Host) EnableResponderAdmission(admit func(context.Context, *identity.Peer) error) error {
	h.lifecycle.Lock()
	defer h.lifecycle.Unlock()
	if h.serving || h.ctx.Err() != nil || admit == nil {
		return errors.New("asks: configure responder admission before Serve")
	}
	h.responderAdmission = admit
	return nil
}

// EnableResponderRefusal names callers refused by identity alone. Responder
// calls refuse them as forbidden before any preparation runs. refused learns
// whether the call is a responder wait.
func (h *Host) EnableResponderRefusal(refused func(*identity.Peer, bool) bool) error {
	h.lifecycle.Lock()
	defer h.lifecycle.Unlock()
	if h.serving || h.ctx.Err() != nil || refused == nil {
		return errors.New("asks: configure responder refusal before Serve")
	}
	h.responderRefusal = refused
	return nil
}

// errResponderIdentity is a refusal by the caller's identity alone.
var errResponderIdentity = fmt.Errorf("%w: caller identity", ErrResponderForbidden)

type responderReceiver struct {
	receiver
	ctx context.Context
}

func (r *responderReceiver) prepare(waiting bool) error {
	if r.host.responderRefusal != nil {
		peer, err := r.call.Peer()
		if err != nil || r.host.responderRefusal(peer, waiting) {
			return errResponderIdentity
		}
	}
	if r.host.responderPreparation == nil {
		return nil
	}
	if err := r.call.Recheck(); err != nil {
		return ErrResponderForbidden
	}
	if r.ctx.Err() != nil {
		return r.ctx.Err()
	}
	ctx, err := r.host.responderPreparation(r.ctx)
	if err != nil {
		return err
	}
	if ctx == nil {
		return errors.New("asks: responder preparation returned no context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.ctx = ctx
	return nil
}

func (r *responderReceiver) preparationRefused(err error) bool {
	return errors.Is(err, errResponderIdentity) || r.host.responderAdmission == nil && errors.Is(err, ErrResponderForbidden)
}

func (r *responderReceiver) checkCaller(waiting bool) error {
	if !waiting && r.host.responderAdmission == nil {
		return nil
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if _, _, err := r.scope(); err != nil || r.call.Recheck() != nil {
		return ErrResponderForbidden
	}
	peer, err := r.call.Peer()
	if err != nil {
		return ErrResponderForbidden
	}
	if waiting {
		enrolled, err := r.host.responderWait(r.ctx, peer)
		if err != nil {
			return err
		}
		if !enrolled {
			return ErrResponderForbidden
		}
		return r.ctx.Err()
	}
	if err := r.host.responderAdmission(r.ctx, peer); err != nil {
		return err
	}
	return r.ctx.Err()
}

func (r *responderReceiver) authorize(record asks.Record, scope, option string) (ResponderEffect, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	if _, _, err := r.scope(); err != nil || r.call.Recheck() != nil {
		return nil, ErrResponderForbidden
	}
	// Only the person answers a question about a box (ASK-B1) or one that
	// lets a script host use the person's models (ruling 40): no responder
	// lists, answers or is woken for it, whatever its grant.
	if r.host.responder == nil || asks.PersonOnly(record) {
		return nil, ErrResponderForbidden
	}
	peer, err := r.call.Peer()
	if err != nil {
		return nil, ErrResponderForbidden
	}
	return r.host.responder(r.ctx, peer, record, scope, option)
}

func responderPageRefusal(outcome wire.OperatorPageOutcome) wire.OperatorPage {
	return wire.OperatorPage{Outcome: outcome, Records: []wire.RecordMetadata{}}
}

func responderPageFailure(err error) wire.OperatorPageOutcome {
	if errors.Is(err, ErrResponderForbidden) {
		return wire.OperatorPageOutcomeForbidden
	}
	return wire.OperatorPageOutcomeUnavailable
}

// A responder sees the immutable trusted operation list. Stored/archival Text
// stays unchanged; this presentation never supplies authority to Answer.
func responderMetadata(record asks.Record) wire.RecordMetadata {
	meta := operatorMetadata(record)
	if p := record.TypedPermission; p != nil {
		var text strings.Builder
		text.WriteString("Program: " + p.Effect.Subject.Program + "\nAccount: " + p.Effect.Subject.Account)
		for _, d := range p.Display.Selections {
			text.WriteString("\n" + d.Operation + " — " + d.Target)
			if d.Disclosure != "" {
				text.WriteString("\n" + d.Disclosure)
			}
		}
		meta.Text = text.String()
	}
	return meta
}

func (r *responderReceiver) answerableOptions(entry asks.ScopedApplicationRecord) ([]string, error) {
	if !entry.Record.Pending() || entry.Scope == "" {
		return nil, nil
	}
	var options []string
	for _, option := range entry.Record.Options {
		if _, err := r.authorize(entry.Record, entry.Scope, option); err == nil {
			options = append(options, option)
		} else if !errors.Is(err, ErrResponderForbidden) {
			return nil, err
		}
	}
	return options, nil
}

func (r *responderReceiver) ListAnswerable(cursor string, limit int64) (wire.OperatorPage, error) {
	return r.listAnswerable(cursor, limit, false)
}

func (r *responderReceiver) listAnswerable(cursor string, limit int64, waiting bool) (wire.OperatorPage, error) {
	caller, _, err := r.scope()
	if err != nil || r.host.responder == nil {
		return responderPageRefusal(wire.OperatorPageOutcomeForbidden), nil
	}
	if len(cursor) > 256 || !utf8.ValidString(cursor) || limit < 1 || limit > 64 {
		return responderPageRefusal(wire.OperatorPageOutcomeInvalid), nil
	}
	if err := r.prepare(waiting); err != nil {
		if r.preparationRefused(err) {
			return responderPageRefusal(wire.OperatorPageOutcomeForbidden), nil
		}
		return responderPageRefusal(wire.OperatorPageOutcomeUnavailable), nil
	}
	if err := r.checkCaller(waiting); err != nil {
		return responderPageRefusal(responderPageFailure(err)), nil
	}
	finish := func(page wire.OperatorPage) (wire.OperatorPage, error) {
		if waiting {
			success := page.Outcome == wire.OperatorPageOutcomePage
			if r.host.responderAdmission == nil {
				// An existing custom host checks enrollment on the page before
				// ListWaiting filters it.
				if !success {
					return page, nil
				}
			} else if success {
				// ListWaiting makes the last check after reading live waiters.
				return page, nil
			}
		}
		if err := r.checkCaller(waiting); err != nil {
			return responderPageRefusal(responderPageFailure(err)), nil
		}
		return page, nil
	}
	entries, revision, err := r.host.book.ApplicationHistoryScoped()
	if err != nil {
		return finish(responderPageRefusal(wire.OperatorPageOutcomeUnavailable))
	}
	sum := sha256.Sum256([]byte(caller))
	prefix := r.host.operatorEpoch + ":" + hex.EncodeToString(sum[:]) + ":" + revision + ":"
	offset := 0
	if cursor != "" {
		word, ok := strings.CutPrefix(cursor, prefix)
		n, parseErr := strconv.Atoi(word)
		if !ok || parseErr != nil || n < 0 || n > len(entries) || strconv.Itoa(n) != word {
			return finish(responderPageRefusal(wire.OperatorPageOutcomeGap))
		}
		offset = n
	}
	page := wire.OperatorPage{Outcome: wire.OperatorPageOutcomePage, Records: []wire.RecordMetadata{}}
	used := 2048
	for offset < len(entries) && int64(len(page.Records)) < limit {
		entry := entries[offset]
		offset++
		options, err := r.answerableOptions(entry)
		if err != nil {
			return finish(responderPageRefusal(wire.OperatorPageOutcomeUnavailable))
		}
		if len(options) == 0 {
			continue
		}
		meta := responderMetadata(entry.Record)
		meta.Options = options
		data, e := json.Marshal(meta)
		cost := len(data) + 1024 + 32*len(meta.Options)
		if e != nil || cost > (256<<10)-2048 {
			return finish(responderPageRefusal(wire.OperatorPageOutcomeUnavailable))
		}
		if used+cost > 256<<10 {
			offset--
			break
		}
		used += cost
		page.Records = append(page.Records, meta)
	}
	page.Complete = offset == len(entries)
	if !page.Complete {
		page.Next = prefix + strconv.Itoa(offset)
	}
	// A revocation while composing a page must not disclose a now-unanswerable
	// record as actionable. Recheck every returned option before reply.
	for i := range page.Records {
		entry := entries[0]
		for _, candidate := range entries {
			if candidate.Record.ID == page.Records[i].ID {
				entry = candidate
				break
			}
		}
		for _, option := range page.Records[i].Options {
			if _, err := r.authorize(entry.Record, entry.Scope, option); err != nil {
				return finish(responderPageRefusal(wire.OperatorPageOutcomeGap))
			}
		}
	}
	return finish(page)
}

func (r *responderReceiver) Answer(id, option string) (wire.ResponderDecision, error) {
	result := wire.ResponderDecision{Outcome: wire.OperatorDecisionOutcomeUnavailable, Effect: wire.ResponderEffectOutcomeNone}
	if _, _, err := r.scope(); err != nil || r.host.responder == nil {
		result.Outcome = wire.OperatorDecisionOutcomeForbidden
		return result, nil
	}
	// The answer records its actor, the answering program the call bound
	// (ASK-O7, ASK-R5).
	peer, err := r.call.Peer()
	if err != nil {
		result.Outcome = wire.OperatorDecisionOutcomeForbidden
		return result, nil
	}
	answerer, err := identity.SubjectProgram(peer, listen.Program.Path)
	if err != nil {
		result.Outcome = wire.OperatorDecisionOutcomeForbidden
		return result, nil
	}
	if err := r.prepare(false); err != nil {
		if r.preparationRefused(err) {
			result.Outcome = wire.OperatorDecisionOutcomeForbidden
		}
		return result, nil
	}
	refused := func(err error) (wire.ResponderDecision, error) {
		if errors.Is(err, ErrResponderForbidden) {
			result.Outcome = wire.OperatorDecisionOutcomeForbidden
		}
		return result, nil
	}
	if err := r.checkCaller(false); err != nil {
		return refused(err)
	}
	var effect ResponderEffect
	var record asks.Record
	var outcome string
	wasPending, checked := false, false
	stored, found, err := r.host.book.ApplicationRecord(id)
	if err == nil {
		answer := r.host.book.AnswerApplicationAsResponder
		if found && stored.TypedPermission != nil {
			answer = r.host.book.AnswerTypedPermissionAsResponderAuthorized
		}
		record, outcome, err = answer(id, option, answerer, func(record asks.Record, scope string) error {
			checked = true
			wasPending = record.Pending()
			var e error
			effect, e = r.authorize(record, scope, option)
			return e
		})
	}
	if !checked {
		if err := r.checkCaller(false); err != nil {
			return refused(err)
		}
	}
	if err != nil {
		if checked && errors.Is(err, ErrResponderForbidden) {
			r.askAnswering()
		}
		return refused(err)
	}
	parsed, ok := wire.ParseOperatorDecisionOutcome(outcome)
	if !ok {
		return result, nil
	}
	result.Outcome = parsed
	if parsed == wire.OperatorDecisionOutcomeAnswered {
		meta := responderMetadata(record)
		result.Record = &meta
		if record.AnsweredBy == asks.AnsweredByResponder {
			r.notifyAnswered(record.ID, record.Answered.UnixMilli(), false)
		}
		if effect != nil {
			result.Effect, result.TargetOutcome = effect(r.ctx, r.call.Recheck, wasPending)
		}
	}
	return result, nil
}
