package customers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/dbtx"
	"github.com/kuipid01/bizup/internal/platform/validator"
)

type Repository struct {
	db *gorm.DB
}

func NewCustomerRepository(db *gorm.DB) *Repository {
	return &Repository{
		db: db,
	}
}

// --- Customer CRUD ---

func (r *Repository) CreateCustomer(ctx context.Context, customer *Customer) error {
	if customer.ID == uuid.Nil {
		customer.ID = uuid.New()
	}
	db := dbtx.DB(ctx, r.db)
	if db == nil {
		return fmt.Errorf("customer database is not configured")
	}
	if err := db.Create(customer).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("customer already exists: %w", err)
		}
		return fmt.Errorf("create customer: %w", err)
	}
	return nil
}

func (r *Repository) ListCustomers(ctx context.Context, businessID uuid.UUID, limit, offset int, search string) ([]Customer, int64, error) {
	var customers []Customer
	var total int64

	query := r.db.WithContext(ctx).Model(&Customer{}).Where("business_id = ?", businessID)
	if term := strings.TrimSpace(search); term != "" {
		pattern := "%" + term + "%"
		query = query.Where(
			"first_name ILIKE ? OR last_name ILIKE ? OR (first_name || ' ' || last_name) ILIKE ? OR email ILIKE ? OR phone ILIKE ?",
			pattern, pattern, pattern, pattern, pattern,
		)
	}
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count customers: %w", err)
	}

	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}

	err := query.
		Order("created_at DESC").
		Limit(limit).
		Offset(offset).
		Find(&customers).Error
	if err != nil {
		return nil, 0, fmt.Errorf("list customers: %w", err)
	}
	return customers, total, nil
}

func (r *Repository) GetCustomerByID(ctx context.Context, businessID, customerID uuid.UUID) (*Customer, error) {
	var customer Customer
	db := dbtx.DB(ctx, r.db)
	err := db.
		Where("id = ? AND business_id = ?", customerID, businessID).
		First(&customer).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, fmt.Errorf("get customer: %w", err)
	}
	return &customer, nil
}

func (r *Repository) UpdateCustomer(ctx context.Context, customer *Customer) error {
	if err := r.db.WithContext(ctx).Save(customer).Error; err != nil {
		return fmt.Errorf("update customer: %w", err)
	}
	return nil
}

