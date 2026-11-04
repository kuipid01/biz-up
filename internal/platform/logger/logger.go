package logger

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
)

func New(environment, configuredLevel string) (*slog.Logger, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.ToUpper(configuredLevel))); err != nil {
		return nil, fmt.Errorf("parse log level: %w", err)
	}

	var handler slog.Handler

	options := &slog.HandlerOptions{Level: level}
	if strings.EqualFold(environment, "production") {
		handler = slog.NewJSONHandler(os.Stdout, options)
	} else {
		handler = slog.NewTextHandler(os.Stdout, options)
	}

	return slog.New(handler), nil
}
