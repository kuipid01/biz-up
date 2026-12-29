package workflows

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
)

type Status string

const (
	StatusDraft          Status = "draft"
	StatusActive         Status = "active"
	StatusPaused         Status = "paused"
	StatusNeedsAttention Status = "needs_attention"
)

type ExecutionStatus string

const (
	ExecutionPending   ExecutionStatus = "pending"
	ExecutionQueued    ExecutionStatus = "queued"
	ExecutionRunning   ExecutionStatus = "running"
	ExecutionWaiting   ExecutionStatus = "waiting"
	ExecutionCompleted ExecutionStatus = "completed"
	ExecutionFailed    ExecutionStatus = "failed"
	ExecutionCancelled ExecutionStatus = "cancelled"
)

type NodeStatus string

const (
	NodePending   NodeStatus = "pending"
	NodeRunning   NodeStatus = "running"
	NodeCompleted NodeStatus = "completed"
	NodeSkipped   NodeStatus = "skipped"
	NodeFailed    NodeStatus = "failed"
	NodeRetrying  NodeStatus = "retrying"
	NodeWaiting   NodeStatus = "waiting"
)

// Workflow stores the editable draft and the last published graph.
type Workflow struct {
	ID               uuid.UUID      `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID       uuid.UUID      `gorm:"type:uuid;not null;index" json:"business_id"`
	Name             string         `gorm:"type:varchar(180);not null" json:"name"`
	Description      string         `gorm:"type:text;not null;default:''" json:"description"`
	Status           Status         `gorm:"type:varchar(32);not null;default:'draft'" json:"status"`
	Category         string         `gorm:"type:varchar(64);not null;default:'general'" json:"category"`
	DraftGraph       models.JSONB   `gorm:"type:jsonb;not null;default:'{\"nodes\":[],\"edges\":[]}'" json:"-"`
	Version          int            `gorm:"not null;default:1" json:"version"`
	PublishedVersion int            `gorm:"not null;default:0" json:"published_version"`
	PublishedGraph   models.JSONB   `gorm:"type:jsonb;not null;default:'{\"nodes\":[],\"edges\":[]}'" json:"-"`
	LastRunAt        *time.Time     `gorm:"type:timestamptz" json:"last_run_at,omitempty"`
	ExecutionCount   int64          `gorm:"not null;default:0" json:"execution_count"`
	CreatedBy        *uuid.UUID     `gorm:"type:uuid" json:"created_by,omitempty"`
	CreatedAt        time.Time      `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt        time.Time      `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt        gorm.DeletedAt `gorm:"index" json:"-"`

	Graph     Graph `gorm:"-" json:"graph"`
	Published Graph `gorm:"-" json:"published_graph,omitempty"`
}

func (Workflow) TableName() string { return "automation_workflows" }

// WorkflowVersion is an immutable snapshot of a published graph.
type WorkflowVersion struct {
	ID         uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	WorkflowID uuid.UUID    `gorm:"type:uuid;not null;index" json:"workflow_id"`
	BusinessID uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	Version    int          `gorm:"not null" json:"version"`
	Graph      models.JSONB `gorm:"type:jsonb;not null" json:"-"`
	CreatedBy  *uuid.UUID   `gorm:"type:uuid" json:"created_by,omitempty"`
	CreatedAt  time.Time    `gorm:"not null;default:now()" json:"created_at"`

	GraphData Graph `gorm:"-" json:"graph"`
}

func (WorkflowVersion) TableName() string { return "automation_workflow_versions" }

// Rider is a merchant-managed delivery resource.
type Rider struct {
	ID                 uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID         uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	Name               string       `gorm:"type:varchar(120);not null" json:"name"`
	Phone              string       `gorm:"type:varchar(40);not null;default:''" json:"phone"`
	Email              string       `gorm:"type:varchar(255);not null;default:''" json:"email"`
	PhotoURL           string       `gorm:"type:text;not null;default:''" json:"photo_url"`
	VehicleType        string       `gorm:"type:varchar(24);not null;default:'bike'" json:"vehicle_type"`
	VehiclePlate       string       `gorm:"type:varchar(32);not null;default:''" json:"vehicle_plate"`
	VehicleDescription string       `gorm:"type:varchar(120);not null;default:''" json:"vehicle_description"`
	ZoneIDs            models.JSONB `gorm:"type:jsonb;not null;default:'[]'" json:"-"`
	Zones              models.JSONB `gorm:"type:jsonb;not null;default:'[]'" json:"-"`
	FeeMinor           int64        `gorm:"not null;default:0" json:"fee_minor"`
	// PayoutRule is what the store pays this rider. It is separate from the
	// customer fee and never affects a customer price.
	PayoutRule         string         `gorm:"type:varchar(16);not null;default:'flat'" json:"payout_rule"`
	PayoutFlatMinor    int64          `gorm:"not null;default:0" json:"payout_flat_minor"`
	PayoutPerKMMinor   int64          `gorm:"not null;default:0" json:"payout_per_km_minor"`
	VerifiedAt         *time.Time     `gorm:"type:timestamptz" json:"verified_at,omitempty"`
	VerificationSentAt *time.Time     `gorm:"type:timestamptz" json:"verification_sent_at,omitempty"`
	Channel            string         `gorm:"type:varchar(20);not null;default:'whatsapp'" json:"channel"`
	IsActive           bool           `gorm:"not null;default:true" json:"is_active"`
	IsAvailable        bool           `gorm:"not null;default:true" json:"is_available"`
	CreatedAt          time.Time      `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt          time.Time      `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt          gorm.DeletedAt `gorm:"index" json:"-"`

	ZoneIDList   []string `gorm:"-" json:"zone_ids"`
	ZoneNameList []string `gorm:"-" json:"zones"`
}

func (Rider) TableName() string { return "automation_riders" }

// Provider is an external delivery integration for a business.
type Provider struct {
	ID           uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID   uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	Slug         string       `gorm:"type:varchar(64);not null" json:"slug"`
	Name         string       `gorm:"type:varchar(120);not null" json:"name"`
	IsConnected  bool         `gorm:"not null;default:false" json:"is_connected"`
	Config       models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"-"`
	LastTestedAt *time.Time   `gorm:"type:timestamptz" json:"last_tested_at,omitempty"`
	CreatedAt    time.Time    `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt    time.Time    `gorm:"not null;default:now()" json:"updated_at"`
}

func (Provider) TableName() string { return "automation_providers" }

// Event is an outbox row written in the same transaction as a business change.
type Event struct {
	ID          uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID  uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	EventType   string       `gorm:"type:varchar(64);not null;index" json:"event_type"`
	Payload     models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"payload"`
	DedupeKey   string       `gorm:"type:varchar(255);not null;uniqueIndex" json:"dedupe_key"`
	Status      string       `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	Attempts    int          `gorm:"not null;default:0" json:"attempts"`
	AvailableAt time.Time    `gorm:"not null;default:now()" json:"available_at"`
	ProcessedAt *time.Time   `gorm:"type:timestamptz" json:"processed_at,omitempty"`
	LastError   string       `gorm:"type:text;not null;default:''" json:"last_error,omitempty"`
	// TraceID/RequestID preserve the originating request across asynchronous
	// outbox processing, so logs stay correlated after the HTTP call ends.
	TraceID        string     `gorm:"type:varchar(64);not null;default:''" json:"trace_id,omitempty"`
	RequestID      string     `gorm:"type:varchar(64);not null;default:''" json:"request_id,omitempty"`
	CreatedAt      time.Time  `gorm:"not null;default:now()" json:"created_at"`
	LockedBy       string     `gorm:"type:varchar(128);not null;default:''" json:"locked_by,omitempty"`
	LockedAt       *time.Time `gorm:"type:timestamptz" json:"locked_at,omitempty"`
	LeaseExpiresAt *time.Time `gorm:"type:timestamptz" json:"lease_expires_at,omitempty"`
	AttemptCount   int        `gorm:"not null;default:0" json:"attempt_count"`
	MaxAttempts    int        `gorm:"not null;default:8" json:"max_attempts"`
	NextAttemptAt  *time.Time `gorm:"type:timestamptz" json:"next_attempt_at,omitempty"`
	DeadLetteredAt *time.Time `gorm:"type:timestamptz" json:"dead_lettered_at,omitempty"`
	FencingToken   int64      `gorm:"not null;default:0" json:"fencing_token"`
}

func (Event) TableName() string { return "automation_events" }

type BackgroundJobStatus string

const (
	BackgroundJobPending   BackgroundJobStatus = "pending"
	BackgroundJobRunning   BackgroundJobStatus = "running"
	BackgroundJobCompleted BackgroundJobStatus = "completed"
	BackgroundJobDead      BackgroundJobStatus = "dead"
)

type BackgroundJob struct {
	ID             uuid.UUID           `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID     uuid.UUID           `gorm:"type:uuid;not null;index" json:"business_id"`
	SourceEventID  *uuid.UUID          `gorm:"type:uuid;index" json:"source_event_id,omitempty"`
	Kind           string              `gorm:"type:varchar(100);not null;index" json:"kind"`
	Payload        models.JSONB        `gorm:"type:jsonb;not null;default:'{}'" json:"payload"`
	Status         BackgroundJobStatus `gorm:"type:varchar(20);not null;default:'pending';index" json:"status"`
	IdempotencyKey string              `gorm:"type:varchar(255);not null;uniqueIndex" json:"-"`
	Attempts       int                 `gorm:"not null;default:0" json:"attempts"`
	MaxAttempts    int                 `gorm:"not null;default:5" json:"max_attempts"`
	RunAfter       time.Time           `gorm:"not null;default:now()" json:"run_after"`
	LockedAt       *time.Time          `gorm:"type:timestamptz" json:"locked_at,omitempty"`
	LockedBy       string              `gorm:"type:varchar(255);not null;default:''" json:"locked_by,omitempty"`
	LeaseExpiresAt *time.Time          `gorm:"type:timestamptz" json:"lease_expires_at,omitempty"`
	LastError      string              `gorm:"type:text;not null;default:''" json:"last_error,omitempty"`
	StartedAt      *time.Time          `gorm:"type:timestamptz" json:"started_at,omitempty"`
	CompletedAt    *time.Time          `gorm:"type:timestamptz" json:"completed_at,omitempty"`
	CreatedAt      time.Time           `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt      time.Time           `gorm:"not null;default:now()" json:"updated_at"`
}

func (BackgroundJob) TableName() string { return "background_jobs" }

type Execution struct {
	ID                      uuid.UUID       `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID              uuid.UUID       `gorm:"type:uuid;not null;index" json:"business_id"`
	WorkflowID              uuid.UUID       `gorm:"type:uuid;not null;index" json:"workflow_id"`
	WorkflowVersion         int             `gorm:"not null" json:"workflow_version"`
	EventID                 *uuid.UUID      `gorm:"type:uuid" json:"event_id,omitempty"`
	TriggerType             string          `gorm:"type:varchar(64);not null;default:''" json:"trigger_type"`
	Status                  ExecutionStatus `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	Mode                    string          `gorm:"type:varchar(20);not null;default:'live'" json:"mode"`
	Context                 models.JSONB    `gorm:"type:jsonb;not null;default:'{}'" json:"-"`
	Error                   string          `gorm:"type:text;not null;default:''" json:"error,omitempty"`
	CorrelationID           string          `gorm:"type:varchar(64);not null;default:''" json:"correlation_id"`
	StartedAt               *time.Time      `gorm:"type:timestamptz" json:"started_at,omitempty"`
	FinishedAt              *time.Time      `gorm:"type:timestamptz" json:"finished_at,omitempty"`
	CreatedAt               time.Time       `gorm:"not null;default:now()" json:"created_at"`
	LockedBy                string          `gorm:"type:varchar(128);not null;default:''" json:"locked_by,omitempty"`
	LockedAt                *time.Time      `gorm:"type:timestamptz" json:"locked_at,omitempty"`
	LeaseExpiresAt          *time.Time      `gorm:"type:timestamptz" json:"lease_expires_at,omitempty"`
	FencingToken            int64           `gorm:"not null;default:0" json:"fencing_token"`
	AttemptCount            int             `gorm:"not null;default:0" json:"attempt_count"`
	MaxAttempts             int             `gorm:"not null;default:5" json:"max_attempts"`
	NextAttemptAt           *time.Time      `gorm:"type:timestamptz" json:"next_attempt_at,omitempty"`
	WaitUntil               *time.Time      `gorm:"type:timestamptz" json:"wait_until,omitempty"`
	WaitNodeID              string          `gorm:"type:varchar(120);not null;default:''" json:"wait_node_id,omitempty"`
	CancellationRequestedAt *time.Time      `gorm:"type:timestamptz" json:"cancellation_requested_at,omitempty"`
	DeadLetteredAt          *time.Time      `gorm:"type:timestamptz" json:"dead_lettered_at,omitempty"`
	LastError               string          `gorm:"type:text;not null;default:''" json:"last_error,omitempty"`

	WorkflowName string          `gorm:"-" json:"workflow_name,omitempty"`
	NodeRuns     []NodeExecution `gorm:"-" json:"node_runs,omitempty"`
}

func (Execution) TableName() string { return "automation_executions" }

type NodeExecution struct {
	ID            uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ExecutionID   uuid.UUID    `gorm:"type:uuid;not null;index" json:"execution_id"`
	BusinessID    uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	NodeID        string       `gorm:"type:varchar(120);not null" json:"node_id"`
	NodeType      string       `gorm:"type:varchar(80);not null" json:"node_type"`
	Status        NodeStatus   `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	Branch        string       `gorm:"type:varchar(20);not null;default:''" json:"branch,omitempty"`
	Input         models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"input"`
	Output        models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"output"`
	Error         string       `gorm:"type:text;not null;default:''" json:"error,omitempty"`
	Attempt       int          `gorm:"not null;default:1" json:"attempt"`
	StartedAt     *time.Time   `gorm:"type:timestamptz" json:"started_at,omitempty"`
	FinishedAt    *time.Time   `gorm:"type:timestamptz" json:"finished_at,omitempty"`
	NextAttemptAt *time.Time   `gorm:"type:timestamptz" json:"next_attempt_at,omitempty"`
	MaxAttempts   int          `gorm:"not null;default:3" json:"max_attempts"`
	Retryable     bool         `gorm:"not null;default:true" json:"retryable"`
	LastError     string       `gorm:"type:text;not null;default:''" json:"last_error,omitempty"`
	OperationKey  string       `gorm:"type:varchar(180);not null;default:''" json:"operation_key,omitempty"`
}

