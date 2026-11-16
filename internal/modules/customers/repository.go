package customers

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
	return r.db.WithContext(ctx).Create(address).Error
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
