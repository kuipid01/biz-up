package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"os"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/kuipid01/bizup/internal/config"
	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/deliveries"
	"github.com/kuipid01/bizup/internal/modules/orders"
	usersRepo "github.com/kuipid01/bizup/internal/modules/users/repository"
	"github.com/kuipid01/bizup/internal/modules/workflows"
)

const stateFile = "/tmp/bizup-proof-ui.json"

type state struct {
	BusinessID uuid.UUID `json:"business_id"`
	UserID     uuid.UUID `json:"user_id"`
	OrderID    uuid.UUID `json:"order_id"`
	RiderID    uuid.UUID `json:"rider_id"`
	RiderURL   string    `json:"rider_url"`
	Email      string    `json:"email"`
	Password   string    `json:"password"`
}

func main() {
	command := "seed"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	db, err := database.Connect(cfg.DatabaseConfig.URL())
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	if command == "cleanup" {
		var s state
		raw, err := os.ReadFile(stateFile)
		if err != nil {
			log.Fatal(err)
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			log.Fatal(err)
		}
		if err := db.WithContext(ctx).Exec("DELETE FROM businesses WHERE id = ?", s.BusinessID).Error; err != nil {
			log.Fatal(err)
		}
		if err := db.WithContext(ctx).Exec("DELETE FROM users WHERE id = ?", s.UserID).Error; err != nil {
			log.Fatal(err)
		}
		_ = os.Remove(stateFile)
		log.Printf("cleaned proof UI seed for %s", s.Email)
		return
	}
	if command == "subscribe" {
		var s state
		raw, err := os.ReadFile(stateFile)
		if err != nil {
			log.Fatal(err)
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			log.Fatal(err)
		}
		var plan struct{ ID uuid.UUID }
		if err := db.WithContext(ctx).Table("subscription_plans").Where("slug = ?", "starter").Take(&plan).Error; err != nil {
			log.Fatal(err)
		}
		if err := db.WithContext(ctx).Exec("DELETE FROM business_subscriptions WHERE user_id = ?", s.UserID).Error; err != nil {
			log.Fatal(err)
		}
		if err := db.WithContext(ctx).Exec(`INSERT INTO business_subscriptions (business_id, user_id, plan_id, status, billing_interval, current_period_start, current_period_end) VALUES (?, ?, ?, 'active', 'month', now(), now() + interval '30 days')`, s.BusinessID, s.UserID, plan.ID).Error; err != nil {
			log.Fatal(err)
		}
		fmt.Println("subscription-active")
		return
	}

	now := time.Now().UTC()
	password := "RiderProof123!"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		log.Fatal(err)
	}
	hashText := string(hash)
	user := models.User{ID: uuid.New(), FirstName: "Morrow", LastName: "Owner", Email: fmt.Sprintf("proof-ui-%s@example.com", uuid.NewString()[:8]), PasswordHash: &hashText, EmailVerifiedAt: &now}
	if err := db.WithContext(ctx).Create(&user).Error; err != nil {
		log.Fatal(err)
	}
	business := models.Business{ID: uuid.New(), Name: "Morrow Provisions", BusinessType: "retail", Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive}
	if err := db.WithContext(ctx).Create(&business).Error; err != nil {
		log.Fatal(err)
	}
	member := models.BusinessMember{ID: uuid.New(), UserID: user.ID, BusinessID: business.ID, Role: models.BusinessRoleOwner, Status: models.MembershipStatusActive, JoinedAt: &now}
	if err := db.WithContext(ctx).Create(&member).Error; err != nil {
		log.Fatal(err)
	}
	phone := "+2348022222222"
	customer := customers.Customer{ID: uuid.New(), BusinessID: business.ID, FirstName: "Amara", LastName: "Okafor", Phone: &phone, Status: "active"}
	if err := db.WithContext(ctx).Create(&customer).Error; err != nil {
		log.Fatal(err)
	}
	line2, postal := "Lekki Phase 1", "106104"
	address := customers.CustomerAddress{ID: uuid.New(), BusinessID: business.ID, CustomerID: customer.ID, Recipient: "Amara Okafor", Phone: &phone, AddressLine1: "18 Admiralty Way", AddressLine2: &line2, City: "Lagos", State: "Lagos", Country: "Nigeria", PostalCode: &postal, IsDefault: true}
	if err := db.WithContext(ctx).Create(&address).Error; err != nil {
		log.Fatal(err)
	}
	conversationSvc := conversations.NewService(conversations.NewRepository(db), nil, nil)
	conv, err := conversationSvc.CreateConversation(ctx, business.ID, &customer.ID)
	if err != nil {
		log.Fatal(err)
	}
	orderSvc := orders.NewService(orders.NewRepository(db))
	order, err := orderSvc.CreateOrder(ctx, business.ID, orders.CreateOrderDTO{
		CustomerID: &customer.ID, OrderNumber: "UI-PROOF-" + uuid.NewString()[:8], Currency: "NGN",
		DeliveryFee: 120000, Source: "manual", ConversationID: &conv.ID,
		Items: []orders.CreateOrderItemDTO{{ProductName: "Jollof rice family pack", Quantity: 2, UnitPrice: 450000}},
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := db.WithContext(ctx).Model(&orders.Order{}).Where("id = ?", order.ID).Updates(map[string]any{"payment_status": "paid", "order_status": "processing"}).Error; err != nil {
		log.Fatal(err)
	}
	workflowSvc := workflows.NewService(workflows.NewRepository(db), usersRepo.New(db), workflows.NewDBDeps(db, nil), slog.Default())
	rider, err := workflowSvc.CreateRider(ctx, business.ID, workflows.CreateRiderInput{
		Name: "Tunde Bakare", Phone: "+2348133333333", Email: "tunde@example.com",
		PhotoURL: "https://i.pravatar.cc/240?img=12", VehicleType: "motorcycle", VehiclePlate: "LAG-482-QR", VehicleDescription: "Blue Honda motorcycle", FeeMinor: 50000,
	})
	if err != nil {
		log.Fatal(err)
	}
	deliverySvc := deliveries.NewService(deliveries.NewRepository(db))
	link, err := deliverySvc.CreateRiderAccessLink(ctx, business.ID, rider.ID, &user.ID)
	if err != nil {
		log.Fatal(err)
	}
	s := state{BusinessID: business.ID, UserID: user.ID, OrderID: order.ID, RiderID: rider.ID, RiderURL: "http://localhost:3000" + link.Path, Email: user.Email, Password: password}
	raw, _ := json.MarshalIndent(s, "", "  ")
	if err := os.WriteFile(stateFile, raw, 0o600); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("email=%s\npassword=%s\nbusiness-id=%s\norder-id=%s\nrider-url=%s\n", s.Email, s.Password, s.BusinessID, s.OrderID, s.RiderURL)
	fmt.Printf("order-url=http://localhost:3000/w/%s/orders/%s\n", s.BusinessID, s.OrderID)
}
