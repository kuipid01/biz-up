package logger

import (
	"log/slog"

	"github.com/kuipid01/bizup/internal/platform/observability"
)

// New builds the process logger. It is kept as the single entry point used by
// main and tests; handler selection and context helpers live in the
// observability package so no module creates its own competing logger.
func New(environment, configuredLevel string) (*slog.Logger, error) {
	return observability.New(observability.Options{
		Environment: environment,
		Level:       configuredLevel,
	})
}