// DeleteCustomerData deletes a customer and the personal data attached to it,
// while retaining financial records that must stay. Orders stay with the
// business, with customer and conversation links removed. Delivery recipient
// details and notes are redacted. Conversations, messages, attachments and
// media references are removed and external media objects are queued for
// durable cleanup. Every statement is scoped to businessID.
func (r *Repository) DeleteCustomerData(
	ctx context.Context,
	businessID, customerID, actorID uuid.UUID,
) (CustomerDeletionResult, error) {
	result := CustomerDeletionResult{}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var customer Customer
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND business_id = ?", customerID, businessID).
			First(&customer).Error; err != nil {
			return err
		}

		var conversationIDs []uuid.UUID
		if err := tx.Table("conversations").
			Where("business_id = ? AND customer_id = ?", businessID, customerID).
			Pluck("id", &conversationIDs).Error; err != nil {
			return fmt.Errorf("find customer conversations: %w", err)
		}

		var orderIDs []uuid.UUID
		orderQuery := tx.Table("orders").Where("business_id = ?", businessID)
		if len(conversationIDs) > 0 {
			orderQuery = orderQuery.Where("customer_id = ? OR conversation_id IN ?", customerID, conversationIDs)
		} else {
			orderQuery = orderQuery.Where("customer_id = ?", customerID)
		}
		if err := orderQuery.Pluck("id", &orderIDs).Error; err != nil {
			return fmt.Errorf("find customer orders: %w", err)
		}

		mediaSet := map[string]bool{}
		addMedia := func(url string) {
			trimmed := strings.TrimSpace(url)
			if trimmed != "" {
				mediaSet[trimmed] = true
			}
		}
		if len(conversationIDs) > 0 {
			var attachmentURLs []string
			if err := tx.Table("conversation_attachments").
				Where("business_id = ? AND conversation_id IN ?", businessID, conversationIDs).
				Pluck("url", &attachmentURLs).Error; err != nil {
				return fmt.Errorf("find customer attachments: %w", err)
			}
			for _, url := range attachmentURLs {
				addMedia(url)
			}
			var messageURLs []string
			if err := tx.Table("conversation_messages").
				Where("business_id = ? AND conversation_id IN ? AND media_url <> ''", businessID, conversationIDs).
				Pluck("media_url", &messageURLs).Error; err != nil {
				return fmt.Errorf("find customer message media: %w", err)
			}
			for _, url := range messageURLs {
				addMedia(url)
			}
		}
		if len(orderIDs) > 0 {
			var proofURLs []string
			if err := tx.Table("order_progress_media").
				Where("business_id = ? AND order_id IN ?", businessID, orderIDs).
				Pluck("url", &proofURLs).Error; err != nil {
				return fmt.Errorf("find customer delivery media: %w", err)
			}
			for _, url := range proofURLs {
				addMedia(url)
			}
		}

		// Remove import rows that contain this customer's identifiers.
		identifiers := make([]string, 0, 4)
		if customer.Phone != nil {
			identifiers = append(identifiers, strings.TrimSpace(*customer.Phone))
		}
		if customer.Email != nil {
			identifiers = append(identifiers, strings.TrimSpace(*customer.Email))
		}
		var identityValues []string
		if err := tx.Table("customer_identities").
			Where("business_id = ? AND customer_id = ?", businessID, customerID).
			Pluck("identifier", &identityValues).Error; err == nil {
			identifiers = append(identifiers, identityValues...)
		}
		seenIdentifier := map[string]bool{}
		for _, identifier := range identifiers {
			identifier = strings.TrimSpace(identifier)
			if len(identifier) < 3 || seenIdentifier[identifier] {
				continue
			}
			seenIdentifier[identifier] = true
			pattern := "%" + escapeLike(identifier) + "%"
			rows := tx.Exec(
				"DELETE FROM customer_import_rows WHERE import_id IN "+
					"(SELECT id FROM customer_imports WHERE business_id = ?) AND raw_data ILIKE ? ESCAPE '\\'",
				businessID, pattern,
			)
			if rows.Error != nil {
				return fmt.Errorf("remove customer import rows: %w", rows.Error)
			}
			result.ImportRowsRemoved += int(rows.RowsAffected)
		}

		// Redact delivery details but keep the delivery and order records.
		if len(orderIDs) > 0 {
			deliveries := tx.Exec(
				"UPDATE order_deliveries SET recipient = ?, phone = '', address_line_1 = ?, address_line_2 = '', "+
					"city = '', state = '', country = '', postal_code = '', issue_note = '', updated_at = ? "+
					"WHERE business_id = ? AND order_id IN ?",
				"Deleted customer", "Removed", time.Now().UTC(), businessID, orderIDs,
			)
			if deliveries.Error != nil {
				return fmt.Errorf("anonymize customer deliveries: %w", deliveries.Error)
			}
			result.DeliveriesAnonymised = int(deliveries.RowsAffected)
			if err := tx.Exec(
				"UPDATE delivery_events SET note = '' WHERE business_id = ? AND delivery_id IN "+
					"(SELECT id FROM order_deliveries WHERE business_id = ? AND order_id IN ?)",
				businessID, businessID, orderIDs,
			).Error; err != nil {
				return fmt.Errorf("redact delivery event notes: %w", err)
			}
			if err := tx.Exec(
				"DELETE FROM order_progress_media WHERE business_id = ? AND order_id IN ?",
				businessID, orderIDs,
			).Error; err != nil {
				return fmt.Errorf("delete customer delivery media rows: %w", err)
			}
		}

		if len(orderIDs) > 0 {
			ordersUpdate := tx.Exec(
				"UPDATE orders SET customer_id = NULL, conversation_id = NULL, updated_at = ? WHERE business_id = ? AND id IN ?",
				time.Now().UTC(), businessID, orderIDs,
			)
			if ordersUpdate.Error != nil {
				return fmt.Errorf("anonymize customer orders: %w", ordersUpdate.Error)
			}
			result.OrdersAnonymised = int(ordersUpdate.RowsAffected)
		}

		// Remove conversations and every child row.
		if len(conversationIDs) > 0 {
			for _, table := range []string{
				"conversation_audit_events", "conversation_access_grants",
				"conversation_sessions", "conversation_attachments", "conversation_messages",
			} {
				if err := tx.Exec(
					"DELETE FROM "+table+" WHERE business_id = ? AND conversation_id IN ?",
					businessID, conversationIDs,
				).Error; err != nil {
					return fmt.Errorf("delete customer %s: %w", table, err)
				}
			}
			deleted := tx.Exec(
				"DELETE FROM conversations WHERE business_id = ? AND id IN ?",
				businessID, conversationIDs,
			)
			if deleted.Error != nil {
				return fmt.Errorf("delete customer conversations: %w", deleted.Error)
			}
			result.ConversationsDeleted = int(deleted.RowsAffected)
		}

		// Remove customer-linked personal rows in every referring table.
		for _, table := range []string{
			"customer_addresses", "customer_identities", "customer_sources",
			"customer_attribute_preferences", "customer_budget_preferences",
			"customer_category_preferences", "customer_pricing_policies",
			"customer_segment_memberships", "negotiation_sessions",
			"product_interactions", "recommendation_histories",
		} {
			if err := tx.Exec("DELETE FROM "+table+" WHERE customer_id = ?", customerID).Error; err != nil {
				return fmt.Errorf("delete customer %s: %w", table, err)
			}
		}
		deletedCustomer := tx.Exec("DELETE FROM customers WHERE id = ? AND business_id = ?", customerID, businessID)
		if deletedCustomer.Error != nil {
			return fmt.Errorf("delete customer: %w", deletedCustomer.Error)
		}
		if deletedCustomer.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}

		urls := make([]string, 0, len(mediaSet))
		for url := range mediaSet {
			urls = append(urls, url)
		}
		sort.Strings(urls)
		if len(urls) > 0 {
			encoded, err := json.Marshal(urls)
			if err != nil {
				return fmt.Errorf("encode customer media urls: %w", err)
			}
			job := models.MediaCleanupJob{
				ID: uuid.New(), BusinessID: &businessID, CustomerID: &customerID,
				URLs: models.JSONB(encoded), Status: "pending",
				NextAttemptAt: time.Now().UTC(), CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
			}
			if err := tx.Create(&job).Error; err != nil {
				return fmt.Errorf("queue customer media cleanup: %w", err)
			}
			result.MediaObjectsQueued = len(urls)
		}

		metadata, _ := json.Marshal(map[string]any{
			"conversations_deleted": result.ConversationsDeleted,
			"orders_anonymised":     result.OrdersAnonymised,
			"deliveries_anonymised": result.DeliveriesAnonymised,
			"import_rows_removed":   result.ImportRowsRemoved,
			"media_objects_queued":  result.MediaObjectsQueued,
		})
		actorType := "system"
		var actor *uuid.UUID
		if actorID != uuid.Nil {
			actorType = "staff"
			actor = &actorID
		}
		if err := tx.Create(&models.DataLifecycleEvent{
			BusinessID: &businessID, ActorUserID: actor, ActorType: actorType,
			EventType: "customer_deleted", TargetType: "customer", TargetID: customerID.String(),
			Metadata: models.JSONB(metadata), CreatedAt: time.Now().UTC(),
		}).Error; err != nil {
			return fmt.Errorf("record customer deletion event: %w", err)
		}
		return nil
	})
	if err != nil {
		return CustomerDeletionResult{}, err
	}
	return result, nil
}

