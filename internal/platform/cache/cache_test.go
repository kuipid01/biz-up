package cache

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

type trackingStore struct {
	mu         sync.Mutex
	inner      Store
	gets       int
	sets       int
	deletes    int
	setKeys    []string
	deleteKeys []string
	ttls       map[string]time.Duration
}

func newTrackingStore(inner Store) *trackingStore {
	return &trackingStore{inner: inner, ttls: map[string]time.Duration{}}
}

func (store *trackingStore) Get(ctx context.Context, key string) ([]byte, bool, error) {
	store.mu.Lock()
	store.gets++
	store.mu.Unlock()
	return store.inner.Get(ctx, key)
}

func (store *trackingStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	store.mu.Lock()
	store.sets++
	store.setKeys = append(store.setKeys, key)
	store.ttls[key] = ttl
	store.mu.Unlock()
	return store.inner.Set(ctx, key, value, ttl)
}

func (store *trackingStore) Delete(ctx context.Context, keys ...string) error {
	store.mu.Lock()
	store.deletes++
	store.deleteKeys = append(store.deleteKeys, keys...)
	store.mu.Unlock()
	return store.inner.Delete(ctx, keys...)
}

type failingStore struct{}

func (failingStore) Get(context.Context, string) ([]byte, bool, error) {
	return nil, false, errors.New("redis unavailable")
}

func (failingStore) Set(context.Context, string, []byte, time.Duration) error {
	return errors.New("redis unavailable")
}

func (failingStore) Delete(context.Context, ...string) error {
	return errors.New("redis unavailable")
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestMemoryStoreHonorsTTLAndDelete(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	if err := store.Set(ctx, "key", []byte("value"), 30*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	value, found, err := store.Get(ctx, "key")
	if err != nil || !found || string(value) != "value" {
		t.Fatalf("get = %q/%v/%v, want value/true/nil", value, found, err)
	}
	time.Sleep(50 * time.Millisecond)
	if _, found, _ := store.Get(ctx, "key"); found {
		t.Fatal("expired key was still returned")
	}
	if err := store.Set(ctx, "key", []byte("value"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, "key"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := store.Get(ctx, "key"); found {
		t.Fatal("deleted key was still returned")
	}
}

func TestLoadCachesHitsAndMisses(t *testing.T) {
	tracking := newTrackingStore(NewMemoryStore())
	client := NewClient(tracking, testLogger())
	ctx := context.Background()
	var calls int
	load := func(context.Context) (string, bool, error) {
		calls++
		return "value", true, nil
	}
	first, err := Load(ctx, client, "key", func(string) time.Duration { return time.Minute }, load)
	if err != nil || first != "value" || calls != 1 || tracking.sets != 1 {
		t.Fatalf("first load = %q calls=%d sets=%d err=%v", first, calls, tracking.sets, err)
	}
	second, err := Load(ctx, client, "key", func(string) time.Duration { return time.Minute }, load)
	if err != nil || second != "value" || calls != 1 {
		t.Fatalf("cache hit = %q calls=%d err=%v, want cached value and 1 loader call", second, calls, err)
	}
	if tracking.gets < 2 {
		t.Fatalf("cache gets = %d, want at least 2", tracking.gets)
	}
	client.Delete(ctx, "key")
	if _, err := Load(ctx, client, "key", func(string) time.Duration { return time.Minute }, load); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("loader calls after delete = %d, want 2", calls)
	}
}

func TestLoadCollapsesConcurrentMisses(t *testing.T) {
	tracking := newTrackingStore(NewMemoryStore())
	client := NewClient(tracking, testLogger())
	ctx := context.Background()
	var calls int32
	load := func(context.Context) (string, bool, error) {
		atomic.AddInt32(&calls, 1)
		time.Sleep(30 * time.Millisecond)
		return "value", true, nil
	}
	var wait sync.WaitGroup
	for index := 0; index < 20; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			value, err := Load(ctx, client, "shared", func(string) time.Duration { return time.Minute }, load)
			if err != nil || value != "value" {
				t.Errorf("load = %q/%v", value, err)
			}
		}()
	}
	wait.Wait()
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("loader calls = %d, want 1 collapsed load", got)
	}
	if tracking.sets != 1 {
		t.Fatalf("cache writes = %d, want 1", tracking.sets)
	}
}

