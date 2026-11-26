package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

func jsonBytes(v any) ([]byte, error) {
	return json.Marshal(v)
}

// StartDispatcher runs the outbox consumer until ctx is cancelled. Processing
// is idempotent: the unique (event_id, workflow_id) index prevents duplicate
// executions when a poller retries an event.
func (s *Service) StartDispatcher(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				func() {
					defer func() {
						if r := recover(); r != nil {
							s.logger.With("service", "workflows").Error("Automation dispatcher panic",
								"event", "dispatcher.panic",
								errorGroup("panic", fmt.Sprint(r), false),
							)
						}
					}()
					if _, err := s.ProcessPendingEvents(ctx, 20); err != nil {
						s.logger.With("service", "workflows").Error("Automation dispatcher poll failed",
							"event", "dispatcher.poll_failed",
							errorGroup("poll_failed", err.Error(), true),
						)
					}
				}()
			}
		}
	}()
}
