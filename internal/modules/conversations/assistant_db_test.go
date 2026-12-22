package conversations

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/modules/customers"
)

func assistantTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	portStr := os.Getenv("DB_PORT")
	if portStr == "" {
		portStr = "5432"
	}
	port, _ := strconv.Atoi(portStr)
	user := os.Getenv("DB_USER")
	if user == "" {
		user = "postgres"
	}
	host := os.Getenv("DB_HOST")
	if host == "" {
		host = "localhost"
	}
	name := os.Getenv("DB_NAME")
	if name == "" {
		name = "bizup"
	}
	dsn := (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, os.Getenv("DB_PASSWORD")),
		Host:     fmt.Sprintf("%s:%d", host, port),
		Path:     "/" + name,
		RawQuery: "sslmode=disable",
	}).String()
	db, err := database.Connect(dsn)
	if err != nil {
		t.Skipf("postgres unavailable, skipping DB test: %v", err)
	}
	return db
}

func TestRepositorySearchActiveProductsMatchesVariantOptions(t *testing.T) {
	db := assistantTestDB(t)
	ctx := context.Background()

	businessID := uuid.New()
	catID := uuid.New()
	schemaVersionID := uuid.New()
	catSchemaVersionID := uuid.New()
	prodMatchID := uuid.New()
	prodOtherID := uuid.New()

	t.Cleanup(func() {
		db.Exec("DELETE FROM product_variants WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM products WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM business_schema_versions WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM category_attribute_schema_versions WHERE id = ?", catSchemaVersionID)
		db.Exec("DELETE FROM categories WHERE id = ?", catID)
		db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
	})

	biz := models.Business{
		ID:           businessID,
		Name:         "Test Apparel",
		BusinessType: "retail",
		Country:      "NG",
		Currency:     "NGN",
		Status:       models.BusinessStatusActive,
	}
	if err := db.Create(&biz).Error; err != nil {
		t.Fatalf("create business: %v", err)
	}

	cat := models.Category{
		ID:         catID,
		BusinessID: &businessID,
		Key:        "shirts-" + businessID.String()[:8],
		Name:       "Shirts",
		Status:     "active",
	}
	if err := db.Create(&cat).Error; err != nil {
		t.Fatalf("create category: %v", err)
	}
	now := time.Now().UTC()
	catSchema := models.CategoryAttributeSchemaVersion{
		ID: catSchemaVersionID, CategoryID: catID, Version: 1, Status: "published", PublishedAt: &now,
	}
	if err := db.Create(&catSchema).Error; err != nil {
		t.Fatalf("create category schema: %v", err)
	}
	bizSchema := models.BusinessSchemaVersion{
		ID: schemaVersionID, BusinessID: businessID, CategoryID: catID, CategorySchemaVersionID: catSchemaVersionID, Version: 1, Status: "published", PublishedAt: &now,
	}
	if err := db.Create(&bizSchema).Error; err != nil {
		t.Fatalf("create business schema: %v", err)
	}

	// Title does NOT say "black", only the variant option does, and category is "Shirts".
	p1 := models.Product{
		ID:              prodMatchID,
		BusinessID:      businessID,
		CategoryID:      catID,
		SchemaVersionID: schemaVersionID,
		Title:           "Classic Cotton Tee",
		Description:     "Soft everyday wear",
		Status:          models.ProductStatusActive,
	}
	p2 := models.Product{
		ID:              prodOtherID,
		BusinessID:      businessID,
		CategoryID:      catID,
		SchemaVersionID: schemaVersionID,
		Title:           "Denim Jacket",
		Description:     "Blue outerwear",
		Status:          models.ProductStatusActive,
	}
	if err := db.Create(&[]models.Product{p1, p2}).Error; err != nil {
		t.Fatalf("create products: %v", err)
	}
	v1 := models.ProductVariant{
		ID:               uuid.New(),
		BusinessID:       businessID,
		ProductID:        prodMatchID,
		SKU:              "TEE-BLK-" + businessID.String()[:6],
		NormalPriceMinor: 1500000,
		Status:           models.ProductStatusActive,
		Options:          models.JSONB(`{"color":"black","size":"L"}`),
	}
	v2 := models.ProductVariant{
		ID:               uuid.New(),
		BusinessID:       businessID,
		ProductID:        prodOtherID,
		SKU:              "JKT-BLU-" + businessID.String()[:6],
		NormalPriceMinor: 4500000,
		Status:           models.ProductStatusActive,
		Options:          models.JSONB(`{"color":"blue","size":"M"}`),
	}
	if err := db.Create(&[]models.ProductVariant{v1, v2}).Error; err != nil {
		t.Fatalf("create variants: %v", err)
	}

	repo := NewRepository(db)
	count, err := repo.CountActiveProducts(ctx, businessID)
	if err != nil {
		t.Fatalf("count active products: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected 2 active products, got %d", count)
	}

	products, categories, err := repo.SearchActiveProducts(ctx, businessID, []string{"black", "shirt"}, 10)
	if err != nil {
		t.Fatalf("search active products: %v", err)
	}
	if len(products) != 1 || products[0].ID != prodMatchID {
		t.Fatalf("expected only Classic Cotton Tee to match [black shirt], got %#v", products)
	}
	if categories[catID] != "Shirts" {
		t.Fatalf("expected category Shirts, got %q", categories[catID])
	}
}

