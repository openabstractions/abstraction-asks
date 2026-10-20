package catalogue

import (
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// QuestionView is a catalogue question's native popup words, rendered from
// the occurrence's retained slots (architect popup ruling 2026-11-10): one
// plain question naming the app and the action, at most one short body
// sentence, and the exact values behind Show details. Request codes, expiry
// times, keys and sources belong in Details (architect ruling 2026-11-22,
// popup-style-and-asks). The stored record text
// is unchanged; every client that reads the record still reads it.
type QuestionView struct {
	Heading string
	Body    string
	Details string
}

// PopupChoicePolicy describes display labels for selected recorded options.
// DefaultOption names a recorded refusal. CloseLabel instead describes a
// neutral close control that sends no answer. The presenter owns the current
// occurrence's options and display order.
type PopupChoicePolicy struct {
	Labels        map[string]string
	DefaultOption string
	CloseLabel    string
	// Outcomes words the settled popup record for an affirmative option
	// whose Allow is not lasting.
	Outcomes map[string]string
}

// QuestionPopupChoices reads the native button policy for the catalogue
// questions covered by the 2026-11-10 popup ruling, rows 24 to 26.
func QuestionPopupChoices(key string) (PopupChoicePolicy, bool) {
	switch key {
	case "content.replace":
		return PopupChoicePolicy{Labels: map[string]string{"once": "Allow"}, CloseLabel: "Not now"}, true
	case "download.reach":
		return PopupChoicePolicy{Labels: map[string]string{"allow": "Allow", "refuse": "Not now"}, DefaultOption: "refuse"}, true
	case BoxFolderChangeKey:
		// Ruling 31(a) of 2026-11-24: Allow and Don't allow.
		return PopupChoicePolicy{Labels: map[string]string{"allow": "Allow", "refuse": "Don't allow"}, DefaultOption: "refuse"}, true
	case AgentEnrollmentKey:
		return PopupChoicePolicy{Labels: map[string]string{"keep": "Connect", "refuse": "Not now"}, DefaultOption: "refuse"}, true
	case SelfRegisteredKey, SelfRegisteredNoRequestsKey:
		return PopupChoicePolicy{Labels: map[string]string{"keep": "Allow", "not_now": "Not now", "remove": "Not now"}, DefaultOption: "not_now"}, true
	case RightsChangeKey:
		return PopupChoicePolicy{Labels: map[string]string{"allow": "Allow", "not_now": "Not now"}, DefaultOption: "not_now"}, true
	case EngineInstallKey:
		// Batch-2 ruling 4.1 of 2026-12-05: Install and Not now.
		return PopupChoicePolicy{Labels: map[string]string{"install": "Install", "not_now": "Not now"}, DefaultOption: "not_now"}, true
	case MessagesFullToolsKey:
		// S5 ruling, 2026-11-22: the buttons are the ruling's words.
		return PopupChoicePolicy{Labels: map[string]string{"allow": "Allow for this conversation", "not_now": "Not now"}, DefaultOption: "not_now", Outcomes: map[string]string{"allow": "allowed for this conversation"}}, true
	}
	return PopupChoicePolicy{}, false
}

// messagesFullToolsHeading words the full-tools question, naming each chat
// whose title is known and leaving out one that has none.
func messagesFullToolsHeading(sender, senderChat, receiver, receiverChat string) string {
	heading := "Let " + sender + "'s messages"
	if chat := strings.TrimSpace(senderChat); chat != "" {
		heading += " (chat '" + chat + "')"
	}
	heading += " use all of " + receiver + "'s tools in this conversation"
	if chat := strings.TrimSpace(receiverChat); chat != "" {
		heading += " (chat '" + chat + "')"
	}
	return heading + "?"
}

// QuestionPresentation words the popup of a question whose catalogue entry
// has popup words; ok is false for every other key and for slots that do not
// carry every value the words need. asker is the requester's display name.
func QuestionPresentation(key, asker string, slots map[string]string) (QuestionView, bool) {
	if asker == "" || slots == nil {
		return QuestionView{}, false
	}
	has := func(names ...string) bool {
		for _, name := range names {
			if strings.TrimSpace(slots[name]) == "" {
				return false
			}
		}
		return true
	}
	request := func() []string {
		return []string{"Request: " + slots["code"], "Expires: " + slots["until"]}
	}
	switch key {
	case SelfRegisteredKey, SelfRegisteredNoRequestsKey:
		if !has("title") {
			return QuestionView{}, false
		}
		title := slots["title"]
		v := QuestionView{Heading: "Let " + title + " use OpenAbstractions?", Body: "You can turn it off on the Apps page in OpenAbstractions."}
		if key == SelfRegisteredKey && has("requests") {
			v.Body = SelfRegisteredListHeader(title) + "\n" + strings.ReplaceAll(slots["requests"], SelfRegisteredSeparator, "\n") + "\n\n" + v.Body
		}
		var details []string
		if key == SelfRegisteredKey && strings.TrimSpace(slots["purposes"]) != "" {
			details = append(details, SelfRegisteredListHeader(title))
			for _, entry := range strings.Split(slots["purposes"], SelfRegisteredSeparator) {
				words, purpose, _ := strings.Cut(entry, ": ")
				details = append(details, SelfRegisteredLine(words, purpose))
			}
		}
		if program := strings.TrimSpace(slots["program"]); program != "" {
			details = append(details, "Folder: "+filepath.Dir(program))
		}
		v.Details = strings.Join(details, "\n")
		return v, true
	case RightsChangeKey:
		if !has("requester", "change", "program", "action", "resource", "code", "until") {
			return QuestionView{}, false
		}
		return QuestionView{
			Heading: "Let " + slots["requester"] + " " + slots["change"] + "?",
			Details: strings.Join(append([]string{"Program: " + slots["program"], "Action: " + slots["action"], "Resource: " + slots["resource"]}, request()...), "\n"),
		}, true
	case MessagesFullToolsKey:
		if !has("sender", "receiver", "code", "until") {
			return QuestionView{}, false
		}
		// Ruling 2026-11-28 (s5-promotion, 4): the question names both
		// chats, so the person can tell which conversation it is. A chat
		// whose title is unknown is left out.
		return QuestionView{
			Heading: messagesFullToolsHeading(slots["sender"], slots["senderchat"], slots["receiver"], slots["receiverchat"]),
			Details: strings.Join(request(), "\n"),
		}, true
	case EngineInstallKey:
		if !has("engine", "publisher", "code", "until") {
			return QuestionView{}, false
		}
		return QuestionView{
			Heading: "Install the " + slots["engine"] + " engine from " + slots["publisher"] + "?",
			Details: strings.Join(request(), "\n"),
		}, true
	case SystemSecurityLogKey:
		if !has("code", "until") {
			return QuestionView{}, false
		}
		return QuestionView{
			Heading: "Allow " + asker + " to read one page of the Windows Security log?",
			Body:    "Windows asks for administrator approval next.",
			Details: strings.Join(request(), "\n"),
		}, true
	case "content.replace":
		if !has("target", "replacement", "code", "until") {
			return QuestionView{}, false
		}
		return QuestionView{
			Heading: "Allow " + asker + " to replace " + slots["target"] + " once?",
			Details: strings.Join(append([]string{"Replacement: " + slots["replacement"]}, request()...), "\n"),
		}, true
	case "rights.register":
		if !has("rights") {
			return QuestionView{}, false
		}
		return QuestionView{
			Heading: "Allow " + asker + " to use these permissions?",
			Details: "Permissions: " + slots["rights"],
		}, true
	case "download.reach":
		if !has("host") {
			return QuestionView{}, false
		}
		return QuestionView{Heading: "Allow " + asker + " to download from " + slots["host"] + "?"}, true
	case BoxFolderChangeKey:
		// The box is named by the display the runtime pinned (ASK-B1), never
		// by the asker, which is OA's own launcher.
		box, pinned := BoxDisplayOf(slots)
		if !pinned || !has("folder") || slots["box"] != box.Subject {
			return QuestionView{}, false
		}
		folder := slots["folder"]
		details := []string{"Folder: " + folder}
		if box.Workspace != "" {
			details = append(details, "Workspace: "+box.Workspace)
		}
		return QuestionView{
			// Ruling 31(a) of 2026-11-24: one question naming the app and
			// the folder as the person's home names it.
			Heading: "Allow " + box.App + " to change files in " + homeRelative(folder) + "?",
			Body:    box.Working(),
			Details: strings.Join(append(details, box.FolderScope()), "\n"),
		}, true
	case ApplicationCommandOnceKey:
		if !has("operation", "command", "code", "until") {
			return QuestionView{}, false
		}
		operation := lowerInitial(slots["operation"] + slots["operationmore"])
		details := []string{}
		if program := slots["program"]; program != "" {
			details = append(details, "Program: "+program)
		}
		details = append(details, "Command: "+slots["command"])
		return QuestionView{
			Heading: "Allow " + asker + " to " + operation + " this once?",
			Details: strings.Join(append(details, request()...), "\n"),
		}, true
	}
	return QuestionView{}, false
}

// folderName is a folder path's last element, the name a person knows the
// folder by; a drive root keeps its whole path.
func folderName(path string) string {
	trimmed := strings.TrimRight(path, `\/`)
	if i := strings.LastIndexAny(trimmed, `\/`); i >= 0 && i+1 < len(trimmed) {
		return trimmed[i+1:]
	}
	if trimmed == "" || strings.HasSuffix(trimmed, ":") {
		return path
	}
	return trimmed
}

// lowerInitial lowers the first letter of an operation and preserves a leading
// acronym ("OA build").
func lowerInitial(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 || !unicode.IsUpper(r) {
		return s
	}
	if next, _ := utf8.DecodeRuneInString(s[size:]); unicode.IsUpper(next) {
		return s
	}
	return string(unicode.ToLower(r)) + s[size:]
}

// SelfRegisteredListHeader heads the requests of an app's question, in the
// body and in the Details.
func SelfRegisteredListHeader(title string) string { return title + " will be able to:" }

// appQuotes turns the quotation marks of an app's sentence into single
// ones, so the sentence cannot close the marks around it.
var appQuotes = strings.NewReplacer("\u201c", "\u2018", "\u201d", "\u2019", "\"", "'", "\u201e", "\u201a")

// SelfRegisteredLine is one request of an app's question in its Details:
// OA's words for it, then the app's own sentence in quotation marks when
// it gave one.
func SelfRegisteredLine(words, purpose string) string {
	if purpose = strings.TrimSpace(purpose); purpose == "" {
		return words
	}
	return words + ": \u201c" + appQuotes.Replace(purpose) + "\u201d"
}