func escapeLike(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(value)
}

// --- Identities & Sources ---

func (r *Repository) FindIdentity(ctx context.Context, businessID uuid.UUID, provider, identifier string) (*CustomerIdentity, error) {
	var identity CustomerIdentity
	db := dbtx.DB(ctx, r.db)
	err := db.
		Where("business_id = ? AND provider = ? AND identifier = ?", businessID, provider, identifier).
		First(&identity).Error
	if err != nil {
		return nil, err
	}
	return &identity, nil
}

func (r *Repository) FindOrCreateByPhone(ctx context.Context, businessID uuid.UUID, phone string) (*Customer, error) {
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return nil, fmt.Errorf("phone is required")
	}

	// 1. Check if identity exists with provider "whatsapp" and identifier phone
	identity, err := r.FindIdentity(ctx, businessID, "whatsapp", phone)
	if err == nil && identity != nil {
		cust, err := r.GetCustomerByID(ctx, businessID, identity.CustomerID)
		if err == nil && cust != nil {
			return cust, nil
		}
	}

	// 2. Check if customer exists by phone directly in customers table
	var customer Customer
	db := dbtx.DB(ctx, r.db)
	err = db.
		Where("business_id = ? AND phone = ?", businessID, phone).
		First(&customer).Error
	if err == nil && customer.ID != uuid.Nil {
		if err := r.CreateIdentity(ctx, &CustomerIdentity{
			BusinessID: businessID,
			CustomerID: customer.ID,
			Provider:   "whatsapp",
			Identifier: phone,
		}); err != nil {
			return nil, err
		}
		return &customer, nil
	}

	// 3. Otherwise, create a new Customer profile
	newCust := Customer{
		ID:         uuid.New(),
		BusinessID: businessID,
		FirstName:  phone,
		LastName:   "",
		Phone:      &phone,
		Status:     "active",
	}
	if err := r.CreateCustomer(ctx, &newCust); err != nil {
		return nil, fmt.Errorf("create customer by phone: %w", err)
	}

	if err := r.CreateIdentity(ctx, &CustomerIdentity{
		BusinessID: businessID,
		CustomerID: newCust.ID,
		Provider:   "whatsapp",
		Identifier: phone,
	}); err != nil {
		return nil, err
	}

	return &newCust, nil
}

