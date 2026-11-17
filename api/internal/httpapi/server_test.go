package httpapi

// Integration tests against a real Postgres. Set TEST_DATABASE_URL to run them
// (docker compose does; `go test ./...` without it skips this file's tests).

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/analytics"
	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/cache"
	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/store"
)

const key = "test-key-123"

type env struct {
	h   http.Handler
	st  *store.Store
	rec *analytics.Recorder
	c   cache.Cache
}

func setup(t *testing.T, limit int) *env {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Exec(ctx, `DROP TABLE IF EXISTS clicks, links, api_keys, _migrations`)
	conn.Close(ctx)
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureAPIKey(ctx, "test", key); err != nil {
		t.Fatal(err)
	}
	rec := analytics.NewRecorder(st, 1000, 100, 50*time.Millisecond)
	c := cache.NewMemoryCache()
	s := New(Config{PublicBaseURL: "https://sho.rt", VisitorSalt: "s", CreateLimit: limit, CreateWindow: time.Minute,
		CacheTTL: time.Hour, NegativeTTL: time.Minute}, st, c, cache.NewMemoryLimiter(), rec)
	t.Cleanup(func() { rec.Close(); st.Close() })
	return &env{s.Routes(), st, rec, c}
}

func (e *env) do(method, path string, body any, hdr map[string]string) *httptest.ResponseRecorder {
	var b bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&b).Encode(body)
	}
	r := httptest.NewRequest(method, path, &b)
	r.Header.Set("X-API-Key", key)
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	return v
}

func TestShortenRedirectAndCount(t *testing.T) {
	e := setup(t, 100)
	w := e.do("POST", "/api/links", map[string]any{"url": "https://example.com/launch?utm=x"}, nil)
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	l := decode[linkOut](t, w)
	if len(l.Code) != 7 || l.ShortURL != "https://sho.rt/"+l.Code {
		t.Fatalf("bad link %+v", l)
	}
	ua := map[string]string{"User-Agent": "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0) Mobile Safari/604.1", "Referer": "https://www.linkedin.com/feed/"}
	first := e.do("GET", "/"+l.Code, nil, ua)
	if first.Code != 302 || first.Header().Get("Location") != "https://example.com/launch?utm=x" || first.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("redirect: %d %v", first.Code, first.Header())
	}
	if e.do("GET", "/"+l.Code, nil, ua).Header().Get("X-Cache") != "HIT" {
		t.Error("second redirect should be served from cache")
	}
	e.do("GET", "/"+l.Code, nil, map[string]string{"User-Agent": "Slackbot-LinkExpanding 1.0"}) // not counted
	e.rec.Close()
	st := decode[store.Stats](t, e.do("GET", "/api/links/"+l.Code+"/stats", nil, nil))
	if st.Total != 2 || st.Unique != 1 {
		t.Errorf("total=%d unique=%d, want 2 and 1", st.Total, st.Unique)
	}
	if len(st.Referrer) != 1 || st.Referrer[0].Key != "linkedin.com" || st.Device[0].Key != "mobile" {
		t.Errorf("breakdowns: %+v %+v", st.Referrer, st.Device)
	}
	if len(st.Daily) < 30 {
		t.Errorf("daily series should be zero-filled, got %d days", len(st.Daily))
	}
}

func TestAliasExpiryDeleteAndErrors(t *testing.T) {
	e := setup(t, 100)
	if w := e.do("GET", "/spring-sale", nil, nil); w.Code != 404 {
		t.Fatalf("unknown code: %d", w.Code) // ...and now negatively cached
	}
	if w := e.do("POST", "/api/links", map[string]any{"url": "https://shop.example.in", "alias": "spring-sale"}, nil); w.Code != 201 {
		t.Fatalf("alias: %d %s", w.Code, w.Body)
	}
	if w := e.do("GET", "/spring-sale", nil, nil); w.Code != 302 {
		t.Errorf("creating an alias must clear its negative cache entry, got %d", w.Code)
	}
	if w := e.do("POST", "/api/links", map[string]any{"url": "https://other.example", "alias": "spring-sale"}, nil); w.Code != 409 {
		t.Errorf("duplicate alias: %d", w.Code)
	}
	for _, body := range []map[string]any{
		{"url": "javascript:alert(1)"}, {"url": "https://sho.rt/loop"}, {"url": "http://10.0.0.1"},
		{"url": "https://ok.example", "alias": "a b"}, {"url": "https://ok.example", "alias": "api"},
		{"url": "https://ok.example", "expires_in_days": -1},
	} {
		if w := e.do("POST", "/api/links", body, nil); w.Code != 422 {
			t.Errorf("%v: got %d", body, w.Code)
		}
	}
	// expiry: create, then move expires_at into the past behind the cache's back
	w := e.do("POST", "/api/links", map[string]any{"url": "https://expiring.example", "expires_in_days": 1}, nil)
	l := decode[linkOut](t, w)
	conn, _ := pgx.Connect(context.Background(), os.Getenv("TEST_DATABASE_URL"))
	_, _ = conn.Exec(context.Background(), `UPDATE links SET expires_at = now() - interval '1 minute' WHERE code = $1`, l.Code)
	conn.Close(context.Background())
	if w := e.do("GET", "/"+l.Code, nil, nil); w.Code != 410 {
		t.Errorf("expired link: %d", w.Code)
	}
	// delete must invalidate the cache immediately
	e.do("GET", "/spring-sale", nil, nil)
	if w := e.do("DELETE", "/api/links/spring-sale", nil, nil); w.Code != 204 {
		t.Fatalf("delete: %d", w.Code)
	}
	if w := e.do("GET", "/spring-sale", nil, nil); w.Code != 404 {
		t.Errorf("deleted link still redirects: %d", w.Code)
	}
}

func TestAuthAndRateLimit(t *testing.T) {
	e := setup(t, 3)
	r := httptest.NewRequest("GET", "/api/links", nil)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Errorf("no key: %d", w.Code)
	}
	if w := e.do("GET", "/api/links", nil, map[string]string{"X-API-Key": "wrong"}); w.Code != 401 {
		t.Errorf("bad key: %d", w.Code)
	}
	codes := []int{}
	for i := 0; i < 5; i++ {
		codes = append(codes, e.do("POST", "/api/links", map[string]any{"url": "https://x.example"}, nil).Code)
	}
	if codes[2] != 201 || codes[3] != 429 {
		t.Errorf("rate limit: %v", codes)
	}
	list := decode[map[string][]linkOut](t, e.do("GET", "/api/links", nil, nil))
	if len(list["links"]) != 3 {
		t.Errorf("list: %d links", len(list["links"]))
	}
}
