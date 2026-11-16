package cache

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func redisPair(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	mr := miniredis.RunT(t)
	return mr, redis.NewClient(&redis.Options{Addr: mr.Addr()})
}

func TestCaches(t *testing.T) {
	_, rc := redisPair(t)
	exp := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]Cache{"redis": NewRedisCache(rc), "memory": NewMemoryCache()} {
		ctx := context.Background()
		c.Set(ctx, "abc", Entry{URL: "https://x.io", LinkID: 42, ExpiresAt: &exp}, time.Minute)
		e, ok := c.Get(ctx, "abc")
		if !ok || e.URL != "https://x.io" || e.LinkID != 42 || !e.ExpiresAt.Equal(exp) {
			t.Errorf("%s: got %+v %v", name, e, ok)
		}
		c.Set(ctx, "nope", Entry{Missing: true}, time.Minute)
		if e, ok := c.Get(ctx, "nope"); !ok || !e.Missing {
			t.Errorf("%s: negative entry not cached", name)
		}
		// a negative entry replaced by a real one must not keep the "missing" flag
		c.Set(ctx, "nope", Entry{URL: "https://y.io", LinkID: 7}, time.Minute)
		if e, _ := c.Get(ctx, "nope"); e.Missing || e.URL != "https://y.io" {
			t.Errorf("%s: stale negative flag: %+v", name, e)
		}
		c.Delete(ctx, "abc")
		if _, ok := c.Get(ctx, "abc"); ok {
			t.Errorf("%s: delete", name)
		}
	}
}

func TestRedisCacheTTL(t *testing.T) {
	mr, rc := redisPair(t)
	c := NewRedisCache(rc)
	c.Set(context.Background(), "k", Entry{URL: "https://x.io", LinkID: 1}, 30*time.Second)
	mr.FastForward(31 * time.Second)
	if _, ok := c.Get(context.Background(), "k"); ok {
		t.Error("entry should have expired")
	}
}

func TestLimiters(t *testing.T) {
	_, rc := redisPair(t)
	for name, l := range map[string]Limiter{"redis": NewRedisLimiter(rc), "memory": NewMemoryLimiter()} {
		allowed := 0
		for i := 0; i < 8; i++ {
			if ok, _, _ := l.Allow(context.Background(), "k:"+name, 5, time.Hour); ok {
				allowed++
			}
		}
		if allowed != 5 {
			t.Errorf("%s: allowed %d of 8 with limit 5", name, allowed)
		}
		if ok, _, _ := l.Allow(context.Background(), "other:"+name, 5, time.Hour); !ok {
			t.Errorf("%s: keys must be independent", name)
		}
	}
}

func TestRedisLimiterFailsOpen(t *testing.T) {
	mr, rc := redisPair(t)
	mr.Close()
	if ok, _, _ := NewRedisLimiter(rc).Allow(context.Background(), "k", 1, time.Minute); !ok {
		t.Error("a Redis outage must not block the API")
	}
}
