package application

import (
	"context"
	"errors"

	asks "github.com/openabstractions/abstraction-asks/go"
	identity "github.com/openabstractions/abstraction-identity"
)

// ResolveBox is trusted host composition for a question about a box
// (catalogue.AboutBox, ASK-B1). It runs after the ask policy admitted the
// caller and returns how the person knows the box subject names, read from
// the box's record under the host's box root. An error refuses the question:
// a subject no recorded box has is never asked about. Return
// ErrAskPolicyUnavailable when the box root could not be read.
type ResolveBox func(ctx context.Context, peer *identity.Peer, subject string) (asks.BoxDisplay, error)

// EnableBoxQuestions admits questions about a box, pinning the display
// resolve returns. Without it, Ask refuses every such question. Configure it
// before Serve.
func (h *Host) EnableBoxQuestions(resolve ResolveBox) error {
	h.lifecycle.Lock()
	defer h.lifecycle.Unlock()
	if h.serving || h.ctx.Err() != nil {
		return errors.New("asks: configure box questions before Serve")
	}
	if resolve == nil {
		return errors.New("asks: explicit box resolver required")
	}
	h.resolveBox = resolve
	return nil
}

// AdmitBoxQuestion is trusted host composition for a question about a box,
// run after ResolveBox with the question's key and slots: the host checks
// what the question would give the box before the person is asked and keeps
// what it needs to apply the answer. An error refuses the question;
// ErrAskPolicyUnavailable reads unavailable.
type AdmitBoxQuestion func(ctx context.Context, peer *identity.Peer, key string, slots map[string]string, box asks.BoxDisplay) error

// AwaitBoxAnswer is trusted host composition run before an asker reads the
// answer to its question about a box: the host finishes the answer's effect
// first. An error reads unavailable: the answer stands and its effect did not
// apply.
type AwaitBoxAnswer func(ctx context.Context, record asks.Record) error

// EnableBoxAnswers lets the host check each question about a box before it
// is asked and finish each answer's effect before the asker reads it.
// Configure it before Serve, beside EnableBoxQuestions.
func (h *Host) EnableBoxAnswers(admit AdmitBoxQuestion, await AwaitBoxAnswer) error {
	h.lifecycle.Lock()
	defer h.lifecycle.Unlock()
	if h.serving || h.ctx.Err() != nil {
		return errors.New("asks: configure box answers before Serve")
	}
	if admit == nil || await == nil {
		return errors.New("asks: explicit box admission and answer owner required")
	}
	h.admitBox, h.awaitBox = admit, await
	return nil
}
