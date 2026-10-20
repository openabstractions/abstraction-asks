package asks

import (
	"context"
	"errors"

	cas "github.com/openabstractions/abstraction-cas/go"
	"github.com/openabstractions/abstraction-identity/listen"
)

type permissionEditGuard struct {
	ctx     context.Context
	current func() bool
}

type stalePermissionCapture struct{}

func (stalePermissionCapture) Error() string           { return "asks: caller capture changed" }
func (stalePermissionCapture) StalePermissionCapture() {}

func (g *permissionEditGuard) check() error {
	if g != nil && (g.current == nil || !g.current()) {
		return stalePermissionCapture{}
	}
	return nil
}

func (g *permissionEditGuard) proposal(data []byte) ([]byte, error) {
	if err := g.check(); err != nil {
		return nil, err
	}
	return data, nil
}

type guardedPermissionEdits struct {
	book  *Book
	guard permissionEditGuard
}

// WithPermissionGuard scopes untyped permission admission and exact answered
// release to the caller's current capture. current checks the generation,
// existing expiry, and required held process or session liveness without
// taking another lock or refreshing the proof. The Book checks it after
// preparing the edit and at CAS replacement, including after a compare
// conflict.
func (b *Book) WithPermissionGuard(ctx context.Context, current func() bool) *guardedPermissionEdits {
	return &guardedPermissionEdits{book: b, guard: permissionEditGuard{ctx: ctx, current: current}}
}

func (e *guardedPermissionEdits) AskPermissionFrom(scope, display, key string, permission PermissionRequest, via listen.Seen, publisher Publisher) (Record, string, error) {
	return e.book.askPermissionWithGuard(scope, display, key, permission, via, publisher, nil, &e.guard)
}

func (e *guardedPermissionEdits) AskPermissionFromBox(scope, key string, permission PermissionRequest, via listen.Seen, publisher Publisher, box BoxDisplay) (Record, string, error) {
	return e.book.askPermissionFromBox(scope, key, permission, via, publisher, box, &e.guard)
}

func (e *guardedPermissionEdits) AskPermissionFromExtension(scope, key string, permission PermissionRequest, via listen.Seen, publisher Publisher, extension ExtensionDisplay) (Record, string, error) {
	return e.book.askPermissionFromExtension(scope, key, permission, via, publisher, extension, &e.guard)
}

func (e *guardedPermissionEdits) ReleaseAnsweredApplicationID(scope, key, expectedID, option string) (bool, error) {
	if !ValidRequestKey(expectedID) {
		return false, errors.New("asks: exact answered occurrence required")
	}
	return e.book.releaseAnsweredApplicationID(nil, scope, key, expectedID, option, &e.guard)
}

func (b *Book) changeApplicationWithGuard(guard *permissionEditGuard, edit func(*book) error) error {
	if guard == nil {
		return b.changeApplication(edit)
	}
	for {
		err := b.changeApplicationAttempt(guard, edit)
		if !errors.Is(err, cas.ErrMoved) {
			return err
		}
	}
}
