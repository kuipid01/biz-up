package workflows

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/wallets"
)

func TestDeliveryBookingRequiresAndChargesWallet(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	businessID := uuid.New()
	t.Cleanup(func() {
		db.Exec("DELETE FROM wallet_transactions WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM business_wallets WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM automation_providers WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM shipments WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
	})
	seedActiveBusiness(t, db, businessID)

	config, _ := json.Marshal(map[string]any{
		"api_token": "sb_test", "sender_address_code": 1, "receiver_address_code": 2, "category_id": 3,
	})
	if err := db.Create(&Provider{
		BusinessID: businessID, Slug: ProviderShipbubble, Name: "Shipbubble",
		IsConnected: true, Config: models.JSONB(config),
	}).Error; err != nil {
		t.Fatalf("create provider: %v", err)
	}

	labelsCalled := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/shipping/labels" {
			t.Errorf("unexpected path %s", r.URL.Path)
			return
		}
		labelsCalled++
		_, _ = w.Write([]byte(`{"status":"success","data":{"order_id":"SB-WALLET-1","status":"pending",
			"courier":{"name":"Kwik"},"payment":{"shipping_fee":420,"currency":"NGN"}}}`))
	}))
	previous := shipbubbleAPIBase
	shipbubbleAPIBase = server.URL
	t.Cleanup(func() { shipbubbleAPIBase = previous; server.Close() })

	walletService := wallets.NewService(wallets.NewRepository(db), nil, nil, wallets.Config{Currency: "NGN"}, slog.Default())
	deps := NewDBDeps(db, nil, walletService)

	quote := encodeQuote(quotePayload{
		BusinessID: businessID.String(), Provider: ProviderShipbubble,
		RequestToken: "tok", ServiceCode: "kwik", CourierID: "kwik",
		Partner: "Kwik", PriceMinor: 42000, Currency: "NGN",
	})

	_, err := deps.BookDelivery(ctx, businessID, "", quote)
	if err == nil || !strings.Contains(err.Error(), "insufficient wallet balance") {
		t.Fatalf("expected insufficient balance, got %v", err)
	}
	if labelsCalled != 0 {
		t.Fatal("a label was booked without funds")
	}

	pending, err := wallets.NewRepository(db).CreatePendingFunding(ctx, businessID, "fund-"+businessID.String(), 100000, "paystack", "test funding")
	if err != nil {
		t.Fatalf("create funding: %v", err)
	}
	if _, _, _, err := wallets.NewRepository(db).SettleFunding(ctx, pending.Reference, "paystack-1", 100000, "NGN"); err != nil {
		t.Fatalf("settle funding: %v", err)
	}

	booking, err := deps.BookDelivery(ctx, businessID, "", quote)
	if err != nil {
		t.Fatalf("book with funds: %v", err)
	}
	if booking["wallet_charge_minor"] != int64(42000) {
		t.Fatalf("unexpected booking charge: %+v", booking)
	}
	balance, _, err := walletService.Balance(ctx, businessID)
	if err != nil {
		t.Fatalf("balance: %v", err)
	}
	if balance != 58000 {
		t.Fatalf("expected 58000 after booking, got %d", balance)
	}
}
