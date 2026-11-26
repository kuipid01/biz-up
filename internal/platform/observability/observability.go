// Package observability centralises logger construction, correlation context
// and redaction. Modules must not build their own slog handlers: they take the
// logger passed down from server wiring and enrich it through context.
package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// PayloadPolicy controls how much of an event payload reaches the log.
// Development defaults to full, production to summary, and both can be
// overridden with LOG_PAYLOADS=off|summary|full.
type PayloadPolicy string

const (
	PayloadOff     PayloadPolicy = "off"
	PayloadSummary PayloadPolicy = "summary"
	PayloadFull    PayloadPolicy = "full"
)

var (
	currentPayloadPolicy atomic.Value
	currentEnvironment   atomic.Value
)

func init() {
	currentPayloadPolicy.Store(PayloadSummary)
	currentEnvironment.Store("development")
}

// IsDevelopment reports whether the process runs in a developer environment.
// Development keeps explanatory lifecycle details visible; production pushes
// them to DEBUG so log volume stays controlled.
func IsDevelopment() bool {
	env, _ := currentEnvironment.Load().(string)
	return env != "production"
}

// ExecutionLevel is the level for per-step execution detail: visible in
// development, DEBUG in production.
func ExecutionLevel() slog.Level {
	if IsDevelopment() {
		return slog.LevelInfo
	}
	return slog.LevelDebug
}

// ParsePayloadPolicy accepts an empty value (meaning "use the environment
// default") or one of off, summary and full.
func ParsePayloadPolicy(value string) (PayloadPolicy, bool) {
	switch PayloadPolicy(strings.ToLower(strings.TrimSpace(value))) {
	case "":
		return "", true
	case PayloadOff:
		return PayloadOff, true
	case PayloadSummary:
		return PayloadSummary, true
	case PayloadFull:
		return PayloadFull, true
	default:
		return "", false
	}
}

// CurrentPayloadPolicy is the process-wide policy configured by New. It is
// read-only after startup.
func CurrentPayloadPolicy() PayloadPolicy {
	policy, _ := currentPayloadPolicy.Load().(PayloadPolicy)
	if policy == "" {
		return PayloadSummary
	}
	return policy
}

func (p PayloadPolicy) AllowsPayload() bool     { return p != PayloadOff }
func (p PayloadPolicy) AllowsFullPayload() bool { return p == PayloadFull }

// Options configures the process logger.
type Options struct {
	Environment string
	Level       string
	Writer      io.Writer
	Payloads    PayloadPolicy
}

// New builds the single application logger. Both environments use
// slog.NewJSONHandler. Development pretty-prints every record so a terminal
// shows one indented JSON object per log line; production keeps compact JSON
// Lines with stable timestamp and message keys for log aggregation.
func New(opts Options) (*slog.Logger, error) {
	env := NormalizeEnvironment(opts.Environment)
	currentEnvironment.Store(env)
	level, err := ParseLevel(opts.Level)
	if err != nil {
		return nil, err
	}
	writer := opts.Writer
	if writer == nil {
		writer = os.Stdout
	}

	policy := opts.Payloads
	if policy == "" {
		configured, ok := ParsePayloadPolicy(os.Getenv("LOG_PAYLOADS"))
		if !ok {
			return nil, fmt.Errorf("LOG_PAYLOADS must be off, summary, or full")
		}
		if configured == "" {
			if env == "production" {
				configured = PayloadSummary
			} else {
				configured = PayloadFull
			}
		}
		policy = configured
	}
	currentPayloadPolicy.Store(policy)

	var handler slog.Handler
	if env == "production" {
		handler = slog.NewJSONHandler(writer, &slog.HandlerOptions{
			Level: level,
			// Stable production field names: timestamp/message instead of
			// slog's time/msg, with an RFC3339 timestamp.
			ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
				switch attr.Key {
				case slog.TimeKey:
					attr.Key = "timestamp"
					if t, ok := attr.Value.Any().(time.Time); ok {
						attr.Value = slog.StringValue(t.UTC().Format(time.RFC3339Nano))
					}
				case slog.MessageKey:
					attr.Key = "message"
				}
				return attr
			},
		})
	} else {
		handler = slog.NewJSONHandler(&prettyJSONWriter{out: writer}, &slog.HandlerOptions{
			Level:     level,
			AddSource: true,
			ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
				switch attr.Key {
				case slog.TimeKey:
					if t, ok := attr.Value.Any().(time.Time); ok {
						attr.Value = slog.StringValue(t.Format("15:04:05.000"))
					}
				case slog.MessageKey:
					attr.Key = "message"
				case slog.SourceKey:
					// A full path on every record buries the data; file:line is
					// enough to jump to the call site.
					if src, ok := attr.Value.Any().(*slog.Source); ok {
						attr.Value = slog.StringValue(fmt.Sprintf("%s:%d", filepath.Base(src.File), src.Line))
					}
				}
				return attr
			},
		})
	}

	return slog.New(handler).With("env", env), nil
}

// NormalizeEnvironment resolves the environment name the same way config does.
func NormalizeEnvironment(value string) string {
	env := strings.ToLower(strings.TrimSpace(value))
	if env == "" {
		env = strings.ToLower(strings.TrimSpace(os.Getenv("NODE_ENV")))
	}
	if env == "" {
		env = "development"
	}
	return env
}

// ParseLevel accepts the LOG_LEVEL values the application documents.
func ParseLevel(value string) (slog.Level, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = "info"
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.ToUpper(value))); err != nil {
		return 0, fmt.Errorf("parse log level: %w", err)
	}
	return level, nil
}

