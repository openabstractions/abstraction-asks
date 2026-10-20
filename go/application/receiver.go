package application

import (
	"errors"
	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
)

type receiver struct {
	host *Host
	call *listen.FramedCall
}

// callerScope derives the admission subject from the receiving account and
// the bound program (ASK-A1). It returns the scope and that program, the
// clean absolute path the platform proved; records keep the program and
// derive their display name from it (asks.AskerDisplay).
func callerScope(p *identity.Peer, owner string) (string, string, error) {
	if p == nil {
		return "", "", errors.New("asks: caller required")
	}
	s, verdict := identity.AdmitOwner(p, identity.Need{User: listen.Program.User}, owner)
	if verdict == identity.OwnerOtherAccount {
		return "", "", errors.New("asks: caller account refused")
	}
	if verdict != identity.OwnerAdmitted {
		return "", "", errors.New("asks: caller identity required")
	}
	// A process inside an OA box is scoped by its box, never by its image:
	// two boxes of one app see neither each other's questions nor those of
	// the image run outside a box (ID-O1).
	path, e := identity.ScopeProgram(p, listen.Program.Path)
	if e != nil {
		return "", "", errors.New("asks: bound program required")
	}
	return asks.ApplicationOwnerProgramScope(s.AccountKind, s.Account, path), path, nil
}
func (r *receiver) scope() (string, string, error) {
	p, e := r.call.Peer()
	if e != nil {
		return "", "", e
	}
	return r.host.peerScope(p)
}

// peerScope is callerScope with the serving scope kept to the process the
// host admits there (EnableServingScope). Every other process of that
// executable gets the image scope, one for all of them.
func (h *Host) peerScope(p *identity.Peer) (string, string, error) {
	scope, path, err := callerScope(p, h.owner)
	if err != nil {
		return "", "", err
	}
	h.lifecycle.Lock()
	reserved, serving := h.servingScope, h.servingProcess
	h.lifecycle.Unlock()
	if reserved == "" || scope != reserved || serving != nil && serving(p) {
		return scope, path, nil
	}
	s, verdict := identity.AdmitOwner(p, identity.Need{User: listen.Program.User}, h.owner)
	if verdict != identity.OwnerAdmitted {
		return "", "", errors.New("asks: caller identity required")
	}
	return asks.ApplicationImageScope(s.AccountKind, s.Account, path), path, nil
}