func TestAssistantAdapterKeepsAssistantStatusAndSendsWhatsApp(t *testing.T) {
	repo := newMockConversationRepo()
	finder := &mockCustomerFinder{customers: make(map[string]*customers.Customer)}
	sender := &mockWhatsAppSender{}
	svc := NewService(repo, finder, sender)
	svc.SetPublicWebURL("https://shop.biztika.test")
	svc.now = func() time.Time { return time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC) }

	businessID := uuid.New()
	connID := uuid.New()
	custPhone := "+2348011223344"
	inbound, err := svc.HandleInboundWhatsApp(ctxBackground(), businessID, &connID, custPhone, "i need black shirt", "", "", "wamid.1")
	if err != nil {
		t.Fatalf("inbound: %v", err)
	}
	// Simulate GORM Preload("Customer") on GetConversationByID.
	repo.conversations[inbound.ConversationID].Customer = finder.customers[custPhone]

	store := svc.AssistantStore()
	res, err := store.SendAssistantReply(ctxBackground(), assistant.ReplyRequest{
		BusinessID:     businessID,
		ConversationID: inbound.ConversationID,
		ClientID:       "assistant:wamid.1",
		Text:           "We have a Black Cotton Tee for NGN 15,000.",
	})
	if err != nil {
		t.Fatalf("SendAssistantReply: %v", err)
	}
	if res.MessageID == uuid.Nil {
		t.Fatalf("expected message ID")
	}
	if len(sender.sent) != 1 || sender.sent[0].Text != "We have a Black Cotton Tee for NGN 15,000." {
		t.Fatalf("expected WhatsApp dispatch, got %#v", sender.sent)
	}
	conv := repo.conversations[inbound.ConversationID]
	if conv.Status != ConversationStatusAssistant {
		t.Fatalf("expected conversation status to stay assistant, got %s", conv.Status)
	}
}

func ctxBackground() context.Context { return context.Background() }

func TestAssistantAdapterSuppressesReplyAfterHumanTakeover(t *testing.T) {
	repo := newMockConversationRepo()
	finder := &mockCustomerFinder{customers: make(map[string]*customers.Customer)}
	sender := &mockWhatsAppSender{}
	svc := NewService(repo, finder, sender)
	svc.now = func() time.Time { return time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC) }

	businessID := uuid.New()
	connID := uuid.New()
	custPhone := "+2348011223344"
	inbound, err := svc.HandleInboundWhatsApp(ctxBackground(), businessID, &connID, custPhone, "help", "", "", "wamid.takeover")
	if err != nil {
		t.Fatalf("inbound: %v", err)
	}
	repo.conversations[inbound.ConversationID].Customer = finder.customers[custPhone]

	_, err = svc.UpdateStatus(ctxBackground(), businessID, inbound.ConversationID, UpdateConversationStatusDTO{
		Status:         ConversationStatusNeedsHuman,
		HandoverReason: "merchant took over",
	})
	if err != nil {
		t.Fatalf("takeover: %v", err)
	}

	store := svc.AssistantStore()
	res, err := store.SendAssistantReply(ctxBackground(), assistant.ReplyRequest{
		BusinessID:     businessID,
		ConversationID: inbound.ConversationID,
		ClientID:       "assistant:wamid.takeover",
		Text:           "This reply must be suppressed.",
	})
	if err != nil {
		t.Fatalf("SendAssistantReply after takeover: %v", err)
	}
	if res.MessageID != uuid.Nil {
		t.Fatalf("suppressed reply created message %s", res.MessageID)
	}
	if len(sender.sent) != 0 {
		t.Fatalf("suppressed reply dispatched %d WhatsApp messages", len(sender.sent))
	}
	if conv := repo.conversations[inbound.ConversationID]; conv.Status != ConversationStatusNeedsHuman {
		t.Fatalf("takeover status changed to %q", conv.Status)
	}
}
