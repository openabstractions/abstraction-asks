package application

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	watch "github.com/openabstractions/abstraction-watch/go"
	"github.com/openabstractions/abstraction-watch/go/cursor"
)

// maxQuestionChanges bounds one OccurrenceChangePage reply.
const maxQuestionChanges = 256

// changeCursors is the envelope of operator change cursors: the host epoch,
// the caller binding and the change log position (abstraction-watch cursor).
var changeCursors = cursor.Codec{Separator: ":", Scoped: true}

// changeCursorPrefix binds an operator change cursor to the caller's scope and
// the host epoch, as list cursors are bound. It is the envelope with an empty
// payload.
func (r *operatorReceiver) changeCursorPrefix(kind, scope string) string {
	sum := sha256.Sum256([]byte(scope))
	return changeCursors.Encode(cursor.Envelope{Epoch: r.host.operatorEpoch, Scope: kind + "." + hex.EncodeToString(sum[:])})
}

// parseChangeCursor reads an operator change cursor. The empty cursor is the
// zero position, which reads the present.
func parseChangeCursor(value, prefix string) (asks.OccurrenceCursor, bool) {
	if value == "" {
		return asks.OccurrenceCursor{}, true
	}
	binding, ok := changeCursors.Parse(prefix)
	if !ok {
		return asks.OccurrenceCursor{}, false
	}
	word, ok := changeCursors.Open(value, binding)
	if !ok {
		return asks.OccurrenceCursor{}, false
	}
	return asks.ParseOccurrenceCursor(word)
}

// observeChanges waits up to waitMS for changes the caller keeps after
// cursor. read returns whether it has something to say; it runs after every
// wake. Authorization is rechecked after every read (WATCH-W4). Expiries that
// fall due during the wait are stored, so their changes reach the caller.
func (r *operatorReceiver) observeChanges(waitMS int64, read func() (bool, error)) (wire.OperatorPageOutcome, error) {
	book := r.host.book
	outcome, err := book.ChangeGate().Wait(r.ctx, time.Duration(waitMS)*time.Millisecond, watch.Probe{
		Read: func() (bool, error) {
			if due := book.NextDeadline(); !due.IsZero() && !time.Now().Before(due) {
				if err := book.ExpireDue(); err != nil && r.host.OnError != nil {
					r.host.OnError(err)
				}
			}
			return read()
		},
		Recheck: func() error {
			if _, err := r.authorize(); err != nil {
				return recheckRefusal{err}
			}
			return nil
		},
		Deadline: book.NextDeadline,
	})
	var refused recheckRefusal
	switch {
	case errors.As(err, &refused):
		return operatorPageError(refused.error), nil
	case errors.Is(err, asks.ErrOccurrenceGap):
		return wire.OperatorPageOutcomeGap, nil
	case err != nil && r.ctx.Err() != nil:
		return wire.OperatorPageOutcomeUnavailable, err
	case err != nil:
		return wire.OperatorPageOutcomeUnavailable, nil
	case outcome == watch.Busy || outcome == watch.Failed:
		return wire.OperatorPageOutcomeUnavailable, nil
	}
	return wire.OperatorPageOutcomePage, nil
}

func questionChangesRefusal(outcome wire.OperatorPageOutcome) wire.OccurrenceChangePage {
	return wire.OccurrenceChangePage{Outcome: outcome, Changes: []wire.OccurrenceChange{}}
}

func questionKind(kind asks.OccurrenceKind) (wire.OccurrenceKind, bool) {
	switch kind {
	case wire.OccurrenceKindQuestion, wire.OccurrenceKindPermission, wire.OccurrenceKindChoice:
		return kind, true
	}
	return 0, false
}

// Observe waits for changes to the questions, permissions and choices an
// operator lists (ASK-O18).
func (r *operatorReceiver) Observe(cursor string, waitMS int64) (wire.OccurrenceChangePage, error) {
	scope, err := r.authorize()
	if err != nil {
		return questionChangesRefusal(operatorPageError(err)), nil
	}
	prefix := r.changeCursorPrefix("changes", scope)
	if len(cursor) > 256 || !utf8.ValidString(cursor) || waitMS < 0 || waitMS > 30000 {
		return questionChangesRefusal(wire.OperatorPageOutcomeInvalid), nil
	}
	at, ok := parseChangeCursor(cursor, prefix)
	if !ok {
		return questionChangesRefusal(wire.OperatorPageOutcomeGap), nil
	}
	keep := func(kind asks.OccurrenceKind) bool { _, ok := questionKind(kind); return ok }
	var changes []asks.OccurrenceChange
	next := at
	outcome, err := r.observeChanges(waitMS, func() (bool, error) {
		var e error
		changes, next, e = r.host.book.ChangesAfter(at, maxQuestionChanges, keep)
		if e != nil {
			return false, e
		}
		// The present is always an answer; a cursor answers once it moved.
		return cursor == "" || len(changes) > 0, nil
	})
	if err != nil || outcome != wire.OperatorPageOutcomePage {
		return questionChangesRefusal(outcome), err
	}
	result := wire.OccurrenceChangePage{Outcome: wire.OperatorPageOutcomePage, Changes: make([]wire.OccurrenceChange, 0, len(changes)), Next: prefix + next.String()}
	for _, c := range changes {
		kind, _ := questionKind(c.Kind)
		state, ok := wire.ParseOccurrenceState(c.State)
		if !ok {
			continue
		}
		result.Changes = append(result.Changes, wire.OccurrenceChange{ID: c.ID, Kind: kind, State: state})
	}
	return result, nil
}

