package assistant

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RateLimitError means the shared provider gate will not allow a model call
// yet. The conversation must be rescheduled, not retried in a tight loop.
type RateLimitError struct {
	RetryAfter time.Duration
	Err        error
}

func (e *RateLimitError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("AI provider rate limited (retry after %s): %v", e.RetryAfter, e.Err)
	}
	return fmt.Sprintf("AI provider rate limited (retry after %s)", e.RetryAfter)
}

func (e *RateLimitError) Unwrap() error { return e.Err }

// IsRateLimited reports whether err is a provider rate limit or gate cooldown,
// and returns the wait before the next allowed call.
func IsRateLimited(err error) (time.Duration, bool) {
	var limited *RateLimitError
	if errors.As(err, &limited) {
		return limited.RetryAfter, true
	}
	if isRateLimitText(err) {
		return defaultRetryAfter(err), true
	}
	return 0, false
}

// GateConfig bounds calls to the shared AI provider.
type GateConfig struct {
	// MaxConcurrent is the maximum number of in-flight model calls.
	MaxConcurrent int
	// RequestsPerMinute is the per-process request budget (0 = unlimited).
	RequestsPerMinute    int
	InputTokensPerMinute int
	Provider             string
	Model                string
	DB                   *gorm.DB
	// Cooldown is the default pause after a provider rate limit with no
	// Retry-After value.
	Cooldown time.Duration
	// Now is injectable for tests.
	Now func() time.Time
}

// ProviderGate coordinates Gemini calls across all conversation workers in one
// process. When Gemini answers 429 the gate sets a shared cooldown so workers
// stop starting new calls instead of each retrying on its own.
type ProviderGate struct {
	cfg GateConfig
	db  *gorm.DB

	sem           chan struct{}
	mu            sync.Mutex
	cooldownUntil time.Time
	recent        []time.Time
	requests      int64
	rateLimited   int64
}

// NewProviderGate builds a shared provider gate with safe defaults.
func NewProviderGate(cfg GateConfig) *ProviderGate {
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 16
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = 20 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &ProviderGate{
		cfg: cfg,
		db:  cfg.DB,
		sem: make(chan struct{}, cfg.MaxConcurrent),
	}
}

// AcquireReservation coordinates RPM, TPM and concurrency with PostgreSQL
// when a database is configured. Without a database it preserves the
// process-local gate used by tests and local development.
func (g *ProviderGate) AcquireReservation(ctx context.Context, estimatedInputTokens int64) (uuid.UUID, error) {
	return g.AcquireReservationForBusiness(ctx, estimatedInputTokens, uuid.Nil)
}

