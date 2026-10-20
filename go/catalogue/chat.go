package catalogue

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// The slots a runtime pins on a first-use question about the tasks one chat
// of another app sends: the sending app's registered title and the chat's
// title. Each name carries a dot, which no catalogue placeholder has.
const (
	chatSenderSlot = "chat.sender"
	chatTitleSlot  = "chat.title"
)

// maxChatTitle bounds a chat's title in runes.
const maxChatTitle = 64

// ChatDisplay is the chat a first-use question is about: Sender is the
// sending app's registered title, and Title the chat's title as the sending
// app reported it, which nothing verifies. Title is empty for an untitled
// chat.
type ChatDisplay struct {
	Sender, Title string
}

// CleanChatTitle is title as a question may show it: one line without
// control or format characters, cut at 64 runes, or "" when nothing is left.
func CleanChatTitle(title string) string {
	title = strings.Join(strings.FieldsFunc(title, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) || r == '“' || r == '”' || r == '"'
	}), " ")
	if runes := []rune(title); len(runes) > maxChatTitle {
		title = string(runes[:maxChatTitle-1]) + "…"
	}
	return title
}

// Chat is the chat as a sentence names it: the chat “title”, or one of its
// chats when it has none.
func (d ChatDisplay) Chat() string {
	if d.Title == "" {
		return "one of its chats"
	}
	return "the chat “" + d.Title + "”"
}

// Slots are the display's pinned slots.
func (d ChatDisplay) Slots() map[string]string {
	out := map[string]string{chatSenderSlot: d.Sender}
	if d.Title != "" {
		out[chatTitleSlot] = d.Title
	}
	return out
}

// ValidChatDisplay reports whether d can be pinned.
func ValidChatDisplay(d ChatDisplay) bool {
	_, ok := ChatDisplayOf(d.Slots())
	return ok
}

// SplitChatDisplay separates the pinned chat display from an occurrence's
// slots. pinned reports whether any pinned slot is present, and ok whether
// they form one display. rest holds the other slots.
func SplitChatDisplay(slots map[string]string) (d ChatDisplay, rest map[string]string, pinned, ok bool) {
	rest = map[string]string{}
	for name, value := range slots {
		switch name {
		case chatSenderSlot:
			d.Sender, pinned = value, true
		case chatTitleSlot:
			d.Title, pinned = value, true
		default:
			rest[name] = value
		}
	}
	if !pinned {
		return ChatDisplay{}, rest, false, false
	}
	_, titled := slots[chatTitleSlot]
	ok = d.Sender != "" && utf8.RuneCountInString(d.Sender) <= maxChatTitle && validQuestionSlot(d.Sender) &&
		(!titled || d.Title != "" && CleanChatTitle(d.Title) == d.Title)
	return d, rest, true, ok
}

// ChatDisplayOf reads the pinned chat display of an occurrence's slots.
func ChatDisplayOf(slots map[string]string) (ChatDisplay, bool) {
	d, _, pinned, ok := SplitChatDisplay(slots)
	return d, pinned && ok
}