// prettyJSONWriter indents each record the JSON handler emits. Records are
// terminated by a newline, so buffering by line keeps concurrent producers
// from interleaving and needs no knowledge of the handler's internals.
type prettyJSONWriter struct {
	mu  sync.Mutex
	out io.Writer
	buf bytes.Buffer
}

func (p *prettyJSONWriter) Write(chunk []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.buf.Write(chunk)
	for {
		line, err := p.buf.ReadBytes('\n')
		if err != nil {
			// Incomplete record: put the read bytes back and wait for the rest.
			p.buf.Write(line)
			break
		}
		if err := p.writeRecord(line); err != nil {
			return len(chunk), err
		}
	}
	return len(chunk), nil
}

func (p *prettyJSONWriter) writeRecord(line []byte) error {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return nil
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, trimmed, "", "  "); err != nil {
		// Not JSON (a panic line, for example): keep it verbatim.
		pretty.Reset()
		pretty.Write(trimmed)
	}
	pretty.WriteByte('\n')
	_, err := p.out.Write(pretty.Bytes())
	return err
}

// ─── Correlation ─────────────────────────────────────────────────────────────

// Correlation carries the identifiers that tie one operation together. Only
// identifiers that exist at a stage are populated; every downstream logger
// adds the next one instead of generating an unrelated id.
type Correlation struct {
	RequestID     string
	TraceID       string
	CorrelationID string
	BatchID       string
	EventID       string
	BusinessID    string
	WorkflowID    string
	ExecutionID   string
	StepID        string
	ActionID      string
	WorkerID      string
}

func (c Correlation) attrs() []any {
	attrs := make([]any, 0, 20)
	add := func(key, value string) {
		if strings.TrimSpace(value) != "" {
			attrs = append(attrs, key, value)
		}
	}
	add("request_id", c.RequestID)
	add("trace_id", c.TraceID)
	add("correlation_id", c.CorrelationID)
	add("batch_id", c.BatchID)
	add("event_id", c.EventID)
	add("business_id", c.BusinessID)
	add("workflow_id", c.WorkflowID)
	add("execution_id", c.ExecutionID)
	add("step_id", c.StepID)
	add("action_id", c.ActionID)
	add("worker_id", c.WorkerID)
	return attrs
}

type state struct {
	logger *slog.Logger
	corr   Correlation
}

type stateKey struct{}

// WithLogger stores the base logger for this operation. Correlation fields are
// added by FromContext so they cannot be duplicated in the output.
func WithLogger(ctx context.Context, logger *slog.Logger) context.Context {
	current, _ := ctx.Value(stateKey{}).(*state)
	next := &state{logger: logger}
	if current != nil {
		next.corr = current.corr
	}
	return context.WithValue(ctx, stateKey{}, next)
}

// WithCorrelation merges non-empty identifiers into the context.
func WithCorrelation(ctx context.Context, corr Correlation) context.Context {
	current, _ := ctx.Value(stateKey{}).(*state)
	next := &state{}
	if current != nil {
		next.logger = current.logger
		next.corr = current.corr
	}
	merge := func(dst *string, value string) {
		if strings.TrimSpace(value) != "" {
			*dst = value
		}
	}
	merge(&next.corr.RequestID, corr.RequestID)
	merge(&next.corr.TraceID, corr.TraceID)
	merge(&next.corr.CorrelationID, corr.CorrelationID)
	merge(&next.corr.BatchID, corr.BatchID)
	merge(&next.corr.EventID, corr.EventID)
	merge(&next.corr.BusinessID, corr.BusinessID)
	merge(&next.corr.WorkflowID, corr.WorkflowID)
	merge(&next.corr.ExecutionID, corr.ExecutionID)
	merge(&next.corr.StepID, corr.StepID)
	merge(&next.corr.ActionID, corr.ActionID)
	merge(&next.corr.WorkerID, corr.WorkerID)
	return context.WithValue(ctx, stateKey{}, next)
}

// CorrelationFrom returns the identifiers attached to ctx.
func CorrelationFrom(ctx context.Context) Correlation {
	if current, ok := ctx.Value(stateKey{}).(*state); ok && current != nil {
		return current.corr
	}
	return Correlation{}
}

// HasLogger reports whether an operation logger was attached to ctx. Tests and
// background helpers use it to stay quiet when no logging was configured.
func HasLogger(ctx context.Context) bool {
	current, ok := ctx.Value(stateKey{}).(*state)
	return ok && current != nil && current.logger != nil
}

// FromContext returns the operation logger with its correlation fields. It
// never returns nil.
func FromContext(ctx context.Context) *slog.Logger {
	current, ok := ctx.Value(stateKey{}).(*state)
	if !ok || current == nil || current.logger == nil {
		return slog.Default().With(currentCorrelationArgs(ctx)...)
	}
	return current.logger.With(current.corr.attrs()...)
}

func currentCorrelationArgs(ctx context.Context) []any {
	return CorrelationFrom(ctx).attrs()
}

// EnsureTrace gives a background operation a trace id without inventing a new
// one on every call. HTTP-originated work already carries the request id.
func EnsureTrace(ctx context.Context) context.Context {
	corr := CorrelationFrom(ctx)
	if corr.TraceID != "" {
		return ctx
	}
	corr.TraceID = uuid.NewString()
	corr.CorrelationID = corr.TraceID
	return WithCorrelation(ctx, corr)
}

// NewID returns a random identifier for batches and workers.
func NewID() string { return uuid.NewString() }
