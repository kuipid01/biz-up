package billing

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	businessrepository "github.com/kuipid01/bizup/internal/modules/businesses/repository"
	businessservice "github.com/kuipid01/bizup/internal/modules/businesses/service"
	"github.com/kuipid01/bizup/internal/modules/staff"
	"github.com/kuipid01/bizup/internal/modules/wallets"
	"github.com/kuipid01/bizup/internal/platform/cache"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type countingStore struct {
	mu         sync.Mutex
	inner      cache.Store
	gets       int
	sets       int
	deletes    int
	setKeys    []string
	deleteKeys []string
	ttlByKey   map[string]time.Duration
}

func newCountingStore() *countingStore {
	return &countingStore{inner: cache.NewMemoryStore(), ttlByKey: map[string]time.Duration{}}
}

func (store *countingStore) Get(ctx context.Context, key string) ([]byte, bool, error) {
	store.mu.Lock()
	store.gets++
	store.mu.Unlock()
	return store.inner.Get(ctx, key)
}

func (store *countingStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	store.mu.Lock()
	store.sets++
	store.setKeys = append(store.setKeys, key)
	store.ttlByKey[key] = ttl
	store.mu.Unlock()
	return store.inner.Set(ctx, key, value, ttl)
}

func (store *countingStore) Delete(ctx context.Context, keys ...string) error {
	store.mu.Lock()
	store.deletes++
	store.deleteKeys = append(store.deleteKeys, keys...)
	store.mu.Unlock()
	return store.inner.Delete(ctx, keys...)
}

func (store *countingStore) wasDeleted(key string) bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, deleted := range store.deleteKeys {
		if deleted == key {
			return true
		}
	}
	return false
}

func (store *countingStore) totalDeletes() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.deletes
}

type failingStore struct{}

func (failingStore) Get(context.Context, string) ([]byte, bool, error) {
	return nil, false, errors.New("redis unavailable")
}

func (failingStore) Set(context.Context, string, []byte, time.Duration) error {
	return errors.New("redis unavailable")
}

func (failingStore) Delete(context.Context, ...string) error {
	return errors.New("redis unavailable")
}

type authorizationFixture struct {
	t           *testing.T
	db          *gorm.DB
	growth      SubscriptionPlan
	starter     SubscriptionPlan
	store       *countingStore
	client      *cache.Client
	billing     *Service
	businesses  *businessservice.Service
	staff       *staff.Service
	userIDs     []uuid.UUID
	businessIDs []uuid.UUID
}

