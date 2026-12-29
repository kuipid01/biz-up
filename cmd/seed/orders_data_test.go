package main

import "testing"

func TestDefaultSeedOrdersProvideRecentAnalyticsVolume(t *testing.T) {
	seedOrders := defaultSeedOrders()
	if len(seedOrders) < 100 {
		t.Fatalf("expected at least 100 sample orders, got %d", len(seedOrders))
	}

	seen := make(map[string]struct{}, len(seedOrders))
	recentOrders := 0
	for _, order := range seedOrders {
		if _, exists := seen[order.OrderNumber]; exists {
			t.Fatalf("duplicate seeded order number %q", order.OrderNumber)
		}
		seen[order.OrderNumber] = struct{}{}
		if order.DaysAgo <= 30 {
			recentOrders++
		}
	}
	if recentOrders == 0 {
		t.Fatal("expected sample orders in the last 30 days")
	}
}
