package catalogue

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// The slots a runtime pins on a first-use question that a browser extension's
// call raised through the gateway window (inference ruling 39, 2026-11-24).
// The question's target stays the browser program the connection was bound
// to; the slots name the extension beside it. Each name carries a dot, which
// no catalogue placeholder has.
const (
	extensionOriginSlot  = "extension.origin"
	extensionTitleSlot   = "extension.title"
	extensionBrowserSlot = "extension.browser"
)

// maxExtensionText bounds the extension's title and the browser's name in
// runes, as a box's app title is bounded.
const maxExtensionText = 80

// extensionOrigin is exactly one browser extension origin:
// chrome-extension://<32 letters a to p> or moz-extension://<lowercase UUID>.
var extensionOrigin = regexp.MustCompile(`^(chrome-extension://[a-p]{32}|moz-extension://[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)

// ExtensionDisplay is how a person reads a browser extension that called the
// gateway window: the origin the person added in OpenAbstractions, the title
// the browser's installed-extension record gives it, and the browser. The
// runtime resolves the title from the browser's record when it admits the
// question; the extension wrote that record, and nothing verifies it.
type ExtensionDisplay struct {
	// Origin is chrome-extension://<id> or moz-extension://<uuid>.
	Origin string
	// Title is the extension's name in the browser's record, empty when it
	// could not be read.
	Title string
	// Browser is the browser program's display name, Chrome or Firefox.
	Browser string
}

// Name is the extension as a question names it: "Page Assist in Chrome", or
// "an extension in Chrome" when its title could not be read.
func (d ExtensionDisplay) Name() string {
	if d.Title == "" {
		return "an extension in " + d.Browser
	}
	return d.Title + " in " + d.Browser
}

// Unverified is the popup's one body sentence: where the extension's name
// comes from, and that it is unverified.
func (d ExtensionDisplay) Unverified() string {
	if d.Title == "" {
		return d.Browser + " has no readable name for this extension."
	}
	return "The name " + d.Title + " comes from " + d.Browser + " and is not verified."
}

// FirstUseScope is where a first-use answer about the extension applies: the
// browser program, for every extension the person added in OpenAbstractions.
func (d ExtensionDisplay) FirstUseScope() string {
	return "Applies to " + d.Browser + " and the extensions you added in OpenAbstractions."
}

// Slots are the display's pinned slots. A title the slots cannot hold is left
// out, and the extension then reads as "an extension in" its browser.
func (d ExtensionDisplay) Slots() map[string]string {
	out := map[string]string{extensionOriginSlot: d.Origin, extensionBrowserSlot: d.Browser}
	if d.Title != "" && utf8.RuneCountInString(d.Title) <= maxExtensionText && validQuestionSlot(d.Title) {
		out[extensionTitleSlot] = d.Title
	}
	return out
}

// ValidExtensionDisplay reports whether d can be pinned: one extension
// origin and a browser name, with a title within its bound or none.
func ValidExtensionDisplay(d ExtensionDisplay) bool {
	_, ok := ExtensionDisplayOf(d.Slots())
	return ok
}

// SplitExtensionDisplay separates the pinned extension display from an
// occurrence's slots. pinned reports whether any pinned slot is present, and
// ok whether they form one display: one extension origin, a browser name,
// and a title within its bound or none. rest holds the other slots.
func SplitExtensionDisplay(slots map[string]string) (d ExtensionDisplay, rest map[string]string, pinned, ok bool) {
	rest = map[string]string{}
	for name, value := range slots {
		switch name {
		case extensionOriginSlot:
			d.Origin, pinned = value, true
		case extensionTitleSlot:
			d.Title, pinned = value, true
		case extensionBrowserSlot:
			d.Browser, pinned = value, true
		default:
			rest[name] = value
		}
	}
	if !pinned {
		return ExtensionDisplay{}, rest, false, false
	}
	_, titled := slots[extensionTitleSlot]
	ok = extensionOrigin.MatchString(d.Origin) &&
		d.Browser != "" && strings.TrimSpace(d.Browser) == d.Browser && utf8.RuneCountInString(d.Browser) <= maxExtensionText && validQuestionSlot(d.Browser) &&
		(!titled || d.Title != "" && utf8.RuneCountInString(d.Title) <= maxExtensionText && validQuestionSlot(d.Title))
	return d, rest, true, ok
}

// ExtensionDisplayOf reads the pinned extension display of an occurrence's
// slots. ok is false when none is pinned or the pinned slots do not form one.
func ExtensionDisplayOf(slots map[string]string) (ExtensionDisplay, bool) {
	d, _, pinned, ok := SplitExtensionDisplay(slots)
	return d, pinned && ok
}
