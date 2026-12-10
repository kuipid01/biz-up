package deliveryhub

import (
	"context"
	"testing"
	"time"
)

func TestApplyMarkup(t *testing.T) {
	if got := ApplyMarkup(100000, "flat", 20000); got != 120000 {
		t.Fatalf("flat markup = %d, want 120000", got)
	}
	if got := ApplyMarkup(100000, "percent", 10); got != 110000 {
		t.Fatalf("percent markup = %d, want 110000", got)
	}
	if got := ApplyMarkup(100000, "none", 50000); got != 100000 {
		t.Fatalf("no markup = %d, want 100000", got)
	}
}

func TestProviderHealthUsesLastThree(t *testing.T) {
	cases := []struct {
		results []string
		want    string
	}{
		{[]string{"ok", "ok", "ok"}, "healthy"},
		{[]string{"fail", "fail", "fail"}, "down"},
		{[]string{"ok", "fail", "ok"}, "degraded"},
		{[]string{"fail", "fail", "fail", "ok", "ok", "ok"}, "healthy"},
		{nil, "unknown"},
	}
	for _, tc := range cases {
		if got := ProviderHealth(tc.results); got != tc.want {
			t.Fatalf("ProviderHealth(%v) = %s, want %s", tc.results, got, tc.want)
		}
	}
}

func TestStubQuoteAndBookingAreIdempotent(t *testing.T) {
	stub := &StubProvider{}
	ctx := context.Background()
	quote, err := stub.Quote(ctx, "test-key", ProviderQuoteRequest{
		BusinessID: "biz", DistanceKM: 4, Currency: "NGN",
	})
	if err != nil {
		t.Fatalf("quote: %v", err)
	}
	if quote.FeeMinor <= 0 || quote.ProviderName == "" {
		t.Fatalf("quote = %+v", quote)
	}
	first, err := stub.Book(ctx, "test-key", ProviderBookingRequest{Reference: "order-1"})
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	second, err := stub.Book(ctx, "test-key", ProviderBookingRequest{Reference: "order-1"})
	if err != nil {
		t.Fatalf("book again: %v", err)
	}
	if first.Reference != second.Reference {
		t.Fatalf("booking references differ: %q and %q", first.Reference, second.Reference)
	}
	if _, err := stub.Quote(ctx, "", ProviderQuoteRequest{}); err == nil {
		t.Fatal("quote without a key should fail")
	}
}

func TestProviderQuoteHonoursTimeout(t *testing.T) {
	stub := &StubProvider{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	time.Sleep(time.Millisecond)
	if _, err := stub.Quote(ctx, "key", ProviderQuoteRequest{}); err == nil {
		t.Fatal("a cancelled context should stop the quote")
	}
}

func TestProviderWebhookMapping(t *testing.T) {
	stub := &StubProvider{}
	event, err := stub.ParseWebhook([]byte(`{"event":"rider_assigned","reference":"order-1","rider_name":"Ada"}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if event.Type != "rider_assigned" || event.Reference != "order-1" || event.RiderName != "Ada" {
		t.Fatalf("event = %+v", event)
	}
	if _, err := stub.ParseWebhook([]byte(`{"event":"unknown"}`)); err == nil {
		t.Fatal("unknown event should fail")
	}
}
