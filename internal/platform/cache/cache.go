// Package cache provides the shared Redis cache used for business membership
// and business subscription entitlement lookups. A cache failure never grants
// access: the client falls back to the database loader when Redis fails.
package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"
)

const (
	// MaxTTL is the longest time authorization data may stay cached.
	MaxTTL = 5 * time.Hour
	// MembershipTTL is how long a resolved membership and its permissions are
	// cached. Staff and role changes delete the key before this time passes.
	MembershipTTL = time.Hour
	// SubscriptionTTL is the default cache time for a live business
	// subscription. The actual TTL is clamped to the end of the billing period.
	SubscriptionTTL = time.Hour
	// InactiveSubscriptionTTL keeps a lapsed subscription cached only briefly
	// so a renewal becomes visible quickly even if invalidation is missed.
	InactiveSubscriptionTTL = 30 * time.Second

	lockTTL = 5 * time.Second
)

// Store is the small key-value contract shared by Redis and the in-process
// fallback used in development and tests.
type Store interface {
	Get(ctx context.Context, key string) ([]byte, bool, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	Delete(ctx context.Context, keys ...string) error
}

// Locker is implemented by stores that can hold a short distributed fill lock
// to protect the database from a cache stampede.
type Locker interface {
	Acquire(ctx context.Context, key string, ttl time.Duration) (token string, acquired bool, err error)
	Release(ctx context.Context, key, token string) error
}

// Client wraps a Store with JSON encoding, single-flight collapsing and
// database fallback. A nil or failing store never blocks a request.
type Client struct {
	store  Store
	logger *slog.Logger
	group  singleflight.Group
}

func NewClient(store Store, logger *slog.Logger) *Client {
	if store == nil {
		store = NewMemoryStore()
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{store: store, logger: logger}
}

// NewClientFromURL connects to Redis when url is set. When Redis is missing or
// unreachable it logs a warning and uses the in-process store so authentication
// still works from the database.
func NewClientFromURL(url string, logger *slog.Logger) *Client {
	if logger == nil {
		logger = slog.Default()
	}
	url = strings.TrimSpace(url)
	if url == "" {
		logger.Info("authorization cache uses in-process memory", "reason", "REDIS_URL is not set")
		return NewClient(NewMemoryStore(), logger)
	}
	store, err := NewRedisStore(url)
	if err != nil {
		logger.Warn("authorization cache redis unavailable; using in-process memory", "error", err)
		return NewClient(NewMemoryStore(), logger)
	}
	logger.Info("authorization cache uses shared redis")
	return NewClient(store, logger)
}

// Store exposes the backing store for health checks and tests.
func (client *Client) Store() Store {
	if client == nil {
		return nil
	}
	return client.store
}

// Load returns the cached JSON value for key. On a miss it runs load once per
// process (and under a shared Redis lock when supported). load returns
// cacheable=false for results that must not be stored, such as "no membership".
func Load[T any](
	ctx context.Context,
	client *Client,
	key string,
	ttlFor func(T) time.Duration,
	load func(context.Context) (T, bool, error),
) (T, error) {
	var zero T
	if client == nil || client.store == nil {
		value, _, err := load(ctx)
		return value, err
	}
	if value, ok := getValue[T](client, ctx, key); ok {
		return value, nil
	}
	result, err, _ := client.group.Do(key, func() (any, error) {
		if value, ok := getValue[T](client, ctx, key); ok {
			return value, nil
		}
		release := client.acquireLock(ctx, key)
		if release == nil {
			// Another process holds the fill lock. Wait briefly for it to
			// publish the value, then load from the database instead of
			// blocking the request behind a slow lock holder.
			for attempt := 0; attempt < 10; attempt++ {
				select {
				case <-ctx.Done():
					return zero, ctx.Err()
				case <-time.After(30 * time.Millisecond):
				}
				if value, ok := getValue[T](client, ctx, key); ok {
					return value, nil
				}
			}
		} else {
			defer release()
			if value, ok := getValue[T](client, ctx, key); ok {
				return value, nil
			}
		}
		value, cacheable, err := load(ctx)
		if err != nil {
			return zero, err
		}
		if cacheable {
			var ttl time.Duration
			if ttlFor != nil {
				ttl = ttlFor(value)
			}
			if ttl > MaxTTL {
				ttl = MaxTTL
			}
			if ttl > 0 {
				client.set(ctx, key, value, ttl)
			}
		}
		return value, nil
	})
	if err != nil {
		return zero, err
	}
	return result.(T), nil
}

// Delete removes the keys. Failures are logged and ignored because invalidation
// is also bounded by the short cache TTLs; the next read still uses the
// database if the cache is unavailable.
func (client *Client) Delete(ctx context.Context, keys ...string) {
	if client == nil || client.store == nil || len(keys) == 0 {
		return
	}
	if err := client.store.Delete(context.WithoutCancel(ctx), keys...); err != nil {
		client.logger.Warn("cache invalidation failed", "keys", strings.Join(keys, ","), "error", err)
	}
}

func getValue[T any](client *Client, ctx context.Context, key string) (T, bool) {
	var value T
	raw, found, err := client.store.Get(ctx, key)
	if err != nil {
		client.logger.Warn("cache read failed; using database", "key", key, "error", err)
		return value, false
	}
	if !found || len(raw) == 0 {
		return value, false
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		client.logger.Warn("cache value is unreadable; using database", "key", key, "error", err)
		return value, false
	}
	return value, true
}

func (client *Client) set(ctx context.Context, key string, value any, ttl time.Duration) {
	raw, err := json.Marshal(value)
	if err != nil {
		client.logger.Warn("cache value could not be encoded", "key", key, "error", err)
		return
	}
	if err := client.store.Set(ctx, key, raw, ttl); err != nil {
		client.logger.Warn("cache write failed", "key", key, "error", err)
	}
}

// acquireLock returns a release function when this caller owns the fill lock.
// It returns nil when another process owns the lock, and a no-op release when
// the store has no locking support or the lock call failed.
func (client *Client) acquireLock(ctx context.Context, key string) func() {
	locker, ok := client.store.(Locker)
	if !ok {
		return func() {}
	}
	lockKey := "cache-lock:" + key
	token, acquired, err := locker.Acquire(ctx, lockKey, lockTTL)
	if err != nil {
		client.logger.Warn("cache lock failed; loading from database", "key", key, "error", err)
		return func() {}
	}
	if !acquired {
		return nil
	}
	return func() {
		if err := locker.Release(context.WithoutCancel(ctx), lockKey, token); err != nil {
			client.logger.Warn("cache lock release failed", "key", key, "error", err)
		}
	}
}

func MembershipKey(businessID, userID uuid.UUID) string {
	return fmt.Sprintf("business:membership:%s:user:%s", businessID.String(), userID.String())
}

func SubscriptionKey(businessID uuid.UUID) string {
	return fmt.Sprintf("business:subscription:%s", businessID.String())
}
