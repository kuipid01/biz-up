package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/database/models"
)

func testLifecycleDB(t *testing.T) *gorm.DB {
	t.Helper()
	port, _ := strconv.Atoi(testEnvOr("DB_PORT", "5432"))
	dsn := fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable",
		testEnvOr("DB_USER", "postgres"), os.Getenv("DB_PASSWORD"),
		testEnvOr("DB_HOST", "localhost"), port, testEnvOr("DB_NAME", "bizup"))
	db, err := database.Connect(dsn)
	if err != nil {
		t.Skipf("postgres unavailable, skipping lifecycle integration test: %v", err)
	}
	return db
}

func testEnvOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func TestSanitizeExportRowsRemovesSecrets(t *testing.T) {
	rows := []map[string]any{{
		"id":               "row-1",
		"access_token":     "should-not-leak",
		"password_hash":    "hash",
		"value_encrypted":  "ciphertext",
		"metadata":         map[string]any{"api_key": "secret", "display_name": "Shop", "nested": []any{map[string]any{"refresh_token": "x", "safe": "yes"}}},
		"webhook_secret":   "secret",
		"provider_message": "hello",
	}}
	cleaned := sanitizeExportRows(rows)
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, leaked := range []string{"should-not-leak", "password_hash", "value_encrypted", "api_key", "refresh_token", "webhook_secret", "secret"} {
		if strings.Contains(text, leaked) {
			t.Fatalf("sanitized export leaked %q: %s", leaked, text)
		}
	}
	if !strings.Contains(text, "display_name") || !strings.Contains(text, `"safe":"yes"`) || !strings.Contains(text, "provider_message") {
		t.Fatalf("sanitizer removed non-sensitive data: %s", text)
	}
}

func cleanupLifecycleFixture(db *gorm.DB, businessIDs []uuid.UUID, userIDs []uuid.UUID) {
	for _, table := range []string{
		"media_cleanup_jobs", "data_lifecycle_events", "workspace_exports",
		"delivery_events", "order_deliveries", "order_progress_media",
		"delivery_ping", "delivery_provider_event", "delivery_provider_link",
		"delivery_quote", "shipments",
	} {
		db.Exec("DELETE FROM "+table+" WHERE business_id IN ?", businessIDs)
	}
	for _, table := range []string{
		"conversation_attachments", "conversation_audit_events", "conversation_access_grants",
		"conversation_sessions", "conversation_messages", "conversations",
		"customer_addresses", "customer_identities", "customer_sources", "customers",
		"customer_imports", "channel_webhook_events", "channel_credentials",
		"channel_connections", "order_items", "orders", "channel_message_deliveries",
	} {
		if table == "channel_webhook_events" || table == "channel_credentials" {
			db.Exec("DELETE FROM "+table+" WHERE connection_id IN (SELECT id FROM channel_connections WHERE business_id IN ?)", businessIDs)
			continue
		}
		if table == "order_items" || table == "channel_message_deliveries" {
			continue
		}
		db.Exec("DELETE FROM "+table+" WHERE business_id IN ?", businessIDs)
	}
	db.Exec("DELETE FROM auth_sessions WHERE user_id IN ?", userIDs)
	db.Exec("DELETE FROM business_members WHERE business_id IN ?", businessIDs)
	db.Exec("DELETE FROM users WHERE id IN ?", userIDs)
	db.Exec("DELETE FROM businesses WHERE id IN ?", businessIDs)
}

