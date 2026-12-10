package deliveryhub

import (
	"testing"
	"time"
)

func hoursJSON() WeekHours {
	return WeekHours{
		"tue": {{Open: "08:00", Close: "20:00"}},
		"wed": {{Open: "08:00", Close: "20:00"}},
	}
}

func TestStoreOpenWithinHours(t *testing.T) {
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC) // Tuesday
	open, _ := StoreOpen(hoursJSON(), at)
	if !open {
		t.Fatal("store should be open at 09:00 on a Tuesday")
	}
}

func TestStoreClosedReturnsNextOpening(t *testing.T) {
	at := time.Date(2026, 12, 15, 21, 0, 0, 0, time.UTC) // Tuesday 21:00
	open, next := StoreOpen(hoursJSON(), at)
	if open {
		t.Fatal("store should be closed at 21:00")
	}
	want := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC) // Wednesday 08:00
	if !next.Equal(want) {
		t.Fatalf("next opening = %s, want %s", next, want)
	}
}

func TestNoHoursMeansAlwaysOpen(t *testing.T) {
	open, _ := StoreOpen(nil, time.Now())
	if !open {
		t.Fatal("a store without hours is always open")
	}
}

func TestClosedStoreQuoteIsTyped(t *testing.T) {
	store := liveStore()
	store.Hours = hoursJSON()
	at := time.Date(2026, 12, 15, 21, 0, 0, 0, time.UTC)
	_, failure := GetDeliveryQuote(store, pointAt(2), Cart{SubtotalMinor: 500000}, at)
	wantCode(t, failure, CodeStoreClosed)
	if failure.MessageData["next_open_label"] == "" {
		t.Fatal("expected a readable next opening label")
	}
}
