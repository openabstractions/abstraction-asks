// Package application hosts caller-bound questions over shared framed IPC.
package application

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	presenterwire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/presenter"
	responderwait "github.com/openabstractions/abstraction-asks/go/abstraction/asks/responderwait"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
	"os/user"

	"sync"
)

const MaxFrameBytes = 1 << 20

const (
	maxAsksCalls      = 32
	maxResponderParks = maxAsksCalls / 2
)

type Host struct {
	lifecycle sync.Mutex
	serving   bool
	listener  listen.Listener
	endpoint  string
	owner     string
	book      *asks.Book
	ctx       context.Context
	cancel    context.CancelFunc
	once      sync.Once
	workers   sync.WaitGroup
	slots     listen.CallAdmission
	OnError   func(error)
	// Assign before Serve. Called when admission stops, before calls drain.
	OnStopped            func()
	operator             AuthorizeOperator
	operatorAnswers      AuthorizeOperator
	presenter            PresentationSession
	responder            AuthorizeResponder
	responderWait        ResponderEnrollment
	responderChanges     func(func()) func()
	responderParked      chan struct{}
	responderAdmission   func(context.Context, *identity.Peer) error
	responderPreparation func(context.Context) (context.Context, error)
	responderRefusal     func(*identity.Peer, bool) bool
	// choiceResponder checks an enrolled assistant answering a shared
	// ordinary choice (ASK-R9).
	choiceResponder AuthorizeChoiceResponder
	// answeringRequest asks for an answerer's enrollment (ASK-R10).
	answeringRequest      RequestAnswering
	operatorEpoch         string
	askPolicy             AskPolicy
	resolveBox            ResolveBox
	admitBox              AdmitBoxQuestion
	awaitBox              AwaitBoxAnswer
	permission            PreparePermission
	permissionObservation ObservePermission
	// Notification configuration (ASK-N1..N7) and the per-epoch key that
	// binds presentation tokens.
	notificationPolicy  NotificationPolicy
	notificationBlocked NotificationBlocked
	operationOwner      OperationOwner
	presentationKey     [32]byte
	// servingScope is the composing runtime's own owner scope, kept to the
	// peers servingProcess admits (EnableServingScope).
	servingScope   string
	servingProcess func(*identity.Peer) bool
}

// Listen requires a separate application-profile Book owned by this host.
func Listen(endpoint string, book *asks.Book) (*Host, error) {
	return listenHost(endpoint, book, nil)
}

// ListenWithResponderObservation composes the listener with the Rights
// owner's post-change subscription. Configure ResponderWait before Serve.
// The parked capability starts with Serve after that configuration is ready.
func ListenWithResponderObservation(endpoint string, book *asks.Book, onRightsChange func(func()) func()) (*Host, error) {
	if onRightsChange == nil {
		return nil, errors.New("asks: responder observation requires Rights changes")
	}
	return listenHost(endpoint, book, onRightsChange)
}

