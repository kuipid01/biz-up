package routes

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/config"
	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/database/models"
	platformauth "github.com/kuipid01/bizup/internal/platform/auth"
	"github.com/kuipid01/bizup/internal/server/middleware"
)

type apiTestFixture struct {
	t           *testing.T
	app         *fiber.App
	db          *gorm.DB
	cfg         *config.Config
	planID      uuid.UUID
	userIDs     []uuid.UUID
	businessIDs []uuid.UUID
	sessionIDs  []uuid.UUID
}

func envOrTest(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func newAuthorizationAPIFixture(t *testing.T) *apiTestFixture {
	t.Helper()
	port, _ := strconv.Atoi(envOrTest("DB_PORT", "5432"))
	dsn := fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable",
		envOrTest("DB_USER", "postgres"), os.Getenv("DB_PASSWORD"), envOrTest("DB_HOST", "localhost"), port, envOrTest("DB_NAME", "bizup"))
	db, err := database.Connect(dsn)
	if err != nil {
		t.Skipf("postgres unavailable, skipping authorization API test: %v", err)
	}
	var planIDText string
	if err := db.Table("subscription_plans").Select("id").Where("slug = ?", "growth").Scan(&planIDText).Error; err != nil {
		t.Fatalf("load seeded growth plan: %v", err)
	}
	planID, err := uuid.Parse(planIDText)
	if err != nil {
		t.Fatalf("parse seeded growth plan id: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{
		AppName:                 "test",
		Environment:             "test",
		Port:                    8080,
		JWTSecret:               strings.Repeat("s", 32),
		CredentialEncryptionKey: strings.Repeat("k", 32),
		CORSAllowedOrigins:      []string{"http://localhost:3000"},
		MediaProvider:           "none",
		MailProvider:            "demo",
		PublicWebURL:            "http://localhost:3000",
		PublicAPIBaseURL:        "http://localhost:8080",
		ImportStorageDir:        t.TempDir(),
		WorkflowWorkers:         1,
		WalletMinFundingMinor:   100000,
		WalletIntentTTL:         time.Hour,
		WalletJanitorInterval:   time.Hour,
		RedisURL:                os.Getenv("REDIS_TEST_URL"),
	}
	app := fiber.New(fiber.Config{ErrorHandler: middleware.ErrorHandler(logger)})
	if err := Register(app, db, cfg, logger); err != nil {
		t.Fatalf("register routes: %v", err)
	}
	fixture := &apiTestFixture{t: t, app: app, db: db, cfg: cfg, planID: planID}
	t.Cleanup(fixture.cleanup)
	return fixture
}

func (fixture *apiTestFixture) cleanup() {
	for _, sessionID := range fixture.sessionIDs {
		fixture.db.Exec("DELETE FROM auth_sessions WHERE id = ?", sessionID)
	}
	for _, businessID := range fixture.businessIDs {
		for _, table := range []string{
			"billing_audit_logs", "business_invitations", "business_subscriptions",
			"business_members", "business_wallets", "audit_events",
		} {
			fixture.db.Exec("DELETE FROM "+table+" WHERE business_id = ?", businessID)
		}
		fixture.db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
	}
	for _, userID := range fixture.userIDs {
		fixture.db.Exec("DELETE FROM business_members WHERE user_id = ?", userID)
		fixture.db.Exec("DELETE FROM billing_audit_logs WHERE actor_user_id = ?", userID)
		fixture.db.Exec("DELETE FROM audit_events WHERE actor_user_id = ? OR target_user_id = ?", userID, userID)
		fixture.db.Exec("DELETE FROM users WHERE id = ?", userID)
	}
}

func (fixture *apiTestFixture) addUser(label string) uuid.UUID {
	fixture.t.Helper()
	user := models.User{FirstName: label, LastName: "API", Email: "api-auth-" + label + "-" + uuid.NewString() + "@example.test"}
	if err := fixture.db.Create(&user).Error; err != nil {
		fixture.t.Fatalf("create user: %v", err)
	}
	fixture.userIDs = append(fixture.userIDs, user.ID)
	return user.ID
}

func (fixture *apiTestFixture) addBusiness(name string, ownerID uuid.UUID) uuid.UUID {
	fixture.t.Helper()
	business := models.Business{Name: name + " " + uuid.NewString()[:8], BusinessType: "retail", Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive}
	if err := fixture.db.Create(&business).Error; err != nil {
		fixture.t.Fatalf("create business: %v", err)
	}
	fixture.businessIDs = append(fixture.businessIDs, business.ID)
	fixture.addMember(business.ID, ownerID, models.BusinessRoleOwner, models.MembershipStatusActive)
	return business.ID
}

func (fixture *apiTestFixture) addMember(businessID, userID uuid.UUID, role models.BusinessRole, status models.MembershipStatus) uuid.UUID {
	fixture.t.Helper()
	joined := time.Now().UTC()
	member := models.BusinessMember{UserID: userID, BusinessID: businessID, Role: role, Status: status, JoinedAt: &joined}
	if err := fixture.db.Create(&member).Error; err != nil {
		fixture.t.Fatalf("create membership: %v", err)
	}
	return member.ID
}

func (fixture *apiTestFixture) subscribe(businessID, ownerID uuid.UUID, status string, periodEnd time.Time) {
	fixture.t.Helper()
	nextBilling := periodEnd
	row := map[string]any{
		"id": uuid.New(), "user_id": ownerID, "business_id": businessID, "plan_id": fixture.planID,
		"status": status, "billing_interval": "month", "price_minor": 0, "currency": "NGN",
		"country_code": "NG", "base_price_minor": 0,
		"current_period_start": periodEnd.AddDate(0, -1, 0), "current_period_end": periodEnd, "next_billing_date": nextBilling,
	}
	if err := fixture.db.Table("business_subscriptions").Create(row).Error; err != nil {
		fixture.t.Fatalf("create subscription: %v", err)
	}
}

func (fixture *apiTestFixture) token(userID uuid.UUID) string {
	fixture.t.Helper()
	sessionID := uuid.New()
	hash := strings.ReplaceAll(uuid.NewString(), "-", "") + strings.ReplaceAll(uuid.NewString(), "-", "")
	session := models.AuthSession{ID: sessionID, UserID: userID, RefreshTokenHash: hash, ExpiresAt: time.Now().UTC().Add(time.Hour)}
	if err := fixture.db.Create(&session).Error; err != nil {
		fixture.t.Fatalf("create session: %v", err)
	}
	fixture.sessionIDs = append(fixture.sessionIDs, sessionID)
	tokens, err := platformauth.NewTokens([]byte(fixture.cfg.JWTSecret))
	if err != nil {
		fixture.t.Fatal(err)
	}
	access, err := tokens.IssueAccess(userID, sessionID)
	if err != nil {
		fixture.t.Fatal(err)
	}
	return access
}

func (fixture *apiTestFixture) request(method, path, token string, body any) (int, map[string]any) {
	fixture.t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			fixture.t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, path, reader)
	if err != nil {
		fixture.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := fixture.app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		fixture.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	payload := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &payload)
	}
	return resp.StatusCode, payload
}

