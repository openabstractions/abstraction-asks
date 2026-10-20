package asks

import (
	"github.com/openabstractions/abstraction-asks/go/catalogue"
	"github.com/openabstractions/abstraction-identity/listen"
)

// ChatDisplay is catalogue.ChatDisplay: the chat of another app whose tasks a
// first-use question is about.
type ChatDisplay = catalogue.ChatDisplay

// ChatDisplayOf is catalogue.ChatDisplayOf.
func ChatDisplayOf(slots map[string]string) (ChatDisplay, bool) {
	return catalogue.ChatDisplayOf(slots)
}

// CleanChatTitle is catalogue.CleanChatTitle.
func CleanChatTitle(title string) string { return catalogue.CleanChatTitle(title) }

// AskPermissionAboutChat is AskPermissionFrom for a permission about the
// tasks one chat of another app sends: the record pins chat in its retained
// slots, and only the person answers it.
func (b *Book) AskPermissionAboutChat(scope, requestKey string, permission PermissionRequest, via listen.Seen, publisher Publisher, chat ChatDisplay) (Record, string, error) {
	if !ValidPermissionRequest(permission) || !catalogue.ValidChatDisplay(chat) {
		return Record{}, "invalid", nil
	}
	return b.askPermissionWithGuard(scope, "", requestKey, permission, via, publisher, chat.Slots(), nil)
}
