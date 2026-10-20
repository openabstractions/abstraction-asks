package asks

import (
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"

	cas "github.com/openabstractions/abstraction-cas/go"
)

var errAnswerRetired = errors.New("asks: an older version ran since this answer; it applies nothing and the question is asked again")

// previousMark reads the state of the previous version's Book file beside
// this version's own.
func (b *Book) previousMark() (*importMark, error) {
	data, err := cas.ReadLimit(filepath.Join(filepath.Dir(b.path), PreviousBookFileName), MaxApplicationFileBytes)
	switch {
	case errors.Is(err, os.ErrNotExist), err == nil && data == nil:
		return markOf(nil, false), nil
	case errors.Is(err, cas.ErrTooLarge):
		return &importMark{Size: -1}, nil
	case err != nil:
		return nil, err
	}
	return markOf(data, true), nil
}

// retireHeld compares the previous version's Book file with the state
// this Book recorded of it. An older version changes that file only while
// it writes its own answers, and only then does it drop answer receipts
// from the shared rights state. When the file changed, every answered
// record that gives something (an allow, a keep, a paired allow) and whose
// receipt is gone is retired: it applies nothing at a retry or a finish at
// start, reads as no answer to every caller, and its question is asked
// again when needed. Refusals and answers that give nothing keep their
// effect. The new state of the file is recorded, with one log line. The
// caller holds b.mu.
func (b *Book) retireHeld(receipted func(id string) (bool, error)) error {
	mark, err := b.previousMark()
	if err != nil {
		return err
	}
	f, err := b.readApplicationRaw()
	if err != nil {
		return err
	}
	if f.Imported.sameFile(mark) {
		return nil
	}
	if f.Imported != nil {
		mark.Epoch, mark.Read, mark.Unread = f.Imported.Epoch, f.Imported.Read, f.Imported.Unread
	}
	// A Book that recorded no state of the previous file has nothing to
	// compare: it records the file as it stands and retires nothing.
	recorded := f.Imported != nil
	retired := 0
	err = b.changeApplicationHeld(nil, func(f *book) error {
		retired = 0
		for _, r := range f.Asks {
			if !recorded {
				break
			}
			if r.Pending() || !r.Yes {
				continue
			}
			held, err := receipted(r.ID)
			if err != nil {
				return err
			}
			if !held {
				f.RetiredAnswers = append(f.RetiredAnswers, r.ID)
				retired++
			}
		}
		f.Imported = mark
		return nil
	})
	if err != nil {
		return err
	}
	if !recorded {
		log.Printf("asks: the Book %s records the state of the previous Book for the first time", b.path)
		return nil
	}
	log.Printf("asks: the previous Book %s changed since this Book recorded it; %d answers without their receipt are retired", filepath.Join(filepath.Dir(b.path), PreviousBookFileName), retired)
	return nil
}

// setAsideBook keeps a Book aside whole; a test replaces it to see the
// file change under the start.
var setAsideBook = cas.SetAside

// openingStep runs before each step of the opening sequence; a test makes
// one fail.
var openingStep = func(string) error { return nil }

var errRightsStateUnknown = errors.New("asks: the Book was not yet compared with the rights state at this start; it takes no question and applies no answer")

var errEpochMoved = errors.New("asks: the rights epoch changed while the Book was compared with it")

