package asks

import (
	"time"
)

// PresentationSlot is one session's presentation slot as an observation
// reads it (presenter@1 ObserveLease).
type PresentationSlot struct {
	// Held is a live lease on the slot; Expires is when it lapses.
	Held    bool
	Expires time.Time
	// Stale is an exact occurrence the caller asked about that is no longer
	// presentable.
	Stale bool
	// Cursor counts the slot's claims and releases in this process.
	Cursor string
}

// presentationChanged counts a claim or release of session's slot and wakes
// observations. Callers hold b.mu.
func (b *Book) presentationChanged(session PresentationSession) {
	if b.presentationGen == nil {
		b.presentationGen = make(map[PresentationSession]uint64)
	}
	b.presentationGen[session]++
	b.changeLogLocked().gate.Advance()
}

// ReadPresentationSlot reads session's slot. id, when set, names the exact
// occurrence the caller will claim.
func (b *Book) ReadPresentationSlot(session PresentationSession, id string) (PresentationSlot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.presentationSessionValid(session) {
		return PresentationSlot{}, errInvalidPresentationSession
	}
	slot := PresentationSlot{Cursor: OccurrenceCursor{b.changeLogLocked().epoch, b.presentationGen[session]}.String()}
	now := b.clock()
	if claim, ok := b.presentationClaims[session]; ok && now.Before(claim.Expires) {
		slot.Held, slot.Expires = true, claim.Expires
	}
	if id != "" {
		f, err := b.readApplication()
		if err != nil {
			return PresentationSlot{}, err
		}
		i := f.index(id)
		slot.Stale = i < 0 || !b.presentationPending(f.Asks[i], now) && !b.explicitPresentation(f.Asks[i], now)
	}
	return slot, nil
}

// SamePresentationCursor reports whether cursor names the slot state slot
// was read at. An empty cursor matches every state.
func SamePresentationCursor(cursor string, slot PresentationSlot) bool {
	return cursor == "" || cursor == slot.Cursor
}

// ValidPresentationCursor reports whether cursor has the form a slot read
// writes.
func ValidPresentationCursor(value string) bool {
	if value == "" {
		return true
	}
	_, ok := ParseOccurrenceCursor(value)
	return ok && len(value) <= 128
}
