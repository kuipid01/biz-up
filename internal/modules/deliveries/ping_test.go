package deliveries

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPingReplyButtons(t *testing.T) {
	deliveryID := uuid.New()
	buttons := PingReplyButtons(deliveryID)
	if len(buttons) != 3 {
		t.Fatalf("expected three buttons, got %d", len(buttons))
	}
	wantTitles := []string{"On my way", "Delayed 10 min", "Cannot make it"}
	wantIDs := []string{"on_my_way", "delayed_10", "cannot_make_it"}
	for i, button := range buttons {
		if button.Title != wantTitles[i] {
			t.Errorf("button %d title = %q, want %q", i, button.Title, wantTitles[i])
		}
		if button.ID != "rd:"+deliveryID.String()+":"+wantIDs[i] {
			t.Errorf("button %d id = %q, want rd:%s:%s", i, button.ID, deliveryID, wantIDs[i])
		}
		if len(button.Title) > 20 {
			t.Errorf("button %d title %q exceeds WhatsApp's 20 character limit", i, button.Title)
		}
	}
	// A tap on each button id must answer with the right command.
	for i, button := range buttons {
		want := []RiderCommand{RiderCommandOnMyWay, RiderCommandDelayed, RiderCommandCannotMake}[i]
		if got := ParseRiderCommand(button.ID); got != want {
			t.Errorf("ParseRiderCommand(%q) = %q, want %q", button.ID, got, want)
		}
		if got := ParseRiderCommand(button.Title); got != want {
			t.Errorf("ParseRiderCommand(%q) = %q, want %q", button.Title, got, want)
		}
	}
}

func TestParsePingTitlesAndIds(t *testing.T) {
	deliveryID := uuid.NewString()
	cases := map[string]RiderCommand{
		"On my way":                            RiderCommandOnMyWay,
		"on my way!":                           RiderCommandOnMyWay,
		"Delayed 10 min":                       RiderCommandDelayed,
		"delayed":                              RiderCommandDelayed,
		"Cannot make it":                       RiderCommandCannotMake,
		"rd:" + deliveryID + ":on_my_way":      RiderCommandOnMyWay,
		"rd:" + deliveryID + ":delayed_10":     RiderCommandDelayed,
		"rd:" + deliveryID + ":cannot_make_it": RiderCommandCannotMake,
		"rd:" + deliveryID + ":unknown":        RiderCommandUnknown,
		"hello there":                          RiderCommandUnknown,
	}
	for input, want := range cases {
		if got := ParseRiderCommand(input); got != want {
			t.Errorf("ParseRiderCommand(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestPingTemplateForReason(t *testing.T) {
	if got := PingTemplateForReason(PingReasonNewOrder); got != PingTemplateNewOrder {
		t.Errorf("new order template = %q", got)
	}
	if got := PingTemplateForReason(PingReasonCustom); got != PingTemplateCustom {
		t.Errorf("custom template = %q", got)
	}
}

func TestCallCode(t *testing.T) {
	if got := callCode("ORD-20261211-8050"); got != "8050" {
		t.Errorf("callCode = %q, want 8050", got)
	}
	if got := callCode("ORD-1"); got != "0001" {
		t.Errorf("short order callCode = %q, want 0001", got)
	}
}

func TestSuggestCall(t *testing.T) {
	now := time.Now().UTC()
	sentAt := now.Add(-3 * time.Minute)
	readAt := now.Add(-time.Minute)
	cases := []struct {
		name string
		rows []DeliveryPing
		want bool
	}{
		{name: "no pings", rows: nil, want: false},
		{name: "failed whatsapp ping", rows: []DeliveryPing{{Channel: PingChannelWhatsApp, Status: PingStatusFailed}}, want: true},
		{name: "unread after two minutes", rows: []DeliveryPing{{Channel: PingChannelWhatsApp, Status: PingStatusSent, SentAt: &sentAt}}, want: true},
		{name: "just sent", rows: []DeliveryPing{{Channel: PingChannelWhatsApp, Status: PingStatusSent, SentAt: &now}}, want: false},
		{name: "read ping", rows: []DeliveryPing{{Channel: PingChannelWhatsApp, Status: PingStatusRead, SentAt: &sentAt, ReadAt: &readAt}}, want: false},
		{name: "replied ping", rows: []DeliveryPing{{Channel: PingChannelWhatsApp, Status: PingStatusRead, SentAt: &sentAt, Reply: PingReplyOnMyWay}}, want: false},
		{name: "failed ping with a reply", rows: []DeliveryPing{{Channel: PingChannelWhatsApp, Status: PingStatusFailed, SentAt: &sentAt, Reply: PingReplyDelayed}}, want: false},
		{name: "call ping never suggests", rows: []DeliveryPing{{Channel: PingChannelCall, Status: PingStatusSent, SentAt: &sentAt}}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := suggestCall(tc.rows, now); got != tc.want {
				t.Errorf("suggestCall = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHumanDuration(t *testing.T) {
	if got := humanDuration(90 * time.Second); got != "1 min 31 s" {
		t.Errorf("humanDuration = %q, want 1 min 31 s", got)
	}
	if got := humanDuration(5 * time.Second); got != "6 s" {
		t.Errorf("humanDuration = %q, want 6 s", got)
	}
}