// OpenAfterRights compares this version's own Book with the configured
// rights state and only then lets it decide. In this order it reads the
// epoch of the rights decisions file; keeps a Book of another epoch aside
// whole and starts it from the previous version's file if that changed
// since, else empty; saves the Book without its unreadable rows; retires
// the answers an older version may have undone (retireHeld); withdraws the
// questions bound to the previous runtime; records the epoch; and reads the
// epoch again. Only when both reads agree does the Book decide. Any error,
// an epoch not made yet, or an epoch that moves twice leaves the Book
// deciding nothing for this start, with one log line naming the cause.
// The withdrawn questions are returned.
func (b *Book) OpenAfterRights(epoch func() (string, error), receipted func(id string) (bool, error)) ([]Record, error) {
	if b == nil || !b.own {
		return nil, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.rightsUnknown {
		return nil, nil
	}
	var withdrawn []Record
	err := errEpochMoved
	for attempt := 0; attempt < 2 && errors.Is(err, errEpochMoved); attempt++ {
		withdrawn, err = b.openHeld(epoch, receipted)
	}
	if err != nil {
		log.Printf("asks: the Book %s takes no question and applies no answer at this start: %v", b.path, err)
		return nil, err
	}
	b.rightsUnknown = false
	for _, r := range withdrawn {
		b.settle(r.ID)
	}
	return withdrawn, nil
}

func (b *Book) openHeld(epoch func() (string, error), receipted func(id string) (bool, error)) ([]Record, error) {
	if err := openingStep("epoch"); err != nil {
		return nil, err
	}
	first, err := epoch()
	if err != nil {
		return nil, fmt.Errorf("the rights epoch could not be read: %w", err)
	}
	if first == "" {
		return nil, errors.New("the rights decisions file has no epoch yet")
	}
	if err := openingStep("compare"); err != nil {
		return nil, err
	}
	if err := b.followEpochHeld(first); err != nil {
		return nil, err
	}
	f, err := b.readApplicationRaw()
	if err != nil {
		return nil, err
	}
	if len(f.dropped) > 0 {
		for _, note := range f.dropped {
			slog.Warn("asks: unreadable row dropped", "row", note)
		}
		if err := b.changeApplicationHeld(nil, func(*book) error { return nil }); err != nil {
			return nil, err
		}
	}
	if err := openingStep("reimport"); err != nil {
		return nil, err
	}
	if err := b.retryImportHeld(receipted); err != nil {
		return nil, err
	}
	if err := openingStep("retire"); err != nil {
		return nil, err
	}
	if err := b.retireHeld(receipted); err != nil {
		return nil, err
	}
	if err := openingStep("withdraw"); err != nil {
		return nil, err
	}
	withdrawn, err := b.withdrawRuntimeBoundHeld()
	if err != nil {
		return nil, err
	}
	if err := openingStep("record"); err != nil {
		return nil, err
	}
	if err := b.changeApplicationHeld(nil, func(f *book) error {
		f.Imported.Epoch = first
		return nil
	}); err != nil {
		return nil, err
	}
	again, err := epoch()
	if err != nil {
		return nil, fmt.Errorf("the rights epoch could not be read again: %w", err)
	}
	if again != first {
		return nil, errEpochMoved
	}
	return withdrawn, nil
}

// followEpochHeld keeps a Book of another rights epoch aside whole. A
// different epoch means the rights state was reset, removed or repaired
// since, by this version or an older one, and the Book's answers belong to
// the state before: this version's file is kept aside as
// <name>.bad-<stamp>, and the previous version's file is imported as at a
// first update when it changed since this Book last recorded it, which is
// the Book an older version wrote after its reset; unchanged or absent, the
// Book starts empty. A Book that recorded no epoch takes the current one
// and records the previous file as it stands.
func (b *Book) followEpochHeld(epoch string) error {
	f, err := b.readApplicationRaw()
	if err != nil {
		return err
	}
	if f.Imported == nil || f.Imported.Epoch == "" {
		current, err := b.previousMark()
		if err != nil {
			return err
		}
		return b.changeApplicationHeld(nil, func(f *book) error {
			if f.Imported == nil {
				f.Imported = current
			}
			return nil
		})
	}
	if f.Imported.Epoch == epoch {
		return nil
	}
	if err := openingStep("import"); err != nil {
		return err
	}
	previous := filepath.Join(filepath.Dir(b.path), PreviousBookFileName)
	now, err := b.previousMark()
	if err != nil {
		return err
	}
	fresh, _ := decodeApplication(nil)
	imported := "nothing"
	// The Book of the new rights state is done with the previous file
	// unless this step imports it and the read fails.
	now.Read = true
	if !now.Absent && !now.sameFile(f.Imported) {
		fresh = importPrevious(b.path, previous)
		imported = previous
		now.Read, now.Unread = fresh.Imported.Read, fresh.Imported.Unread
	}
	if err := openingStep("set aside"); err != nil {
		return err
	}
	setAside := func() (string, error) {
		return setAsideBook(b.path, MaxApplicationFileBytes, func([]byte) bool { return true }, b.clock())
	}
	kept, err := setAside()
	if errors.Is(err, cas.ErrChanged) {
		kept, err = setAside()
	}
	if err != nil {
		return fmt.Errorf("the Book of the earlier rights state could not be kept aside: %w", err)
	}
	fresh.Imported = now
	fresh.Imported.Epoch = epoch
	if err := writeNewBook(b.path, fresh); err != nil {
		return err
	}
	log.Printf("asks: rights_state_new: the rights state changed since the Book %s was written; it is kept as %s and the Book starts from %s", b.path, kept, imported)
	return nil
}