func TestBeginRecoveryPurgeWithRealDatabase(t *testing.T) {
	db := testLifecycleDB(t)
	repo := New(db)
	ctx := context.Background()

	owner := models.User{FirstName: "Owner", LastName: "One", Email: "lc-owner-" + uuid.NewString() + "@example.test"}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatalf("create owner: %v", err)
	}
	staff := models.User{FirstName: "Staff", LastName: "Two", Email: "lc-staff-" + uuid.NewString() + "@example.test"}
	if err := db.Create(&staff).Error; err != nil {
		t.Fatalf("create staff: %v", err)
	}
	business := models.Business{
		Name: "Lifecycle Shop", BusinessType: "retail", Country: "NG", Currency: "NGN",
		Status: models.BusinessStatusActive,
	}
	if err := db.Create(&business).Error; err != nil {
		t.Fatalf("create business: %v", err)
	}
	joined := time.Now().UTC()
	for _, membership := range []models.BusinessMember{
		{UserID: owner.ID, BusinessID: business.ID, Role: models.BusinessRoleOwner, Status: models.MembershipStatusActive, JoinedAt: &joined},
		{UserID: staff.ID, BusinessID: business.ID, Role: models.BusinessRoleManager, Status: models.MembershipStatusActive, JoinedAt: &joined},
	} {
		if err := db.Create(&membership).Error; err != nil {
			t.Fatalf("create membership: %v", err)
		}
	}
	t.Cleanup(func() {
		cleanupLifecycleFixture(db, []uuid.UUID{business.ID}, []uuid.UUID{owner.ID, staff.ID})
	})

	seedSession := func(userID uuid.UUID) uuid.UUID {
		id := uuid.New()
		hash := strings.ReplaceAll(uuid.NewString()+uuid.NewString(), "-", "")
		if len(hash) > 64 {
			hash = hash[:64]
		}
		if err := db.Exec(
			"INSERT INTO auth_sessions (id, user_id, refresh_token_hash, expires_at, created_at, updated_at) VALUES (?, ?, ?, ?, now(), now())",
			id, userID, hash, time.Now().Add(time.Hour),
		).Error; err != nil {
			t.Fatalf("seed session: %v", err)
		}
		return id
	}
	ownerSessionID := seedSession(owner.ID)
	staffSessionID := seedSession(staff.ID)

	// Two channels: one with a valid credential and one with an expired credential.
	validConn := models.ChannelConnection{
		ID: uuid.New(), BusinessID: business.ID, ChannelType: models.ChannelTypeWhatsApp,
		Provider: "meta_cloud", PhoneNumber: "+2348100000001", Status: models.ChannelConnectionStatusConnected,
	}
	expiredConn := models.ChannelConnection{
		ID: uuid.New(), BusinessID: business.ID, ChannelType: models.ChannelTypeWhatsApp,
		Provider: "meta_cloud", PhoneNumber: "+2348100000002", Status: models.ChannelConnectionStatusConnected,
	}
	for _, conn := range []*models.ChannelConnection{&validConn, &expiredConn} {
		if err := db.Create(conn).Error; err != nil {
			t.Fatalf("create connection: %v", err)
		}
	}
	credentialNow := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	future := credentialNow.Add(72 * time.Hour)
	past := credentialNow.Add(-time.Hour)
	if err := db.Create(&models.ChannelCredential{
		ConnectionID: validConn.ID, CredentialType: models.ChannelCredentialTypeAccessToken,
		ValueEncrypted: "enc-valid", ExpiresAt: &future,
	}).Error; err != nil {
		t.Fatalf("create valid credential: %v", err)
	}
	if err := db.Create(&models.ChannelCredential{
		ConnectionID: expiredConn.ID, CredentialType: models.ChannelCredentialTypeAccessToken,
		ValueEncrypted: "enc-expired", ExpiresAt: &past,
	}).Error; err != nil {
		t.Fatalf("create expired credential: %v", err)
	}

	mediaURLs := []string{
		"https://media.example/attachments/one.jpg",
		"https://media.example/messages/two.jpg",
		"https://media.example/proof/three.jpg",
	}
	customerID := uuid.New()
	if err := db.Exec("INSERT INTO customers (id, business_id, first_name, last_name, status, created_at, updated_at) VALUES (?, ?, 'Ada', 'Buyer', 'active', now(), now())",
		customerID, business.ID).Error; err != nil {
		t.Fatalf("seed customer: %v", err)
	}
	conversationID := uuid.New()
	if err := db.Exec("INSERT INTO conversations (id, business_id, customer_id, channel, created_at, updated_at) VALUES (?, ?, ?, 'whatsapp', now(), now())",
		conversationID, business.ID, customerID).Error; err != nil {
		t.Fatalf("seed conversation: %v", err)
	}
	messageID := uuid.New()
	if err := db.Exec("INSERT INTO conversation_messages (id, conversation_id, business_id, sender_role, text, media_url, created_at, updated_at) VALUES (?, ?, ?, 'customer', 'hello', ?, now(), now())",
		messageID, conversationID, business.ID, mediaURLs[1]).Error; err != nil {
		t.Fatalf("seed message: %v", err)
	}
	if err := db.Exec("INSERT INTO conversation_attachments (id, conversation_id, business_id, message_id, url, created_at) VALUES (?, ?, ?, ?, ?, now())",
		uuid.New(), conversationID, business.ID, messageID, mediaURLs[0]).Error; err != nil {
		t.Fatalf("seed attachment: %v", err)
	}
	orderID := uuid.New()
	if err := db.Exec("INSERT INTO orders (id, business_id, customer_id, conversation_id, order_number, currency, total, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 'NGN', 250000, now(), now())",
		orderID, business.ID, customerID, conversationID, "LC-"+uuid.NewString()[:8]).Error; err != nil {
		t.Fatalf("seed order: %v", err)
	}
	if err := db.Exec("INSERT INTO order_progress_media (id, business_id, order_id, kind, url, created_at, updated_at) VALUES (?, ?, ?, 'image', ?, now(), now())",
		uuid.New(), business.ID, orderID, mediaURLs[2]).Error; err != nil {
		t.Fatalf("seed order media: %v", err)
	}

	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	scheduled := now.Add(7 * 24 * time.Hour)
	started, err := repo.BeginDeletion(ctx, business.ID, owner.ID, now, scheduled)
	if err != nil {
		t.Fatalf("begin deletion: %v", err)
	}
	if started.Status != models.BusinessStatusPendingDeletion {
		t.Fatalf("status = %q, want pending_deletion", started.Status)
	}
	for _, conn := range []*models.ChannelConnection{&validConn, &expiredConn} {
		var status string
		db.Raw("SELECT status FROM channel_connections WHERE id = ?", conn.ID).Scan(&status)
		if status != "disabled" {
			t.Fatalf("channel %s status = %q, want disabled", conn.ID, status)
		}
	}
	var ownerSessionCount, staffSessionCount int64
	db.Table("auth_sessions").Where("id = ?", ownerSessionID).Count(&ownerSessionCount)
	db.Table("auth_sessions").Where("id = ?", staffSessionID).Count(&staffSessionCount)
	if ownerSessionCount != 1 || staffSessionCount != 0 {
		t.Fatalf("sessions owner=%d staff=%d, want 1/0", ownerSessionCount, staffSessionCount)
	}

	// Recovery before the deadline restores only the valid channel.
	restored, err := repo.RestoreDeletion(ctx, business.ID, now.Add(24*time.Hour))
	if err != nil {
		t.Fatalf("restore deletion: %v", err)
	}
	if restored.Status != models.BusinessStatusActive {
		t.Fatalf("restored status = %q, want active", restored.Status)
	}
	var validStatus, expiredStatus string
	db.Raw("SELECT status FROM channel_connections WHERE id = ?", validConn.ID).Scan(&validStatus)
	db.Raw("SELECT status FROM channel_connections WHERE id = ?", expiredConn.ID).Scan(&expiredStatus)
	if validStatus != "connected" || expiredStatus != "disabled" {
		t.Fatalf("restored channel statuses valid=%q expired=%q, want connected/disabled", validStatus, expiredStatus)
	}

	// Recovery after the deadline is rejected by the database transition.
	if _, err := repo.BeginDeletion(ctx, business.ID, owner.ID, now.Add(2*24*time.Hour), now.Add(9*24*time.Hour)); err != nil {
		t.Fatalf("second begin deletion: %v", err)
	}
	if _, err := repo.RestoreDeletion(ctx, business.ID, now.Add(9*24*time.Hour+time.Second)); err == nil {
		t.Fatal("restore after deadline succeeded")
	}

	// Purge removes operating data and credentials, keeps orders/billing anonymised.
	if err := repo.FinalizeBusinessDeletion(ctx, business.ID, now.Add(9*24*time.Hour+time.Minute)); err != nil {
		t.Fatalf("finalize deletion: %v", err)
	}
	// Idempotent second call.
	if err := repo.FinalizeBusinessDeletion(ctx, business.ID, now.Add(10*24*time.Hour)); err != nil {
		t.Fatalf("repeat finalize deletion: %v", err)
	}

	countRows := func(query string, args ...any) int64 {
		var count int64
		if err := db.Raw(query, args...).Scan(&count).Error; err != nil {
			t.Fatalf("count query failed: %v", err)
		}
		return count
	}
	for _, check := range []struct {
		name  string
		query string
	}{
		{"conversation attachments", "SELECT count(*) FROM conversation_attachments WHERE business_id = ?"},
		{"conversation messages", "SELECT count(*) FROM conversation_messages WHERE business_id = ?"},
		{"conversations", "SELECT count(*) FROM conversations WHERE business_id = ?"},
		{"customers", "SELECT count(*) FROM customers WHERE business_id = ?"},
		{"channel connections", "SELECT count(*) FROM channel_connections WHERE business_id = ?"},
		{"order progress media", "SELECT count(*) FROM order_progress_media WHERE business_id = ?"},
	} {
		if count := countRows(check.query, business.ID); count != 0 {
			t.Fatalf("%s remaining after purge: %d", check.name, count)
		}
	}
	var credentialCount int64
	db.Raw("SELECT count(*) FROM channel_credentials WHERE connection_id IN (?, ?)", validConn.ID, expiredConn.ID).Scan(&credentialCount)
	if credentialCount != 0 {
		t.Fatalf("credentials remaining after purge: %d", credentialCount)
	}

	var businessName, businessStatus string
	db.Raw("SELECT name, status FROM businesses WHERE id = ?", business.ID).Row().Scan(&businessName, &businessStatus)
	if businessName != "Deleted workspace" || businessStatus != "closed" {
		t.Fatalf("business after purge = %q/%q, want Deleted workspace/closed", businessName, businessStatus)
	}
	var orderCustomer, orderConversation *uuid.UUID
	db.Raw("SELECT customer_id, conversation_id FROM orders WHERE id = ?", orderID).Row().Scan(&orderCustomer, &orderConversation)
	if orderCustomer != nil || orderConversation != nil {
		t.Fatalf("retained order links not cleared: customer=%v conversation=%v", orderCustomer, orderConversation)
	}
	var deletedEmail string
	db.Raw("SELECT email FROM users WHERE id = ?", owner.ID).Scan(&deletedEmail)
	if !strings.HasPrefix(deletedEmail, "deleted-") {
		t.Fatalf("owner email after purge = %q, want anonymised", deletedEmail)
	}
	var staffCount int64
	db.Raw("SELECT count(*) FROM users WHERE id = ? AND deleted_at IS NOT NULL", staff.ID).Scan(&staffCount)
	if staffCount != 1 {
		t.Fatal("former staff login was not anonymised")
	}

	var jobCount int64
	db.Raw("SELECT count(*) FROM media_cleanup_jobs WHERE business_id = ? AND status = 'pending'", business.ID).Scan(&jobCount)
	if jobCount != 1 {
		t.Fatalf("media cleanup jobs = %d, want 1", jobCount)
	}
	var job models.MediaCleanupJob
	if err := db.Where("business_id = ?", business.ID).First(&job).Error; err != nil {
		t.Fatalf("load media cleanup job: %v", err)
	}
	var queuedURLs []string
	if err := json.Unmarshal(job.URLs, &queuedURLs); err != nil {
		t.Fatalf("decode queued urls: %v", err)
	}
	if len(queuedURLs) != len(mediaURLs) {
		t.Fatalf("queued media urls = %v, want %v", queuedURLs, mediaURLs)
	}
	var eventCount int64
	db.Raw("SELECT count(*) FROM data_lifecycle_events WHERE business_id = ? AND event_type IN ('deletion_requested', 'recovery_requested', 'deletion_cancelled')", business.ID).Scan(&eventCount)
	if eventCount < 3 {
		t.Fatalf("lifecycle audit events = %d, want at least 3", eventCount)
	}
}

