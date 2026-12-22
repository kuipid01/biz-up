package analytics

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
)

func seedAIStreamTest(t *testing.T, db *gorm.DB) (bizA, bizB, userA, userB uuid.UUID) {
	t.Helper()
	bizA, bizB = uuid.New(), uuid.New()
	userA, userB = uuid.New(), uuid.New()
	for _, business := range []struct {
		id   uuid.UUID
		name string
	}{
		{bizA, "Tenant A"},
		{bizB, "Tenant B"},
	} {
		if err := db.Create(&models.Business{
			ID: business.id, Name: business.name, BusinessType: "retail",
			Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive,
		}).Error; err != nil {
			t.Fatalf("create business: %v", err)
		}
	}
	for _, user := range []struct {
		id    uuid.UUID
		email string
	}{
		{userA, "a-" + userA.String() + "@example.com"},
		{userB, "b-" + userB.String() + "@example.com"},
	} {
		if err := db.Exec(
			"INSERT INTO users (id, first_name, last_name, email) VALUES (?, 'Test', 'User', ?)",
			user.id, user.email,
		).Error; err != nil {
			t.Fatalf("create user: %v", err)
		}
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM analytics_ai_queries WHERE business_id IN ?", []uuid.UUID{bizA, bizB})
		db.Exec("DELETE FROM businesses WHERE id IN ?", []uuid.UUID{bizA, bizB})
		db.Exec("DELETE FROM users WHERE id IN ?", []uuid.UUID{userA, userB})
	})
	return
}

func beginPendingAIQuery(t *testing.T, service *Service, biz, user, requestID uuid.UUID) *AIQuery {
	t.Helper()
	row, created, err := service.BeginAIAnalysisStream(
		context.Background(), biz, user, requestID,
		"Which products sold best?", QueryParams{Range: "month"},
	)
	if err != nil {
		t.Fatalf("BeginAIAnalysisStream: %v", err)
	}
	if !created {
		t.Fatal("expected a new AI request")
	}
	return row
}

func TestAIQueryEventOrderingAndReplay(t *testing.T) {
	db := analyticsTestDB(t)
	bizA, _, userA, _ := seedAIStreamTest(t, db)
	service := NewService(NewRepository(db), nil)
	ctx := context.Background()
	requestID := uuid.New()
	query := beginPendingAIQuery(t, service, bizA, userA, requestID)

	if _, err := service.AppendAIAnalysisEvent(ctx, query.ID, requestID, "step.one", map[string]any{"n": 1}, false); err != nil {
		t.Fatalf("append event 1: %v", err)
	}
	if _, err := service.AppendAIAnalysisEvent(ctx, query.ID, requestID, "step.two", map[string]any{"n": 2}, false); err != nil {
		t.Fatalf("append event 2: %v", err)
	}
	if _, err := service.AppendAIAnalysisEvent(ctx, query.ID, requestID, "response.completed", map[string]any{"n": 3}, true); err != nil {
		t.Fatalf("append event 3: %v", err)
	}

	all, err := service.repo.ListAIQueryEvents(ctx, query.ID, 0, 50)
	if err != nil {
		t.Fatalf("list all events: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("expected 3 events, got %d", len(all))
	}
	for index, event := range all {
		if event.Sequence != int64(index+1) {
			t.Fatalf("event %d sequence = %d, want %d", index, event.Sequence, index+1)
		}
	}
	if all[0].EventType != "step.one" || all[1].EventType != "step.two" || all[2].EventType != "response.completed" {
		t.Fatalf("events out of order: %s, %s, %s", all[0].EventType, all[1].EventType, all[2].EventType)
	}
	if !all[2].Completed {
		t.Fatal("final event must be marked completed")
	}

	replay, err := service.repo.ListAIQueryEvents(ctx, query.ID, 1, 50)
	if err != nil {
		t.Fatalf("list replay events: %v", err)
	}
	if len(replay) != 2 || replay[0].Sequence != 2 || replay[1].Sequence != 3 {
		t.Fatalf("replay after cursor 1 returned %+v", replay)
	}
	if replay[0].EventType != "step.two" {
		t.Fatalf("replay first event = %s, want step.two", replay[0].EventType)
	}
}

func TestAIQueryCancellation(t *testing.T) {
	db := analyticsTestDB(t)
	bizA, _, userA, _ := seedAIStreamTest(t, db)
	service := NewService(NewRepository(db), nil)
	ctx := context.Background()
	requestID := uuid.New()
	query := beginPendingAIQuery(t, service, bizA, userA, requestID)

	cancelled := false
	service.RegisterAIRequestCancel(requestID, func() { cancelled = true })
	defer service.UnregisterAIRequestCancel(requestID)

	updated, err := service.CancelAIAnalysisRequest(ctx, bizA, userA, requestID)
	if err != nil {
		t.Fatalf("CancelAIAnalysisRequest: %v", err)
	}
	if updated.Status != "cancelled" {
		t.Fatalf("cancel status = %q, want cancelled", updated.Status)
	}
	if !cancelled {
		t.Fatal("cancel function was not called")
	}
	stored, err := service.repo.AIQueryByRequest(ctx, bizA, userA, requestID)
	if err != nil {
		t.Fatalf("reload query: %v", err)
	}
	if stored.Status != "cancelled" {
		t.Fatalf("stored status = %q, want cancelled", stored.Status)
	}
	events, err := service.repo.ListAIQueryEvents(ctx, query.ID, 0, 50)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if len(events) != 1 || events[0].EventType != "analysis.cancelled" || !events[0].Completed {
		t.Fatalf("expected one completed analysis.cancelled event, got %+v", events)
	}

	// A second cancel is idempotent and must not append another terminal event.
	again, err := service.CancelAIAnalysisRequest(ctx, bizA, userA, requestID)
	if err != nil {
		t.Fatalf("second cancel: %v", err)
	}
	if again.Status != "cancelled" {
		t.Fatalf("second cancel status = %q, want cancelled", again.Status)
	}
	events, err = service.repo.ListAIQueryEvents(ctx, query.ID, 0, 50)
	if err != nil {
		t.Fatalf("list events after second cancel: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("second cancel appended events: %d", len(events))
	}
}

func TestAIQueryTenantIsolation(t *testing.T) {
	db := analyticsTestDB(t)
	bizA, bizB, userA, userB := seedAIStreamTest(t, db)
	service := NewService(NewRepository(db), nil)
	ctx := context.Background()
	requestID := uuid.New()
	beginPendingAIQuery(t, service, bizA, userA, requestID)

	if _, err := service.GetAIAnalysisRequest(ctx, bizB, userA, requestID); err == nil {
		t.Fatal("another business could read the AI request")
	}
	if _, err := service.GetAIAnalysisRequest(ctx, bizA, userB, requestID); err == nil {
		t.Fatal("another user could read the AI request")
	}
	if _, err := service.CancelAIAnalysisRequest(ctx, bizB, userA, requestID); err == nil {
		t.Fatal("another business could cancel the AI request")
	}
	if _, err := service.CancelAIAnalysisRequest(ctx, bizA, userB, requestID); err == nil {
		t.Fatal("another user could cancel the AI request")
	}

	stored, err := service.repo.AIQueryByRequest(ctx, bizA, userA, requestID)
	if err != nil {
		t.Fatalf("reload query: %v", err)
	}
	if stored.Status != "pending" {
		t.Fatalf("unauthorized cancel changed status to %q", stored.Status)
	}

	if _, err := service.repo.AIQueryByRequest(ctx, bizB, userA, requestID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("wrong tenant lookup error = %v, want record not found", err)
	}
}
