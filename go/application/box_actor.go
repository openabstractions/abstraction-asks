package application

import (
	"errors"

	identity "github.com/openabstractions/abstraction-identity"
)

// errBoxActor refuses a caller inside an OA box at an actor's door.
var errBoxActor = errors.New("asks: a box is never an actor")

// actorScope is receiver.scope for the actor doors: operator@1,
// permission-operator@1, notification-operator@1, the presenter, and the
// responder and responder-wait doors. A process inside an OA box (identity
// ID-O1) asks, chooses and posts, and never answers, administers or presents
// (rights RIGHTS-B1, box admission ruling §3 condition 2 and §4.2): every
// method of these doors refuses it as forbidden, whatever any rule names.
func (r *receiver) actorScope() (string, string, error) {
	p, err := r.call.Peer()
	if err != nil {
		return "", "", err
	}
	if _, boxed := identity.BoxSubjectOf(p); boxed {
		return "", "", errBoxActor
	}
	return r.host.peerScope(p)
}

// scope shadows receiver.scope for every operator, presenter,
// notification-operator and permission-operator method.
func (r *operatorReceiver) scope() (string, string, error) { return r.actorScope() }

// scope shadows receiver.scope for every responder and responder-wait method.
func (r *responderReceiver) scope() (string, string, error) { return r.actorScope() }
