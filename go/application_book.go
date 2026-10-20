package asks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-asks/go/catalogue"
	"github.com/openabstractions/abstraction-asks/go/typedpermission"
	cas "github.com/openabstractions/abstraction-cas/go"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
	watch "github.com/openabstractions/abstraction-watch/go"
	"log/slog"
	"maps"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Version 10 keeps, with each legacy admission and each acknowledged
// choice, the fingerprint of the program it counts against (ASK-P5), so a
// retired or acknowledged occurrence stays in that program's share; a read
// of an earlier version fills it in from each retained record.
// Version 9 replaces the delegated-answer audit with the answer audit of
// every answer recorded through operator@1 or responder@1 (ASK-O15); a read
// of version 7 or 8 moves the delegated entries into it. Version 8 adds the
// notification partition (ASK-N1). Version 7 keeps an
// ordinary choice's bound requester program, the options its application
// shared with an assistant, its decision route and the delegated-answer
// audit. Version 6 keeps an application question's bound asker program.
// Version 5 retains typed permission occurrences separately from exact first
// use. Versions 1..7 migrate on a real edit; version 3's exact targets retain
// their original meaning and version 4's ordinary partition stays bounded.
// Version 11 records a typed responder's real actor. Older readers explicitly
// refuse this version; versions 1..10 retain their original attribution rules.
// Version 12 retains native canonical ownership on new ordinary admissions.
// Existing legacy rows keep their original scopes and historical provenance.
// Version 13 retains catalogue content with questions and audited answers.
// Old readers refuse the profile; old occurrences keep absent content.
// Version 14 is the profile of BookFileName; it records the state of the
// previous file at import.
const ApplicationProfile = "asks-application@14"
const contentApplicationProfile = "asks-application@13"
const nativeApplicationProfile = "asks-application@12"
const responderApplicationProfile = "asks-application@11"
const shareApplicationProfile = "asks-application@10"
const auditApplicationProfile = "asks-application@9"
const notificationApplicationProfile = "asks-application@8"
const delegatedApplicationProfile = "asks-application@7"
const askerProgramApplicationProfile = "asks-application@6"
const typedApplicationProfile = "asks-application@5"
const ordinaryApplicationProfile = "asks-application@4"
const structuredApplicationProfile = "asks-application@3"
const answererApplicationProfile = "asks-application@2"
const previousApplicationProfile = "asks-application@1"