func newAuthorizationFixture(t *testing.T) *authorizationFixture {
	t.Helper()
	db := testBillingDB(t)
	fixture := &authorizationFixture{t: t, db: db, store: newCountingStore()}
	for slug, target := range map[string]*SubscriptionPlan{"growth": &fixture.growth, "starter": &fixture.starter} {
		if err := db.Preload("Entitlements").Where("slug = ?", slug).First(target).Error; err != nil {
			t.Fatalf("load seeded plan %s: %v", slug, err)
		}
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	fixture.client = cache.NewClient(fixture.store, logger)
	fixture.billing = New(NewRepository(db), wallets.NewRepository(db), Config{Currency: "NGN"})
	fixture.billing.SetCache(fixture.client)
	fixture.businesses = businessservice.New(businessrepository.New(db))
	fixture.businesses.SetCache(fixture.client)
	fixture.staff = staff.New(staff.NewRepository(db), fixture.billing, nil, fixture.businesses, staff.Config{FrontendURL: "http://localhost:3000"})
	t.Cleanup(fixture.cleanup)
	return fixture
}

func (fixture *authorizationFixture) useCache(client *cache.Client) {
	fixture.client = client
	fixture.billing.SetCache(client)
	fixture.businesses.SetCache(client)
}

func (fixture *authorizationFixture) trackUser(id uuid.UUID) uuid.UUID {
	fixture.userIDs = append(fixture.userIDs, id)
	return id
}

func (fixture *authorizationFixture) addUser(label string) uuid.UUID {
	fixture.t.Helper()
	user := models.User{
		FirstName: label, LastName: "Test",
		Email: "auth-" + label + "-" + uuid.NewString() + "@example.test",
	}
	if err := fixture.db.Create(&user).Error; err != nil {
		fixture.t.Fatalf("create user: %v", err)
	}
	return fixture.trackUser(user.ID)
}

func (fixture *authorizationFixture) addBusiness(name string, ownerID uuid.UUID) uuid.UUID {
	fixture.t.Helper()
	business := models.Business{Name: name + " " + uuid.NewString()[:8], BusinessType: "retail", Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive}
	if err := fixture.db.Create(&business).Error; err != nil {
		fixture.t.Fatalf("create business: %v", err)
	}
	fixture.businessIDs = append(fixture.businessIDs, business.ID)
	fixture.addMember(business.ID, ownerID, models.BusinessRoleOwner, models.MembershipStatusActive)
	if err := fixture.db.Create(&wallets.Wallet{BusinessID: business.ID, Currency: "NGN", Version: 1}).Error; err != nil {
		fixture.t.Fatalf("create wallet: %v", err)
	}
	return business.ID
}

func (fixture *authorizationFixture) addMember(businessID, userID uuid.UUID, role models.BusinessRole, status models.MembershipStatus) uuid.UUID {
	fixture.t.Helper()
	joined := time.Now().UTC()
	member := models.BusinessMember{UserID: userID, BusinessID: businessID, Role: role, Status: status, JoinedAt: &joined}
	if err := fixture.db.Create(&member).Error; err != nil {
		fixture.t.Fatalf("create membership: %v", err)
	}
	return member.ID
}

func (fixture *authorizationFixture) subscribe(businessID, ownerID uuid.UUID, plan SubscriptionPlan, status string, periodEnd time.Time) *BusinessSubscription {
	fixture.t.Helper()
	nextBilling := periodEnd
	sub := &BusinessSubscription{
		ID: uuid.New(), UserID: &ownerID, BusinessID: businessID, PlanID: plan.ID,
		Status: status, BillingInterval: "month", PriceMinor: plan.PriceMinor, Currency: "NGN",
		CurrentPeriodStart: periodEnd.AddDate(0, -1, 0), CurrentPeriodEnd: periodEnd,
		NextBillingDate: &nextBilling, BasePriceMinor: plan.PriceMinor,
	}
	if err := fixture.db.Create(sub).Error; err != nil {
		fixture.t.Fatalf("create subscription: %v", err)
	}
	return sub
}

func (fixture *authorizationFixture) cleanup() {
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

func TestBusinessEntitlementsAndMembershipsAreCachedPerBusiness(t *testing.T) {
	ctx := context.Background()
	fixture := newAuthorizationFixture(t)
	owner := fixture.addUser("owner")
	staffUser := fixture.addUser("staff")
	outsider := fixture.addUser("outsider")

	businessActive := fixture.addBusiness("Active", owner)
	businessExpired := fixture.addBusiness("Expired", owner)
	staffOwnBusiness := fixture.addBusiness("Staff personal", staffUser)
	fixture.subscribe(businessActive, owner, fixture.growth, SubscriptionActive, time.Now().UTC().Add(30*24*time.Hour))
	fixture.subscribe(businessExpired, owner, fixture.growth, SubscriptionActive, time.Now().UTC().Add(-24*time.Hour))
	fixture.subscribe(staffOwnBusiness, staffUser, fixture.growth, SubscriptionActive, time.Now().UTC().Add(-24*time.Hour))
	memberID := fixture.addMember(businessActive, staffUser, models.BusinessRoleStaff, models.MembershipStatusActive)
	if memberID == uuid.Nil {
		t.Fatal("staff membership was not created")
	}
	fixture.addMember(businessExpired, staffUser, models.BusinessRoleStaff, models.MembershipStatusActive)

	activeEntitlements, err := fixture.billing.Entitlements(ctx, businessActive)
	if err != nil {
		t.Fatalf("active entitlements: %v", err)
	}
	if !activeEntitlements.Subscribed || activeEntitlements.PlanName != "Growth" || activeEntitlements.BusinessID != businessActive {
		t.Fatalf("active entitlements = %+v", activeEntitlements)
	}
	expiredEntitlements, err := fixture.billing.Entitlements(ctx, businessExpired)
	if err != nil {
		t.Fatalf("expired entitlements: %v", err)
	}
	if expiredEntitlements.Subscribed {
		t.Fatalf("expired entitlements = %+v, want subscribed false", expiredEntitlements)
	}
	staffOwnEntitlements, err := fixture.billing.Entitlements(ctx, staffOwnBusiness)
	if err != nil {
		t.Fatalf("staff own entitlements: %v", err)
	}
	if staffOwnEntitlements.Subscribed {
		t.Fatalf("staff personal business = %+v, want subscribed false", staffOwnEntitlements)
	}
	subscriptionKey := cache.SubscriptionKey(businessActive)
	if _, ok := fixture.store.ttlByKey[subscriptionKey]; !ok {
		t.Fatalf("subscription cache key %q was not written", subscriptionKey)
	}

	// Staff personal business is expired, but the active business they are
	// invited to still resolves their membership and its own entitlements.
	workspace, err := fixture.businesses.ResolveWorkspace(ctx, staffUser, businessActive)
	if err != nil || workspace == nil || workspace.Status != models.MembershipStatusActive || workspace.Role != models.BusinessRoleStaff {
		t.Fatalf("staff workspace in active business = %+v, %v", workspace, err)
	}
	if !workspace.Has("catalogue:read") {
		t.Fatalf("staff permissions = %v, want catalogue:read", workspace.Permissions)
	}
	membershipKey := cache.MembershipKey(businessActive, staffUser)
	if _, ok := fixture.store.ttlByKey[membershipKey]; !ok {
		t.Fatalf("membership cache key %q was not written", membershipKey)
	}
	if fixture.store.ttlByKey[membershipKey] > cache.MaxTTL {
		t.Fatalf("membership ttl = %v, want <= %v", fixture.store.ttlByKey[membershipKey], cache.MaxTTL)
	}

	// Cache hit: mutate the database directly and verify the cached snapshot is
	// still served until the key is invalidated.
	if err := fixture.db.Model(&BusinessSubscription{}).
		Where("business_id = ? AND status = ?", businessActive, SubscriptionActive).
		Update("current_period_end", time.Now().UTC().Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	cached, err := fixture.billing.Entitlements(ctx, businessActive)
	if err != nil || !cached.Subscribed {
		t.Fatalf("cached entitlements = %+v, %v, want cached subscribed=true", cached, err)
	}
	fixture.billing.invalidateSubscription(ctx, businessActive)
	if !fixture.store.wasDeleted(subscriptionKey) {
		t.Fatal("subscription invalidation did not delete the cache key")
	}
	fresh, err := fixture.billing.Entitlements(ctx, businessActive)
	if err != nil || fresh.Subscribed {
		t.Fatalf("entitlements after invalidation = %+v, %v, want subscribed=false from database", fresh, err)
	}

	if err := fixture.db.Model(&models.BusinessMember{}).Where("id = ?", memberID).Update("role", models.BusinessRoleSales).Error; err != nil {
		t.Fatal(err)
	}
	cachedWorkspace, err := fixture.businesses.ResolveWorkspace(ctx, staffUser, businessActive)
	if err != nil || cachedWorkspace == nil || cachedWorkspace.Role != models.BusinessRoleStaff {
		t.Fatalf("membership cache hit = %+v, %v, want cached staff role", cachedWorkspace, err)
	}
	blocks := fixture.store.totalDeletes()
	fixture.businesses.InvalidateMembership(ctx, businessActive, staffUser)
	if fixture.store.totalDeletes() <= blocks || !fixture.store.wasDeleted(membershipKey) {
		t.Fatal("membership invalidation did not delete the cache key")
	}
	freshWorkspace, err := fixture.businesses.ResolveWorkspace(ctx, staffUser, businessActive)
	if err != nil || freshWorkspace == nil || freshWorkspace.Role != models.BusinessRoleSales {
		t.Fatalf("membership after invalidation = %+v, %v, want sales role from database", freshWorkspace, err)
	}

	// A missing membership is never cached as a negative entry.
	setsBefore := fixture.store.sets
	if workspace, err := fixture.businesses.ResolveWorkspace(ctx, outsider, businessActive); err != nil || workspace != nil {
		t.Fatalf("outsider workspace = %+v, %v, want nil", workspace, err)
	}
	if workspace, err := fixture.businesses.ResolveWorkspace(ctx, outsider, businessActive); err != nil || workspace != nil {
		t.Fatalf("second outsider workspace = %+v, %v, want nil", workspace, err)
	}
	if fixture.store.sets != setsBefore {
		t.Fatalf("cache writes grew by %d for a missing membership", fixture.store.sets-setsBefore)
	}

	// A live subscription that ends soon is cached no longer than the period.
	shortBusiness := fixture.addBusiness("Short", owner)
	endsSoon := time.Now().UTC().Add(2 * time.Minute)
	fixture.subscribe(shortBusiness, owner, fixture.growth, SubscriptionActive, endsSoon)
	if _, err := fixture.billing.Entitlements(ctx, shortBusiness); err != nil {
		t.Fatal(err)
	}
	ttl := fixture.store.ttlByKey[cache.SubscriptionKey(shortBusiness)]
	if ttl <= 0 || ttl > 2*time.Minute {
		t.Fatalf("short subscription ttl = %v, want (0, 2m]", ttl)
	}
}

func TestCacheFailureFallsBackToDatabaseWithoutGrantingAccess(t *testing.T) {
	ctx := context.Background()
	fixture := newAuthorizationFixture(t)
	fixture.useCache(cache.NewClient(failingStore{}, slog.New(slog.NewTextHandler(io.Discard, nil))))
	owner := fixture.addUser("owner")
	staffUser := fixture.addUser("staff")
	outsider := fixture.addUser("outsider")
	businessActive := fixture.addBusiness("Active", owner)
	businessExpired := fixture.addBusiness("Expired", owner)
	fixture.subscribe(businessActive, owner, fixture.growth, SubscriptionActive, time.Now().UTC().Add(24*time.Hour))
	fixture.subscribe(businessExpired, owner, fixture.growth, SubscriptionActive, time.Now().UTC().Add(-time.Hour))
	memberID := fixture.addMember(businessActive, staffUser, models.BusinessRoleStaff, models.MembershipStatusActive)

	entitlements, err := fixture.billing.Entitlements(ctx, businessActive)
	if err != nil || !entitlements.Subscribed {
		t.Fatalf("entitlements with failing cache = %+v, %v", entitlements, err)
	}
	expired, err := fixture.billing.Entitlements(ctx, businessExpired)
	if err != nil || expired.Subscribed {
		t.Fatalf("expired entitlements with failing cache = %+v, %v", expired, err)
	}
	if workspace, err := fixture.businesses.ResolveWorkspace(ctx, staffUser, businessActive); err != nil || workspace == nil {
		t.Fatalf("member with failing cache = %+v, %v", workspace, err)
	}
	if workspace, err := fixture.businesses.ResolveWorkspace(ctx, outsider, businessActive); err != nil || workspace != nil {
		t.Fatalf("outsider with failing cache = %+v, %v, want nil", workspace, err)
	}
	if err := fixture.db.Model(&models.BusinessMember{}).Where("id = ?", memberID).Update("role", models.BusinessRoleManager).Error; err != nil {
		t.Fatal(err)
	}
	workspace, err := fixture.businesses.ResolveWorkspace(ctx, staffUser, businessActive)
	if err != nil || workspace == nil || workspace.Role != models.BusinessRoleManager {
		t.Fatalf("role after direct change with failing cache = %+v, %v, want manager", workspace, err)
	}
}

func TestRoleChangeRemovalAndInvitationInvalidateMembershipCache(t *testing.T) {
	ctx := context.Background()
	fixture := newAuthorizationFixture(t)
	owner := fixture.addUser("owner")
	staffUser := fixture.addUser("staff")
	businessID := fixture.addBusiness("Team", owner)
	fixture.subscribe(businessID, owner, fixture.growth, SubscriptionActive, time.Now().UTC().Add(24*time.Hour))
	memberID := fixture.addMember(businessID, staffUser, models.BusinessRoleStaff, models.MembershipStatusActive)
	key := cache.MembershipKey(businessID, staffUser)

	// Prime the membership cache.
	if workspace, err := fixture.businesses.ResolveWorkspace(ctx, staffUser, businessID); err != nil || workspace == nil || workspace.Role != models.BusinessRoleStaff {
		t.Fatalf("prime workspace = %+v, %v", workspace, err)
	}
	manager := string(models.BusinessRoleManager)
	if _, err := fixture.staff.UpdateMember(ctx, owner, businessID, memberID, staff.UpdateMemberInput{Role: &manager}); err != nil {
		t.Fatalf("update role: %v", err)
	}
	if !fixture.store.wasDeleted(key) {
		t.Fatal("role change did not invalidate the membership cache")
	}
	workspace, err := fixture.businesses.ResolveWorkspace(ctx, staffUser, businessID)
	if err != nil || workspace == nil || workspace.Role != models.BusinessRoleManager || !workspace.Has("business:settings") {
		t.Fatalf("workspace after role change = %+v, %v", workspace, err)
	}
	var storedMember models.BusinessMember
	if err := fixture.db.Where("id = ?", memberID).First(&storedMember).Error; err != nil {
		t.Fatal(err)
	}
	if storedMember.Role != models.BusinessRoleManager {
		t.Fatalf("database role = %s, want manager", storedMember.Role)
	}

	// Permission change: revoke a manager permission and confirm the cached
	// permissions are replaced immediately.
	revoke := []string{"!business:settings"}
	if _, err := fixture.staff.UpdateMember(ctx, owner, businessID, memberID, staff.UpdateMemberInput{Permissions: &revoke}); err != nil {
		t.Fatalf("update permissions: %v", err)
	}
	workspace, err = fixture.businesses.ResolveWorkspace(ctx, staffUser, businessID)
	if err != nil || workspace == nil {
		t.Fatalf("workspace after permission change: %+v, %v", workspace, err)
	}
	if workspace.Has("business:settings") {
		t.Fatalf("permissions = %v, want business:settings revoked", workspace.Permissions)
	}
	if err := fixture.db.Where("id = ?", memberID).First(&storedMember).Error; err != nil {
		t.Fatal(err)
	}
	if string(storedMember.Permissions) != `["!business:settings"]` {
		t.Fatalf("stored permissions = %s", storedMember.Permissions)
	}

	// Removal: the cached active membership must not survive.
	if err := fixture.staff.RemoveMember(ctx, owner, businessID, memberID); err != nil {
		t.Fatalf("remove member: %v", err)
	}
	workspace, err = fixture.businesses.ResolveWorkspace(ctx, staffUser, businessID)
	if err != nil || workspace == nil || workspace.Status != models.MembershipStatusRemoved {
		t.Fatalf("workspace after removal = %+v, %v", workspace, err)
	}
	if allowed, err := fixture.businesses.CanAccess(ctx, staffUser, businessID); err != nil || allowed {
		t.Fatalf("CanAccess after removal = %v, %v, want false", allowed, err)
	}

	// Invitation acceptance invalidates a cached invited membership.
	email := "invited-" + uuid.NewString() + "@example.test"
	invitationView, err := fixture.staff.Invite(ctx, owner, businessID, staff.CreateInvitationInput{
		Email: email, FirstName: "Invited", LastName: "Person", Role: string(models.BusinessRoleSales),
	})
	if err != nil {
		t.Fatalf("invite: %v", err)
	}
	var stub models.User
	if err := fixture.db.Where("email = ?", email).First(&stub).Error; err != nil {
		t.Fatal(err)
	}
	fixture.trackUser(stub.ID)
	if workspace, err := fixture.businesses.ResolveWorkspace(ctx, stub.ID, businessID); err != nil || workspace == nil || workspace.Status != models.MembershipStatusInvited {
		t.Fatalf("invited workspace = %+v, %v", workspace, err)
	}
	if _, err := fixture.staff.AcceptInvitationByID(ctx, stub.ID, invitationView.ID); err != nil {
		t.Fatalf("accept invitation: %v", err)
	}
	workspace, err = fixture.businesses.ResolveWorkspace(ctx, stub.ID, businessID)
	if err != nil || workspace == nil || workspace.Status != models.MembershipStatusActive || workspace.Role != models.BusinessRoleSales {
		t.Fatalf("accepted workspace = %+v, %v", workspace, err)
	}
	if !fixture.store.wasDeleted(cache.MembershipKey(businessID, stub.ID)) {
		t.Fatal("invitation acceptance did not invalidate the membership cache")
	}
}

func TestSubscriptionLifecycleInvalidatesEntitlementCache(t *testing.T) {
	ctx := context.Background()
	fixture := newAuthorizationFixture(t)
	owner := fixture.addUser("owner")

	// Renewal: a lapsed business renews from its wallet and becomes subscribed
	// again immediately after the cached lapsed snapshot is invalidated.
	renewBusiness := fixture.addBusiness("Renewal", owner)
	if err := fixture.db.Model(&wallets.Wallet{}).Where("business_id = ?", renewBusiness).Update("balance_minor", 1_000_000).Error; err != nil {
		t.Fatal(err)
	}
	ended := time.Now().UTC().Add(-time.Hour)
	fixture.subscribe(renewBusiness, owner, fixture.growth, SubscriptionActive, ended)
	beforeRenewal, err := fixture.billing.Entitlements(ctx, renewBusiness)
	if err != nil || beforeRenewal.Subscribed {
		t.Fatalf("before renewal = %+v, %v, want subscribed false", beforeRenewal, err)
	}
	if _, failed := fixture.billing.RunRenewalPass(ctx, 1000); failed != 0 {
		t.Fatalf("renewal pass failed=%d, want 0", failed)
	}
	var renewed BusinessSubscription
	if err := fixture.db.Where("business_id = ?", renewBusiness).Order("created_at DESC").First(&renewed).Error; err != nil {
		t.Fatal(err)
	}
	if renewed.Status != SubscriptionActive || !renewed.CurrentPeriodEnd.After(time.Now().UTC()) {
		t.Fatalf("renewed subscription = %+v", renewed)
	}
	afterRenewal, err := fixture.billing.Entitlements(ctx, renewBusiness)
	if err != nil || !afterRenewal.Subscribed {
		t.Fatalf("after renewal = %+v, %v, want subscribed true", afterRenewal, err)
	}
	if !fixture.store.wasDeleted(cache.SubscriptionKey(renewBusiness)) {
		t.Fatal("renewal did not invalidate the subscription cache")
	}
	var wallet wallets.Wallet
	if err := fixture.db.Where("business_id = ?", renewBusiness).First(&wallet).Error; err != nil {
		t.Fatal(err)
	}
	if wallet.BalanceMinor != 1_000_000-fixture.growth.PriceMinor {
		t.Fatalf("wallet after renewal = %d, want %d", wallet.BalanceMinor, 1_000_000-fixture.growth.PriceMinor)
	}

	// Expiration: an active business that reaches its period end is marked
	// expired and its cached entitlements are cleared.
	expireBusiness := fixture.addBusiness("Expire", owner)
	fixture.subscribe(expireBusiness, owner, fixture.growth, SubscriptionActive, time.Now().UTC().Add(10*time.Minute))
	if current, err := fixture.billing.Entitlements(ctx, expireBusiness); err != nil || !current.Subscribed {
		t.Fatalf("before expiry = %+v, %v", current, err)
	}
	if err := fixture.db.Model(&BusinessSubscription{}).
		Where("business_id = ? AND status = ?", expireBusiness, SubscriptionActive).
		Updates(map[string]any{"current_period_end": time.Now().UTC().Add(-time.Minute), "next_billing_date": nil}).Error; err != nil {
		t.Fatal(err)
	}
	if stillCached, err := fixture.billing.Entitlements(ctx, expireBusiness); err != nil || !stillCached.Subscribed {
		t.Fatalf("expired cache snapshot = %+v, %v, want cached subscribed true", stillCached, err)
	}
	if _, err := fixture.billing.ExpireSubscriptions(ctx, 1000); err != nil {
		t.Fatalf("expire subscriptions: %v", err)
	}
	var expiredRow BusinessSubscription
	if err := fixture.db.Where("business_id = ?", expireBusiness).Order("created_at DESC").First(&expiredRow).Error; err != nil {
		t.Fatal(err)
	}
	if expiredRow.Status != SubscriptionExpired {
		t.Fatalf("database status = %s, want expired", expiredRow.Status)
	}
	if afterExpire, err := fixture.billing.Entitlements(ctx, expireBusiness); err != nil || afterExpire.Subscribed {
		t.Fatalf("after expiry = %+v, %v, want subscribed false", afterExpire, err)
	}

	// Cancellation: cached status changes immediately, even while paid access
	// continues to the end of the current period.
	cancelBusiness := fixture.addBusiness("Cancel", owner)
	fixture.subscribe(cancelBusiness, owner, fixture.growth, SubscriptionActive, time.Now().UTC().Add(24*time.Hour))
	if current, err := fixture.billing.Entitlements(ctx, cancelBusiness); err != nil || !current.Subscribed || current.Status != SubscriptionActive {
		t.Fatalf("before cancel = %+v, %v", current, err)
	}
	updated, err := fixture.billing.CancelSubscription(ctx, owner, cancelBusiness, "test")
	if err != nil || updated.Status != SubscriptionCancelled || updated.CancelledAt == nil {
		t.Fatalf("cancel subscription = %+v, %v", updated, err)
	}
	afterCancel, err := fixture.billing.Entitlements(ctx, cancelBusiness)
	if err != nil || afterCancel.Status != SubscriptionCancelled || !afterCancel.Subscribed {
		t.Fatalf("after cancel = %+v, %v, want cancelled but still live until period end", afterCancel, err)
	}

	// Plan change: the new plan replaces the cached plan immediately.
	changeBusiness := fixture.addBusiness("Change", owner)
	if err := fixture.db.Model(&wallets.Wallet{}).Where("business_id = ?", changeBusiness).Update("balance_minor", 1_000_000).Error; err != nil {
		t.Fatal(err)
	}
	fixture.subscribe(changeBusiness, owner, fixture.growth, SubscriptionActive, time.Now().UTC().Add(24*time.Hour))
	if _, err := fixture.billing.Entitlements(ctx, changeBusiness); err != nil {
		t.Fatal(err)
	}
	changed, err := fixture.billing.ChangePlan(ctx, owner, changeBusiness, ChangePlanInput{PlanID: fixture.starter.ID, IdempotencyKey: "change-" + uuid.NewString()})
	if err != nil {
		t.Fatalf("change plan: %v", err)
	}
	if changed.PlanID != fixture.starter.ID {
		t.Fatalf("changed plan = %s, want starter %s", changed.PlanID, fixture.starter.ID)
	}
	afterChange, err := fixture.billing.Entitlements(ctx, changeBusiness)
	if err != nil || afterChange.PlanName != "Starter" || !afterChange.Subscribed {
		t.Fatalf("after plan change = %+v, %v, want Starter", afterChange, err)
	}
	var oldSub BusinessSubscription
	if err := fixture.db.Where("business_id = ? AND plan_id = ?", changeBusiness, fixture.growth.ID).First(&oldSub).Error; err != nil {
		t.Fatal(err)
	}
	if oldSub.Status != SubscriptionCancelled {
		t.Fatalf("old plan status = %s, want cancelled", oldSub.Status)
	}

	// Trial start: a business without a cached plan becomes subscribed.
	trialBusiness := fixture.addBusiness("Trial", owner)
	if before, err := fixture.billing.Entitlements(ctx, trialBusiness); err != nil || before.Subscribed {
		t.Fatalf("trial business before = %+v, %v", before, err)
	}
	if _, err := fixture.billing.StartTrial(ctx, owner, trialBusiness, fixture.growth.ID); err != nil {
		t.Fatalf("start trial: %v", err)
	}
	afterTrial, err := fixture.billing.Entitlements(ctx, trialBusiness)
	if err != nil || !afterTrial.Subscribed || afterTrial.Status != SubscriptionTrialing {
		t.Fatalf("after trial = %+v, %v, want trialing subscribed", afterTrial, err)
	}
}

func TestStaffSeatsAndAllowanceArePerBusiness(t *testing.T) {
	ctx := context.Background()
	fixture := newAuthorizationFixture(t)
	owner := fixture.addUser("owner")
	staffUser := fixture.addUser("staff")
	otherStaff := fixture.addUser("other")
	businessGrowth := fixture.addBusiness("Growth team", owner)
	businessStarter := fixture.addBusiness("Starter team", owner)
	fixture.subscribe(businessGrowth, owner, fixture.growth, SubscriptionActive, time.Now().UTC().Add(24*time.Hour))
	fixture.subscribe(businessStarter, owner, fixture.starter, SubscriptionActive, time.Now().UTC().Add(24*time.Hour))
	fixture.addMember(businessGrowth, staffUser, models.BusinessRoleStaff, models.MembershipStatusActive)
	fixture.addMember(businessGrowth, otherStaff, models.BusinessRoleStaff, models.MembershipStatusActive)
	fixture.addMember(businessStarter, staffUser, models.BusinessRoleStaff, models.MembershipStatusActive)

	growthSeats, err := fixture.staff.SeatUsage(ctx, businessGrowth)
	if err != nil {
		t.Fatal(err)
	}
	if growthSeats.Used != 2 || growthSeats.Limit != 10 || growthSeats.PlanName != "Growth" || !growthSeats.Subscribed {
		t.Fatalf("growth seats = %+v, want used 2 limit 10 Growth subscribed", growthSeats)
	}
	starterSeats, err := fixture.staff.SeatUsage(ctx, businessStarter)
	if err != nil {
		t.Fatal(err)
	}
	if starterSeats.Used != 1 || starterSeats.Limit != 2 || starterSeats.PlanName != "Starter" || !starterSeats.Subscribed {
		t.Fatalf("starter seats = %+v, want used 1 limit 2 Starter subscribed", starterSeats)
	}

	// An expired business keeps its staff listing and invitation acceptance
	// available, while creating a new invitation requires a live plan.
	if err := fixture.db.Model(&BusinessSubscription{}).
		Where("business_id = ? AND status = ?", businessGrowth, SubscriptionActive).
		Update("current_period_end", time.Now().UTC().Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	fixture.billing.invalidateSubscription(ctx, businessGrowth)
	team, err := fixture.staff.ListTeam(ctx, businessGrowth, "")
	if err != nil || len(team.Members) == 0 {
		t.Fatalf("expired team listing = %+v, %v", team, err)
	}
	if seats, err := fixture.staff.SeatUsage(ctx, businessGrowth); err != nil || seats.Subscribed {
		t.Fatalf("expired seats = %+v, %v, want subscribed false", seats, err)
	}
	email := "expired-invite-" + uuid.NewString() + "@example.test"
	_, err = fixture.staff.Invite(ctx, owner, businessGrowth, staff.CreateInvitationInput{
		Email: email, FirstName: "New", LastName: "Person", Role: string(models.BusinessRoleSales),
	})
	if err == nil {
		t.Fatal("expired business invited a new staff member without a live plan")
	}
	if code := apperrors.ErrorCode(err); code != "staff_plan_required" {
		t.Fatalf("invite error = %v (code %q), want staff_plan_required", err, code)
	}
	// The starter business is still affected only by its own active plan.
	if _, err := fixture.staff.Invite(ctx, owner, businessStarter, staff.CreateInvitationInput{
		Email: "starter-invite-" + uuid.NewString() + "@example.test", FirstName: "New", LastName: "Person", Role: string(models.BusinessRoleSales),
	}); err != nil {
		t.Fatalf("active starter business invite failed: %v", err)
	}
	var invited models.User
	if err := fixture.db.Where("email LIKE ?", "starter-invite-%").Order("created_at DESC").First(&invited).Error; err == nil {
		fixture.trackUser(invited.ID)
	}
}