func listenHost(endpoint string, book *asks.Book, onRightsChange func(func()) func()) (*Host, error) {
	if !book.ApplicationProfile() {
		return nil, errors.New("asks: application-profile Book required")
	}
	owner, e := user.Current()
	if e != nil {
		return nil, e
	}
	if owner.Uid == "" {
		return nil, errors.New("asks: service principal unavailable")
	}
	var epoch [16]byte
	if _, e = rand.Read(epoch[:]); e != nil {
		return nil, e
	}
	var key [32]byte
	if _, e = rand.Read(key[:]); e != nil {
		return nil, e
	}
	l, e := listen.ListenFramed(endpoint, listen.Program)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(context.Background())
	if onRightsChange == nil {
		l = listen.Sessions(l, listen.SessionOptions{MaxSessions: maxAsksCalls})
	}
	return &Host{listener: l, endpoint: endpoint, owner: owner.Uid, book: book, ctx: ctx, cancel: cancel,
		slots: listen.NewCallAdmission(maxAsksCalls), operatorEpoch: hex.EncodeToString(epoch[:]), presentationKey: key,
		responderChanges: onRightsChange, responderParked: make(chan struct{}, maxResponderParks)}, nil
}
func (h *Host) Close() error {
	var e error
	h.once.Do(func() {
		h.cancel()
		h.lifecycle.Lock()
		listener := h.listener
		h.lifecycle.Unlock()
		e = listener.Close()
	})
	return e
}
func (h *Host) Serve(ctx context.Context) error {
	h.lifecycle.Lock()
	if h.serving {
		h.lifecycle.Unlock()
		return errors.New("asks: host already served")
	}
	if h.ctx.Err() != nil {
		h.lifecycle.Unlock()
		return nil
	}
	if h.responderChanges != nil {
		if h.responderWait == nil || h.responder == nil {
			h.lifecycle.Unlock()
			return errors.New("asks: configure responder observation before Serve with enrollment")
		}
		h.listener = listen.SessionsWithParkedWait(h.listener, listen.SessionOptions{MaxSessions: maxAsksCalls})
	}
	listener := h.listener
	h.serving = true
	h.lifecycle.Unlock()
	if h.responderChanges != nil {
		remove := h.responderChanges(h.book.ChangeGate().Advance)
		defer remove()
	}
	stop := context.AfterFunc(ctx, func() { h.Close() })
	defer stop()
	defer h.workers.Wait()
	defer func() {
		if h.OnStopped != nil {
			h.OnStopped()
		}
	}()
	defer h.Close()
	for {
		conn, e := listener.Accept()
		if e != nil {
			if ctx.Err() != nil || h.ctx.Err() != nil {
				return nil
			}
			return e
		}
		release, admitted := h.slots.Take(conn)
		if !admitted {
			continue
		}
		h.workers.Add(1)
		go func() {
			defer h.workers.Done()
			defer release()
			defer conn.Close()
			callCtx, cancel := context.WithCancel(h.ctx)
			defer cancel()
			call, e := listen.ReceiveFramed(callCtx, conn, listen.Program, MaxFrameBytes)
			if call != nil {
				defer call.Close()
			}
			if e == nil {
				// WaitContext starts the ordinary EOF watch. Select the
				// parked route before constructing any ordinary handler.
				contract, _, parked, preflight := responderwait.ParkedServiceMethod(call.Frame)
				if preflight == nil && parked {
					if err := h.exchangeParkedResponderWait(call, contract); err != nil && h.OnError != nil && h.ctx.Err() == nil {
						h.OnError(err)
					}
					return
				}
				var reply []byte
				services := []wire.ServedService{
					&wire.QuestionApplicationDispatcher{Handler: &receiver{host: h, call: call}},
					&wire.ChoiceApplicationDispatcher{Handler: &choiceReceiver{receiver{host: h, call: call}}},
					&wire.PermissionApplicationDispatcher{Handler: &permissionReceiver{receiver{host: h, call: call}}},
					&wire.PermissionOperatorDispatcher{Handler: &permissionOperatorReceiver{operatorReceiver{receiver: receiver{host: h, call: call}, ctx: call.WaitContext()}}},
					&wire.QuestionOperatorDispatcher{Handler: &operatorReceiver{receiver: receiver{host: h, call: call}, ctx: call.WaitContext()}},
					&wire.QuestionResponderDispatcher{Handler: &responderReceiver{receiver: receiver{host: h, call: call}, ctx: call.WaitContext()}},
					&wire.NotificationApplicationDispatcher{Handler: &notificationReceiver{receiver{host: h, call: call}}},
					&wire.NotificationOperatorDispatcher{Handler: &notificationOperatorReceiver{operatorReceiver{receiver: receiver{host: h, call: call}, ctx: call.WaitContext()}}},
				}
				if h.presenter != nil {
					services = append(services, &presenterwire.PresenterDispatcher{Handler: &presenterReceiver{operatorReceiver{receiver: receiver{host: h, call: call}, ctx: call.WaitContext()}}})
				}
				if h.responderWait != nil {
					services = append(services, &responderwait.ResponderWaitDispatcher{Handler: &responderWaitReceiver{
						responderReceiver{receiver: receiver{host: h, call: call}, ctx: call.WaitContext()},
					}})
				}
				reply, e = wire.ServeEndpointContext(listen.CallContext(call), call.Frame, "openabstractions", "", services...)
				if e == nil {
					e = call.Reply(reply)
				}
			}
			if e != nil && h.OnError != nil && h.ctx.Err() == nil {
				h.OnError(e)
			}
		}()
	}
}