func (r *Repository) CreateIdentity(ctx context.Context, identity *CustomerIdentity) error {
	if identity.ID == uuid.Nil {
		identity.ID = uuid.New()
	}
	db := dbtx.DB(ctx, r.db)
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(identity).Error
}

// SetCustomerName stores a collected real name on a customer record, split
// into first and last parts. It reports ErrRecordNotFound when the customer
// does not belong to the business.
func (r *Repository) SetCustomerName(ctx context.Context, businessID, customerID uuid.UUID, fullName string) error {
	first, last := SplitName(fullName)
	if first == "" {
		return fmt.Errorf("customer name is required")
	}
	return r.UpdateCustomerName(ctx, businessID, customerID, first, last)
}

// SetCustomerEmail stores a collected email on a customer record. It
// normalizes the address first and reports ErrRecordNotFound when the
// customer does not belong to the business.
func (r *Repository) SetCustomerEmail(ctx context.Context, businessID, customerID uuid.UUID, email string) error {
	normalized, err := validator.NormalizeEmail(email)
	if err != nil {
		return err
	}
	return r.UpdateCustomerEmail(ctx, businessID, customerID, normalized)
}

// UpdateCustomerEmail replaces a customer's email with a collected, validated
// address. It only writes the email column, so it cannot clobber other
// fields, and reports ErrRecordNotFound when the customer does not belong
// to the business.
func (r *Repository) UpdateCustomerEmail(ctx context.Context, businessID, customerID uuid.UUID, email string) error {
	result := r.db.WithContext(ctx).
		Model(&Customer{}).
		Where("id = ? AND business_id = ?", customerID, businessID).
		Updates(map[string]any{"email": email})
	if result.Error != nil {
		return fmt.Errorf("update customer email: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// UpdateCustomerName replaces a customer's name with a collected real name.
// It only writes the name columns, so it cannot clobber other fields, and it
// reports ErrRecordNotFound when the customer does not belong to the business.
func (r *Repository) UpdateCustomerName(ctx context.Context, businessID, customerID uuid.UUID, firstName, lastName string) error {
	result := r.db.WithContext(ctx).
		Model(&Customer{}).
		Where("id = ? AND business_id = ?", customerID, businessID).
		Updates(map[string]any{"first_name": firstName, "last_name": lastName})
	if result.Error != nil {
		return fmt.Errorf("update customer name: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (r *Repository) CreateIdentityTx(ctx context.Context, tx *gorm.DB, identity *CustomerIdentity) error {
	if identity.ID == uuid.Nil {
		identity.ID = uuid.New()
	}
	return tx.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(identity).Error
}

func (r *Repository) ListIdentities(ctx context.Context, businessID, customerID uuid.UUID) ([]CustomerIdentity, error) {
	var identities []CustomerIdentity
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND customer_id = ?", businessID, customerID).
		Find(&identities).Error
	return identities, err
}

// --- Addresses ---

func (r *Repository) ListAddresses(ctx context.Context, businessID, customerID uuid.UUID) ([]CustomerAddress, error) {
	var addresses []CustomerAddress
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND customer_id = ?", businessID, customerID).
		Order("is_default DESC, last_used_at DESC NULLS LAST, created_at DESC").
		Find(&addresses).Error
	return addresses, err
}

func (r *Repository) GetAddressByID(ctx context.Context, businessID, customerID, addressID uuid.UUID) (*CustomerAddress, error) {
	var address CustomerAddress
	err := r.db.WithContext(ctx).
		Where("id = ? AND customer_id = ? AND business_id = ?", addressID, customerID, businessID).
		First(&address).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, fmt.Errorf("get customer address: %w", err)
	}
	return &address, nil
}

func (r *Repository) CreateAddress(ctx context.Context, address *CustomerAddress) error {
	if address.ID == uuid.Nil {
		address.ID = uuid.New()
	}
	now := time.Now().UTC()
	if address.LastUsedAt == nil {
		address.LastUsedAt = &now
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var live int64
		if err := tx.Model(&CustomerAddress{}).
			Where("business_id = ? AND customer_id = ?", address.BusinessID, address.CustomerID).
			Count(&live).Error; err != nil {
			return fmt.Errorf("count customer addresses: %w", err)
		}
		if live == 0 {
			address.IsDefault = true
		}
		if address.IsDefault {
			if err := tx.Model(&CustomerAddress{}).
				Where("business_id = ? AND customer_id = ? AND id <> ?", address.BusinessID, address.CustomerID, address.ID).
				Update("is_default", false).Error; err != nil {
				return fmt.Errorf("clear default address: %w", err)
			}
		}
		return tx.Create(address).Error
	})
}

// TouchAddress marks a saved address as recently used.
func (r *Repository) TouchAddress(ctx context.Context, businessID, customerID, addressID uuid.UUID) error {
	result := r.db.WithContext(ctx).
		Model(&CustomerAddress{}).
		Where("id = ? AND customer_id = ? AND business_id = ?", addressID, customerID, businessID).
		Update("last_used_at", time.Now().UTC())
	if result.Error != nil {
		return fmt.Errorf("touch customer address: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// FindNearbyAddress finds a live address within the radius. It is used to stop
// the same pin being saved twice.
func (r *Repository) FindNearbyAddress(ctx context.Context, businessID, customerID uuid.UUID, lat, lng, withinMeters float64) (*CustomerAddress, error) {
	rows, err := r.ListAddresses(ctx, businessID, customerID)
	if err != nil {
		return nil, err
	}
	var best *CustomerAddress
	bestMeters := withinMeters
	for i := range rows {
		if rows[i].Latitude == nil || rows[i].Longitude == nil {
			continue
		}
		metres := haversineMeters(lat, lng, *rows[i].Latitude, *rows[i].Longitude)
		if metres <= bestMeters {
			best = &rows[i]
			bestMeters = metres
		}
	}
	return best, nil
}

func haversineMeters(lat1, lng1, lat2, lng2 float64) float64 {
	const earthRadiusM = 6371000.0
	rad := math.Pi / 180
	dLat := (lat2 - lat1) * rad
	dLng := (lng2 - lng1) * rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * earthRadiusM * math.Asin(math.Sqrt(a))
}

func (r *Repository) UpdateAddress(ctx context.Context, address *CustomerAddress) error {
	return r.db.WithContext(ctx).Save(address).Error
}

func (r *Repository) DeleteAddress(ctx context.Context, businessID, customerID, addressID uuid.UUID) error {
	result := r.db.WithContext(ctx).
		Where("id = ? AND customer_id = ? AND business_id = ?", addressID, customerID, businessID).
		Delete(&CustomerAddress{})
	if result.Error != nil {
		return fmt.Errorf("delete address: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// --- Import Pipeline ---

func (r *Repository) CreateImport(ctx context.Context, imp *CustomerImport) error {
	if imp.ID == uuid.Nil {
		imp.ID = uuid.New()
	}
	return r.db.WithContext(ctx).Create(imp).Error
}

func (r *Repository) GetImport(ctx context.Context, businessID, importID uuid.UUID) (*CustomerImport, error) {
	var imp CustomerImport
	err := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", importID, businessID).
		First(&imp).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, fmt.Errorf("get customer import: %w", err)
	}
	return &imp, nil
}

func (r *Repository) UpdateImport(ctx context.Context, imp *CustomerImport) error {
	return r.db.WithContext(ctx).Save(imp).Error
}

func (r *Repository) CreateImportRows(ctx context.Context, rows []CustomerImportRow) error {
	if len(rows) == 0 {
		return nil
	}
	for i := range rows {
		if rows[i].ID == uuid.Nil {
			rows[i].ID = uuid.New()
		}
	}
	return r.db.WithContext(ctx).CreateInBatches(rows, 100).Error
}

func (r *Repository) ListImportRows(ctx context.Context, importID uuid.UUID) ([]CustomerImportRow, error) {
	var rows []CustomerImportRow
	err := r.db.WithContext(ctx).
		Where("import_id = ?", importID).
		Order("row_number ASC").
		Find(&rows).Error
	return rows, err
}

func (r *Repository) UpdateImportRow(ctx context.Context, row *CustomerImportRow) error {
	return r.db.WithContext(ctx).Save(row).Error
}

func (r *Repository) DB() *gorm.DB {
	return r.db
}