func (g *ProviderGate) AcquireReservationForBusiness(ctx context.Context, estimatedInputTokens int64, businessID uuid.UUID) (uuid.UUID, error) {
	if g == nil {
		return uuid.Nil, nil
	}
	if g.db == nil {
		if err := g.Acquire(ctx); err != nil {
			return uuid.Nil, err
		}
		return uuid.Nil, nil
	}

	provider := strings.TrimSpace(g.cfg.Provider)
	if provider == "" {
		provider = "gemini"
	}
	model := strings.TrimSpace(g.cfg.Model)
	if model == "" {
		model = "gemini"
	}
	now := g.cfg.Now().UTC()
	reservationID := uuid.New()
	err := g.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Table("provider_gateway_state").Create(map[string]any{
			"id": uuid.New(), "provider": provider, "model": model,
			"rpm_limit": g.cfg.RequestsPerMinute, "tpm_limit": g.cfg.InputTokensPerMinute,
			"max_concurrent": g.cfg.MaxConcurrent, "rpm_count": 0, "tpm_reserved": 0,
			"concurrent_count": 0, "rpm_window_started_at": now, "tpm_window_started_at": now,
			"cooldown_until": nil, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		if err := tx.Table("provider_gateway_state").
			Where("provider=? AND model=?", provider, model).
			Updates(map[string]any{
				"rpm_limit":      g.cfg.RequestsPerMinute,
				"tpm_limit":      g.cfg.InputTokensPerMinute,
				"max_concurrent": g.cfg.MaxConcurrent,
				"updated_at":     now,
			}).Error; err != nil {
			return err
		}

		var state struct {
			RPMLimit           int
			TPMLimit           int
			MaxConcurrent      int
			RPMCount           int
			TPMReserved        int
			ConcurrentCount    int
			RPMWindowStartedAt *time.Time
			TPMWindowStartedAt *time.Time
			CooldownUntil      *time.Time
		}
		if err := tx.Raw(
			`SELECT rpm_limit,rpm_count,tpm_limit,tpm_reserved,max_concurrent,concurrent_count,
			        rpm_window_started_at,tpm_window_started_at,cooldown_until
			   FROM provider_gateway_state
			  WHERE provider=? AND model=? FOR UPDATE`,
			provider, model,
		).Scan(&state).Error; err != nil {
			return err
		}
		if state.RPMLimit <= 0 {
			return &RateLimitError{RetryAfter: time.Minute, Err: fmt.Errorf("GEMINI_REQUESTS_PER_MINUTE is not configured")}
		}
		if state.TPMLimit <= 0 {
			return &RateLimitError{RetryAfter: time.Minute, Err: fmt.Errorf("GEMINI_INPUT_TOKENS_PER_MINUTE is not configured")}
		}

		if state.RPMWindowStartedAt == nil || now.Sub(*state.RPMWindowStartedAt) >= time.Minute {
			state.RPMCount = 0
			state.RPMWindowStartedAt = &now
		}
		if state.TPMWindowStartedAt == nil || now.Sub(*state.TPMWindowStartedAt) >= time.Minute {
			state.TPMReserved = 0
			state.TPMWindowStartedAt = &now
		}
		if state.CooldownUntil != nil && now.Before(*state.CooldownUntil) {
			return &RateLimitError{RetryAfter: state.CooldownUntil.Sub(now)}
		}
		if state.RPMLimit > 0 && state.RPMCount >= state.RPMLimit {
			return &RateLimitError{RetryAfter: time.Minute - now.Sub(*state.RPMWindowStartedAt)}
		}
		if state.TPMLimit > 0 && state.TPMReserved+int(estimatedInputTokens) > state.TPMLimit {
			return &RateLimitError{RetryAfter: time.Minute - now.Sub(*state.TPMWindowStartedAt)}
		}
		if state.ConcurrentCount >= state.MaxConcurrent {
			return &RateLimitError{RetryAfter: time.Second}
		}

		leaseUntil := now.Add(g.cfg.Cooldown + 2*time.Minute)
		if err := tx.Table("provider_gateway_reservations").Create(map[string]any{
			"id": reservationID, "provider": provider, "model": model,
			"owner": reservationID.String(), "estimated_input_tokens": int(estimatedInputTokens),
			"business_id":      businessID,
			"lease_expires_at": leaseUntil, "created_at": now,
		}).Error; err != nil {
			return err
		}
		return tx.Table("provider_gateway_state").
			Where("provider=? AND model=?", provider, model).
			Updates(map[string]any{
				"rpm_count":             state.RPMCount + 1,
				"tpm_reserved":          state.TPMReserved + int(estimatedInputTokens),
				"concurrent_count":      state.ConcurrentCount + 1,
				"rpm_window_started_at": state.RPMWindowStartedAt,
				"tpm_window_started_at": state.TPMWindowStartedAt,
				"updated_at":            now,
			}).Error
	})
	if err != nil {
		return uuid.Nil, err
	}
	g.mu.Lock()
	g.requests++
	g.mu.Unlock()
	return reservationID, nil
}

func (g *ProviderGate) ReleaseReservation(reservation uuid.UUID) {
	if g == nil {
		return
	}
	if g.db == nil {
		g.Release()
		return
	}
	if reservation == uuid.Nil {
		return
	}
	now := g.cfg.Now().UTC()
	provider := strings.TrimSpace(g.cfg.Provider)
	if provider == "" {
		provider = "gemini"
	}
	model := strings.TrimSpace(g.cfg.Model)
	if model == "" {
		model = "gemini"
	}
	_ = g.db.WithContext(context.WithoutCancel(context.Background())).Transaction(func(tx *gorm.DB) error {
		var estimated int
		var actual int
		var found struct {
			EstimatedInputTokens int `gorm:"column:estimated_input_tokens"`
			ActualInputTokens    int `gorm:"column:actual_input_tokens"`
		}
		if err := tx.Raw(`SELECT estimated_input_tokens, actual_input_tokens FROM provider_gateway_reservations WHERE id=? AND provider=? AND model=?`, reservation, provider, model).Scan(&found).Error; err == nil {
			estimated = found.EstimatedInputTokens
			actual = found.ActualInputTokens
		}
		_ = tx.Exec(`DELETE FROM provider_gateway_reservations WHERE id=? AND provider=? AND model=?`, reservation, provider, model).Error
		releasedTokens := estimated
		if actual > 0 {
			releasedTokens = actual
		}
		_ = tx.Exec(`UPDATE provider_gateway_state
		    SET concurrent_count=GREATEST(concurrent_count-1,0),
		        tpm_reserved=GREATEST(tpm_reserved-?,0),
		        updated_at=? WHERE provider=? AND model=?`,
			releasedTokens, now, provider, model,
		).Error
		return nil
	})
}