// applicationProfileVersion is the version number of an application
// profile name, or zero for a name of another form. Every rule about what
// a profile may carry compares this number, so a new profile inherits the
// rules of the versions before it.
func applicationProfileVersion(profile string) int {
	rest, found := strings.CutPrefix(profile, "asks-application@")
	if !found {
		return 0
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 || strconv.Itoa(n) != rest {
		return 0
	}
	return n
}

const MaxApplicationBytes = 4 << 20
const MaxApplicationAdmissions = 4096

var ErrApplicationCapacity = errors.New("asks: application capacity reached")

// applicationAdmission is one admitted request key. ProgramHash, from version
// 10, is the fingerprint of the program its record counts against (ASK-P5),
// kept after the record is retired; "" counts against the scope.
type applicationAdmission struct {
	NativeOwner *nativeApplicationOwner `json:"native_owner,omitempty"`
	Scope       string                  `json:"scope"`
	Key         string                  `json:"key"`
	Fingerprint string                  `json:"fingerprint"`
	ID          string                  `json:"id"`
	ProgramHash string                  `json:"program_hash,omitempty"`
}

// LoadApplicationBook opens the separate application-profile file. The host owns
// this file; legacy binaries must never be configured with its path. Native
// Answer/Forget on this returned Book are explicit trusted operator integration.
func LoadApplicationBook(path string) (*Book, error) { return loadApplicationBook(path, false) }

func currentAccount() (string, error) {
	owner, e := user.Current()
	if e != nil || owner.Uid == "" {
		return "", errors.New("asks: application account unavailable")
	}
	return owner.Uid, nil
}

// loadApplicationBook opens the Book at path; own marks the file of this
// version, the only file a read that cannot use it renames.
func loadApplicationBook(path string, own bool) (*Book, error) {
	owner, e := currentAccount()
	if e != nil {
		return nil, e
	}
	b := &Book{path: path, own: own, application: true, owner: owner, decided: map[string]chan struct{}{}, gate: watch.NewGate(watch.DefaultWaiters)}
	if own {
		// This version's own Book decides nothing until OpenAfterRights
		// has compared it with the rights state; the sequence saves its
		// dropped rows.
		if _, e := b.readApplicationRaw(); e != nil {
			return b, e
		}
		b.rightsUnknown = true
		return b, nil
	}
	f, e := b.readApplication()
	if e == nil && len(f.dropped) > 0 {
		// The cleaned book is saved at once, so each dropped row is logged
		// once.
		for _, note := range f.dropped {
			slog.Warn("asks: unreadable row dropped", "row", note)
		}
		if err := b.changeApplication(func(*book) error { return nil }); err != nil {
			slog.Warn("asks: the book without its unreadable rows could not be saved", "error", err)
		}
	}
	return b, e
}
func (b *Book) ApplicationProfile() bool { return b != nil && b.application }

// Retained native records share the Book's strict canonical JSON owner.
func decodeRetainedJSON(data []byte, v any) error   { return catalogue.DecodeRetainedJSON(data, v) }
func canonicalRetainedJSON(data []byte, v any) bool { return catalogue.CanonicalRetainedJSON(data, v) }

func decodeApplication(data []byte) (book, error) {
	if data == nil {
		return book{Profile: ApplicationProfile}, nil
	}
	// A Book formatted with line breaks is the same Book: the whitespace
	// between values goes, and every value keeps its bytes.
	var compact bytes.Buffer
	if json.Compact(&compact, data) == nil {
		data = compact.Bytes()
	}
	var f book
	// Each record decodes on its own: one this version cannot read is set
	// aside and carried, and the rest of the Book loads.
	wire := bookRead{bookPlain: (*bookPlain)(&f)}
	if e := decodeRetainedJSON(data, &wire); e != nil {
		return book{}, e
	}
	raws := wire.Asks
	f.Asks, f.Admissions, f.Choices = nil, nil, nil
	version := applicationProfileVersion(f.Profile)
	content := version >= applicationProfileVersion(contentApplicationProfile)
	if (f.Imported != nil || f.RetiredAnswers != nil) && f.Profile != ApplicationProfile {
		return f, errors.New("asks: only version 14 records its import")
	}
	nativeOwnership := version >= applicationProfileVersion(nativeApplicationProfile)
	if err := f.validateNativeOwners(nativeOwnership); err != nil {
		return f, err
	}
	typedResponder := version >= applicationProfileVersion(responderApplicationProfile)
	shareHashes := version >= applicationProfileVersion(shareApplicationProfile)
	audited := version >= applicationProfileVersion(auditApplicationProfile)
	delegated := version >= applicationProfileVersion(delegatedApplicationProfile)
	askerProgram := version >= applicationProfileVersion(askerProgramApplicationProfile)
	typed := version >= applicationProfileVersion(typedApplicationProfile)
	ordinary := version >= applicationProfileVersion(ordinaryApplicationProfile)
	structured := version >= applicationProfileVersion(structuredApplicationProfile)
	known := version >= applicationProfileVersion(previousApplicationProfile) && version <= applicationProfileVersion(ApplicationProfile)
	if !known || len(wire.Admissions) > MaxApplicationAdmissions || len(raws) > MaxApplicationAdmissions || len(wire.Choices) > MaxOrdinaryAdmissions || !ordinary && (len(wire.Choices) != 0 || f.ChoiceTimeMs != 0) {
		return f, errors.New("asks: unsupported application state")
	}
	if !delegated && (len(f.Delegated) != 0 || f.DelegatedSinceMs != 0) {
		return f, errors.New("asks: version 6 and earlier cannot carry shared choices")
	}
	if !audited && (len(f.Answers) != 0 || f.AnswersSinceMs != 0) || audited && (len(f.Delegated) != 0 || f.DelegatedSinceMs != 0) {
		return f, errors.New("asks: only versions 9 and 10 carry the answer audit")
	}
	ids := map[string]bool{}
	recordProblem := func(r *Record) error {
		if r == nil || r.ID == "" || ids[r.ID] {
			return errors.New("asks: invalid application record")
		}
		q, ok := Find(r.Key)
		if !validRecordContent(*r) || !content && r.Content != nil {
			return errors.New("asks: invalid retained catalogue content")
		}
		if !ok || r.Asked.IsZero() || r.Asker == "" || !validRecordedPublisher(r) {
			return errors.New("asks: invalid application question")
		}
		if r.AnsweredBy != "" && r.AnsweredBy != AnsweredByOperator && r.AnsweredBy != AnsweredByResponder {
			return errors.New("asks: invalid answerer")
		}
		if r.Answerer != "" && (r.AnsweredBy != AnsweredByResponder || !validAnswerer(r.Answerer)) || r.TypedPermission != nil && r.AnsweredBy == AnsweredByResponder && !validAnswerer(r.Answerer) {
			return errors.New("asks: invalid answering program")
		}
		if f.Profile == previousApplicationProfile && r.Answerer != "" {
			return errors.New("asks: version 1 cannot carry answering program")
		}
		// The display name is derived from the bound program, never stored apart from it.
		if r.AskerProgram != "" && (!askerProgram || !validAskerProgram(r.AskerProgram) || r.Asker != AskerDisplay(r.AskerProgram)) {
			return errors.New("asks: invalid asker program")
		}
		if r.Permission != nil && (!structured || r.Key != FirstUseKey || !ValidPermissionRequest(*r.Permission)) ||
			structured && r.Key == FirstUseKey && r.Permission == nil {
			return errors.New("asks: invalid structured permission")
		}
		if r.TypedPermission != nil && (!typed || r.Key != TypedPermissionKey || r.Permission != nil || !ValidTypedPermission(*r.TypedPermission) || r.AnsweredBy == AnsweredByResponder && !typedResponder) || r.Key == TypedPermissionKey && r.TypedPermission == nil {
			return errors.New("asks: invalid typed permission")
		}
		if r.TypedPermission != nil && (r.About != r.TypedPermission.Effect.Subject.Program || r.Text != "OA permission request" ||
			!slices.Equal(r.Options, []string{"allow", "refuse"}) && (!content || !typedPermissionOnce(*r))) {
			return errors.New("asks: mismatched typed permission projection")
		}
		if r.Pending() {
			if r.Yes || r.Kept || !r.Answered.IsZero() || r.AnsweredBy != "" || r.Answerer != "" {
				return errors.New("asks: invalid pending decision")
			}
		} else {
			option, ok := recordedQuestionOption(*r, q, r.Option, r.AnsweredBy)
			if !ok || option.Yes != r.Yes || option.Kept != r.Kept || r.Answered.IsZero() {
				return errors.New("asks: invalid recorded decision")
			}
		}
		return nil
	}
	records := make([]readRecord, 0, len(raws))
	for _, raw := range raws {
		var r *Record
		problem := decodeRetainedJSON(raw, &r)
		if problem == nil {
			problem = recordProblem(r)
		}
		if problem == nil && !canonicalRetainedJSON(raw, r) {
			problem = errors.New("asks: noncanonical application record")
		}
		if problem != nil {
			records = append(records, readRecord{raw: raw, problem: problem})
			continue
		}
		ids[r.ID] = true
		if slices.Contains(f.RetiredAnswers, r.ID) {
			records = append(records, readRecord{raw: raw, problem: errAnswerRetired})
			continue
		}
		records = append(records, readRecord{raw: raw, r: r})
	}
	f.readAdmissions(records, wire.Admissions, nativeOwnership, shareHashes)
	f.placeRecords(records, raws != nil)
	f.readChoices(wire.Choices, nativeOwnership, delegated, shareHashes)
	// The checks of the lists run again on the lists as rebuilt.
	if err := f.validateNativeOwners(nativeOwnership); err != nil {
		return f, err
	}
	if !shareHashes && (slices.ContainsFunc(f.Admissions, func(a applicationAdmission) bool { return a.ProgramHash != "" }) ||
		slices.ContainsFunc(f.Choices, func(a choiceAdmission) bool { return a.ProgramHash != "" })) {
		return f, errors.New("asks: only version 10 carries program fingerprints")
	}
	// This version owns a canonical JSON file. Refuse duplicate fields, invalid
	// Unicode and alternate spellings before they can normalize authority data.
	if !canonicalRetainedJSON(data, &f) {
		return f, errors.New("asks: noncanonical application state")
	}
	// Only ids of retired records still in the file stay listed; the next
	// write drops the rest.
	f.RetiredAnswers = slices.DeleteFunc(f.RetiredAnswers, func(id string) bool {
		return !slices.ContainsFunc(f.setAside, func(s setAsideRecord) bool { return s.cause == errAnswerRetired.Error() && s.id == id })
	})
	// Versions 7 and 8 audited only assistants' answers to shared choices;
	// those entries open the answer audit, oldest first (ASK-O15).
	if !audited {
		for _, d := range f.Delegated {
			f.Answers = append(f.Answers, retainedAnswer{AnswerEntry: delegatedEntry(d)})
		}
		f.AnswersSinceMs = f.DelegatedSinceMs
		f.Delegated, f.DelegatedSinceMs = nil, 0
	}
	if e := validateChoicePartition(f); e != nil {
		return f, e
	}
	if !content && slices.ContainsFunc(f.Answers, func(answer retainedAnswer) bool { return answer.Content != nil }) {
		return f, errors.New("asks: legacy profile carries catalogue content")
	}
	dropUnreadableNotifications(&f)
	if e := validateNotificationPartition(f); e != nil {
		return f, e
	}
	if f.Profile == previousApplicationProfile || f.Profile == answererApplicationProfile {
		for _, r := range f.Asks {
			r.legacyPermission = r.Key == FirstUseKey
		}
	}
	return f, nil
}

func (b *Book) validatePermissionAccounts(f book) error {
	for _, a := range f.Admissions {
		if a.NativeOwner != nil && a.NativeOwner.Subject.Account != b.owner {
			return errors.New("asks: foreign native admission account")
		}
	}
	for _, a := range f.Choices {
		if a.NativeOwner != nil && a.NativeOwner.Subject.Account != b.owner {
			return errors.New("asks: foreign native choice account")
		}
	}
	for _, a := range f.Notifications {
		if a.NativeOwner != nil && a.NativeOwner.Subject.Account != b.owner {
			return errors.New("asks: foreign native notification account")
		}
	}
	for _, r := range f.Asks {
		if r.Permission != nil && r.Permission.Targets[0].Account != b.owner {
			return errors.New("asks: foreign permission account")
		}
		if r.TypedPermission != nil && r.TypedPermission.Effect.Subject.Account != b.owner {
			return errors.New("asks: foreign typed permission account")
		}
	}
	for _, answer := range f.Answers {
		if answer.Content != nil && answer.Content.Permission != nil && answer.Content.Permission.Targets[0].Account != b.owner {
			return errors.New("asks: foreign audited permission account")
		}
	}
	return nil
}

func (b *Book) readApplication() (book, error) {
	// A Book whose rights state is unknown may belong to the state before a
	// reset: none of its records decides anything.
	if b.rightsUnknown {
		return book{}, errRightsStateUnknown
	}
	f, e := b.readApplicationRaw()
	if e == nil {
		// Expired questions are not retained (ASK-A7); the next edit writes that.
		f.expire(b.clock(), b.lifetimeOf)
		f.collectChoices(f.ChoiceTimeMs)
		f.collectNotifications(f.ChoiceTimeMs)
	}
	return f, e
}

// readApplicationRaw reads the stored Book as written, before expiry.
func (b *Book) readApplicationRaw() (book, error) {
	if e := b.applicationFile(); e != nil {
		return book{}, e
	}
	data, e := cas.ReadLimit(b.path, MaxApplicationFileBytes)
	if b.own && errors.Is(e, cas.ErrTooLarge) {
		return b.setAsideUnreadable(e)
	}
	if e != nil {
		return book{}, e
	}
	f, e := decodeApplication(data)
	if b.own && e != nil {
		return b.setAsideUnreadable(e)
	}
	if e != nil {
		return book{}, e
	}
	// Another account's Book is refused and left where it is.
	if e = b.validatePermissionAccounts(f); e != nil {
		return book{}, e
	}
	logSetAside(f)
	return f, nil
}

// changeApplication applies edit to the current state with expired questions
// removed (ASK-A7). Callers hold b.mu; waiters on an expired question are
// released.
func (b *Book) changeApplication(edit func(*book) error) error {
	return b.changeApplicationAttempt(nil, edit)
}

func (b *Book) changeApplicationAttempt(guard *permissionEditGuard, edit func(*book) error) error {
	if b.rightsUnknown {
		return errRightsStateUnknown
	}
	return b.changeApplicationHeld(guard, edit)
}

// changeApplicationHeld is changeApplicationAttempt for the opening
// sequence, which writes while the Book decides nothing yet.
func (b *Book) changeApplicationHeld(guard *permissionEditGuard, edit func(*book) error) error {
	if e := b.applicationFile(); e != nil {
		return e
	}
	var expired []string
	var changes questionChanges
	var occurrences []OccurrenceChange
	var after map[occurrenceKey]occurrence
	propose := func(data []byte) ([]byte, error) {
		changes = questionChanges{}
		occurrences, after = nil, nil
		f, e := decodeApplication(data)
		if e != nil {
			return nil, e
		}
		logSetAside(f)
		ids, pending := pendingQuestions(&f)
		before := occurrenceStates(&f)
		if e = b.validatePermissionAccounts(f); e != nil {
			return nil, e
		}
		legacy := f.Profile != ApplicationProfile
		snapshot := func() ([]byte, error) {
			if !legacy {
				return nil, nil
			}
			return json.Marshal(&f)
		}
		beforeMaintenance, e := snapshot()
		if e != nil {
			return nil, e
		}
		oldChoiceTime := f.ChoiceTimeMs
		expired = f.expire(b.clock(), b.lifetimeOf)
		choiceTime := f.choiceTime(b.clock().UnixMilli())
		choiceExpired := append(f.collectChoices(choiceTime), f.collectNotifications(choiceTime)...)
		if f.ChoiceTimeMs == 0 || len(choiceExpired) > 0 {
			f.noteChoiceTime(choiceTime)
		}
		expired = append(expired, choiceExpired...)
		maintainedChoiceTime := f.ChoiceTimeMs
		f.ChoiceTimeMs = oldChoiceTime
		afterMaintenance, e := snapshot()
		f.ChoiceTimeMs = maintainedChoiceTime
		if e != nil {
			return nil, e
		}
		// Resolve known legacy first-use records before emitting the new profile.
		for _, r := range f.Asks {
			if r.legacyPermission {
				permission, ok := PermissionForRecord(b.owner, *r)
				if !ok {
					return nil, errors.New("asks: invalid legacy permission")
				}
				r.Permission, r.legacyPermission = &permission, false
			}
		}
		// An admission from before version 10 takes its record's program
		// fingerprint, so a later retirement keeps its share (ASK-P5).
		f.fillProgramHashes()
		beforeEdit, e := snapshot()
		if e != nil {
			return nil, e
		}
		b.keepRoom(&f)
		if e = edit(&f); e != nil {
			return nil, e
		}
		afterEdit, e := snapshot()
		if e != nil {
			return nil, e
		}
		// A replay may inspect a legacy Book without changing it. Commit the
		// new representation only with an operation or expiry-maintenance edit.
		if legacy && bytes.Equal(beforeMaintenance, afterMaintenance) && bytes.Equal(beforeEdit, afterEdit) {
			return guard.proposal(data)
		}
		changes = diffQuestions(&f, ids, pending, expired)
		after = occurrenceStates(&f)
		occurrences = diffOccurrences(before, after, &f, expired)
		f.Profile = ApplicationProfile
		if e := validateChoicePartition(f); e != nil {
			return nil, e
		}
		if e := validateNotificationPartition(f); e != nil {
			return nil, e
		}
		next, e := json.Marshal(&f)
		if e != nil {
			return nil, e
		}
		return guard.proposal(next)
	}
	var e error
	if guard == nil {
		e = cas.ChangeLimit(b.path, MaxApplicationFileBytes, propose)
	} else {
		ctx := cas.WithCommitCheck(guard.ctx, guard.check)
		e = cas.ChangeLimitContext(ctx, b.path, MaxApplicationFileBytes, propose)
		if e != nil {
			// A refused or superseded proposal cannot settle its expiry
			// maintenance or publish any of its changes.
			return e
		}
	}
	for _, id := range expired {
		b.settle(id)
	}
	if e == nil {
		b.recordChanges(occurrences, after)
		b.emit(changes)
	}
	return e
}
func (b *Book) applicationFile() error {
	info, e := os.Lstat(b.path)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	if !info.Mode().IsRegular() {
		return errors.New("asks: application state must be a regular file")
	}
	return nil
}
func ValidRequestKey(key string) bool {
	return len(key) > 0 && len(key) <= 128 && utf8.ValidString(key) && strings.IndexFunc(key, unicode.IsControl) < 0
}
func applicationQuestion(display, key string, slots map[string]string) (Ask, string, error) {
	a, text, err := catalogue.ApplicationQuestion(display, key, slots)
	return Ask{Asker: a.Asker, Key: a.Key, Slots: a.Slots}, text, err
}

// AskApplication receives only receiver-derived scope/display/evidence. It is a
// provider method; the application service supplies these after native binding.
// It records no publisher; AskApplicationFrom does.
func (b *Book) AskApplication(scope, display, requestKey, key string, slots map[string]string, via listen.Seen) (Record, string, error) {
	return b.AskApplicationFrom(scope, display, requestKey, key, slots, via, Publisher{})
}

// AskApplicationFrom is AskApplication recording publisher, the requester's
// code signer the admitting service verified at admission (ASK-A6), with a new
// question. A replay or a shared question keeps the evidence it was admitted with.
func (b *Book) AskApplicationFrom(scope, display, requestKey, key string, slots map[string]string, via listen.Seen, publisher Publisher) (Record, string, error) {
	return b.askApplicationFrom(nil, scope, display, "", requestKey, key, slots, via, publisher, nil, nil)
}

// AskApplicationAs is AskApplicationFrom for the bound program the receiver
// derived scope from (ASK-A1). The new record keeps that program and shows
// AskerDisplay of it as its asker (ASK-A2). A replay or a shared question
// keeps the record it was admitted with.
func (b *Book) AskApplicationAs(scope, program, requestKey, key string, slots map[string]string, via listen.Seen, publisher Publisher) (Record, string, error) {
	if !validAskerProgram(program) {
		return Record{}, "invalid", nil
	}
	return b.askApplicationFrom(nil, scope, AskerDisplay(program), program, requestKey, key, slots, via, publisher, nil, nil)
}

// AskerDisplay is the display name of a bound asker program: its file name.
// It is the one derivation of Record.Asker from Record.AskerProgram (ASK-A2).
// A display name confers no authority and identifies no program.
func AskerDisplay(program string) string { return typedpermission.AskerDisplay(program) }

// validAskerProgram reports whether program is a bound program an application
// record may keep as its asker (ASK-A1): a clean absolute executable path.
func validAskerProgram(program string) bool {
	return validAsker(program) && !strings.HasPrefix(program, identity.PackagedProgramPrefix)
}

// AskPermissionFrom is trusted runtime integration. No application service
// request carries permission data; the runtime derives it from its own refusal.
func (b *Book) AskPermissionFrom(scope, display, requestKey string, permission PermissionRequest, via listen.Seen, publisher Publisher) (Record, string, error) {
	return b.askPermissionFrom(scope, display, requestKey, permission, via, publisher, nil)
}

// AskPermissionFromBox is AskPermissionFrom for a refusal of a boxed caller:
// the permission's target is box:<app>, every box of the app box names, and
// the record shows box.Name() as its asker and pins box in its retained
// slots (ASK-B1). The display is the runtime's own, resolved from the box's
// record; nothing the box sent names it.
func (b *Book) AskPermissionFromBox(scope, requestKey string, permission PermissionRequest, via listen.Seen, publisher Publisher, box BoxDisplay) (Record, string, error) {
	return b.askPermissionFromBox(scope, requestKey, permission, via, publisher, box, nil)
}

func (b *Book) askPermissionFromBox(scope, requestKey string, permission PermissionRequest, via listen.Seen, publisher Publisher, box BoxDisplay, guard *permissionEditGuard) (Record, string, error) {
	if !ValidPermissionRequest(permission) || !identity.ValidOneBoxSubject(box.Subject) {
		return Record{}, "invalid", nil
	}
	pin := box.Slots()
	if d, ok := BoxDisplayOf(pin); !ok || d.AppSubject() != permission.Targets[0].Program {
		return Record{}, "invalid", nil
	}
	return b.askPermissionWithGuard(scope, box.Name(), requestKey, permission, via, publisher, pin, guard)
}

func (b *Book) askPermissionFrom(scope, display, requestKey string, permission PermissionRequest, via listen.Seen, publisher Publisher, pin map[string]string) (Record, string, error) {
	return b.askPermissionWithGuard(scope, display, requestKey, permission, via, publisher, pin, nil)
}

func (b *Book) askPermissionWithGuard(scope, display, requestKey string, permission PermissionRequest, via listen.Seen, publisher Publisher, pin map[string]string, guard *permissionEditGuard) (Record, string, error) {
	if !ValidPermissionRequest(permission) || permission.Targets[0].Account != b.owner {
		return Record{}, "invalid", nil
	}
	provider, pairedProvider := ProviderPermissionName(permission)
	permission, err := NewPermissionRequest(permission.Targets[0])
	if err != nil {
		return Record{}, "invalid", nil
	}
	if pairedProvider {
		companion := permission.Targets[0]
		companion.Action = "abstraction.inference/complete"
		companion.Resource = "host:" + provider
		permission.Targets = append(permission.Targets, companion)
	}
	// The asking program is the permission's own program when it is one; a
	// box keeps the display the runtime resolved for it.
	asker := ""
	_, boxed := BoxDisplayOf(pin)
	_, extension := ExtensionDisplayOf(pin)
	if program := permission.Targets[0].Program; !boxed && !extension && validAskerProgram(program) {
		asker, display = program, AskerDisplay(program)
	}
	return b.askApplicationWithGuard(nil, scope, display, asker, requestKey, FirstUseKey, nil, via, publisher, &permission, pin, guard)
}

// askApplicationFrom admits one question. pin holds the slots the runtime
// pins on a question about a box (ASK-B1): they join the retained content
// and stay out of the fingerprint. A replay returns the display its first
// admission pinned.
func (b *Book) askApplicationFrom(native *nativeApplicationOwner, scope, display, program, requestKey, key string, slots map[string]string, via listen.Seen, publisher Publisher, permission *PermissionRequest, pin map[string]string) (Record, string, error) {
	return b.askApplicationWithGuard(native, scope, display, program, requestKey, key, slots, via, publisher, permission, pin, nil)
}

func (b *Book) askApplicationWithGuard(native *nativeApplicationOwner, scope, display, program, requestKey, key string, slots map[string]string, via listen.Seen, publisher Publisher, permission *PermissionRequest, pin map[string]string, guard *permissionEditGuard) (Record, string, error) {
	if key == TypedPermissionKey || catalogue.Retired(key) {
		return Record{}, "invalid", nil
	}
	if !b.application {
		return Record{}, "", errors.New("asks: application Book required")
	}
	if !ValidRequestKey(scope) || !ValidRequestKey(requestKey) {
		return Record{}, "invalid", nil
	}
	var a Ask
	var text string
	var e error
	if permission == nil {
		a, text, e = applicationQuestion(display, key, slots)
	} else {
		t := permission.Targets[0]
		a = Ask{Asker: display, Key: FirstUseKey, Slots: map[string]string{"program": t.Program}}
		// Keep the legacy metadata projection complete for older readers.
		text = t.Program + " wants to " + t.Action + " on " + t.Resource
	}
	if e != nil {
		return Record{}, "invalid", nil
	}
	var recordedPermission = permission
	if key == FirstUseKey && permission == nil {
		p, err := NewPermissionRequest(PermissionTarget{Account: b.owner, Program: a.Slots["program"], Action: a.Slots["action"], Resource: a.Slots["resource"]})
		if err != nil {
			return Record{}, "invalid", nil
		}
		recordedPermission = &p
		// The retained content names the program as its permission names it
		// (ValidCatalogueContent): the subject spelling, so an 8.3 alias in the
		// asking slots becomes the program's own name before it is stored.
		if program := p.Targets[0].Program; program != slots["program"] {
			slots = maps.Clone(slots)
			slots["program"] = program
			if a, text, e = applicationQuestion(display, key, slots); e != nil {
				return Record{}, "invalid", nil
			}
		}
	}
	canonical, _ := json.Marshal(struct {
		Key        string
		Slots      map[string]string
		Permission *PermissionRequest `json:",omitempty"`
	}{key, slots, permission})
	sum := sha256.Sum256(canonical)
	fingerprint := hex.EncodeToString(sum[:])
	b.mu.Lock()
	defer b.mu.Unlock()
	var out Record
	outcome := ""
	e = b.changeApplicationWithGuard(guard, func(f *book) error {
		out, outcome = Record{}, ""
		selected, nativeErr := f.nativeScope(native, scope, "application", requestKey)
		if nativeErr != nil {
			return nativeErr
		}
		if !ValidRequestKey(selected) {
			return errors.New("asks: invalid application scope")
		}
		scope = selected

		for _, ad := range f.Admissions {
			if ad.Scope == scope && ad.Key == requestKey {
				if ad.Fingerprint != fingerprint {
					outcome = "conflict"
					return nil
				}
				i := f.index(ad.ID)
				if i < 0 {
					outcome = "gone"
					return nil
				}
				out = *f.Asks[i]
				outcome = recordOutcome(out)
				return nil
			}
		}
		if f.admissionCount() >= MaxApplicationAdmissions {
			return ErrApplicationCapacity
		}
		for _, ad := range f.Admissions {
			if ad.Scope != scope || ad.Fingerprint != fingerprint {
				continue
			}
			i := f.index(ad.ID)
			if i >= 0 && (f.Asks[i].Pending() || f.Asks[i].Kept) {
				out = *f.Asks[i]
				break
			}
		}
		if out.ID == "" {
			if len(f.Asks)+len(f.setAside) >= MaxApplicationAdmissions {
				return f.capacityRefusal()
			}
			q, _ := Find(key)
			publisher = publisher.recorded()
			out = Record{ID: random(16), Asker: display, AskerProgram: program, Key: key, About: a.Slots[q.About], Text: text, Options: q.OptionNames(), Asked: b.clock().UTC(), Via: via,
				Publisher: publisher.Subject, PublisherTrusted: publisher.Trusted,
				ProgramDescription: publisher.Description, ProgramOriginalName: publisher.OriginalName, Permission: recordedPermission, AskerImage: publisher.Image}
			if key == ProgramReviewKey {
				out.Options = ProgramReviewOptions(slots)
			}
			retained := maps.Clone(slots)
			if retained == nil {
				retained = map[string]string{}
			}
			maps.Copy(retained, pin)
			out.Content = cloneCatalogueContent(&wire.CatalogueContent{Slots: retained, Permission: recordedPermission})
			if f.nativeApplicationShareFull(native, scope, &out, true) {
				return ErrApplicationCapacity // one program's share (ASK-P5)
			}
			if o, ok := q.refusal(); ok && f.retiredRefusal(key, slots, out.About) {
				// The person's refusal kept under the retired question this
				// one replaced answers it (ruling 44.18). It never gives
				// anything, and the answer history shows it.
				out.Option, out.Answered, out.AnsweredBy = o.Name, b.clock().UTC(), AnsweredByOperator
				f.recordAnswer(questionAnswerEntry(out), b.clock().UnixMilli(), out.Content)
			}
			copy := out
			f.Asks = append(f.Asks, &copy)
		} else if f.nativeApplicationShareFull(native, scope, &out, false) {
			return ErrApplicationCapacity
		}
		f.Admissions = append(f.Admissions, applicationAdmission{NativeOwner: native.recorded(scope), Scope: scope, Key: requestKey, Fingerprint: fingerprint, ID: out.ID, ProgramHash: native.programFingerprint(scope, &out)})
		outcome = recordOutcome(out)
		return nil
	})
	if guard != nil && e != nil {
		return Record{}, "", e
	}
	return out, outcome, e
}

// ApplicationRecord reads one retained question by id. found is false when no
// retained question has that id; a storage failure is an error.
func (b *Book) ApplicationRecord(id string) (Record, bool, error) {
	if !b.application {
		return Record{}, false, errors.New("asks: application Book required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	f, e := b.readApplication()
	if e != nil {
		return Record{}, false, e
	}
	if i := f.index(id); i >= 0 {
		return *f.Asks[i], true, nil
	}
	return Record{}, false, nil
}

// retiredRefusal reports whether f keeps the person's refusal, under a
// retired question replaced by key, about the same folder for the box slots
// name. Only a kept answer that gives nothing, given by the operator and no
// answering program, applies (ruling 44.18): the question that replaced it
// is the person's alone.
func (f *book) retiredRefusal(key string, slots map[string]string, about string) bool {
	if about == "" {
		return false
	}
	for _, r := range f.Asks {
		if r.Kept && !r.Yes && !r.Pending() && r.AnsweredBy == AnsweredByOperator && r.Answerer == "" && r.About == about && catalogue.RetiredRefusal(r.Key, key, slots["box"]) {
			return true
		}
	}
	return false
}

func recordOutcome(r Record) string {
	if r.Pending() {
		return "pending"
	}
	return "answered"
}

// ReleaseAnsweredApplication removes the question scope's key names when it
// is answered with option, with every admission naming it and no tombstone,
// the way expiry removes a pending question (ASK-A7): the key then admits a
// new question. A runtime releases a first-use question whose applied allow
// no longer holds, or whose refuse is older than its interval (ASK-R2). A
// pending, dismissed or otherwise answered question stays. It reports
// whether a question was removed.
func (b *Book) ReleaseAnsweredApplication(scope, key, option string) (bool, error) {
	return b.ReleaseAnsweredApplicationID(scope, key, "", option)
}

// ReleaseAnsweredApplicationID also checks the observed occurrence under the
// Book edit lock. A replacement answer under the same key cannot be released.
func (b *Book) nativeReleaseAnsweredApplicationID(native *nativeApplicationOwner, scope, key, expectedID, option string) (bool, error) {
	return b.releaseAnsweredApplicationID(native, scope, key, expectedID, option, nil)
}

func (b *Book) releaseAnsweredApplicationID(native *nativeApplicationOwner, scope, key, expectedID, option string, guard *permissionEditGuard) (bool, error) {
	if !b.application {
		return false, fmt.Errorf("asks: application Book required")
	}
	if scope == "" || !ValidRequestKey(key) || option == "" {
		return false, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	released := false
	unchanged := errors.New("asks: release without edit")
	err := b.changeApplicationWithGuard(guard, func(f *book) error {
		released = false
		selected, nativeErr := f.nativeScope(native, scope, "application", key)
		if nativeErr != nil {
			return nativeErr
		}
		scope = selected

		id := ""
		for _, a := range f.Admissions {
			if a.Scope == scope && a.Key == key {
				id = a.ID
				break
			}
		}
		i := f.index(id)
		if id == "" || i < 0 || expectedID != "" && id != expectedID || f.Asks[i].Pending() || f.Asks[i].Option != option {
			return unchanged
		}
		f.Asks = slices.Delete(f.Asks, i, i+1)
		f.Admissions = slices.DeleteFunc(f.Admissions, func(a applicationAdmission) bool { return a.ID == id })
		released = true
		return nil
	})
	if errors.Is(err, unchanged) {
		return false, nil
	}
	if guard != nil && err != nil {
		return false, err
	}
	return released, err
}

// ReleaseUnsavedAllow removes a person's Allow, answered through the
// operator, whose permission its effect owner could not save, with every
// admission naming it. Only a first-use or typed permission question is
// released. The asker's next request, under the same key included, then asks
// afresh. The answer audit keeps the person's click.
//
// keep runs under the Book lock, in the Book-then-effect order of
// WithApplicationRecordContext, and reports whether the effect owner saved
// id after all (its completion receipt). A save pinned through that method
// either finished before keep reads it, or finds no record afterwards. An
// error from keep keeps the Allow. It reports whether a question was removed.
func (b *Book) ReleaseUnsavedAllow(id string, keep func() (bool, error)) (bool, error) {
	if !b.application {
		return false, fmt.Errorf("asks: application Book required")
	}
	if !ValidRequestKey(id) || keep == nil {
		return false, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	released := false
	unchanged := errors.New("asks: release without edit")
	err := b.changeApplication(func(f *book) error {
		i := f.index(id)
		if i < 0 {
			return unchanged
		}
		r := f.Asks[i]
		if r.Key != FirstUseKey && r.Key != TypedPermissionKey || r.Pending() || r.Option != "allow" || r.AnsweredBy != AnsweredByOperator {
			return unchanged
		}
		if saved, err := keep(); err != nil || saved {
			return unchanged
		}
		f.Asks = slices.Delete(f.Asks, i, i+1)
		f.Admissions = slices.DeleteFunc(f.Admissions, func(a applicationAdmission) bool { return a.ID == id })
		released = true
		return nil
	})
	if errors.Is(err, unchanged) {
		return false, nil
	}
	if err == nil {
		b.settle(id)
	}
	return released, err
}

// WithApplicationRecordContext pins a retained occurrence and its admission
// through a trusted separate-owner effect. Lock order is Book then effect;
// the effect must never reenter Book. Every retained ID is supplied for safe
// orphan-proof pruning. The read pin writes no Book content.
func (b *Book) WithApplicationRecordContext(ctx context.Context, id string, use func(Record, string, []string) error) (bool, error) {
	for !b.mu.TryLock() {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
	defer b.mu.Unlock()
	if !b.application || use == nil {
		return false, errors.New("asks: application Book and trusted effect required")
	}
	if err := b.applicationFile(); err != nil {
		return false, err
	}
	found := false
	err := cas.ChangeLimitContext(ctx, b.path, MaxApplicationFileBytes, func(data []byte) ([]byte, error) {
		f, err := decodeApplication(data)
		if err != nil {
			return nil, err
		}
		if err = b.validatePermissionAccounts(f); err != nil {
			return nil, err
		}
		f.expire(b.clock(), b.lifetimeOf)
		i := f.index(id)
		if i < 0 {
			return data, nil
		}
		scope := ""
		for _, ad := range f.Admissions {
			if ad.ID == id {
				scope = ad.Scope
				break
			}
		}
		retained := make([]string, 0, len(f.Asks))
		for _, r := range f.Asks {
			retained = append(retained, r.ID)
		}
		found = true
		if err := use(*f.Asks[i], scope, retained); err != nil {
			return nil, err
		}
		return data, nil
	})
	return found, err
}

func (b *Book) nativeObserveApplication(native *nativeApplicationOwner, scope, key string) (Record, string, error) {
	if !b.application {
		return Record{}, "", fmt.Errorf("asks: application Book required")
	}
	if scope == "" || !ValidRequestKey(key) {
		return Record{}, "invalid", nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	f, e := b.readApplication()
	if e != nil {
		return Record{}, "", e
	}

	selected, nativeErr := f.nativeScope(native, scope, "application", key)
	if nativeErr != nil {
		return Record{}, "", nativeErr
	}
	scope = selected

	for _, a := range f.Admissions {
		if a.Scope == scope && a.Key == key {
			i := f.index(a.ID)
			if i < 0 {
				return Record{}, "gone", nil
			}
			r := *f.Asks[i]
			return r, recordOutcome(r), nil
		}
	}
	return Record{}, "unknown", nil
}
