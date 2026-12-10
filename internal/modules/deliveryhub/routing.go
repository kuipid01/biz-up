package deliveryhub

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// DistanceProvider is the seam for a real routing service. Haversine is the
// default, so no key is needed for the product to work.
type DistanceProvider interface {
	DistanceKM(ctx context.Context, from, to Point) (float64, error)
}

// HaversineDistanceProvider is the shipped default.
type HaversineDistanceProvider struct{}

func (HaversineDistanceProvider) DistanceKM(_ context.Context, from, to Point) (float64, error) {
	return HaversineKM(from, to), nil
}

type distanceCacheEntry struct {
	km      float64
	expires time.Time
}

// CachedDistance keeps a routing answer for 24 hours. Two nearby pins share a
// rounded key, so a page refresh never spends another routing call.
type CachedDistance struct {
	provider DistanceProvider
	ttl      time.Duration
	mu       sync.Mutex
	entries  map[string]distanceCacheEntry
}

func NewCachedDistance(provider DistanceProvider) *CachedDistance {
	if provider == nil {
		provider = HaversineDistanceProvider{}
	}
	return &CachedDistance{
		provider: provider,
		ttl:      24 * time.Hour,
		entries:  map[string]distanceCacheEntry{},
	}
}

func (c *CachedDistance) DistanceKM(ctx context.Context, from, to Point) (float64, error) {
	key := distanceKey(from, to)
	c.mu.Lock()
	entry, ok := c.entries[key]
	c.mu.Unlock()
	if ok && time.Now().Before(entry.expires) {
		return entry.km, nil
	}
	km, err := c.provider.DistanceKM(ctx, from, to)
	if err != nil {
		return 0, err
	}
	c.mu.Lock()
	c.entries[key] = distanceCacheEntry{km: km, expires: time.Now().Add(c.ttl)}
	c.mu.Unlock()
	return km, nil
}

func distanceKey(from, to Point) string {
	return formatCoordinate(from) + "|" + formatCoordinate(to)
}

func formatCoordinate(p Point) string {
	// Five decimal places is about one metre.
	return fmt.Sprintf("%.5f,%.5f", p.Lat, p.Lng)
}
