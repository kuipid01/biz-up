package customers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/database/models"
)

func testCustomerDB(t *testing.T) *gorm.DB {
	t.Helper()
	port, _ := strconv.Atoi(customerEnvOr("DB_PORT", "5432"))
	dsn := fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable",
		customerEnvOr("DB_USER", "postgres"), os.Getenv("DB_PASSWORD"),
		customerEnvOr("DB_HOST", "localhost"), port, customerEnvOr("DB_NAME", "bizup"))
	db, err := database.Connect(dsn)
	if err != nil {
		t.Skipf("postgres unavailable, skipping customer deletion integration test: %v", err)
	}
	return db
}

func customerEnvOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func cleanupCustomerFixture(db *gorm.DB, businessIDs []uuid.UUID, userID uuid.UUID) {
	for _, table := range []string{"customer_attribute_preferences", "customer_budget_preferences", "customer_category_preferences", "product_interactions", "recommendation_histories"} {
		db.Exec("DELETE FROM "+table+" WHERE customer_id IN (SELECT id FROM customers WHERE business_id IN ?)", businessIDs)
	}
	for _, table := range []string{
		"media_cleanup_jobs", "data_lifecycle_events", "delivery_events",
		"order_deliveries", "order_progress_media", "conversation_attachments",
		"conversation_audit_events", "conversation_access_grants", "conversation_sessions",
		"conversation_messages", "conversations", "customer_addresses",
		"customer_identities", "customer_sources", "customer_pricing_policies",
		"customer_segment_memberships", "negotiation_sessions",
	} {
		db.Exec("DELETE FROM "+table+" WHERE business_id IN ?", businessIDs)
	}
	db.Exec("DELETE FROM customer_import_rows WHERE import_id IN (SELECT id FROM customer_imports WHERE business_id IN ?)", businessIDs)
	db.Exec("DELETE FROM customer_imports WHERE business_id IN ?", businessIDs)
	db.Exec("DELETE FROM customers WHERE business_id IN ?", businessIDs)
	db.Exec("DELETE FROM orders WHERE business_id IN ?", businessIDs)
	db.Exec("DELETE FROM business_members WHERE business_id IN ?", businessIDs)
	if userID != uuid.Nil {
		db.Exec("DELETE FROM users WHERE id = ?", userID)
	}
	db.Exec("DELETE FROM businesses WHERE id IN ?", businessIDs)
}