// EnableServingScope keeps scope, the owner scope the composing runtime asks
// in itself, to the process serving admits: the serving runtime. Every
// process started from the same executable shares that scope by derivation;
// each other one gets asks.ApplicationImageScope instead, and a native
// subject bound from that executable reaches no record in scope
// (asks.Book.ReserveOwnerScope). A nil serving admits no peer there. Call it
// before Serve.
func (h *Host) EnableServingScope(scope string, serving func(*identity.Peer) bool) error {
	h.lifecycle.Lock()
	defer h.lifecycle.Unlock()
	if h.serving || h.ctx.Err() != nil || scope == "" {
		return errors.New("asks: configure the serving scope before Serve")
	}
	h.servingScope, h.servingProcess = scope, serving
	h.book.ReserveOwnerScope(scope)
	return nil
}
func observation(record asks.Record, outcome string, e error) wire.QuestionObservation {
	if e != nil {
		return wire.QuestionObservation{Outcome: wire.ObservationOutcomeUnavailable}
	}
	parsed, ok := wire.ParseObservationOutcome(outcome)
	if !ok {
		parsed = wire.ObservationOutcomeUnavailable
	}
	result := wire.QuestionObservation{Outcome: parsed}
	if parsed == wire.ObservationOutcomePending || parsed == wire.ObservationOutcomeAnswered {
		result.Answer = &wire.Answer{ID: record.ID, Pending: record.Pending(), Option: record.Option, Yes: record.Yes, Kept: record.Kept}
	}
	return result
}
func (r *receiver) Ask(q wire.ApplicationQuestion) (wire.QuestionObservation, error) {
	if asks.RuntimeOnlyKey(q.Key) {
		return wire.QuestionObservation{Outcome: wire.ObservationOutcomeForbidden}, nil
	}
	scope, program, e := r.scope()
	if e != nil {
		return wire.QuestionObservation{Outcome: wire.ObservationOutcomeForbidden}, nil
	}
	r.host.lifecycle.Lock()
	policy, resolveBox, admitBox := r.host.askPolicy, r.host.resolveBox, r.host.admitBox
	r.host.lifecycle.Unlock()
	if policy != nil {
		peer, err := r.call.Peer()
		if err != nil {
			return wire.QuestionObservation{Outcome: wire.ObservationOutcomeForbidden}, nil
		}
		ctx := r.call.WaitContext()
		err = policy(ctx, peer, q.Key)
		if errors.Is(err, ErrAskPolicyUnavailable) || (err == nil && ctx.Err() != nil) {
			return wire.QuestionObservation{Outcome: wire.ObservationOutcomeUnavailable}, nil
		}
		if err != nil || r.call.Recheck() != nil {
			return wire.QuestionObservation{Outcome: wire.ObservationOutcomeForbidden}, nil
		}
	}
	// The publisher is the code signer of the peer this call bound (ASK-A6).
	publisher := asks.Publisher{}
	if peer, err := r.call.Peer(); err == nil {
		if code, proof := peer.Code.Get(); proof > identity.ProofNone {
			publisher = asks.CodePublisher(code)
		}
	}
	if asks.AboutBox(q.Key) {
		// A question about a box names the box the host recorded, and the
		// record shows how the person knows it (ASK-B1). A box asking about
		// a box names itself, and the service fills in its own subject.
		subject := q.Slots["box"]
		peer, err := r.call.Peer()
		if own, boxed := identity.BoxSubjectOf(peer); err == nil && boxed && subject == "" {
			subject = own
			slots := make(map[string]string, len(q.Slots)+1)
			for name, value := range q.Slots {
				slots[name] = value
			}
			slots["box"] = own
			q.Slots = slots
		}
		if resolveBox == nil || err != nil || !identity.ValidOneBoxSubject(subject) {
			return wire.QuestionObservation{Outcome: wire.ObservationOutcomeForbidden}, nil
		}
		ctx := r.call.WaitContext()
		box, err := resolveBox(ctx, peer, subject)
		if errors.Is(err, ErrAskPolicyUnavailable) || (err == nil && ctx.Err() != nil) {
			return wire.QuestionObservation{Outcome: wire.ObservationOutcomeUnavailable}, nil
		}
		if err != nil || box.Subject != subject || r.call.Recheck() != nil {
			return wire.QuestionObservation{Outcome: wire.ObservationOutcomeForbidden}, nil
		}
		if admitBox != nil {
			err := admitBox(ctx, peer, q.Key, q.Slots, box)
			if errors.Is(err, ErrAskPolicyUnavailable) || (err == nil && ctx.Err() != nil) {
				return wire.QuestionObservation{Outcome: wire.ObservationOutcomeUnavailable}, nil
			}
			if err != nil || r.call.Recheck() != nil {
				return wire.QuestionObservation{Outcome: wire.ObservationOutcomeForbidden}, nil
			}
		}
		b, err := r.nativeBook()
		if err != nil {
			return observation(asks.Record{}, "", err), nil
		}
		record, outcome, e := b.AskBoxApplicationAs(program, q.RequestKey, q.Key, q.Slots, r.call.Caller, publisher, box)
		if e == nil && outcome == wire.ObservationOutcomeAnswered.String() {
			r.host.lifecycle.Lock()
			await := r.host.awaitBox
			r.host.lifecycle.Unlock()
			if await != nil && await(ctx, record) != nil {
				return wire.QuestionObservation{Outcome: wire.ObservationOutcomeUnavailable}, nil
			}
		}
		return observation(record, outcome, e), nil
	}
	record, outcome, e := r.nativeBookAskApplicationAs(scope, program, q.RequestKey, q.Key, q.Slots, r.call.Caller, publisher)
	return observation(record, outcome, e), nil
}
func (r *receiver) Observe(key string, waitMS int64) (wire.QuestionObservation, error) {
	scope, _, e := r.scope()
	if e != nil {
		return wire.QuestionObservation{Outcome: wire.ObservationOutcomeForbidden}, nil
	}
	if waitMS < 0 || waitMS > 30000 || !asks.ValidRequestKey(key) {
		return wire.QuestionObservation{Outcome: wire.ObservationOutcomeInvalid}, nil
	}
	var record asks.Record
	var outcome string
	var readErr error
	// Recheck binding and storage after every read; forgetting is an explicit gap.
	waited, e := r.host.observe(r.call.WaitContext(), waitMS, func() bool {
		record, outcome, readErr = r.nativeBookObserveApplication(scope, key)
		return readErr != nil || outcome != wire.ObservationOutcomePending.String()
	}, func() error { _, _, err := r.scope(); return err }, func() string { return record.ID })
	switch waited {
	case waitForbidden:
		return wire.QuestionObservation{Outcome: wire.ObservationOutcomeForbidden}, nil
	case waitCancelled:
		return wire.QuestionObservation{}, e
	case waitUnavailable:
		return wire.QuestionObservation{Outcome: wire.ObservationOutcomeUnavailable}, nil
	}
	if readErr == nil && outcome == wire.ObservationOutcomeAnswered.String() && asks.AboutBox(record.Key) {
		// The answer's effect on the box is done before its asker reads it.
		r.host.lifecycle.Lock()
		await := r.host.awaitBox
		r.host.lifecycle.Unlock()
		if await != nil && await(r.call.WaitContext(), record) != nil {
			return wire.QuestionObservation{Outcome: wire.ObservationOutcomeUnavailable}, nil
		}
	}
	return observation(record, outcome, readErr), nil
}
