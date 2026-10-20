package asks

import (
	"bytes"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-asks/go/catalogue"
	"github.com/openabstractions/abstraction-facade/go-core/redact/redacttest"
)

func TestPopupLogRedactsTheWholeCatalogue(t *testing.T) {
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(previous)

	for _, name := range redacttest.SecretNames {
		buf.Reset()
		logPending(Record{ID: "q", Key: "example.key"}, map[string]string{name: redacttest.NameValue})
		if strings.Contains(buf.String(), redacttest.NameValue) {
			t.Errorf("slot %q: %s", name, buf.String())
		}
	}
	for _, line := range redacttest.Shapes() {
		buf.Reset()
		logPending(Record{ID: "q", Key: "example.key"}, map[string]string{"command": line})
		r := Record{ID: "q", Key: ApplicationCommandOnceKey, Asker: "OpenCode", Content: &wire.CatalogueContent{Slots: map[string]string{
			"program": "OpenCode", "operation": line, "operationmore": "", "command": line, "code": "1234", "until": "later"}}}
		view, _, _ := popupView(r)
		text := buf.String() + view.Heading + view.Body + view.Details
		if !strings.Contains(view.Heading+view.Body+view.Details, line) && !strings.Contains(text, "[redacted]") {
			t.Errorf("%q not shown in the popup view: %+v", line, view)
		}
		if strings.Contains(text, redacttest.GoogleKey) || !strings.Contains(buf.String(), "[redacted]") {
			t.Errorf("%q reached the popup log: %s %+v", line, buf.String(), view)
		}
	}
}

// Every catalogue question, filled with ordinary slot values, reads the same
// after redaction: the catalogue changes no ordinary word.
func TestPopupRedactionKeepsEveryOrdinaryQuestion(t *testing.T) {
	ordinary := []string{"OpenCode", "C:/Users/person/Projects/app", "llama.cpp", "example.com", "open the model list",
		"2026-12-22T10:00:00Z", "1234", "Qwen2.5-Coder-32B-Instruct-Q4_K_M", "inference.complete", "models/qwen", "Claude Code"}
	checked := 0
	for _, q := range catalogue.Questions {
		for _, value := range ordinary {
			slots := map[string]string{}
			for _, text := range []string{q.Text, q.About} {
				for _, m := range slotPattern.FindAllStringSubmatch(text, -1) {
					// Chat titles are masked by name, a separate rule.
					if !chatSlot(m[1]) {
						slots[m[1]] = value
					}
				}
			}
			r := Record{ID: "q", Key: q.Key, Asker: "OpenCode", Text: q.Text, Content: &wire.CatalogueContent{Slots: slots}}
			view, _, _ := popupView(r)
			plain, ok := catalogue.QuestionPresentation(q.Key, r.Asker, slots)
			if !ok {
				plain = catalogue.QuestionView{Heading: r.Text}
			}
			if !strings.Contains(plain.Heading+plain.Body+plain.Details, "[") && view.Heading+view.Body+view.Details != plain.Heading+plain.Body+plain.Details {
				t.Errorf("%s with %q: %q became %q", q.Key, value, plain.Heading+plain.Body+plain.Details, view.Heading+view.Body+view.Details)
			}
			checked++
		}
	}
	t.Logf("%d question views checked", checked)
}

var slotPattern = regexp.MustCompile(`\{([a-z]+)\}`)