func TestLoadFallsBackWhenCacheFails(t *testing.T) {
	client := NewClient(failingStore{}, testLogger())
	ctx := context.Background()
	var calls int
	value, err := Load(ctx, client, "key", func(string) time.Duration { return time.Minute }, func(context.Context) (string, bool, error) {
		calls++
		return "database", true, nil
	})
	if err != nil || value != "database" || calls != 1 {
		t.Fatalf("fallback load = %q calls=%d err=%v", value, calls, err)
	}
	client.Delete(ctx, "key")
	_, err = Load(ctx, client, "key", func(string) time.Duration { return time.Minute }, func(context.Context) (string, bool, error) {
		return "", false, errors.New("database failed")
	})
	if err == nil {
		t.Fatal("loader error was swallowed")
	}
}

func TestLoadCapsTTLAndSkipsNonCacheableValues(t *testing.T) {
	tracking := newTrackingStore(NewMemoryStore())
	client := NewClient(tracking, testLogger())
	ctx := context.Background()
	if _, err := Load(ctx, client, "long", func(string) time.Duration { return 99 * time.Hour }, func(context.Context) (string, bool, error) {
		return "value", true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := tracking.ttls["long"]; got != MaxTTL {
		t.Fatalf("ttl = %v, want capped at %v", got, MaxTTL)
	}
	if _, err := Load(ctx, client, "missing", func(string) time.Duration { return time.Minute }, func(context.Context) (string, bool, error) {
		return "", false, nil
	}); err != nil {
		t.Fatal(err)
	}
	if tracking.sets != 1 {
		t.Fatalf("cache writes = %d, want 1 (non-cacheable value must not be stored)", tracking.sets)
	}
	if MembershipTTL > MaxTTL {
		t.Fatalf("MembershipTTL %v exceeds MaxTTL %v", MembershipTTL, MaxTTL)
	}
	if got := SubscriptionKey(uuid.MustParse("11111111-1111-1111-1111-111111111111")); got != "business:subscription:11111111-1111-1111-1111-111111111111" {
		t.Fatalf("subscription key = %q", got)
	}
	if got := MembershipKey(
		uuid.MustParse("11111111-1111-1111-1111-111111111111"),
		uuid.MustParse("22222222-2222-2222-2222-222222222222"),
	); got != "business:membership:11111111-1111-1111-1111-111111111111:user:22222222-2222-2222-2222-222222222222" {
		t.Fatalf("membership key = %q", got)
	}
}

func TestNewClientFromURLFallsBackWhenRedisUnreachable(t *testing.T) {
	client := NewClientFromURL("redis://127.0.0.1:1/0", testLogger())
	if _, ok := client.Store().(*MemoryStore); !ok {
		t.Fatalf("store = %T, want in-process fallback", client.Store())
	}
	if _, err := Load(context.Background(), client, "key", func(string) time.Duration { return time.Minute }, func(context.Context) (string, bool, error) {
		return "ok", true, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRedisStoreRoundTripAndLocking(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("REDIS_TEST_URL"))
	if url == "" {
		url = "redis://127.0.0.1:6379/15"
	}
	store, err := NewRedisStore(url)
	if err != nil {
		t.Skipf("redis unavailable, skipping shared cache test: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	key := "test:cache:" + uuid.NewString()
	t.Cleanup(func() { _ = store.Delete(context.Background(), key) })

	if err := store.Set(ctx, key, []byte(`"value"`), time.Minute); err != nil {
		t.Fatal(err)
	}
	value, found, err := store.Get(ctx, key)
	if err != nil || !found || string(value) != `"value"` {
		t.Fatalf("redis get = %q/%v/%v", value, found, err)
	}
	if ttl := store.client.TTL(ctx, key).Val(); ttl <= 0 || ttl > time.Minute {
		t.Fatalf("redis ttl = %v, want (0, 1m]", ttl)
	}
	if err := store.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := store.Get(ctx, key); found {
		t.Fatal("redis key still present after delete")
	}

	lockKey := "test:lock:" + uuid.NewString()
	token, acquired, err := store.Acquire(ctx, lockKey, time.Second)
	if err != nil || !acquired || token == "" {
		t.Fatalf("acquire = %q/%v/%v", token, acquired, err)
	}
	if _, second, _ := store.Acquire(ctx, lockKey, time.Second); second {
		t.Fatal("second lock acquisition succeeded while held")
	}
	if err := store.Release(ctx, lockKey, "wrong-token"); err != nil {
		t.Fatal(err)
	}
	if _, acquiredByOther, _ := store.Acquire(ctx, lockKey, time.Second); acquiredByOther {
		t.Fatal("wrong token released the lock")
	}
	if err := store.Release(ctx, lockKey, token); err != nil {
		t.Fatal(err)
	}
	if _, again, _ := store.Acquire(ctx, lockKey, time.Second); !again {
		t.Fatal("lock was not released")
	}
}
