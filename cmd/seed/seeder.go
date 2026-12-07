package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	catalogrepo "github.com/kuipid01/bizup/internal/modules/catalogue/repository"
	catalogservice "github.com/kuipid01/bizup/internal/modules/catalogue/service"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/orders"
)

// SeedSummary reports what the seeder created or reused for the target store.
type SeedSummary struct {
	BusinessID        uuid.UUID
	BusinessName      string
	Currency          string
	CategoriesCreated int
	ProductsCreated   int
	VariantsSeeded    int
	CustomersCreated  int
	OrdersCreated     int
}

type targetStore struct {
	UserID       uuid.UUID
	BusinessID   uuid.UUID
	BusinessName string
	Currency     string
}

type variantLookup struct {
	ProductID   uuid.UUID
	VariantID   uuid.UUID
	ProductName string
	SKU         string
	VariantName string
	UnitPrice   int64
}

// StoreSeeder orchestrates idempotent seeding for a single merchant business.
type StoreSeeder struct {
	db              *gorm.DB
	logger          *slog.Logger
	catalogueSvc    *catalogservice.Service
	customerRepo    *customers.Repository
	customerService *customers.Service
	orderRepo       *orders.Repository
	orderService    *orders.Service
}

// NewStoreSeeder wires existing domain services so seed records go through normal business logic.
func NewStoreSeeder(db *gorm.DB, logger *slog.Logger) *StoreSeeder {
	catRepo := catalogrepo.New(db)
	custRepo := customers.NewCustomerRepository(db)
	ordRepo := orders.NewRepository(db)

	return &StoreSeeder{
		db:              db,
		logger:          logger,
		catalogueSvc:    catalogservice.New(catRepo),
		customerRepo:    custRepo,
		customerService: customers.NewCustomerService(custRepo),
		orderRepo:       ordRepo,
		orderService:    orders.NewService(ordRepo),
	}
}

// SeedByOwnerEmail resolves the target business for email and populates categories, products, variants, customers, and orders.
func (s *StoreSeeder) SeedByOwnerEmail(ctx context.Context, ownerEmail, businessIDOverride string) (*SeedSummary, error) {
	store, err := s.resolveStore(ctx, ownerEmail, businessIDOverride)
	if err != nil {
		return nil, err
	}

	s.logger.Info("resolved target store",
		"owner_email", ownerEmail,
		"user_id", store.UserID,
		"business_id", store.BusinessID,
		"business_name", store.BusinessName,
		"currency", store.Currency,
	)

	summary := &SeedSummary{
		BusinessID:   store.BusinessID,
		BusinessName: store.BusinessName,
		Currency:     store.Currency,
	}

	categoriesByKey, createdCats, err := s.seedCategories(ctx, store.BusinessID)
	if err != nil {
		return nil, err
	}
	summary.CategoriesCreated = createdCats

	variantsBySKU, createdProducts, variantsSeeded, err := s.seedProducts(ctx, store.BusinessID, store.UserID, categoriesByKey)
	if err != nil {
		return nil, err
	}
	summary.ProductsCreated = createdProducts
	summary.VariantsSeeded = variantsSeeded

	customersByPhone, createdCustomers, err := s.seedCustomers(ctx, store.BusinessID)
	if err != nil {
		return nil, err
	}
	summary.CustomersCreated = createdCustomers

	createdOrders, err := s.seedOrders(ctx, store, variantsBySKU, customersByPhone)
	if err != nil {
		return nil, err
	}
	summary.OrdersCreated = createdOrders

	return summary, nil
}

