package asks

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	watch "github.com/openabstractions/abstraction-watch/go"
	"github.com/openabstractions/abstraction-watch/go/cursor"
)

// OccurrenceKind is the partition a changed occurrence lives in: asks.thrift's
// OccurrenceKind. It names the operator read that discloses the occurrence.
type OccurrenceKind = wire.OccurrenceKind

// The states a change records. A notification change records stateChanged or
// stateRemoved; the operator reads the record as it stands.
const (
	statePending   = "pending"
	stateAnswered  = "answered"
	stateEnforced  = "enforced"
	stateWithdrawn = "withdrawn"
	stateExpired   = "expired"
	stateChanged   = "changed"
	stateRemoved   = "removed"
)

// OccurrenceChange is one committed change to one occurrence, in commit order.
type OccurrenceChange struct {
	Seq   uint64
	Kind  OccurrenceKind
	ID    string
	State string
}

// changeCapacity bounds the retained changes. A cursor older than the oldest
// retained change reads a gap, and its operator restarts from the present.
const changeCapacity = 4096

// changeWaiters bounds concurrent operator observations of one Book: the
// presenter, its open popups, notification presentation and Panel pages.
const changeWaiters = 64

// changeLog is the Book's in-process record of committed occurrence changes
// (ASK-O18). Its epoch is the process's: a restart reads as a gap.
type changeLog struct {
	epoch   string
	next    uint64
	entries []OccurrenceChange
	// enforcing holds answered Allows whose rights rule has not landed yet.
	enforcing map[string]OccurrenceKind
	// awaiting is called when an answered Allow starts awaiting its rule.
	awaiting func()
	gate     *watch.Gate
}

func newChangeLog() *changeLog {
	return &changeLog{epoch: random(8), next: 1, enforcing: map[string]OccurrenceKind{}, gate: watch.NewGate(changeWaiters)}
}

// changeLog returns the Book's log, creating it on first use. Callers hold b.mu.
func (b *Book) changeLogLocked() *changeLog {
	if b.changes == nil {
		b.changes = newChangeLog()
	}
	return b.changes
}

func (l *changeLog) append(kind OccurrenceKind, id, state string) {
	l.entries = append(l.entries, OccurrenceChange{Seq: l.next, Kind: kind, ID: id, State: state})
	l.next++
	if over := len(l.entries) - changeCapacity; over > 0 {
		l.entries = slices.Delete(l.entries, 0, over)
	}
}

// occurrenceKey names one occurrence across partitions.
type occurrenceKey struct {
	kind OccurrenceKind
	id   string
}

// occurrence is what a change compares: a state, and for an answered
// question whether its answer is an Allow with a rights effect.
type occurrence struct {
	state  string
	effect bool
}

// occurrenceStates snapshots every occurrence of f an operator observes.
func occurrenceStates(f *book) map[occurrenceKey]occurrence {
	out := make(map[occurrenceKey]occurrence, len(f.Asks)+len(f.Choices)+len(f.Notifications))
	for _, r := range f.Asks {
		kind := wire.OccurrenceKindQuestion
		if r.TypedPermission != nil {
			kind = wire.OccurrenceKindPermission
		}
		o := occurrence{state: statePending}
		if !r.Pending() {
			o = occurrence{state: stateAnswered, effect: r.Option == "allow" && (r.TypedPermission != nil || r.Permission != nil || r.Key == FirstUseKey)}
		}
		out[occurrenceKey{kind, r.ID}] = o
	}
	for _, a := range f.Choices {
		if a.Record == nil {
			continue
		}
		state := stateAnswered
		switch a.Record.State {
		case wire.ChoiceStatePending:
			state = statePending
		case wire.ChoiceStateExpired:
			state = stateExpired
		}
		out[occurrenceKey{wire.OccurrenceKindChoice, a.ID}] = occurrence{state: state}
	}
	for _, a := range f.Notifications {
		if a.Record == nil {
			continue
		}
		r := a.Record
		state := r.State.String() + ":" + strconv.FormatInt(r.PostedMs, 10)
		if r.Result != nil {
			state += ":" + r.Result.State.String() + ":" + strconv.FormatInt(r.Result.DecidedMs, 10)
		}
		out[occurrenceKey{wire.OccurrenceKindNotification, a.ID}] = occurrence{state: state}
	}
	return out
}

