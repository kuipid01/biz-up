package conversations

import (
	"sync"
	"time"

	"github.com/google/uuid"
)

// Event is a persisted conversation change published after the database write
// succeeds. WebSocket/SSE delivery is therefore an optimization, never the
// source of truth.
type Event struct {
	Type           string    `json:"type"`
	ConversationID uuid.UUID `json:"conversation_id"`
	Data           any       `json:"data,omitempty"`
	OccurredAt     time.Time `json:"occurred_at"`
}

type Hub struct {
	mu          sync.RWMutex
	subscribers map[uuid.UUID]map[chan Event]struct{}
}

func NewHub() *Hub {
	return &Hub{subscribers: make(map[uuid.UUID]map[chan Event]struct{})}
}

func (h *Hub) Subscribe(conversationID uuid.UUID) (<-chan Event, func()) {
	channel := make(chan Event, 32)
	h.mu.Lock()
	if h.subscribers[conversationID] == nil {
		h.subscribers[conversationID] = make(map[chan Event]struct{})
	}
	h.subscribers[conversationID][channel] = struct{}{}
	h.mu.Unlock()

	return channel, func() {
		h.mu.Lock()
		if subscribers := h.subscribers[conversationID]; subscribers != nil {
			delete(subscribers, channel)
			if len(subscribers) == 0 {
				delete(h.subscribers, conversationID)
			}
		}
		h.mu.Unlock()
	}
}

func (h *Hub) Publish(event Event) {
	if event.OccurredAt.IsZero() {
		event.OccurredAt = time.Now().UTC()
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for channel := range h.subscribers[event.ConversationID] {
		select {
		case channel <- event:
		default:
			// A slow stream must not block a database-backed write. The client
			// reconnects and reloads the authoritative snapshot.
		}
	}
}