// resolveStore finds the active business owned by the specified email (or explicit business UUID).
func (s *StoreSeeder) resolveStore(ctx context.Context, ownerEmail, businessIDOverride string) (*targetStore, error) {
	cleanEmail := strings.ToLower(strings.TrimSpace(ownerEmail))
	if cleanEmail == "" {
		return nil, fmt.Errorf("owner email is required")
	}

	var user struct {
		ID uuid.UUID `gorm:"column:id"`
	}
	userRes := s.db.WithContext(ctx).
		Table("users").
		Select("id").
		Where("lower(email) = ?", cleanEmail).
		Limit(1).
		Scan(&user)
	if userRes.Error != nil {
		return nil, fmt.Errorf("lookup user %q: %w", cleanEmail, userRes.Error)
	}
	if userRes.RowsAffected == 0 || user.ID == uuid.Nil {
		return nil, fmt.Errorf("no user found with email %q", cleanEmail)
	}

	query := s.db.WithContext(ctx).
		Table("businesses b").
		Select("b.id AS business_id, b.name AS business_name, COALESCE(NULLIF(b.currency, ''), 'NGN') AS currency").
		Joins("JOIN business_members bm ON bm.business_id = b.id").
		Where("bm.user_id = ? AND bm.status = 'active' AND b.deleted_at IS NULL", user.ID)

	if strings.TrimSpace(businessIDOverride) != "" {
		id, err := uuid.Parse(strings.TrimSpace(businessIDOverride))
		if err != nil {
			return nil, fmt.Errorf("invalid business_id %q: %w", businessIDOverride, err)
		}
		query = query.Where("b.id = ?", id)
	}

	var row struct {
		BusinessID   uuid.UUID `gorm:"column:business_id"`
		BusinessName string    `gorm:"column:business_name"`
		Currency     string    `gorm:"column:currency"`
	}
	bizRes := query.Order("CASE WHEN bm.role = 'owner' THEN 0 ELSE 1 END, b.created_at ASC").Limit(1).Scan(&row)
	if bizRes.Error != nil {
		return nil, fmt.Errorf("lookup active business for %q: %w", cleanEmail, bizRes.Error)
	}
	if bizRes.RowsAffected == 0 || row.BusinessID == uuid.Nil {
		return nil, fmt.Errorf("no active business found for %q", cleanEmail)
	}

	return &targetStore{
		UserID:       user.ID,
		BusinessID:   row.BusinessID,
		BusinessName: row.BusinessName,
		Currency:     strings.ToUpper(row.Currency),
	}, nil
}

// seedCategories creates each catalogue category if not already present and returns a key->category map.
func (s *StoreSeeder) seedCategories(ctx context.Context, businessID uuid.UUID) (map[string]models.Category, int, error) {
	existing, err := s.catalogueSvc.ListCategories(ctx, businessID)
	if err != nil {
		return nil, 0, fmt.Errorf("list categories: %w", err)
	}

	byKey := make(map[string]models.Category, len(existing))
	for _, cat := range existing {
		byKey[cat.Key] = cat
	}

	created := 0
	for _, spec := range defaultSeedCategories() {
		if _, ok := byKey[spec.Key]; ok {
			s.logger.Info("category already exists, skipping", "key", spec.Key, "name", spec.Name)
			continue
		}

		attrs := make([]catalogservice.AttributeInput, 0, len(spec.Attributes))
		for _, a := range spec.Attributes {
			attrs = append(attrs, catalogservice.AttributeInput{
				Key:       a.Key,
				Label:     a.Label,
				ValueType: a.ValueType,
				Required:  a.Required,
				Unit:      a.Unit,
			})
		}

		cat, err := s.catalogueSvc.CreateCategory(ctx, businessID, catalogservice.CreateCategoryInput{
			Key:        spec.Key,
			Name:       spec.Name,
			Attributes: attrs,
		})
		if err != nil {
			return nil, created, fmt.Errorf("create category %q: %w", spec.Key, err)
		}

		byKey[cat.Key] = *cat
		created++
		s.logger.Info("seeded category", "category_id", cat.ID, "key", cat.Key, "name", cat.Name)
	}

	return byKey, created, nil
}

// seedProducts creates all missing products and variants via the catalogue service and returns a SKU lookup map.
func (s *StoreSeeder) seedProducts(
	ctx context.Context,
	businessID, actorUserID uuid.UUID,
	categoriesByKey map[string]models.Category,
) (map[string]variantLookup, int, int, error) {
	createdProducts := 0
	variantsSeeded := 0

	for _, spec := range defaultSeedProducts() {
		category, ok := categoriesByKey[spec.CategoryKey]
		if !ok {
			return nil, createdProducts, variantsSeeded, fmt.Errorf("missing category %q for product %q", spec.CategoryKey, spec.Title)
		}

		skus := make([]string, 0, len(spec.Variants))
		for _, v := range spec.Variants {
			skus = append(skus, v.SKU)
		}

		var existingCount int64
		if err := s.db.WithContext(ctx).
			Model(&models.ProductVariant{}).
			Where("business_id = ? AND sku IN ?", businessID, skus).
			Count(&existingCount).Error; err != nil {
			return nil, createdProducts, variantsSeeded, fmt.Errorf("check existing SKUs for %q: %w", spec.Title, err)
		}
		if existingCount > 0 {
			s.logger.Info("product SKUs already exist, skipping", "title", spec.Title, "matched_skus", existingCount)
			continue
		}

		variants := make([]catalogservice.VariantInput, 0, len(spec.Variants))
		for _, v := range spec.Variants {
			variants = append(variants, catalogservice.VariantInput{
				SKU:              v.SKU,
				Barcode:          v.Barcode,
				NormalPriceMinor: v.NormalPriceMinor,
				Options:          mustJSONB(v.Options, `{}`),
				Attributes:       mustJSONB(v.Attributes, `{}`),
				Images:           mustJSONB(v.Images, `[]`),
				Videos:           models.JSONB(`[]`),
			})
		}

		product, err := s.catalogueSvc.CreateProduct(ctx, businessID, actorUserID, catalogservice.CreateProductInput{
			CategoryID:  category.ID,
			Title:       spec.Title,
			Description: spec.Description,
			Status:      models.ProductStatusActive,
			Attributes:  mustJSONB(spec.Attributes, `{}`),
			Images:      mustJSONB(spec.Images, `[]`),
			Videos:      models.JSONB(`[]`),
			Variants:    variants,
		})
		if err != nil {
			return nil, createdProducts, variantsSeeded, fmt.Errorf("create product %q: %w", spec.Title, err)
		}

		createdProducts++
		variantsSeeded += len(product.Variants)
		s.logger.Info("seeded product",
			"product_id", product.ID,
			"title", product.Title,
			"category", category.Name,
			"variants", len(product.Variants),
		)
	}

	variantsBySKU, err := s.loadVariantLookup(ctx, businessID)
	if err != nil {
		return nil, createdProducts, variantsSeeded, err
	}

	return variantsBySKU, createdProducts, variantsSeeded, nil
}