func errorCode(payload map[string]any) string {
	if raw, ok := payload["error"].(map[string]any); ok {
		if code, ok := raw["code"].(string); ok {
			return code
		}
	}
	return ""
}

func object(payload map[string]any, key string) map[string]any {
	if raw, ok := payload[key].(map[string]any); ok {
		return raw
	}
	return nil
}

func TestBusinessScopedAuthorizationAPI(t *testing.T) {
	fixture := newAuthorizationAPIFixture(t)
	owner := fixture.addUser("owner")
	staffUser := fixture.addUser("staff")
	outsider := fixture.addUser("outsider")

	businessActive := fixture.addBusiness("Active", owner)
	businessExpired := fixture.addBusiness("Expired", owner)
	staffOwnBusiness := fixture.addBusiness("Staff personal", staffUser)
	fixture.subscribe(businessActive, owner, "active", time.Now().UTC().Add(30*24*time.Hour))
	fixture.subscribe(businessExpired, owner, "active", time.Now().UTC().Add(-24*time.Hour))
	fixture.subscribe(staffOwnBusiness, staffUser, "active", time.Now().UTC().Add(-24*time.Hour))
	staffMemberID := fixture.addMember(businessActive, staffUser, models.BusinessRoleStaff, models.MembershipStatusActive)
	fixture.addMember(businessExpired, staffUser, models.BusinessRoleStaff, models.MembershipStatusActive)

	ownerToken := fixture.token(owner)
	staffToken := fixture.token(staffUser)
	outsiderToken := fixture.token(outsider)

	contextPath := func(businessID uuid.UUID) string {
		return "/api/v1/businesses/" + businessID.String() + "/context"
	}
	productsPath := func(businessID uuid.UUID) string {
		return "/api/v1/businesses/" + businessID.String() + "/products?limit=1"
	}

	t.Run("owner with active subscription", func(t *testing.T) {
		status, payload := fixture.request(http.MethodGet, contextPath(businessActive), ownerToken, nil)
		if status != http.StatusOK {
			t.Fatalf("context status = %d body=%v", status, payload)
		}
		membership := object(payload, "membership")
		subscription := object(payload, "subscription")
		if membership["role"] != "owner" || subscription["subscribed"] != true || subscription["plan_name"] != "Growth" {
			t.Fatalf("context = %v", payload)
		}
		if status, payload := fixture.request(http.MethodGet, productsPath(businessActive), ownerToken, nil); status != http.StatusOK {
			t.Fatalf("active products status = %d body=%v", status, payload)
		}
	})

	t.Run("owner with expired subscription keeps management access", func(t *testing.T) {
		status, payload := fixture.request(http.MethodGet, contextPath(businessExpired), ownerToken, nil)
		if status != http.StatusOK {
			t.Fatalf("expired context status = %d body=%v", status, payload)
		}
		subscription := object(payload, "subscription")
		if subscription["subscribed"] != false {
			t.Fatalf("expired subscription = %v, want subscribed false", subscription)
		}
		if status, payload := fixture.request(http.MethodGet, "/api/v1/businesses/"+businessExpired.String()+"/staff", ownerToken, nil); status != http.StatusOK {
			t.Fatalf("expired staff list status = %d body=%v", status, payload)
		}
		if status, payload := fixture.request(http.MethodGet, "/api/v1/businesses/"+businessExpired.String()+"/billing/subscription", ownerToken, nil); status != http.StatusOK {
			t.Fatalf("expired billing status = %d body=%v", status, payload)
		}
		if status, payload := fixture.request(http.MethodPatch, "/api/v1/businesses/"+businessExpired.String(), ownerToken, map[string]any{"name": "Renamed expired"}); status != http.StatusOK {
			t.Fatalf("expired business settings status = %d body=%v", status, payload)
		}
		status, payload = fixture.request(http.MethodGet, productsPath(businessExpired), ownerToken, nil)
		if status != http.StatusForbidden || errorCode(payload) != "subscription_required" {
			t.Fatalf("expired products status = %d code=%q body=%v", status, errorCode(payload), payload)
		}
		if status, payload := fixture.request(http.MethodGet, "/api/v1/me/context", ownerToken, nil); status != http.StatusOK {
			t.Fatalf("session after expired business call = %d body=%v", status, payload)
		}
	})

	t.Run("staff with expired personal business accesses active business", func(t *testing.T) {
		status, payload := fixture.request(http.MethodGet, contextPath(businessActive), staffToken, nil)
		if status != http.StatusOK {
			t.Fatalf("staff active context status = %d body=%v", status, payload)
		}
		membership := object(payload, "membership")
		subscription := object(payload, "subscription")
		if membership["role"] != "staff" || subscription["subscribed"] != true || payload["business"].(map[string]any)["id"] != businessActive.String() {
			t.Fatalf("staff active context = %v", payload)
		}
		if status, payload := fixture.request(http.MethodGet, productsPath(businessActive), staffToken, nil); status != http.StatusOK {
			t.Fatalf("staff active products status = %d body=%v", status, payload)
		}
		// The staff member's own business is still expired, even while the
		// business where they are staff is active.
		status, payload = fixture.request(http.MethodGet, contextPath(staffOwnBusiness), staffToken, nil)
		if status != http.StatusOK {
			t.Fatalf("staff personal context status = %d body=%v", status, payload)
		}
		if object(payload, "subscription")["subscribed"] != false {
			t.Fatalf("staff personal business subscription = %v, want false", payload["subscription"])
		}
		status, payload = fixture.request(http.MethodGet, productsPath(staffOwnBusiness), staffToken, nil)
		if status != http.StatusForbidden || errorCode(payload) != "subscription_required" {
			t.Fatalf("staff personal products status = %d code=%q body=%v", status, errorCode(payload), payload)
		}
	})

	t.Run("staff accessing expired business is limited by subscription not by auth", func(t *testing.T) {
		status, payload := fixture.request(http.MethodGet, contextPath(businessExpired), staffToken, nil)
		if status != http.StatusOK {
			t.Fatalf("staff expired context status = %d body=%v", status, payload)
		}
		if object(payload, "subscription")["subscribed"] != false {
			t.Fatalf("staff expired subscription = %v, want false", payload["subscription"])
		}
		status, payload = fixture.request(http.MethodGet, productsPath(businessExpired), staffToken, nil)
		if status != http.StatusForbidden || errorCode(payload) != "subscription_required" {
			t.Fatalf("staff expired products status = %d code=%q body=%v", status, errorCode(payload), payload)
		}
		// Staff management stays reachable; the permission check still applies.
		status, payload = fixture.request(http.MethodGet, "/api/v1/businesses/"+businessExpired.String()+"/staff", staffToken, nil)
		if status != http.StatusForbidden || errorCode(payload) != "permission_denied" {
			t.Fatalf("staff on expired staff list status = %d code=%q body=%v", status, errorCode(payload), payload)
		}
	})

	t.Run("multiple businesses resolve separate subscriptions", func(t *testing.T) {
		_, activePayload := fixture.request(http.MethodGet, contextPath(businessActive), ownerToken, nil)
		_, expiredPayload := fixture.request(http.MethodGet, contextPath(businessExpired), ownerToken, nil)
		if object(activePayload, "subscription")["subscribed"] != true || object(expiredPayload, "subscription")["subscribed"] != false {
			t.Fatalf("business subscriptions leaked across businesses: active=%v expired=%v", activePayload["subscription"], expiredPayload["subscription"])
		}
		if object(activePayload, "subscription")["business_id"] != businessActive.String() || object(expiredPayload, "subscription")["business_id"] != businessExpired.String() {
			t.Fatalf("subscription business ids mismatch: active=%v expired=%v", activePayload["subscription"], expiredPayload["subscription"])
		}
	})

	t.Run("unauthorized business switching is rejected", func(t *testing.T) {
		status, payload := fixture.request(http.MethodGet, contextPath(businessActive), outsiderToken, nil)
		if status != http.StatusNotFound || errorCode(payload) != "workspace_not_found" {
			t.Fatalf("outsider context status = %d code=%q body=%v", status, errorCode(payload), payload)
		}
		status, payload = fixture.request(http.MethodGet, productsPath(businessActive), outsiderToken, nil)
		if status != http.StatusNotFound || errorCode(payload) != "workspace_not_found" {
			t.Fatalf("outsider products status = %d code=%q body=%v", status, errorCode(payload), payload)
		}
		status, payload = fixture.request(http.MethodGet, "/api/v1/businesses/"+businessActive.String()+"/orders", outsiderToken, nil)
		if status != http.StatusNotFound || errorCode(payload) != "workspace_not_found" {
			t.Fatalf("outsider orders status = %d code=%q body=%v", status, errorCode(payload), payload)
		}
	})

	t.Run("staff role and permission changes invalidate access immediately", func(t *testing.T) {
		// Prime the membership cache through the real request path.
		if status, payload := fixture.request(http.MethodGet, "/api/v1/businesses/"+businessActive.String()+"/staff", staffToken, nil); status != http.StatusForbidden || errorCode(payload) != "permission_denied" {
			t.Fatalf("staff list before promotion status = %d code=%q body=%v", status, errorCode(payload), payload)
		}
		status, payload := fixture.request(http.MethodPatch, "/api/v1/businesses/"+businessActive.String()+"/staff/"+staffMemberID.String(), ownerToken, map[string]any{"role": "manager"})
		if status != http.StatusOK {
			t.Fatalf("promote staff status = %d body=%v", status, payload)
		}
		_, payload = fixture.request(http.MethodGet, contextPath(businessActive), staffToken, nil)
		membership := object(payload, "membership")
		if membership["role"] != "manager" {
			t.Fatalf("role after change = %v, want manager", membership["role"])
		}
		status, payload = fixture.request(http.MethodGet, "/api/v1/businesses/"+businessActive.String()+"/staff", staffToken, nil)
		if status != http.StatusOK {
			t.Fatalf("staff list after promotion status = %d body=%v", status, payload)
		}
		if status, payload := fixture.request(http.MethodPatch, "/api/v1/businesses/"+businessActive.String()+"/staff/"+staffMemberID.String(), ownerToken, map[string]any{"permissions": []string{"!business:settings"}}); status != http.StatusOK {
			t.Fatalf("revoke permission status = %d body=%v", status, payload)
		}
		_, payload = fixture.request(http.MethodGet, contextPath(businessActive), staffToken, nil)
		permissions, _ := object(payload, "membership")["permissions"].([]any)
		for _, value := range permissions {
			if value == "business:settings" {
				t.Fatalf("revoked permission still present: %v", permissions)
			}
		}
		var stored models.BusinessMember
		if err := fixture.db.Where("id = ?", staffMemberID).First(&stored).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Role != models.BusinessRoleManager {
			t.Fatalf("database role = %s, want manager", stored.Role)
		}
	})

	t.Run("staff removal invalidates cached access", func(t *testing.T) {
		if status, payload := fixture.request(http.MethodGet, productsPath(businessActive), staffToken, nil); status != http.StatusOK {
			t.Fatalf("staff access before removal status = %d body=%v", status, payload)
		}
		status, payload := fixture.request(http.MethodDelete, "/api/v1/businesses/"+businessActive.String()+"/staff/"+staffMemberID.String(), ownerToken, nil)
		if status != http.StatusNoContent {
			t.Fatalf("remove staff status = %d body=%v", status, payload)
		}
		var stored models.BusinessMember
		if err := fixture.db.Where("id = ?", staffMemberID).First(&stored).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != models.MembershipStatusRemoved {
			t.Fatalf("database status = %s, want removed", stored.Status)
		}
		status, payload = fixture.request(http.MethodGet, contextPath(businessActive), staffToken, nil)
		if status != http.StatusForbidden || errorCode(payload) != "membership_inactive" {
			t.Fatalf("removed staff context status = %d code=%q body=%v", status, errorCode(payload), payload)
		}
		status, payload = fixture.request(http.MethodGet, productsPath(businessActive), staffToken, nil)
		if status != http.StatusForbidden || errorCode(payload) != "membership_inactive" {
			t.Fatalf("removed staff products status = %d code=%q body=%v", status, errorCode(payload), payload)
		}
	})
}