func (g *ProviderGate) ReconcileReservation(ctx context.Context, reservation uuid.UUID, actualInputTokens int64) {
	if g == nil || g.db == nil || reservation == uuid.Nil {
		return
	}
	provider := strings.TrimSpace(g.cfg.Provider)
	if provider == "" {
		provider = "gemini"
	}
	model := strings.TrimSpace(g.cfg.Model)
	if model == "" {
		model = "gemini"
	}
	_ = g.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row struct {
			EstimatedInputTokens int `gorm:"column:estimated_input_tokens"`
		}
		if err := tx.Raw(`SELECT estimated_input_tokens FROM provider_gateway_reservations WHERE id=? AND provider=? AND model=?`, reservation, provider, model).Scan(&row).Error; err != nil {
			return nil
		}
		delta := int(actualInputTokens) - row.EstimatedInputTokens
		if err := tx.Exec(`UPDATE provider_gateway_reservations
		    SET actual_input_tokens=? WHERE id=? AND provider=? AND model=?`,
			int(actualInputTokens), reservation, provider, model,
		).Error; err != nil {
			return err
		}
		return tx.Exec(`UPDATE provider_gateway_state
		    SET tpm_reserved=GREATEST(tpm_reserved+?,0), updated_at=?
		  WHERE provider=? AND model=?`,
			delta, g.cfg.Now().UTC(), provider, model).Error
	})
}

// StartReservationJanitor removes expired provider reservations and returns
// their concurrency and TPM capacity to the shared provider state.
func (g *ProviderGate) StartReservationJanitor(ctx context.Context, interval time.Duration) {
	if g == nil || g.db == nil {
		return
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				_ = g.db.WithContext(context.WithoutCancel(ctx)).Exec(`
					WITH expired AS (
					    DELETE FROM provider_gateway_reservations
					     WHERE lease_expires_at < ?
					    RETURNING provider, model, estimated_input_tokens,
					             actual_input_tokens
					),
					expired_totals AS (
					    SELECT provider, model,
					           COUNT(*) AS concurrent_released,
					           COALESCE(SUM(CASE WHEN actual_input_tokens > 0
					                              THEN actual_input_tokens
					                              ELSE estimated_input_tokens END),0) AS tpm_released
					      FROM expired
					     GROUP BY provider, model
					)
					UPDATE provider_gateway_state s
					   SET concurrent_count=GREATEST(s.concurrent_count-e.concurrent_released,0),
					       tpm_reserved=GREATEST(s.tpm_reserved-e.tpm_released,0),
					       updated_at=?
					  FROM expired_totals e
					 WHERE s.provider=e.provider AND s.model=e.model`,
					now.UTC(), now.UTC(),
				)
			}
		}
	}()
}

// Acquire blocks until the gate allows one model call or ctx is done.
func (g *ProviderGate) Acquire(ctx context.Context) error {
	if g == nil {
		return nil
	}
	for {
		now := g.cfg.Now()
		g.mu.Lock()
		cooldown := g.cooldownUntil
		if len(g.recent) > 0 && now.Sub(g.recent[0]) >= time.Minute {
			trimmed := g.recent[:0]
			for _, at := range g.recent {
				if now.Sub(at) < time.Minute {
					trimmed = append(trimmed, at)
				}
			}
			g.recent = trimmed
		}
		waitRPM := time.Duration(0)
		if g.cfg.RequestsPerMinute > 0 && len(g.recent) >= g.cfg.RequestsPerMinute {
			waitRPM = g.recent[0].Add(time.Minute).Sub(now)
		}
		g.mu.Unlock()

		if now.Before(cooldown) {
			return &RateLimitError{RetryAfter: cooldown.Sub(now)}
		}
		if waitRPM > 0 {
			timer := time.NewTimer(waitRPM)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			continue
		}

		select {
		case g.sem <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}

		// Re-check cooldown after waiting for the concurrency slot.
		g.mu.Lock()
		now = g.cfg.Now()
		if now.Before(g.cooldownUntil) {
			retry := g.cooldownUntil.Sub(now)
			g.mu.Unlock()
			<-g.sem
			return &RateLimitError{RetryAfter: retry}
		}
		g.recent = append(g.recent, now)
		g.requests++
		g.mu.Unlock()
		return nil
	}
}

