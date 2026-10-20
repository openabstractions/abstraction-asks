package asks

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	watch "github.com/openabstractions/abstraction-watch/go"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	cas "github.com/openabstractions/abstraction-cas/go"
	"github.com/openabstractions/abstraction-identity/listen"
)

var (
	ErrNothingPending = errors.New("asks: nothing is pending under that id")
	ErrNoRecord       = errors.New("asks: no record under that id")
)

// legacyDelegatedAnswer is the private version 7/8 storage shape. Reads migrate
// it into AnswerEntry; the public answer audit has one response type.
type legacyDelegatedAnswer struct {
	ID               string `json:"id"`
	Asker            string `json:"asker"`
	AskerProgram     string `json:"asker_program,omitempty"`
	Publisher        string `json:"publisher,omitempty"`
	PublisherTrusted bool   `json:"publisher_trusted,omitempty"`
	Title            string `json:"title"`
	Option           string `json:"option"`
	Label            string `json:"label"`
	Answerer         string `json:"answerer"`
	AnsweredMs       int64  `json:"answered_ms"`
}

type book struct {
	// dropped names each unreadable notification or notifier row the read
	// left out, with its cause; it is never written.
	dropped []string
	// setAside holds the records this version cannot read, in file order;
	// they decide nothing and every write carries their bytes back.
	setAside []setAsideRecord
	// setAsideAdmissions and setAsideChoices are the entries of those lists
	// this version cannot use; they hold no key and every write carries them.
	setAsideAdmissions []setAsideEntry
	setAsideChoices    []setAsideEntry
	Asks               []*Record              `json:"asks"`
	Profile            string                 `json:"profile,omitempty"`
	Admissions         []applicationAdmission `json:"admissions,omitempty"`
	Choices            []choiceAdmission      `json:"choices,omitempty"`
	ChoiceTimeMs       int64                  `json:"choice_time_ms,omitempty"`
	// Delegated is version 7 and 8's audit of assistants' answers to shared
	// ordinary choices; a read moves it into Answers.
	Delegated        []legacyDelegatedAnswer `json:"delegated,omitempty"`
	DelegatedSinceMs int64                   `json:"delegated_since_ms,omitempty"`
	// Answers is the bounded audit of every answer recorded through
	// operator@1 or responder@1, oldest first (ASK-O13, ASK-O15);
	// AnswersSinceMs is the time at or before which an entry was evicted by
	// the bound, zero for none.
	Answers        []retainedAnswer `json:"answers,omitempty"`
	AnswersSinceMs int64            `json:"answers_since_ms,omitempty"`
	// Notifications and Notifiers form the separately bounded notification
	// partition (ASK-N1, ASK-N6); they share the ordinary time floor.
	Notifications []notificationAdmission `json:"notifications,omitempty"`
	Notifiers     []notifier              `json:"notifiers,omitempty"`
	// Imported is the state of the previous Book file when this file was
	// created from it.
	Imported *importMark `json:"imported,omitempty"`
	// RetiredAnswers names the answered records retired because an older
	// version ran in between and their receipt is gone; a read sets them
	// aside, so they decide nothing.
	RetiredAnswers []string `json:"retired_answers,omitempty"`
}

type Book struct {
	mu   bookMutex
	path string
	// own marks BookFileName opened by OpenApplicationBook.
	own bool
	// rightsUnknown holds every read that decides and every change until
	// OpenAfterRights has compared the Book with the rights state.
	rightsUnknown      bool
	decided            map[string]chan struct{}
	liveWaits          map[string]int
	liveWaitCount      int
	presentationClaims map[PresentationSession]PresentationClaim
	presentationSeen   map[PresentationSession]map[string]bool
	popupShown         map[string]time.Time
	// presentationGen counts each session slot's claims and releases.
	presentationGen map[PresentationSession]uint64
	popupRates      map[string]popupRate
	popupTimes      []time.Time
	// gate wakes every observation waiter when any record settles; each
	// rereads its own record (WATCH-W3).
	gate        *watch.Gate
	application bool
	// lifetime is how long an application-profile question stays pending
	// (ASK-A7); zero means DefaultPendingLifetime. now is the clock.
	lifetime time.Duration
	// keyLifetimes overrides lifetime for the questions of one key
	// (SetKeyLifetime).
	keyLifetimes map[string]time.Duration
	now          func() time.Time
	owner        string
	// events receives raised and settled questions (SetQuestionEvents).
	events QuestionEvents
	// changes records committed occurrence changes for operator
	// observations (ASK-O18); nil until first used.
	changes *changeLog
	// retryMarks reports whether a registry mark names a question id as
	// its question (SetRetryMarks); nil names none.
	retryMarks func(id string) (bool, error)
	// reserved is the owner scope the host asks in itself
	// (ReserveOwnerScope); nil reserves none.
	reserved atomic.Pointer[string]
}

func LoadBook(path string) (*Book, error) {
	b := &Book{path: path, decided: map[string]chan struct{}{}, gate: watch.NewGate(watch.DefaultWaiters)}
	_, err := b.read()
	return b, err
}

func (b *Book) read() (book, error) {
	if b.application {
		return b.readApplication()
	}
	var f book
	raw, err := cas.Read(b.path)
	if err != nil || raw == nil {
		return f, err
	}
	err = json.Unmarshal(raw, &f)
	if err == nil && f.Profile != "" {
		err = errors.New("asks: application profile requires LoadApplicationBook")
	}
	return f, err
}

