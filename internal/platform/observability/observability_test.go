package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestProductionLoggerWritesAggregationFields(t *testing.T) {
	var buffer bytes.Buffer
	logger, err := New(Options{
		Environment: "production",
		Level:       "info",
		Writer:      &buffer,
		Payloads:    PayloadSummary,
	})
	if err != nil {
		t.Fatalf("new logger: %v", err)
	}

	logger.With("module", "workflows").Info("event received",
		"event_id", "evt_123",
		"event_type", "order.created",
		"business_id", "biz_123",
	)

	var record map[string]any
	if err := json.Unmarshal(buffer.Bytes(), &record); err != nil {
		t.Fatalf("decode JSON log %q: %v", buffer.String(), err)
	}
	for _, key := range []string{"timestamp", "level", "message", "module", "env", "event_id", "event_type", "business_id"} {
		if _, ok := record[key]; !ok {
			t.Fatalf("missing %q in JSON log: %s", key, buffer.String())
		}
	}
	if record["level"] != "INFO" {
		t.Fatalf("level = %v, want INFO", record["level"])
	}
	if record["message"] != "event received" {
		t.Fatalf("message = %v", record["message"])
	}
	if _, ok := record["msg"]; ok {
		t.Fatalf("legacy msg key should be renamed: %s", buffer.String())
	}
}

func TestDevelopmentLoggerWritesIndentedJSONRecords(t *testing.T) {
	var buffer bytes.Buffer
	logger, err := New(Options{
		Environment: "development",
		Level:       "debug",
		Writer:      &buffer,
		Payloads:    PayloadFull,
	})
	if err != nil {
		t.Fatalf("new logger: %v", err)
	}

	logger.With("service", "workflows").Info("Action failed",
		"event", "action.failed",
		slog.Group("action", "id", "action_1", "type", "action_notify_merchant"),
		slog.Group("error", "code", "NO_RECIPIENT", "message", "No recipient configured or available", "retryable", false),
	)

	output := buffer.String()
	if !strings.HasPrefix(output, "{\n") {
		t.Fatalf("development record is not indented JSON:\n%s", output)
	}
	for _, want := range []string{
		"\n  \"level\": \"INFO\"",
		"\n  \"service\": \"workflows\"",
		"\n  \"event\": \"action.failed\"",
		"observability_test.go:",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("development output missing %q:\n%s", want, output)
		}
	}

	var record map[string]any
	if err := json.Unmarshal([]byte(output), &record); err != nil {
		t.Fatalf("decode pretty JSON %q: %v", output, err)
	}
	timeText, _ := record["time"].(string)
	if _, err := time.Parse("15:04:05.000", timeText); err != nil {
		t.Fatalf("time %q is not HH:MM:SS.mmm: %v", timeText, err)
	}
	if record["message"] != "Action failed" {
		t.Fatalf("message = %v", record["message"])
	}
	action, ok := record["action"].(map[string]any)
	if !ok || action["id"] != "action_1" {
		t.Fatalf("action group missing: %v", record)
	}
	errorDetail, ok := record["error"].(map[string]any)
	if !ok || errorDetail["code"] != "NO_RECIPIENT" {
		t.Fatalf("error group missing: %v", record)
	}

	// A second record must be its own object, not appended to the first.
	logger.Info("Automation batch completed", "event", "batch.completed")
	decoder := json.NewDecoder(strings.NewReader(buffer.String()))
	records := 0
	for {
		var next map[string]any
		if err := decoder.Decode(&next); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("decode record %d: %v\n%s", records+1, err, buffer.String())
		}
		records++
	}
	if records != 2 {
		t.Fatalf("expected two separate JSON records, got %d:\n%s", records, buffer.String())
	}
}

func TestCorrelationPropagatesThroughContext(t *testing.T) {
	var buffer bytes.Buffer
	logger, err := New(Options{Environment: "production", Level: "info", Writer: &buffer})
	if err != nil {
		t.Fatalf("new logger: %v", err)
	}

	ctx := WithLogger(context.Background(), logger)
	ctx = WithCorrelation(ctx, Correlation{RequestID: "req_1", TraceID: "trace_1"})
	ctx = WithCorrelation(ctx, Correlation{EventID: "evt_1", BusinessID: "biz_1"})
	FromContext(ctx).Info("event persisted")

	var record map[string]any
	if err := json.Unmarshal(buffer.Bytes(), &record); err != nil {
		t.Fatalf("decode log: %v", err)
	}
	if record["request_id"] != "req_1" || record["trace_id"] != "trace_1" ||
		record["event_id"] != "evt_1" || record["business_id"] != "biz_1" {
		t.Fatalf("correlation fields missing: %v", record)
	}
	// A second read must not duplicate fields or generate a new trace.
	FromContext(ctx).Info("second line")
	lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected two log lines, got %d", len(lines))
	}
}

