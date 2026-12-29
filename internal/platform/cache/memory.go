package cache

import (
	"context"
	"sync"
	"time"
)

type memoryEntry struct {
	value   []byte
	expires time.Time
}

// MemoryStore is the in-process fallback used in development and tests. It is
// not shared between API instances; production uses Redis.
type MemoryStore struct {
	mu      sync.RWMutex
	entries map[string]memoryEntry
	now     func() time.Time
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{entries: map[string]memoryEntry{}, now: time.Now}
}

func (store *MemoryStore) Get(_ context.Context, key string) ([]byte, bool, error) {
	store.mu.RLock()
	entry, ok := store.entries[key]
	store.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	if !store.now().Before(entry.expires) {
		store.mu.Lock()
		delete(store.entries, key)
		store.mu.Unlock()
		return nil, false, nil
	}
	return append([]byte(nil), entry.value...), true, nil
}

func (store *MemoryStore) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.entries[key] = memoryEntry{
		value:   append([]byte(nil), value...),
		expires: store.now().Add(ttl),
	}
	return nil
}

func (store *MemoryStore) Delete(_ context.Context, keys ...string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, key := range keys {
		delete(store.entries, key)
	}
	return nil
}
