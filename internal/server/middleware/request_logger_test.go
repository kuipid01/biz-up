package middleware

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/requestid"

	"github.com/kuipid01/bizup/internal/platform/observability"
)

func TestRequestLoggerPropagatesRequestIDToHandlers(t *testing.T) {
	var buffer bytes.Buffer
	logger, err := observability.New(observability.Options{
		Environment: "development",
		Level:       "debug",
		Writer:      &buffer,
		Payloads:    observability.PayloadOff,
	})
	if err != nil {
		t.Fatalf("new logger: %v", err)
	}

	var handlerRequestID, handlerTraceID string
	app := fiber.New()
	app.Use(requestid.New())
	app.Use(RequestLogger(logger))
	app.Get("/ping", func(c fiber.Ctx) error {
		correlation := observability.CorrelationFrom(c.Context())
		handlerRequestID = correlation.RequestID
		handlerTraceID = correlation.TraceID
		observability.FromContext(c.Context()).Info("handler ran")
		return c.SendString("ok")
	})

	response, err := app.Test(httptest.NewRequest("GET", "/ping", nil))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if response.StatusCode != fiber.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	header := response.Header.Get(fiber.HeaderXRequestID)
	if header == "" {
		t.Fatal("response is missing X-Request-ID")
	}
	if handlerRequestID != header {
		t.Fatalf("handler request id = %q, response header = %q", handlerRequestID, header)
	}
	if handlerTraceID != handlerRequestID {
		t.Fatalf("trace id = %q, want request id %q", handlerTraceID, handlerRequestID)
	}
	if !strings.Contains(buffer.String(), `"request_id": "`+header+`"`) {
		t.Fatalf("request log missing request id:\n%s", buffer.String())
	}
	if !strings.Contains(buffer.String(), "handler ran") {
		t.Fatalf("handler log missing from output:\n%s", buffer.String())
	}
}
