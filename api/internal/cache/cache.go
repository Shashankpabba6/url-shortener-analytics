// Package cache holds the redirect cache and the rate limiter, backed by Redis or, for local
// dev and single-instance deployments, by memory.
package cache

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Entry is a cached lookup. Missing=true is a *negative* cache entry, so a burst of hits on a
// non-existent code doesn't turn into a burst of database queries.
type Entry struct {
	URL       string
	ExpiresAt *time.Time
	LinkID    int64
	Missing   bool
}

type Cache interface {
	Get(ctx context.Context, code string) (Entry, bool)
	Set(ctx context.Context, code string, e Entry, ttl time.Duration)
	Delete(ctx context.Context, code string)
}

type Limiter interface {
	// Allow counts one request for key in a fixed window and says whether it's within limit.
	Allow(ctx context.Context, key string, limit int, window time.Duration) (ok bool, remaining int, reset time.Duration)
}

// ---------------- Redis ----------------

type RedisCache struct{ c *redis.Client }

func NewRedis(url string) (*redis.Client, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, err
	}
	return redis.NewClient(opt), nil
}

func NewRedisCache(c *redis.Client) *RedisCache { return &RedisCache{c} }

func (r *RedisCache) Get(ctx context.Context, code string) (Entry, bool) {
	m, err := r.c.HGetAll(ctx, "link:"+code).Result()
	if err != nil || len(m) == 0 {
		return Entry{}, false // a cache error is a miss, never a failure
	}
	if m["missing"] == "1" {
		return Entry{Missing: true}, true
	}
	e := Entry{URL: m["url"]}
	if v := m["exp"]; v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			e.ExpiresAt = &t
		}
	}
	id, err := strconv.ParseInt(m["id"], 10, 64)
	if err != nil {
		return Entry{}, false
	}
	e.LinkID = id
	return e, true
}

func (r *RedisCache) Set(ctx context.Context, code string, e Entry, ttl time.Duration) {
	key := "link:" + code
	fields := map[string]any{"url": e.URL, "id": e.LinkID, "missing": "0", "exp": ""}
	if e.Missing {
		fields = map[string]any{"missing": "1"}
	} else if e.ExpiresAt != nil {
		fields["exp"] = e.ExpiresAt.UTC().Format(time.RFC3339)
	}
	pipe := r.c.TxPipeline()
	pipe.Del(ctx, key)
	pipe.HSet(ctx, key, fields)
	pipe.Expire(ctx, key, ttl)
	_, _ = pipe.Exec(ctx)
}

func (r *RedisCache) Delete(ctx context.Context, code string) { r.c.Del(ctx, "link:"+code) }

type RedisLimiter struct{ c *redis.Client }

func NewRedisLimiter(c *redis.Client) *RedisLimiter { return &RedisLimiter{c} }

func (r *RedisLimiter) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, int, time.Duration) {
	bucket := time.Now().UnixNano() / int64(window)
	k := "rl:" + key + ":" + strconv.FormatInt(bucket, 10)
	pipe := r.c.TxPipeline()
	incr := pipe.Incr(ctx, k)
	pipe.Expire(ctx, k, window)
	if _, err := pipe.Exec(ctx); err != nil {
		return true, limit, window // fail open: a Redis blip shouldn't take the API down
	}
	n := int(incr.Val())
	reset := time.Duration(int64(window) - time.Now().UnixNano()%int64(window))
	return n <= limit, max(0, limit-n), reset
}

// ---------------- memory ----------------

type memItem struct {
	e   Entry
	exp time.Time
}

type MemoryCache struct {
	mu sync.RWMutex
	m  map[string]memItem
}

func NewMemoryCache() *MemoryCache { return &MemoryCache{m: map[string]memItem{}} }

func (c *MemoryCache) Get(_ context.Context, code string) (Entry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	it, ok := c.m[code]
	if !ok || time.Now().After(it.exp) {
		return Entry{}, false
	}
	return it.e, true
}

func (c *MemoryCache) Set(_ context.Context, code string, e Entry, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[code] = memItem{e, time.Now().Add(ttl)}
}

func (c *MemoryCache) Delete(_ context.Context, code string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, code)
}

type MemoryLimiter struct {
	mu sync.Mutex
	m  map[string]int
}

func NewMemoryLimiter() *MemoryLimiter { return &MemoryLimiter{m: map[string]int{}} }

func (l *MemoryLimiter) Allow(_ context.Context, key string, limit int, window time.Duration) (bool, int, time.Duration) {
	now := time.Now().UnixNano()
	k := key + ":" + strconv.FormatInt(now/int64(window), 10)
	l.mu.Lock()
	l.m[k]++
	n := l.m[k]
	if len(l.m) > 100000 { // crude cleanup; old windows are never read again
		l.m = map[string]int{k: n}
	}
	l.mu.Unlock()
	return n <= limit, max(0, limit-n), time.Duration(int64(window) - now%int64(window))
}
