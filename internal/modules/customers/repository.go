package customers

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
	if err := r.db.WithContext(ctx).Create(customer).Error; err != nil {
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
	err := r.db.WithContext(ctx).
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

func (r *Repository) DeleteCustomer(ctx context.Context, businessID, customerID uuid.UUID) error {
	result := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", customerID, businessID).
		Delete(&Customer{})
	if result.Error != nil {
		return fmt.Errorf("delete customer: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// --- Identities & Sources ---

func (r *Repository) FindIdentity(ctx context.Context, businessID uuid.UUID, provider, identifier string) (*CustomerIdentity, error) {
	var identity CustomerIdentity
	err := r.db.WithContext(ctx).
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
	err = r.db.WithContext(ctx).
		Where("business_id = ? AND phone = ?", businessID, phone).
		First(&customer).Error
	if err == nil && customer.ID != uuid.Nil {
		_ = r.CreateIdentity(ctx, &CustomerIdentity{
			BusinessID: businessID,
			CustomerID: customer.ID,
			Provider:   "whatsapp",
			Identifier: phone,
		})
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

	_ = r.CreateIdentity(ctx, &CustomerIdentity{
		BusinessID: businessID,
		CustomerID: newCust.ID,
		Provider:   "whatsapp",
		Identifier: phone,
	})

	return &newCust, nil
}

func (r *Repository) CreateIdentity(ctx context.Context, identity *CustomerIdentity) error {
	if identity.ID == uuid.Nil {
		identity.ID = uuid.New()
	}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(identity).Error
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
