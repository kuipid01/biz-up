package workflows

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
)

func TestBackgroundJobAtomicCreationAndIdempotency(t *testing.T) {
	db := testDB(t)
	businessID := uuid.New()
	eventID := uuid.New()
	now := time.Now().UTC()

	if err := db.Exec(`INSERT INTO businesses (id, name, business_type, country, currency, status)
		VALUES (?, 'Durable Jobs', 'retail', 'NG', 'NGN', 'active')`, businessID).Error; err != nil {
		t.Fatalf("create business: %v", err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM background_jobs WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM automation_events WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
	})
	if err := db.Exec(`INSERT INTO automation_events (id, business_id, event_type, payload, dedupe_key, status)
		VALUES (?, ?, 'message.received', '{}', ?, 'processing')`, eventID, businessID, "durable-"+uuid.NewString()).Error; err != nil {
		t.Fatalf("create source event: %v", err)
	}

	repo := NewRepository(db)
	spec := BackgroundJobSpec{
		Kind:           "assistant.reply",
		Payload:        models.JSONB(`{"message":{"provider_message_id":"wamid-1"}}`),
		IdempotencyKey: "assistant:reply:" + uuid.NewString(),
		MaxAttempts:    5,
		RunAfter:       now,
	}
	if err := repo.CompleteEventWithJobs(context.Background(), eventID, businessID, []BackgroundJobSpec{spec, spec}); err != nil {
		t.Fatalf("complete event with jobs: %v", err)
	}

	var jobCount int64
	db.Model(&BackgroundJob{}).Where("business_id = ? AND idempotency_key = ?", businessID, spec.IdempotencyKey).Count(&jobCount)
	if jobCount != 1 {
		t.Fatalf("background job count = %d, want 1", jobCount)
	}
	var eventStatus string
	db.Table("automation_events").Select("status").Where("id = ?", eventID).Scan(&eventStatus)
	if eventStatus != "processed" {
		t.Fatalf("source event status = %q, want processed", eventStatus)
	}
}

func TestBackgroundJobClaimCompleteAndDeadLetter(t *testing.T) {
	db := testDB(t)
	businessID := uuid.New()
	jobID := uuid.New()
	if err := db.Exec(`INSERT INTO businesses (id, name, business_type, country, currency, status)
		VALUES (?, 'Worker Jobs', 'retail', 'NG', 'NGN', 'active')`, businessID).Error; err != nil {
		t.Fatalf("create business: %v", err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM background_jobs WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
	})
	if err := db.Exec(`INSERT INTO background_jobs
		(id, business_id, kind, payload, status, idempotency_key, attempts, max_attempts, run_after)
		VALUES (?, ?, 'email.send', '{}', 'pending', ?, 0, 1, NOW())`,
		jobID, businessID, "email:test:"+uuid.NewString()).Error; err != nil {
		t.Fatalf("create job: %v", err)
	}

	repo := NewRepository(db)
	jobs, err := repo.ClaimBackgroundJobs(context.Background(), "worker-1", 10, 10*time.Minute)
	if err != nil {
		t.Fatalf("claim jobs: %v", err)
	}
	var claimed *BackgroundJob
	for i := range jobs {
		if jobs[i].ID == jobID {
			claimed = &jobs[i]
			break
		}
	}
	if claimed == nil {
		t.Fatal("created job was not claimed")
	}
	if err := repo.FailBackgroundJob(context.Background(), jobID, "worker-1", false, "provider failed", time.Minute); err != nil {
		t.Fatalf("fail job: %v", err)
	}
	var status BackgroundJobStatus
	db.Model(&BackgroundJob{}).Select("status").Where("id = ?", jobID).Scan(&status)
	if status != BackgroundJobDead {
		t.Fatalf("exhausted job status = %q, want dead", status)
	}
}
