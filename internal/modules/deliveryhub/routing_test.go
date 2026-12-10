package deliveryhub

import (
	"context"
	"errors"
	"testing"
)

type countingDistance struct {
	calls int
	err   error
}

func (c *countingDistance) DistanceKM(context.Context, Point, Point) (float64, error) {
	c.calls++
	if c.err != nil {
		return 0, c.err
	}
	return 7, nil
}

func TestCachedDistanceCachesForADay(t *testing.T) {
	counter := &countingDistance{}
	cached := NewCachedDistance(counter)
	from := Point{Lat: 6.5, Lng: 3.3}
	to := Point{Lat: 6.6, Lng: 3.4}
	for i := 0; i < 3; i++ {
		km, err := cached.DistanceKM(context.Background(), from, to)
		if err != nil || km != 7 {
			t.Fatalf("distance = %v, %v", km, err)
		}
	}
	if counter.calls != 1 {
		t.Fatalf("provider called %d times, want 1", counter.calls)
	}
}

func TestCachedDistanceDoesNotCacheFailures(t *testing.T) {
	counter := &countingDistance{err: errors.New("down")}
	cached := NewCachedDistance(counter)
	_, _ = cached.DistanceKM(context.Background(), Point{Lat: 1, Lng: 1}, Point{Lat: 2, Lng: 2})
	_, _ = cached.DistanceKM(context.Background(), Point{Lat: 1, Lng: 1}, Point{Lat: 2, Lng: 2})
	if counter.calls != 2 {
		t.Fatalf("provider called %d times, want 2", counter.calls)
	}
}
