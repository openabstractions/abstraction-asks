package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	asks "github.com/openabstractions/abstraction-asks/go"
	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	"github.com/openabstractions/abstraction-asks/go/client"
	"github.com/openabstractions/abstraction-identity/listen"
)

// The book fixture lives in the asks root package, which imports logging,
// whose adoption imports the facade client and through it this package: an
// external test package keeps that import out of a cycle.
func TestListAllNotificationsRefusesRepeatedCursor(t *testing.T) {
	book, err := asks.LoadApplicationBook(filepath.Join(t.TempDir(), "questions.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	request := wire.NotificationRequest{
		RequestRef: wire.RequestRef{Key: "stall", ReplayUntilMs: now.Add(24 * time.Hour).UnixMilli()},
		Title:      "Download finished",
		ExpiresMs:  now.Add(time.Hour).UnixMilli(),
		Delivery:   wire.NotificationDeliveryNow,
	}
	program := filepath.Join(t.TempDir(), "poster.exe")
	if _, _, err := book.PostNotificationFrom("scope", program, request, listen.Seen{}, asks.Publisher{}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	history, _, err := book.NotificationHistory()
	if err != nil || len(history) != 1 {
		t.Fatalf("history=%v %v", history, err)
	}
	record := history[0]
	record.Presentation = "shown"
	encoded := wire.EncodeNotificationPage(&wire.NotificationPage{Outcome: wire.OperatorPageOutcomePage, Records: []wire.NotificationRecord{record}, Next: "same"})
	calls := 0
	transport := listen.FrameClient{Endpoint: "explicit-fixture", Dialer: func(context.Context, string) (net.Conn, error) {
		calls++
		caller, server := net.Pipe()
		go func() {
			defer server.Close()
			frame, err := listen.ReadFrameFrom(server, 0)
			if err != nil {
				t.Error(err)
				return
			}
			var request struct {
				Service string `json:"service"`
				Method  string `json:"method"`
			}
			if err := json.Unmarshal(frame, &request); err != nil {
				t.Error(err)
				return
			}
			reply, err := json.Marshal(map[string]any{"version": 1, "service": request.Service, "method": request.Method, "ok": true, "payload": map[string]json.RawMessage{"value": encoded}})
			if err != nil {
				t.Error(err)
				return
			}
			if err := listen.WriteFrameTo(server, reply, 0); err != nil {
				t.Error(err)
			}
		}()
		return caller, nil
	}}
	records, err := client.NewNotificationOperatorWithTransport(transport).ListAllNotificationsContext(context.Background())
	var refusal *client.PageRefusal
	if records != nil || !errors.As(err, &refusal) || refusal.Outcome != "stalled" || calls != 2 {
		t.Fatalf("records=%v err=%v calls=%d", records, err, calls)
	}
}