func TestDeleteCustomerDataRemovesPIIKeepsFinancialRecords(t *testing.T) {
	db := testCustomerDB(t)
	repo := NewCustomerRepository(db)
	ctx := context.Background()

	actor := models.User{FirstName: "Merchant", LastName: "Owner", Email: "cust-owner-" + uuid.NewString() + "@example.test"}
	if err := db.Create(&actor).Error; err != nil {
		t.Fatalf("create actor: %v", err)
	}
	business := models.Business{Name: "Customer Shop", BusinessType: "retail", Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive}
	otherBusiness := models.Business{Name: "Other Shop", BusinessType: "retail", Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive}
	for _, b := range []*models.Business{&business, &otherBusiness} {
		if err := db.Create(b).Error; err != nil {
			t.Fatalf("create business: %v", err)
		}
	}
	t.Cleanup(func() { cleanupCustomerFixture(db, []uuid.UUID{business.ID, otherBusiness.ID}, actor.ID) })

	customerID := uuid.New()
	otherCustomerID := uuid.New()
	phone := "+2348012345678"
	email := "ada.buyer@example.test"
	if err := db.Exec("INSERT INTO customers (id, business_id, first_name, last_name, email, phone, status, created_at, updated_at) VALUES (?, ?, 'Ada', 'Buyer', ?, ?, 'active', now(), now())",
		customerID, business.ID, email, phone).Error; err != nil {
		t.Fatalf("seed customer: %v", err)
	}
	if err := db.Exec("INSERT INTO customers (id, business_id, first_name, last_name, status, created_at, updated_at) VALUES (?, ?, 'Other', 'Buyer', 'active', now(), now())",
		otherCustomerID, otherBusiness.ID).Error; err != nil {
		t.Fatalf("seed other customer: %v", err)
	}
	if err := db.Exec("INSERT INTO customer_identities (id, business_id, customer_id, provider, identifier, created_at, updated_at) VALUES (?, ?, ?, 'whatsapp', ?, now(), now())",
		uuid.New(), business.ID, customerID, phone).Error; err != nil {
		t.Fatalf("seed identity: %v", err)
	}
	if err := db.Exec("INSERT INTO customer_addresses (id, business_id, customer_id, recipient, phone, address_line_1, city, created_at, updated_at) VALUES (?, ?, ?, 'Ada', ?, '1 Test Road', 'Ogbomoso', now(), now())",
		uuid.New(), business.ID, customerID, phone).Error; err != nil {
		t.Fatalf("seed address: %v", err)
	}
	if err := db.Exec(`INSERT INTO customer_attribute_preferences (id, customer_id, attribute_key, preferred_value, created_at) VALUES (?, ?, 'size', '"large"'::jsonb, now())`,
		uuid.New(), customerID).Error; err != nil {
		t.Fatalf("seed preference: %v", err)
	}
	importID := uuid.New()
	if err := db.Exec("INSERT INTO customer_imports (id, business_id, status, file_name, created_at, updated_at) VALUES (?, ?, 'completed', 'customers.csv', now(), now())",
		importID, business.ID).Error; err != nil {
		t.Fatalf("seed import: %v", err)
	}
	if err := db.Exec("INSERT INTO customer_import_rows (id, import_id, row_number, raw_data, created_at, updated_at) VALUES (?, ?, 1, ?, now(), now())",
		uuid.New(), importID, `{"phone":"+2348012345678","name":"Ada Buyer"}`).Error; err != nil {
		t.Fatalf("seed import row: %v", err)
	}
	if err := db.Exec("INSERT INTO customer_import_rows (id, import_id, row_number, raw_data, created_at, updated_at) VALUES (?, ?, 2, ?, now(), now())",
		uuid.New(), importID, `{"phone":"+2348099999999","name":"Keep Me"}`).Error; err != nil {
		t.Fatalf("seed other import row: %v", err)
	}

	conversationID := uuid.New()
	otherConversationID := uuid.New()
	if err := db.Exec("INSERT INTO conversations (id, business_id, customer_id, channel, created_at, updated_at) VALUES (?, ?, ?, 'whatsapp', now(), now())",
		conversationID, business.ID, customerID).Error; err != nil {
		t.Fatalf("seed conversation: %v", err)
	}
	if err := db.Exec("INSERT INTO conversations (id, business_id, customer_id, channel, created_at, updated_at) VALUES (?, ?, ?, 'whatsapp', now(), now())",
		otherConversationID, otherBusiness.ID, otherCustomerID).Error; err != nil {
		t.Fatalf("seed other conversation: %v", err)
	}
	messageID := uuid.New()
	if err := db.Exec("INSERT INTO conversation_messages (id, conversation_id, business_id, sender_role, text, media_url, created_at, updated_at) VALUES (?, ?, ?, 'customer', 'private chat', ?, now(), now())",
		messageID, conversationID, business.ID, "https://media.example/chat/msg.jpg").Error; err != nil {
		t.Fatalf("seed message: %v", err)
	}
	if err := db.Exec("INSERT INTO conversation_attachments (id, conversation_id, business_id, message_id, url, created_at) VALUES (?, ?, ?, ?, ?, now())",
		uuid.New(), conversationID, business.ID, messageID, "https://media.example/chat/attachment.jpg").Error; err != nil {
		t.Fatalf("seed attachment: %v", err)
	}
	orderID := uuid.New()
	otherOrderID := uuid.New()
	for _, seed := range []struct {
		id         uuid.UUID
		businessID uuid.UUID
		customerID uuid.UUID
		convID     uuid.UUID
	}{
		{orderID, business.ID, customerID, conversationID},
		{otherOrderID, otherBusiness.ID, otherCustomerID, otherConversationID},
	} {
		if err := db.Exec("INSERT INTO orders (id, business_id, customer_id, conversation_id, order_number, currency, total, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 'NGN', 500000, now(), now())",
			seed.id, seed.businessID, seed.customerID, seed.convID, "ORD-"+uuid.NewString()[:8]).Error; err != nil {
			t.Fatalf("seed order: %v", err)
		}
	}
	deliveryID := uuid.New()
	if err := db.Exec("INSERT INTO order_deliveries (id, business_id, order_id, status, recipient, phone, address_line_1, city, issue_note, created_at, updated_at) VALUES (?, ?, ?, 'delivered', 'Ada Buyer', ?, '1 Test Road', 'Ogbomoso', 'call on arrival', now(), now())",
		deliveryID, business.ID, orderID, phone).Error; err != nil {
		t.Fatalf("seed delivery: %v", err)
	}
	if err := db.Exec("INSERT INTO delivery_events (id, delivery_id, business_id, new_status, note, created_at) VALUES (?, ?, ?, 'delivered', 'left with Ada at 1 Test Road', now())",
		uuid.New(), deliveryID, business.ID).Error; err != nil {
		t.Fatalf("seed delivery event: %v", err)
	}
	if err := db.Exec("INSERT INTO order_progress_media (id, business_id, order_id, kind, url, created_at, updated_at) VALUES (?, ?, ?, 'image', ?, now(), now())",
		uuid.New(), business.ID, orderID, "https://media.example/orders/proof.jpg").Error; err != nil {
		t.Fatalf("seed delivery media: %v", err)
	}

	result, err := repo.DeleteCustomerData(ctx, business.ID, customerID, actor.ID)
	if err != nil {
		t.Fatalf("delete customer data: %v", err)
	}
	if result.ConversationsDeleted != 1 || result.OrdersAnonymised != 1 || result.DeliveriesAnonymised != 1 ||
		result.ImportRowsRemoved != 1 || result.MediaObjectsQueued != 3 {
		t.Fatalf("unexpected deletion result: %+v", result)
	}

	count := func(query string, args ...any) int64 {
		var value int64
		if err := db.Raw(query, args...).Scan(&value).Error; err != nil {
			t.Fatalf("count query failed: %v", err)
		}
		return value
	}
	for _, query := range []string{
		"SELECT count(*) FROM customers WHERE id = ?",
		"SELECT count(*) FROM customer_identities WHERE customer_id = ?",
		"SELECT count(*) FROM customer_addresses WHERE customer_id = ?",
		"SELECT count(*) FROM customer_attribute_preferences WHERE customer_id = ?",
		"SELECT count(*) FROM conversations WHERE customer_id = ?",
		"SELECT count(*) FROM conversation_messages WHERE conversation_id = ?",
		"SELECT count(*) FROM conversation_attachments WHERE conversation_id = ?",
		"SELECT count(*) FROM order_progress_media WHERE order_id = ?",
	} {
		arg := any(customerID)
		if query == "SELECT count(*) FROM conversation_messages WHERE conversation_id = ?" ||
			query == "SELECT count(*) FROM conversation_attachments WHERE conversation_id = ?" {
			arg = conversationID
		}
		if query == "SELECT count(*) FROM order_progress_media WHERE order_id = ?" {
			arg = orderID
		}
		if got := count(query, arg); got != 0 {
			t.Fatalf("query %q returned %d after deletion, want 0", query, got)
		}
	}
	if got := count("SELECT count(*) FROM customer_import_rows WHERE import_id = ?", importID); got != 1 {
		t.Fatalf("import rows remaining = %d, want 1 unrelated row", got)
	}

	var orderCustomer, orderConversation *uuid.UUID
	db.Raw("SELECT customer_id, conversation_id FROM orders WHERE id = ?", orderID).Row().Scan(&orderCustomer, &orderConversation)
	if orderCustomer != nil || orderConversation != nil {
		t.Fatalf("order personal links not cleared: customer=%v conversation=%v", orderCustomer, orderConversation)
	}
	var recipient, phoneValue, address, note string
	db.Raw("SELECT recipient, phone, address_line_1 FROM order_deliveries WHERE id = ?", deliveryID).Row().Scan(&recipient, &phoneValue, &address)
	db.Raw("SELECT note FROM delivery_events WHERE delivery_id = ?", deliveryID).Scan(&note)
	if recipient != "Deleted customer" || phoneValue != "" || address != "Removed" || note != "" {
		t.Fatalf("delivery not redacted: recipient=%q phone=%q address=%q note=%q", recipient, phoneValue, address, note)
	}

	// Other business data is untouched.
	if got := count("SELECT count(*) FROM customers WHERE id = ?", otherCustomerID); got != 1 {
		t.Fatal("other business customer was deleted")
	}
	if got := count("SELECT count(*) FROM orders WHERE id = ? AND customer_id IS NOT NULL", otherOrderID); got != 1 {
		t.Fatal("other business order was modified")
	}

	var job struct {
		Status string
		URLs   models.JSONB
	}
	if err := db.Raw("SELECT status, urls FROM media_cleanup_jobs WHERE business_id = ? ORDER BY created_at DESC LIMIT 1", business.ID).Row().Scan(&job.Status, &job.URLs); err != nil {
		// Row().Scan on jsonb cannot decode directly; load model instead.
	}
	var cleanupJob models.MediaCleanupJob
	if err := db.Where("business_id = ?", business.ID).Order("created_at DESC").First(&cleanupJob).Error; err != nil {
		t.Fatalf("load cleanup job: %v", err)
	}
	if cleanupJob.Status != "pending" {
		t.Fatalf("cleanup job status = %q, want pending", cleanupJob.Status)
	}
	var urls []string
	if err := json.Unmarshal(cleanupJob.URLs, &urls); err != nil {
		t.Fatalf("decode cleanup urls: %v", err)
	}
	if len(urls) != 3 {
		t.Fatalf("cleanup urls = %v, want 3", urls)
	}
	var eventCount int64
	db.Raw("SELECT count(*) FROM data_lifecycle_events WHERE business_id = ? AND event_type = 'customer_deleted' AND target_id = ?", business.ID, customerID.String()).Scan(&eventCount)
	if eventCount != 1 {
		t.Fatalf("customer_deleted audit events = %d, want 1", eventCount)
	}

	// Repeat deletion is a not-found error, not a second purge.
	if _, err := repo.DeleteCustomerData(ctx, business.ID, customerID, actor.ID); err == nil {
		t.Fatal("second customer deletion should return not found")
	}
	// Cross-tenant attempt cannot delete the other customer.
	if _, err := repo.DeleteCustomerData(ctx, business.ID, otherCustomerID, actor.ID); err == nil {
		t.Fatal("cross-tenant customer deletion should fail")
	}
	if got := count("SELECT count(*) FROM customers WHERE id = ?", otherCustomerID); got != 1 {
		t.Fatal("cross-tenant attempt deleted another business customer")
	}
	_ = time.Now
}