// maxNotificationChangeRecords is NotificationChangePage.records' bound, "at
// most 64 records"; a larger present continues on the next reply.
const maxNotificationChangeRecords = 64

func notificationChangesRefusal(outcome wire.OperatorPageOutcome) wire.NotificationChangePage {
	return wire.NotificationChangePage{Outcome: outcome, Records: []wire.NotificationRecord{}, Removed: []string{}}
}

// Observe waits for changes to the notifications an operator presents
// (ASK-N7). The present is every scheduled and posted notification in id
// order; a present larger than one reply continues after the last id it
// returned before later changes follow. An occurrence that left the present
// between replies reaches the caller as a later change.
func (r *notificationOperatorReceiver) Observe(cursor string, waitMS int64) (wire.NotificationChangePage, error) {
	scope, err := r.authorize()
	if err != nil {
		return notificationChangesRefusal(operatorPageError(err)), nil
	}
	prefix := r.changeCursorPrefix("notification-changes", scope)
	if len(cursor) > 256 || !utf8.ValidString(cursor) || waitMS < 0 || waitMS > 30000 {
		return notificationChangesRefusal(wire.OperatorPageOutcomeInvalid), nil
	}
	word, after := cursor, ""
	if head, rest, ok := strings.Cut(strings.TrimPrefix(cursor, prefix), "+"); ok && strings.HasPrefix(cursor, prefix) {
		if !notificationID(rest) {
			return notificationChangesRefusal(wire.OperatorPageOutcomeGap), nil
		}
		word, after = prefix+head, rest
	}
	at, ok := parseChangeCursor(word, prefix)
	if !ok || after != "" && at == (asks.OccurrenceCursor{}) {
		return notificationChangesRefusal(wire.OperatorPageOutcomeGap), nil
	}
	present := cursor == "" || after != ""
	keep := func(kind asks.OccurrenceKind) bool { return kind == wire.OccurrenceKindNotification }
	var result wire.NotificationChangePage
	outcome, err := r.observeChanges(waitMS, func() (bool, error) {
		result = wire.NotificationChangePage{Outcome: wire.OperatorPageOutcomePage, Records: []wire.NotificationRecord{}, Removed: []string{}}
		var changes []asks.OccurrenceChange
		next := at
		if present {
			var e error
			changes, next, e = r.host.book.ChangesAfter(asks.OccurrenceCursor{}, 0, keep)
			if e != nil {
				return false, e
			}
			// Id order keeps a continuation's place when an earlier
			// occurrence leaves the present between replies.
			slices.SortFunc(changes, func(x, y asks.OccurrenceChange) int { return strings.Compare(x.ID, y.ID) })
			if after != "" {
				// The head the present was read at; changes since follow it.
				next = at
				changes = slices.DeleteFunc(changes, func(c asks.OccurrenceChange) bool { return c.ID <= after })
			}
		} else {
			var e error
			changes, next, e = r.host.book.ChangesAfter(at, 64, keep)
			if e != nil {
				return false, e
			}
		}
		// Each changed id reads once, as it stands now.
		last := map[string]int{}
		for i, c := range changes {
			last[c.ID] = i
		}
		used := 2048
		end := prefix + next.String()
		for i, c := range changes {
			if last[c.ID] != i {
				continue
			}
			record, found, e := r.host.book.NotificationRecord(c.ID)
			if e != nil {
				return false, e
			}
			if !found {
				used += len(c.ID) + 8
				result.Removed = append(result.Removed, c.ID)
				continue
			}
			record = r.present(record)
			raw, e := json.Marshal(record)
			if e != nil {
				return false, e
			}
			if used+len(raw)+2048 > 256<<10 || len(result.Records) == maxNotificationChangeRecords {
				// The rest follows on the next call, from this change on.
				if present {
					resume := after
					if i > 0 {
						resume = changes[i-1].ID
					}
					end = prefix + next.String()
					if resume != "" {
						end += "+" + resume
					}
				} else {
					end = prefix + asks.OccurrenceCursor{Epoch: next.Epoch, Next: c.Seq}.String()
				}
				break
			}
			used += len(raw) + 2048
			result.Records = append(result.Records, record)
		}
		result.Next = end
		return present || len(changes) > 0, nil
	})
	if err != nil || outcome != wire.OperatorPageOutcomePage {
		return notificationChangesRefusal(outcome), err
	}
	return result, nil
}

// notificationID reports whether s has the form of a notification id the
// Book assigns: 32 lowercase hex digits.
func notificationID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}
