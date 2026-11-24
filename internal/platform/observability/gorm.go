package observability

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// GormLogger routes GORM through slog. It intentionally never logs the
// interpolated SQL string: GORM's formatted output contains row values (phone
// numbers, emails, provider keys). Only the statement verb, duration, rows and
// a redacted error are emitted.
type GormLogger struct {
	Logger        *slog.Logger
	Level         gormlogger.LogLevel
	SlowThreshold time.Duration
}

func NewGormLogger(logger *slog.Logger, level gormlogger.LogLevel, slowThreshold time.Duration) *GormLogger {
	if logger == nil {
		logger = slog.Default()
	}
	if slowThreshold <= 0 {
		slowThreshold = 200 * time.Millisecond
	}
	return &GormLogger{Logger: logger.With("module", "database"), Level: level, SlowThreshold: slowThreshold}
}

func (g *GormLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	copy := *g
	copy.Level = level
	return &copy
}

func (g *GormLogger) Info(ctx context.Context, message string, args ...any) {
	if g.Level < gormlogger.Info {
		return
	}
	FromContext(ctx).Info(RedactText(fmt.Sprintf(message, args...)))
}

func (g *GormLogger) Warn(ctx context.Context, message string, args ...any) {
	if g.Level < gormlogger.Warn {
		return
	}
	FromContext(ctx).Warn(RedactText(fmt.Sprintf(message, args...)))
}

func (g *GormLogger) Error(ctx context.Context, message string, args ...any) {
	if g.Level < gormlogger.Error {
		return
	}
	FromContext(ctx).Error(RedactText(fmt.Sprintf(message, args...)))
}

func (g *GormLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if g.Level == gormlogger.Silent {
		return
	}
	elapsed := time.Since(begin)
	_, rows := fc()
	log := FromContext(ctx).With("module", "database")

	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		log.Error("database operation failed",
			"error", RedactText(err.Error()),
			"duration_ms", elapsed.Milliseconds(),
			"rows_affected", rows,
		)
		return
	}
	if errors.Is(err, gorm.ErrRecordNotFound) && g.Level >= gormlogger.Info {
		log.Debug("database record not found", "duration_ms", elapsed.Milliseconds())
		return
	}
	if elapsed > g.SlowThreshold {
		log.Warn("slow database query",
			"duration_ms", elapsed.Milliseconds(),
			"slow_threshold_ms", g.SlowThreshold.Milliseconds(),
			"rows_affected", rows,
		)
		return
	}
	if g.Level >= gormlogger.Info {
		log.Debug("database query",
			"operation", sqlVerb(fc),
			"duration_ms", elapsed.Milliseconds(),
			"rows_affected", rows,
		)
	}
}

// sqlVerb extracts only the leading keyword from GORM's formatted statement.
func sqlVerb(fc func() (string, int64)) string {
	statement, _ := fc()
	fields := strings.Fields(statement)
	if len(fields) == 0 {
		return ""
	}
	return strings.ToUpper(fields[0])
}
