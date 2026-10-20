package asks

import (
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/openabstractions/abstraction-asks/go/catalogue"
	"github.com/openabstractions/abstraction-facade/go-core/redact"
)

// The presenters a popup record names.
const (
	PresenterNative    = "native popup"
	PresenterPanel     = "panel"
	PresenterAssistant = "assistant"
)

// secretSlot reports whether a slot name carries a secret or credential
// value: OA's one redaction catalogue decides.
func secretSlot(name string) bool { return redact.SecretName(name) }

// chatSlot reports whether a slot carries a chat's title. Chat titles come
// from the person's prompts, so records carry the slot name in their place.
func chatSlot(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), "chat")
}

// popupView is the heading, body, details and button labels a presenter
// renders for r, with every secret slot value replaced by its slot name and
// every credential shape redacted.
func popupView(r Record) (view catalogue.QuestionView, buttons []string, secrets []string) {
	var slots map[string]string
	if r.Content != nil {
		slots = r.Content.Slots
	}
	rendered, ok := catalogue.QuestionPresentation(r.Key, r.Asker, slots)
	if !ok {
		rendered = catalogue.QuestionView{Heading: r.Text}
	}
	policy, _ := catalogue.QuestionPopupChoices(r.Key)
	for _, option := range r.Options {
		if label := policy.Labels[option]; label != "" {
			buttons = append(buttons, label)
		} else {
			buttons = append(buttons, option)
		}
	}
	if policy.CloseLabel != "" {
		buttons = append(buttons, policy.CloseLabel)
	}
	type masked struct{ name, value string }
	var masks []masked
	for name, value := range slots {
		secret := secretSlot(name)
		if !secret && !chatSlot(name) {
			continue
		}
		if secret {
			secrets = append(secrets, name)
		}
		if value != "" {
			masks = append(masks, masked{name, value})
		}
	}
	// Longer values first, so a value that contains another is masked whole.
	sort.Slice(masks, func(i, j int) bool {
		if len(masks[i].value) != len(masks[j].value) {
			return len(masks[i].value) > len(masks[j].value)
		}
		return masks[i].name < masks[j].name
	})
	for _, m := range masks {
		mask := "[" + m.name + "]"
		rendered.Heading = strings.ReplaceAll(rendered.Heading, m.value, mask)
		rendered.Body = strings.ReplaceAll(rendered.Body, m.value, mask)
		rendered.Details = strings.ReplaceAll(rendered.Details, m.value, mask)
	}
	// A slot of any name can hold a credential's shape, such as a command
	// line with a key in it.
	rendered.Heading = redact.Values(rendered.Heading)
	rendered.Body = redact.Values(rendered.Body)
	rendered.Details = redact.Values(rendered.Details)
	sort.Strings(secrets)
	return rendered, buttons, secrets
}

// popupRight is the rights resource and verb r asks about.
func popupRight(r Record) (resource, verb string) {
	switch {
	case r.Permission != nil && len(r.Permission.Targets) > 0:
		return r.Permission.Targets[0].Resource, r.Permission.Targets[0].Action
	case r.TypedPermission != nil:
		return r.TypedPermission.Purpose, r.TypedPermission.Origin
	case r.Content != nil:
		return r.Content.Slots["resource"], r.Content.Slots["action"]
	}
	return "", r.Key
}

// logPopupShown writes the record of r shown by presenter and remembers when.
// Callers hold b.mu.
func (b *Book) logPopupShown(r Record, presenter string, at time.Time) {
	if b.popupShown == nil {
		b.popupShown = make(map[string]time.Time)
	}
	if _, seen := b.popupShown[r.ID]; !seen {
		b.popupShown[r.ID] = at
	}
	view, buttons, secrets := popupView(r)
	resource, verb := popupRight(r)
	slog.Info("asks.popup.shown",
		"question.id", r.ID,
		"question.key", r.Key,
		"app.name", r.Asker,
		"caller.program", b.popupRequester(&r),
		"caller.publisher", r.Publisher,
		"rights.resource", resource,
		"rights.verb", verb,
		"popup.heading", view.Heading,
		"popup.body", view.Body,
		"popup.details", view.Details,
		"popup.buttons", buttons,
		"popup.secret_fields", secrets,
		"popup.presenter", presenter)
}

// popupOutcome words a settled outcome for r's popup record. An Allow takes
// the question's own word for its button.
func popupOutcome(r Record, outcome string) string {
	switch outcome {
	case SettledAllowedOnce:
		return "allowed once"
	case SettledAllowed:
		if policy, ok := catalogue.QuestionPopupChoices(r.Key); ok && policy.Outcomes[r.Option] != "" {
			return policy.Outcomes[r.Option]
		}
		return "allowed always"
	case SettledDeclined, SettledBlocked:
		return "refused"
	case SettledExpired:
		return "expired"
	case SettledWithdrawn:
		return "superseded"
	}
	return outcome
}

// logPopupResolved writes the record of r resolving with outcome at at.
// Callers hold b.mu.
func (b *Book) logPopupResolved(r Record, outcome string, at time.Time) {
	who := ""
	switch r.AnsweredBy {
	case AnsweredByOperator:
		who = "person"
	case AnsweredByResponder:
		who = "assistant " + r.Answerer
	}
	since, shown := b.popupShown[r.ID]
	if !shown {
		since = r.Asked
	}
	if outcome != "dismissed" {
		delete(b.popupShown, r.ID)
	}
	slog.Info("asks.popup.resolved",
		"question.id", r.ID,
		"popup.outcome", outcome,
		"popup.answered_by", who,
		"popup.was_shown", shown,
		"popup.wait_ms", at.Sub(since).Milliseconds())
}

// logPending writes the record of a new question r asked with slots: its key
// and its slots, with every secret slot value replaced by its slot name and
// every credential shape in the others redacted.
func logPending(r Record, slots map[string]string) {
	masked := make(map[string]string, len(slots))
	for name, value := range slots {
		if secretSlot(name) || chatSlot(name) {
			value = "[" + name + "]"
		} else {
			value = redact.Values(value)
		}
		masked[name] = value
	}
	slog.Info("pending", "id", r.ID, "question.key", r.Key, "question.slots", masked)
}