func TestExportTablesScopedAndSanitized(t *testing.T) {
	db := testLifecycleDB(t)
	repo := New(db)
	ctx := context.Background()

	businessA := models.Business{Name: "Export A", BusinessType: "retail", Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive}
	businessB := models.Business{Name: "Export B", BusinessType: "retail", Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive}
	if err := db.Create(&businessA).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&businessB).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupLifecycleFixture(db, []uuid.UUID{businessA.ID, businessB.ID}, nil) })

	if err := db.Exec("INSERT INTO customers (id, business_id, first_name, last_name, status, created_at, updated_at) VALUES (?, ?, 'Ada', 'Alpha', 'active', now(), now())",
		uuid.New(), businessA.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO customers (id, business_id, first_name, last_name, status, created_at, updated_at) VALUES (?, ?, 'Bola', 'Beta', 'active', now(), now())",
		uuid.New(), businessB.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.ChannelConnection{
		ID: uuid.New(), BusinessID: businessA.ID, ChannelType: models.ChannelTypeWhatsApp,
		Provider: "meta_cloud", PhoneNumber: "+2348100000010",
		Status:   models.ChannelConnectionStatusConnected,
		Metadata: models.JSONB(`{"display_name":"Export A","access_token":"should-not-leak"}`),
	}).Error; err != nil {
		t.Fatal(err)
	}

	tablesA, err := repo.ExportTables(ctx, businessA.ID)
	if err != nil {
		t.Fatalf("export tables A: %v", err)
	}
	encoded, err := json.Marshal(tablesA)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	if !strings.Contains(text, "Ada") {
		t.Fatal("export A missing its own customer")
	}
	if strings.Contains(text, "Bola") || strings.Contains(text, businessB.ID.String()) {
		t.Fatalf("export A leaked business B data: %s", text)
	}
	if strings.Contains(text, "should-not-leak") || strings.Contains(text, "access_token") {
		t.Fatalf("export A leaked channel metadata secret: %s", text)
	}
	if len(tablesA["customers"]) != 1 || len(tablesA["business"]) != 1 {
		t.Fatalf("unexpected export row counts: customers=%d business=%d", len(tablesA["customers"]), len(tablesA["business"]))
	}
}