// diffOccurrences lists the changes between two snapshots, in a stable order:
// questions in Book order, then choices, then notifications, then removals.
// expired names the pending questions that left by expiry.
func diffOccurrences(before, after map[occurrenceKey]occurrence, f *book, expired []string) []OccurrenceChange {
	var out []OccurrenceChange
	changed := func(key occurrenceKey) {
		now := after[key]
		if was, ok := before[key]; ok && was == now {
			return
		}
		state := now.state
		if key.kind == wire.OccurrenceKindNotification {
			state = stateChanged
		}
		out = append(out, OccurrenceChange{Kind: key.kind, ID: key.id, State: state})
	}
	for _, r := range f.Asks {
		kind := wire.OccurrenceKindQuestion
		if r.TypedPermission != nil {
			kind = wire.OccurrenceKindPermission
		}
		changed(occurrenceKey{kind, r.ID})
	}
	for _, a := range f.Choices {
		if a.Record != nil {
			changed(occurrenceKey{wire.OccurrenceKindChoice, a.ID})
		}
	}
	for _, a := range f.Notifications {
		if a.Record != nil {
			changed(occurrenceKey{wire.OccurrenceKindNotification, a.ID})
		}
	}
	var gone []occurrenceKey
	for key := range before {
		if _, ok := after[key]; !ok {
			gone = append(gone, key)
		}
	}
	slices.SortFunc(gone, func(a, b occurrenceKey) int {
		if a.kind != b.kind {
			return int(a.kind) - int(b.kind)
		}
		return strings.Compare(a.id, b.id)
	})
	for _, key := range gone {
		state := stateWithdrawn
		switch {
		case key.kind == wire.OccurrenceKindNotification:
			state = stateRemoved
		case before[key].state == statePending && slices.Contains(expired, key.id):
			state = stateExpired
		case before[key].state != statePending:
			// An answered occurrence that left the Book was collected or
			// released; an answered choice stays answered to its operator.
			if key.kind == wire.OccurrenceKindChoice {
				continue
			}
		}
		out = append(out, OccurrenceChange{Kind: key.kind, ID: key.id, State: state})
	}
	return out
}

// record appends the changes of one stored edit and wakes every operator
// observation. Callers hold b.mu.
func (b *Book) recordChanges(changes []OccurrenceChange, after map[occurrenceKey]occurrence) {
	if len(changes) == 0 {
		return
	}
	l := b.changeLogLocked()
	awaiting := false
	for _, c := range changes {
		l.append(c.Kind, c.ID, c.State)
		key := occurrenceKey{c.Kind, c.ID}
		switch {
		case c.State == stateAnswered && after[key].effect:
			l.enforcing[c.ID] = c.Kind
			awaiting = true
		default:
			delete(l.enforcing, c.ID)
		}
	}
	l.gate.Advance()
	if awaiting && l.awaiting != nil {
		l.awaiting()
	}
}

// OnAwaitingEnforcement installs the effect owner's signal that an answered
// Allow awaits its rights rule. It runs under the Book's lock and must not
// call the Book; the owner then reads receipts and calls NoteEnforced.
func (b *Book) OnAwaitingEnforcement(signal func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.changeLogLocked().awaiting = signal
}