func (b *Book) change(edit func(*book) error) error {
	if b.application {
		return b.changeApplication(edit)
	}
	return cas.Change(b.path, func(cur []byte) ([]byte, error) {
		var f book
		if cur != nil {
			if err := json.Unmarshal(cur, &f); err != nil {
				return nil, err
			}
			if f.Profile != "" {
				return nil, errors.New("asks: application profile requires LoadApplicationBook")
			}
		}
		if err := edit(&f); err != nil {
			return nil, err
		}
		sort.Slice(f.Asks, func(i, j int) bool { return f.Asks[i].Asked.Before(f.Asks[j].Asked) })
		raw, err := json.MarshalIndent(f, "", "  ")
		return append(raw, '\n'), err
	})
}

func (f *book) index(id string) int {
	return slices.IndexFunc(f.Asks, func(r *Record) bool { return r.ID == id })
}

func random(n int) string {
	buf := make([]byte, n)
	rand.Read(buf)
	return hex.EncodeToString(buf)
}

func (b *Book) Ask(a Ask, via listen.Seen) (Record, bool, error) {
	if a.Key == TypedPermissionKey {
		return Record{}, false, ErrTypedPermissionRequired
	}
	if b.application {
		return Record{}, false, errors.New("asks: use caller-bound application admission")
	}
	q, ok := Find(a.Key)
	if !ok || retired(a.Key) {
		return Record{}, false, fmt.Errorf("%w: %s", ErrUnknownQuestion, a.Key)
	}
	if strings.TrimSpace(a.Asker) == "" {
		return Record{}, false, errors.New("asks: an asker needs a name")
	}
	text, err := q.Render(a)
	if err != nil {
		return Record{}, false, err
	}
	about := a.Slots[q.About]
	b.mu.Lock()
	defer b.mu.Unlock()
	var out Record
	created := false
	err = b.change(func(f *book) error {
		var pending *Record
		for _, r := range f.Asks {
			if r.Asker != a.Asker || r.Key != a.Key || r.About != about {
				continue
			}
			if r.Pending() {
				pending = r
			} else if r.Kept {
				out = *r
				return nil
			}
		}
		if pending != nil {
			out = *pending
			return nil
		}
		r := &Record{ID: random(3), Asker: a.Asker, Key: a.Key, About: about, Text: text,
			Options: q.OptionNames(), Asked: time.Now().UTC(), Via: via, For: a.For}
		f.Asks = append(f.Asks, r)
		out, created = *r, true
		return nil
	})
	if err != nil {
		return Record{}, false, err
	}
	return out, created, nil
}

func (b *Book) Decided(id string) <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.decidedLocked(id)
}

func (b *Book) decidedLocked(id string) chan struct{} {
	ch, ok := b.decided[id]
	if !ok {
		ch = make(chan struct{})
		r, ok := b.get(id)
		if (!ok || !r.Pending()) && !b.choicePending(id) && !b.notificationPending(id) {
			// Already decided: the closed channel is not kept, so a later
			// settle of the same id (a question revived after it read as
			// expired) never closes it twice.
			close(ch)
			return ch
		}
		b.decided[id] = ch
	}
	return ch
}

// Gate is the shared waiter observations of this book wait on.
func (b *Book) Gate() *watch.Gate { return b.gate }

func (b *Book) settle(id string) {
	b.gate.Advance()
	b.liveWaitCount -= b.liveWaits[id]
	delete(b.liveWaits, id)
	if ch, ok := b.decided[id]; ok {
		close(ch)
		delete(b.decided, id)
	}
}

func (b *Book) Answer(id, option string) (Record, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out Record
	err := b.change(func(f *book) error {
		i := f.index(id)
		if i < 0 || !f.Asks[i].Pending() {
			return ErrNothingPending
		}
		r := f.Asks[i]
		if r.TypedPermission != nil {
			return ErrTypedPermissionRequired
		}
		q, _ := Find(r.Key)
		o, ok := q.Option(option)
		if !ok {
			return fmt.Errorf("%w: %s; one of %s", ErrUnknownOption, option, strings.Join(r.Options, ", "))
		}
		r.Option, r.Yes, r.Kept, r.Answered = o.Name, o.Yes, o.Kept, time.Now().UTC()
		out = *r
		return nil
	})
	if err != nil {
		return Record{}, err
	}
	b.settle(id)
	return out, nil
}

func (b *Book) get(id string) (Record, bool) {
	f, _ := b.read()
	if i := f.index(id); i >= 0 {
		return *f.Asks[i], true
	}
	return Record{}, false
}

func (b *Book) Get(id string) (Record, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.get(id)
}

func (b *Book) Forget(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	err := b.change(func(f *book) error {
		i := f.index(id)
		if i < 0 {
			return ErrNoRecord
		}
		if f.Asks[i].TypedPermission != nil {
			return ErrTypedPermissionRequired
		}
		f.Asks = slices.Delete(f.Asks, i, i+1)
		return nil
	})
	if err == nil {
		b.settle(id)
	}
	return err
}

func (b *Book) List(pending bool) []Record {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, _ := b.read()
	var out []Record
	for _, r := range f.Asks {
		if r.Pending() == pending {
			out = append(out, *r)
		}
	}
	return out
}
