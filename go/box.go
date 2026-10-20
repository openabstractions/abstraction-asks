package asks

import (
	"github.com/openabstractions/abstraction-asks/go/catalogue"
	identity "github.com/openabstractions/abstraction-identity"
)

// BoxFolderChangeKey is catalogue.BoxFolderChangeKey.
const BoxFolderChangeKey = catalogue.BoxFolderChangeKey

// BoxDisplay is catalogue.BoxDisplay: how a person reads a box, pinned on a
// question about it when the runtime admits it (ASK-B1).
type BoxDisplay = catalogue.BoxDisplay

// BoxDisplayOf is catalogue.BoxDisplayOf.
func BoxDisplayOf(slots map[string]string) (BoxDisplay, bool) { return catalogue.BoxDisplayOf(slots) }

// AboutBox is catalogue.AboutBox.
func AboutBox(key string) bool { return catalogue.AboutBox(key) }

// PersonOnly reports whether only the person answers record: a first-use
// question whose target is a box, and a question that gives a box something,
// a folder among them (ASK-B1); and a first-use question that lets a script
// host use the person's models (scriptHostQuestion, architect ruling 40,
// 2026-11-24). Delegated answering (ASK-R3, ASK-R5), the
// responder doors and the wake of an enrolled answerer's chat (ASK-R14) skip
// it, and its tier is never routine (ASK-R6).
func PersonOnly(record Record) bool {
	// The S5 promotion is the person's alone: an agent may not lift its own
	// reply-only turn (decisions/RULING-2026-11-22-S5-reply-only.md).
	if AboutBox(record.Key) || record.Key == MessagesFullToolsKey || record.Key == EngineInstallKey {
		return true
	}
	if record.Content != nil {
		if _, pinned := BoxDisplayOf(record.Content.Slots); pinned {
			return true
		}
		// A browser extension's question is answered by the person: the
		// extension reaches the models through an origin the person added
		// (inference ruling 39).
		// Any pinned extension slot counts, a malformed one included.
		if _, _, pinned, _ := catalogue.SplitExtensionDisplay(record.Content.Slots); pinned {
			return true
		}
		// A question about another app's chat changes what that app's
		// tasks may do here.
		if _, _, pinned, _ := catalogue.SplitChatDisplay(record.Content.Slots); pinned {
			return true
		}
	}
	if record.Permission != nil {
		for _, target := range record.Permission.Targets {
			if identity.ValidBoxSubject(target.Program) {
				return true
			}
		}
	}
	if typed := record.TypedPermission; typed != nil && identity.ValidBoxSubject(typed.Effect.Subject.Program) {
		return true
	}
	return scriptHostQuestion(record)
}