func (NodeExecution) TableName() string { return "automation_node_executions" }

// NotificationDelivery is the side-effect ledger. One execution node maps to
// one key, so retries return the provider message id instead of resending.
type NotificationDelivery struct {
	ID                uuid.UUID `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID        uuid.UUID `gorm:"type:uuid;not null;index" json:"business_id"`
	ExecutionID       uuid.UUID `gorm:"type:uuid;not null;index" json:"execution_id"`
	NodeID            string    `gorm:"type:varchar(120);not null" json:"node_id"`
	Channel           string    `gorm:"type:varchar(20);not null" json:"channel"`
	Recipient         string    `gorm:"type:varchar(255);not null;default:''" json:"recipient"`
	IdempotencyKey    string    `gorm:"type:varchar(180);not null;uniqueIndex" json:"idempotency_key"`
	Status            string    `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	ProviderMessageID string    `gorm:"type:varchar(255);not null;default:''" json:"provider_message_id,omitempty"`
	Error             string    `gorm:"type:text;not null;default:''" json:"error,omitempty"`
	CreatedAt         time.Time `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt         time.Time `gorm:"not null;default:now()" json:"updated_at"`
}

func (NotificationDelivery) TableName() string { return "automation_notification_deliveries" }

const (
	NotificationDeliveryPending = "pending"
	NotificationDeliverySent    = "sent"
	NotificationDeliveryFailed  = "failed"
)
