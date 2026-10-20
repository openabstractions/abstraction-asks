package asks

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-identity/listen"
)

func TestPopupShownAndResolvedRecordsCarryRenderedText(t *testing.T) {
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(previous)

	b, err := LoadApplicationBook(filepath.Join(t.TempDir(), "book.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	b.now = func() time.Time { return now }
	record, outcome, err := b.AskApplicationAs("scope", filepath.Join(t.TempDir(), "opencode.exe"), "12345678901234567890", ApplicationCommandOnceKey,
		map[string]string{"program": "OpenCode", "operation": "Open ComfyUI", "operationmore": "", "command": "open",
			"code": "12345678901234567890", "until": now.Add(time.Minute).UTC().Format(time.RFC3339)},
		listen.Seen{}, Publisher{})
	if err != nil || outcome != "pending" {
		t.Fatal(outcome, err)
	}
	claim, err := b.ClaimPresentation(PresentationSession{Account: b.owner, Session: "session"})
	if err != nil || claim.ID != record.ID {
		t.Fatal(claim, err)
	}
	now = now.Add(2 * time.Second)
	if _, outcome, err := b.AnswerApplication(record.ID, "refuse"); err != nil || outcome != "answered" {
		t.Fatal(outcome, err)
	}
	view, _, _ := popupView(record)
	events := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var r map[string]any
		if json.Unmarshal([]byte(line), &r) == nil && r["question.id"] == record.ID {
			events[r["msg"].(string)] = r
		}
	}
	shown, resolved := events["asks.popup.shown"], events["asks.popup.resolved"]
	if shown == nil || resolved == nil {
		t.Fatal(buf.String())
	}
	if view.Heading == "" || shown["popup.heading"] != view.Heading || shown["popup.body"] != view.Body || shown["popup.presenter"] != PresenterNative ||
		shown["app.name"] != record.Asker || len(shown["popup.buttons"].([]any)) == 0 {
		t.Fatal(shown)
	}
	secret := record
	secret.Text = "Use s3cr3t-value?"
	secret.Content = &wire.CatalogueContent{Slots: map[string]string{"api_token": "s3cr3t-value"}}
	if masked, _, names := popupView(secret); strings.Contains(masked.Heading, "s3cr3t") || len(names) != 1 || names[0] != "api_token" {
		t.Fatal(masked, names)
	}
	if resolved["popup.outcome"] != "refused" || resolved["popup.answered_by"] != "person" || resolved["popup.wait_ms"] != float64(2000) {
		t.Fatal(resolved)
	}
}

// The resolved record words an Allow as the button that was pressed: a
// conversation's full tools last for that conversation, a lasting Allow
// always.
func TestPopupResolvedWordsThePressedAllow(t *testing.T) {
	for _, c := range []struct {
		name, key, requestKey, option, want string
		slots                               map[string]string
	}{
		{"full tools", MessagesFullToolsKey, "full-tools", "allow", "allowed for this conversation",
			map[string]string{"sender": "Claude", "receiver": "OpenCode", "senderchat": "chat a", "receiverchat": "chat b", "code": "a1b2c3d4", "until": "later"}},
		{"lasting allow", "download.reach", "reach", "allow", "allowed always", map[string]string{"host": "example.com"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
			defer slog.SetDefault(previous)

			b, err := LoadApplicationBook(filepath.Join(t.TempDir(), "book.json"))
			if err != nil {
				t.Fatal(err)
			}
			record, outcome, err := b.AskApplicationAs("runtime", filepath.Join(t.TempDir(), "openabstractions.exe"), c.requestKey, c.key, c.slots, listen.Seen{}, Publisher{})
			if err != nil || outcome != "pending" {
				t.Fatal(outcome, err)
			}
			if _, outcome, err := b.AnswerApplication(record.ID, c.option); err != nil || outcome != "answered" {
				t.Fatal(outcome, err)
			}
			got := ""
			for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
				var r map[string]any
				if json.Unmarshal([]byte(line), &r) == nil && r["question.id"] == record.ID && r["msg"] == "asks.popup.resolved" {
					got, _ = r["popup.outcome"].(string)
				}
			}
			if got != c.want {
				t.Fatalf("popup.outcome = %q, want %q", got, c.want)
			}
		})
	}
}

func TestPendingRecordMasksSecretSlots(t *testing.T) {
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(previous)

	logPending(Record{ID: "q1", Key: "example.key", Text: "Use s3cr3t-value?"}, map[string]string{"api_token": "s3cr3t-value", "program": "OpenCode", "senderchat": "my tax return"})
	line := buf.String()
	if strings.Contains(line, "s3cr3t-value") || strings.Contains(line, "my tax return") || !strings.Contains(line, `"question.key":"example.key"`) ||
		!strings.Contains(line, `"api_token":"[api_token]"`) || !strings.Contains(line, `"program":"OpenCode"`) {
		t.Fatal(line)
	}
}

// The shown record masks chat titles whole, even when one title contains
// the other.
func TestPopupShownMasksNestedChatTitles(t *testing.T) {
	r := Record{ID: "q1", Key: "messages.full_tools", Asker: "Claude", Content: &wire.CatalogueContent{Slots: map[string]string{
		"sender": "Claude", "receiver": "Codex", "senderchat": "tax return 2026", "receiverchat": "tax return",
		"code": "1234", "until": "2026-12-17T10:00:00Z"}}}
	view, _, secrets := popupView(r)
	text := view.Heading + view.Body + view.Details
	if view.Heading == "" || strings.Contains(text, "tax return") || strings.Contains(text, "2026'") ||
		!strings.Contains(text, "[senderchat]") || !strings.Contains(text, "[receiverchat]") || len(secrets) != 0 {
		t.Fatalf("%+v %v", view, secrets)
	}
}