func TestEnsureTraceIsStable(t *testing.T) {
	ctx := EnsureTrace(context.Background())
	first := CorrelationFrom(ctx).TraceID
	if first == "" {
		t.Fatal("expected a generated trace id")
	}
	second := CorrelationFrom(EnsureTrace(ctx)).TraceID
	if first != second {
		t.Fatalf("trace id changed: %s -> %s", first, second)
	}
}

func TestSensitiveDataIsMasked(t *testing.T) {
	if got := MaskPhone("+2348012345678"); got != "+234*******678" {
		t.Fatalf("MaskPhone = %q", got)
	}
	if got := MaskEmail("ada@example.com"); got != "a***@example.com" {
		t.Fatalf("MaskEmail = %q", got)
	}
	if got := MaskRecipient("ada@example.com"); got != "a***@example.com" {
		t.Fatalf("MaskRecipient(email) = %q", got)
	}
	if got := MaskRecipient("+2348012345678"); got != "+234*******678" {
		t.Fatalf("MaskRecipient(phone) = %q", got)
	}

	sanitized := SanitizeMap(map[string]any{
		"customer_phone": "+2348012345678",
		"customer_email": "ada@example.com",
		"api_key":        "sk_live_secret",
		"authorization":  "Bearer abc",
		"order": map[string]any{
			"number": "ORD-1",
			"token":  "abc",
		},
	})
	if sanitized["customer_phone"] != "+234*******678" {
		t.Fatalf("phone not masked: %v", sanitized["customer_phone"])
	}
	if sanitized["customer_email"] != "a***@example.com" {
		t.Fatalf("email not masked: %v", sanitized["customer_email"])
	}
	if sanitized["api_key"] != redacted || sanitized["authorization"] != redacted {
		t.Fatalf("secrets not redacted: %v", sanitized)
	}
	nested := sanitized["order"].(map[string]any)
	if nested["token"] != redacted {
		t.Fatalf("nested secret not redacted: %v", nested)
	}
}

func TestRedactTextMasksDatabaseErrorValues(t *testing.T) {
	got := RedactText(`duplicate key value violates unique constraint (email)=(ada@example.com) phone=+2348012345678`)
	if strings.Contains(got, "ada@example.com") || strings.Contains(got, "2348012345678") {
		t.Fatalf("sensitive values leaked: %s", got)
	}
}

func TestPayloadPolicyControlsDetail(t *testing.T) {
	payload := map[string]any{
		"order": map[string]any{
			"id":             "order_1",
			"customer_phone": "+2348012345678",
			"items":          []any{map[string]any{"name": "Shoe"}},
		},
	}

	if _, err := New(Options{Environment: "production", Level: "info", Writer: &bytes.Buffer{}, Payloads: PayloadOff}); err != nil {
		t.Fatal(err)
	}
	if got := PayloadForLog(payload); got != nil {
		t.Fatalf("off policy should omit payload, got %v", got)
	}

	if _, err := New(Options{Environment: "production", Level: "info", Writer: &bytes.Buffer{}, Payloads: PayloadSummary}); err != nil {
		t.Fatal(err)
	}
	summary := PayloadForLog(payload).(map[string]any)
	order := summary["order"].(map[string]any)
	if order["customer_phone"] != "+234*******678" {
		t.Fatalf("summary leaked phone: %v", order)
	}
	if order["items"] != "[list:1]" {
		t.Fatalf("summary should collapse lists, got %v", order["items"])
	}

	if _, err := New(Options{Environment: "development", Level: "debug", Writer: &bytes.Buffer{}, Payloads: PayloadFull}); err != nil {
		t.Fatal(err)
	}
	full := PayloadForLog(payload).(map[string]any)["order"].(map[string]any)
	if full["items"] == nil || full["items"] == "[list:1]" {
		t.Fatalf("full policy should keep structure: %v", full)
	}
}

func TestParseLevelRejectsUnknownValues(t *testing.T) {
	if _, err := New(Options{Environment: "development", Level: "verbose", Writer: &bytes.Buffer{}}); err == nil {
		t.Fatal("expected an error for an unknown level")
	}
	if _, err := New(Options{Environment: "development", Level: "warn", Writer: &bytes.Buffer{}}); err != nil {
		t.Fatalf("warn level rejected: %v", err)
	}
}