// AwaitingEnforcement lists the answered Allows whose rights rule has not
// landed since this process recorded the answer. The effect owner reports each
// one it completes through NoteEnforced.
func (b *Book) AwaitingEnforcement() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.changes == nil {
		return nil
	}
	ids := make([]string, 0, len(b.changes.enforcing))
	for id := range b.changes.enforcing {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// NoteEnforced records that the rights rule of one answered Allow has landed
// (ASK-O18). Only the trusted effect owner calls it, after reading the rule's
// durable completion receipt. It reports whether a change was recorded; an id
// not awaiting enforcement records nothing.
func (b *Book) NoteEnforced(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.changes == nil {
		return false
	}
	kind, ok := b.changes.enforcing[id]
	if !ok {
		return false
	}
	delete(b.changes.enforcing, id)
	b.changes.append(kind, id, stateEnforced)
	b.changes.gate.Advance()
	return true
}

// ChangeGate is the waiter operator observations of this Book wait on.
func (b *Book) ChangeGate() *watch.Gate {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.changeLogLocked().gate
}

// OccurrenceCursor is a position in the change log: the log's epoch and the
// sequence of the next change.
type OccurrenceCursor struct {
	Epoch string
	Next  uint64
}

// occurrenceCursors is the change log's cursor envelope: epoch and sequence.
var occurrenceCursors = cursor.Codec{Separator: "."}

func (c OccurrenceCursor) String() string {
	return occurrenceCursors.Encode(cursor.Envelope{Epoch: c.Epoch, Payload: strconv.FormatUint(c.Next, 10)})
}

// ParseOccurrenceCursor reads a cursor OccurrenceCursor.String wrote.
func ParseOccurrenceCursor(s string) (OccurrenceCursor, bool) {
	e, ok := occurrenceCursors.Parse(s)
	n, err := strconv.ParseUint(e.Payload, 10, 64)
	if !ok || err != nil || e.Epoch == "" || strconv.FormatUint(n, 10) != e.Payload {
		return OccurrenceCursor{}, false
	}
	return OccurrenceCursor{e.Epoch, n}, true
}

// ErrOccurrenceGap is a cursor older than the retained changes or from another
// process. The operator restarts from the present.
var ErrOccurrenceGap = fmt.Errorf("asks: change cursor gap")

// ChangesAfter returns the changes after cursor that match keep, at most
// limit, and the cursor that follows the last one returned. A zero cursor
// returns the present instead: every pending occurrence keep accepts, as
// pending, every scheduled or posted notification as changed, and the cursor
// of the log's head. The present has no limit.
func (b *Book) ChangesAfter(cursor OccurrenceCursor, limit int, keep func(OccurrenceKind) bool) ([]OccurrenceChange, OccurrenceCursor, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.application {
		return nil, OccurrenceCursor{}, fmt.Errorf("asks: application Book required")
	}
	l := b.changeLogLocked()
	head := OccurrenceCursor{l.epoch, l.next}
	if cursor == (OccurrenceCursor{}) {
		f, err := b.readApplication()
		if err != nil {
			return nil, OccurrenceCursor{}, err
		}
		var out []OccurrenceChange
		states := occurrenceStates(&f)
		add := func(kind OccurrenceKind, id string) {
			o := states[occurrenceKey{kind, id}]
			live := o.state == statePending
			if kind == wire.OccurrenceKindNotification {
				live = strings.HasPrefix(o.state, wire.NotificationStateScheduled.String()+":") || strings.HasPrefix(o.state, wire.NotificationStatePosted.String()+":")
			}
			if keep(kind) && live {
				state := o.state
				if kind == wire.OccurrenceKindNotification {
					state = stateChanged
				}
				out = append(out, OccurrenceChange{Kind: kind, ID: id, State: state})
			}
		}
		for _, r := range f.Asks {
			kind := wire.OccurrenceKindQuestion
			if r.TypedPermission != nil {
				kind = wire.OccurrenceKindPermission
			}
			add(kind, r.ID)
		}
		for _, a := range f.Choices {
			if a.Record != nil {
				add(wire.OccurrenceKindChoice, a.ID)
			}
		}
		for _, a := range f.Notifications {
			if a.Record != nil {
				add(wire.OccurrenceKindNotification, a.ID)
			}
		}
		return out, head, nil
	}
	oldest := l.next - uint64(len(l.entries))
	if cursor.Epoch != l.epoch || cursor.Next < oldest || cursor.Next > l.next {
		return nil, OccurrenceCursor{}, ErrOccurrenceGap
	}
	var out []OccurrenceChange
	at := cursor.Next
	for _, c := range l.entries[cursor.Next-oldest:] {
		if len(out) >= limit {
			break
		}
		at = c.Seq + 1
		if keep(c.Kind) {
			out = append(out, c)
		}
	}
	return out, OccurrenceCursor{l.epoch, at}, nil
}

// NextDeadline is the earliest moment an occurrence changes by itself: a
// pending question, choice or notification reaching its deadline, or a
// retained one reaching its replay end. The zero time means none.
func (b *Book) NextDeadline() time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.application {
		return time.Time{}
	}
	f, err := b.readApplicationRaw()
	if err != nil {
		return time.Time{}
	}
	var next time.Time
	at := func(t time.Time) {
		if !t.IsZero() && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	for _, r := range f.Asks {
		if r.Pending() {
			at(r.Asked.Add(b.lifetimeOf(r.Key)))
		}
	}
	for _, a := range f.Choices {
		at(time.UnixMilli(a.Reference.ReplayUntilMs))
		if a.Record != nil && a.Record.State == wire.ChoiceStatePending {
			at(time.UnixMilli(a.Record.Request.PendingUntilMs))
		}
	}
	for _, a := range f.Notifications {
		at(time.UnixMilli(a.Reference.ReplayUntilMs))
		if a.Record != nil && notificationLive(a.Record.State) {
			at(time.UnixMilli(a.Record.Request.ExpiresMs))
		}
	}
	return next
}

// ExpireDue stores the expiry of every occurrence whose deadline has passed,
// so its change reaches operator observations. It writes only when something
// is due.
func (b *Book) ExpireDue() error {
	if !b.application {
		return nil
	}
	due := b.NextDeadline()
	if due.IsZero() || b.clock().Before(due) {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.changeApplication(func(*book) error { return nil })
}