// loadVariantLookup indexes all active variants for the business by SKU so order seeding works on re-runs too.
func (s *StoreSeeder) loadVariantLookup(ctx context.Context, businessID uuid.UUID) (map[string]variantLookup, error) {
	var rows []struct {
		ProductID        uuid.UUID    `gorm:"column:product_id"`
		VariantID        uuid.UUID    `gorm:"column:variant_id"`
		ProductName      string       `gorm:"column:product_name"`
		SKU              string       `gorm:"column:sku"`
		NormalPriceMinor int64        `gorm:"column:normal_price_minor"`
		Options          models.JSONB `gorm:"column:options"`
	}

	err := s.db.WithContext(ctx).
		Table("product_variants pv").
		Select("p.id AS product_id, pv.id AS variant_id, p.title AS product_name, pv.sku, pv.normal_price_minor, pv.options").
		Joins("JOIN products p ON p.id = pv.product_id").
		Where("pv.business_id = ? AND pv.deleted_at IS NULL AND p.deleted_at IS NULL", businessID).
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("load variant lookup: %w", err)
	}

	lookup := make(map[string]variantLookup, len(rows))
	for _, r := range rows {
		lookup[r.SKU] = variantLookup{
			ProductID:   r.ProductID,
			VariantID:   r.VariantID,
			ProductName: r.ProductName,
			SKU:         r.SKU,
			VariantName: formatOptionsLabel(r.Options, r.SKU),
			UnitPrice:   r.NormalPriceMinor,
		}
	}
	return lookup, nil
}

// seedCustomers ensures seeded customers exist by phone number and updates placeholder names if still unset.
func (s *StoreSeeder) seedCustomers(ctx context.Context, businessID uuid.UUID) (map[string]*customers.Customer, int, error) {
	byPhone := make(map[string]*customers.Customer)
	created := 0

	for _, spec := range defaultSeedCustomers() {
		var existing customers.Customer
		err := s.db.WithContext(ctx).
			Where("business_id = ? AND phone = ? AND deleted_at IS NULL", businessID, spec.Phone).
			First(&existing).Error

		if err == nil {
			// Upgrade auto-created WhatsApp placeholder records (where first_name equals phone) to realistic names.
			if strings.TrimSpace(existing.FirstName) == "" || existing.FirstName == spec.Phone {
				email := spec.Email
				notes := spec.Notes
				updated, updateErr := s.customerService.UpdateCustomer(ctx, businessID, existing.ID, customers.UpdateCustomerDTO{
					FirstName: &spec.FirstName,
					LastName:  &spec.LastName,
					Email:     &email,
					Notes:     &notes,
				})
				if updateErr == nil {
					existing = *updated
				}
			}
			c := existing
			byPhone[spec.Phone] = &c
			s.logger.Info("customer already exists, reused", "customer_id", existing.ID, "phone", spec.Phone, "name", existing.FirstName+" "+existing.LastName)
			continue
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, created, fmt.Errorf("lookup customer %q: %w", spec.Phone, err)
		}

		email := spec.Email
		phone := spec.Phone
		notes := spec.Notes
		cust, err := s.customerService.CreateCustomer(ctx, businessID, customers.CreateCustomerDTO{
			FirstName: spec.FirstName,
			LastName:  spec.LastName,
			Email:     &email,
			Phone:     &phone,
			Notes:     &notes,
			Status:    "active",
		})
		if err != nil {
			return nil, created, fmt.Errorf("create customer %q: %w", spec.Email, err)
		}

		byPhone[spec.Phone] = cust
		created++
		s.logger.Info("seeded customer", "customer_id", cust.ID, "name", cust.FirstName+" "+cust.LastName, "phone", spec.Phone)
	}

	return byPhone, created, nil
}