// Release frees one concurrency slot.
func (g *ProviderGate) Release() {
	if g == nil {
		return
	}
	<-g.sem
}

// ObserveResult updates the shared cooldown when the call was rate limited.
// It returns the original error or a RateLimitError with Retry-After.
func (g *ProviderGate) ObserveResult(err error) error {
	if g == nil || err == nil {
		return err
	}
	if !isRateLimitText(err) {
		return err
	}
	retryAfter := defaultRetryAfter(err)
	if g.cfg.Cooldown > retryAfter {
		retryAfter = g.cfg.Cooldown
	}
	until := g.cfg.Now().Add(retryAfter)
	g.mu.Lock()
	if until.After(g.cooldownUntil) {
		g.cooldownUntil = until
	}
	g.rateLimited++
	g.mu.Unlock()
	if g.db != nil {
		provider := strings.TrimSpace(g.cfg.Provider)
		if provider == "" {
			provider = "gemini"
		}
		model := strings.TrimSpace(g.cfg.Model)
		if model == "" {
			model = "gemini"
		}
		_ = g.db.WithContext(context.Background()).Exec(
			`UPDATE provider_gateway_state SET
			        cooldown_until=GREATEST(COALESCE(cooldown_until, ?), ?),
			        updated_at=? WHERE provider=? AND model=?`,
			g.cfg.Now().UTC(), until, g.cfg.Now().UTC(), provider, model,
		).Error
	}
	return &RateLimitError{RetryAfter: retryAfter, Err: err}
}

// GateSnapshot reports provider gate state for observability.
type GateSnapshot struct {
	MaxConcurrent     int     `json:"gemini_max_concurrent"`
	InFlight          int     `json:"gemini_in_flight"`
	RequestsPerMinute int     `json:"gemini_requests_per_minute"`
	RequestsTotal     int64   `json:"gemini_requests_total"`
	RateLimitedTotal  int64   `json:"gemini_rate_limited_total"`
	CooldownSeconds   float64 `json:"gemini_cooldown_seconds"`
}

// Snapshot returns the current gate state.
func (g *ProviderGate) Snapshot() GateSnapshot {
	if g == nil {
		return GateSnapshot{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	cooldown := time.Duration(0)
	if now := g.cfg.Now(); now.Before(g.cooldownUntil) {
		cooldown = g.cooldownUntil.Sub(now)
	}
	return GateSnapshot{
		MaxConcurrent:     g.cfg.MaxConcurrent,
		InFlight:          len(g.sem),
		RequestsPerMinute: g.cfg.RequestsPerMinute,
		RequestsTotal:     g.requests,
		RateLimitedTotal:  g.rateLimited,
		CooldownSeconds:   cooldown.Seconds(),
	}
}

func isRateLimitText(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "429"),
		strings.Contains(text, "rate limit"),
		strings.Contains(text, "rate_limit"),
		strings.Contains(text, "too many requests"),
		strings.Contains(text, "resource_exhausted"),
		strings.Contains(text, "resource exhausted"),
		strings.Contains(text, "quota exceeded"),
		strings.Contains(text, "quota_exceeded"):
		return true
	}
	return false
}

var retryAfterPattern = regexp.MustCompile(`(?i)retry[_ -]?after["'=: ]+\s*(\d+)(?:\.(\d+))?`)

var retryInPattern = regexp.MustCompile(`(?i)retry in\s+(\d+)(?:\.(\d+))?\s*(s|sec|secs|seconds|ms)`)

func defaultRetryAfter(err error) time.Duration {
	text := ""
	if err != nil {
		text = err.Error()
	}
	if m := retryAfterPattern.FindStringSubmatch(text); len(m) >= 2 {
		seconds, _ := strconv.ParseFloat(m[1], 64)
		return time.Duration(seconds * float64(time.Second))
	}
	if m := retryInPattern.FindStringSubmatch(text); len(m) >= 2 {
		value, _ := strconv.ParseFloat(m[1], 64)
		if strings.EqualFold(m[3], "ms") {
			return time.Duration(value) * time.Millisecond
		}
		return time.Duration(value * float64(time.Second))
	}
	return 0
}

// RetryAfterFromError extracts a provider Retry-After hint if present.
func RetryAfterFromError(err error) time.Duration {
	if err == nil {
		return 0
	}
	if wait, ok := IsRateLimited(err); ok && wait > 0 {
		return wait
	}
	return defaultRetryAfter(err)
}