// seedOrders creates realistic historical orders and line items referencing the seeded variants.
func (s *StoreSeeder) seedOrders(
	ctx context.Context,
	store *targetStore,
	variantsBySKU map[string]variantLookup,
	customersByPhone map[string]*customers.Customer,
) (int, error) {
	created := 0
	now := time.Now().UTC()

	for _, spec := range defaultSeedOrders() {
		var count int64
		if err := s.db.WithContext(ctx).
			Model(&orders.Order{}).
			Where("business_id = ? AND order_number = ?", store.BusinessID, spec.OrderNumber).
			Count(&count).Error; err != nil {
			return created, fmt.Errorf("check existing order %q: %w", spec.OrderNumber, err)
		}
		if count > 0 {
			s.logger.Info("order already exists, skipping", "order_number", spec.OrderNumber)
			continue
		}

		var customerID *uuid.UUID
		if cust, ok := customersByPhone[spec.CustomerPhone]; ok && cust != nil {
			id := cust.ID
			customerID = &id
		}

		itemsDTO := make([]orders.CreateOrderItemDTO, 0, len(spec.Items))
		for _, item := range spec.Items {
			v, ok := variantsBySKU[item.SKU]
			if !ok {
				return created, fmt.Errorf("variant SKU %q not found for order %q", item.SKU, spec.OrderNumber)
			}
			pid := v.ProductID
			vid := v.VariantID
			sku := v.SKU
			vname := v.VariantName
			itemsDTO = append(itemsDTO, orders.CreateOrderItemDTO{
				ProductID:   &pid,
				VariantID:   &vid,
				ProductName: v.ProductName,
				SKU:         &sku,
				VariantName: &vname,
				Quantity:    item.Quantity,
				UnitPrice:   v.UnitPrice,
			})
		}

		order, err := s.orderService.CreateOrder(ctx, store.BusinessID, orders.CreateOrderDTO{
			CustomerID:  customerID,
			OrderNumber: spec.OrderNumber,
			Currency:    store.Currency,
			Discount:    spec.DiscountMinor,
			DeliveryFee: spec.DeliveryFeeMinor,
			Tax:         spec.TaxMinor,
			Source:      spec.Source,
			Items:       itemsDTO,
		})
		if err != nil {
			return created, fmt.Errorf("create order %q: %w", spec.OrderNumber, err)
		}

		orderTimestamp := now.Add(-time.Duration(spec.DaysAgo) * 24 * time.Hour)
		if err := s.db.WithContext(ctx).
			Model(&orders.Order{}).
			Where("id = ? AND business_id = ?", order.ID, store.BusinessID).
			Updates(map[string]any{
				"payment_status":     spec.PaymentStatus,
				"fulfillment_status": spec.FulfillmentStatus,
				"order_status":       spec.OrderStatus,
				"created_at":         orderTimestamp,
				"updated_at":         orderTimestamp,
			}).Error; err != nil {
			return created, fmt.Errorf("update statuses on order %q: %w", spec.OrderNumber, err)
		}

		created++
		s.logger.Info("seeded order",
			"order_id", order.ID,
			"order_number", order.OrderNumber,
			"total_minor", order.Total,
			"order_status", spec.OrderStatus,
			"payment_status", spec.PaymentStatus,
			"items", len(order.Items),
		)
	}

	return created, nil
}

func mustJSONB(value any, fallback string) models.JSONB {
	if value == nil {
		return models.JSONB(fallback)
	}
	encoded, err := json.Marshal(value)
	if err != nil || string(encoded) == "null" {
		return models.JSONB(fallback)
	}
	return models.JSONB(encoded)
}

func formatOptionsLabel(options models.JSONB, fallbackSKU string) string {
	var parsed map[string]any
	if err := json.Unmarshal(options, &parsed); err != nil || len(parsed) == 0 {
		return fallbackSKU
	}
	keys := make([]string, 0, len(parsed))
	for k := range parsed {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		s := strings.TrimSpace(fmt.Sprintf("%v", parsed[k]))
		if s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return fallbackSKU
	}
	label := strings.Join(parts, " / ")
	if len(label) > 100 {
		return label[:100]
	}
	return label
}
