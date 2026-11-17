// Package httpapi wires the HTTP routes.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/analytics"
	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/cache"
	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/shortener"
	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/store"
)

type Store interface {
	APIKeyID(ctx context.Context, key string) (int64, error)
	CreateLink(ctx context.Context, keyID int64, code, url string, custom bool, expiresAt *time.Time) (store.Link, error)
	Resolve(ctx context.Context, code string) (store.Link, error)
	ListLinks(ctx context.Context, keyID int64, limit int) ([]store.Link, error)
	DeleteLink(ctx context.Context, keyID int64, code string) error
	OwnedLink(ctx context.Context, keyID int64, code string) (store.Link, error)
	Stats(ctx context.Context, l store.Link, days int, until time.Time) (store.Stats, error)
	Ping(ctx context.Context) error
}

type Config struct {
	PublicBaseURL string // e.g. https://sho.rt  (used to build short URLs and block self-links)
	VisitorSalt   string
	TrustProxy    bool
	CreateLimit   int // link creations per key per window
	CreateWindow  time.Duration
	CacheTTL      time.Duration
	NegativeTTL   time.Duration
	// Now is the clock for the analytics window ("last 30 days up to now"). Defaults to
	// time.Now; injectable so tests and demos are reproducible.
	Now func() time.Time
}

type Server struct {
	cfg      Config
	store    Store
	cache    cache.Cache
	limiter  cache.Limiter
	recorder *analytics.Recorder
	host     string
}

func New(cfg Config, s Store, c cache.Cache, l cache.Limiter, rec *analytics.Recorder) *Server {
	host := strings.TrimPrefix(strings.TrimPrefix(cfg.PublicBaseURL, "https://"), "http://")
	host = strings.Split(host, "/")[0]
	host = strings.Split(host, ":")[0]
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Server{cfg: cfg, store: s, cache: c, limiter: l, recorder: rec, host: host}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("POST /api/links", s.auth(s.createLink))
	mux.HandleFunc("GET /api/links", s.auth(s.listLinks))
	mux.HandleFunc("GET /api/links/{code}/stats", s.auth(s.stats))
	mux.HandleFunc("DELETE /api/links/{code}", s.auth(s.deleteLink))
	mux.HandleFunc("GET /{code}", s.redirect)
	return recoverer(logRequests(mux))
}

// ---------- redirect (the hot path) ----------

func (s *Server) redirect(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if len(code) > 32 {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	e, hit := s.cache.Get(ctx, code)
	if !hit {
		l, err := s.store.Resolve(ctx, code)
		switch {
		case errors.Is(err, store.ErrNotFound):
			s.cache.Set(ctx, code, cache.Entry{Missing: true}, s.cfg.NegativeTTL)
			e = cache.Entry{Missing: true}
		case err != nil:
			slog.Error("resolve failed", "code", code, "err", err)
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		default:
			e = cache.Entry{URL: l.URL, ExpiresAt: l.ExpiresAt, LinkID: l.ID}
			ttl := s.cfg.CacheTTL
			if l.ExpiresAt != nil && time.Until(*l.ExpiresAt) < ttl && time.Until(*l.ExpiresAt) > 0 {
				ttl = time.Until(*l.ExpiresAt)
			}
			s.cache.Set(ctx, code, e, ttl)
		}
	}
	w.Header().Set("X-Cache", map[bool]string{true: "HIT", false: "MISS"}[hit])
	if e.Missing {
		http.NotFound(w, r)
		return
	}
	if e.ExpiresAt != nil && time.Now().After(*e.ExpiresAt) {
		http.Error(w, "this link has expired", http.StatusGone)
		return
	}
	ua := r.UserAgent()
	if !analytics.IsBot(ua) {
		now := time.Now()
		s.recorder.Record(analytics.Click{
			LinkID: e.LinkID, ClickedAt: now, Visitor: analytics.VisitorHash(s.cfg.VisitorSalt, analytics.ClientIP(r, s.cfg.TrustProxy), ua, now),
			Referrer: analytics.ReferrerHost(r.Referer()), Device: analytics.Device(ua), Browser: analytics.Browser(ua), Country: analytics.Country(r),
		})
	}
	// 302 (not 301): browsers cache 301s forever, so later clicks would never reach us to be
	// counted, and a link could never be edited or disabled.
	w.Header().Set("Cache-Control", "private, max-age=0")
	w.Header().Set("Referrer-Policy", "no-referrer-when-downgrade")
	http.Redirect(w, r, e.URL, http.StatusFound)
}

// ---------- API ----------

type ctxKey struct{}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("X-API-Key")
		if key == "" {
			writeErr(w, http.StatusUnauthorized, "X-API-Key header required")
			return
		}
		id, err := s.store.APIKeyID(r.Context(), key)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "invalid API key")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	}
}

func keyID(r *http.Request) int64 { return r.Context().Value(ctxKey{}).(int64) }

type createReq struct {
	URL           string `json:"url"`
	Alias         string `json:"alias"`
	ExpiresInDays int    `json:"expires_in_days"`
}

type linkOut struct {
	store.Link
	ShortURL string `json:"short_url"`
}

func (s *Server) out(l store.Link) linkOut {
	return linkOut{Link: l, ShortURL: strings.TrimRight(s.cfg.PublicBaseURL, "/") + "/" + l.Code}
}

func (s *Server) createLink(w http.ResponseWriter, r *http.Request) {
	ok, remaining, reset := s.limiter.Allow(r.Context(), "create:"+strconv.FormatInt(keyID(r), 10), s.cfg.CreateLimit, s.cfg.CreateWindow)
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(s.cfg.CreateLimit))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	if !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(reset.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, "rate limit exceeded")
		return
	}
	var req createReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	target, err := shortener.ValidateURL(req.URL, s.host)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	var exp *time.Time
	if req.ExpiresInDays < 0 || req.ExpiresInDays > 3650 {
		writeErr(w, http.StatusUnprocessableEntity, "expires_in_days must be between 0 and 3650")
		return
	}
	if req.ExpiresInDays > 0 {
		t := time.Now().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour).UTC()
		exp = &t
	}

	if req.Alias != "" {
		if err := shortener.ValidateAlias(req.Alias); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		l, err := s.store.CreateLink(r.Context(), keyID(r), req.Alias, target, true, exp)
		if errors.Is(err, store.ErrCodeTaken) {
			writeErr(w, http.StatusConflict, "that alias is taken")
			return
		} else if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not create link")
			return
		}
		s.cache.Delete(r.Context(), l.Code) // clear any negative-cache entry for this alias
		writeJSON(w, http.StatusCreated, s.out(l))
		return
	}
	// random code: retry on the (astronomically rare) collision
	for i := 0; i < 5; i++ {
		l, err := s.store.CreateLink(r.Context(), keyID(r), shortener.NewCode(), target, false, exp)
		if errors.Is(err, store.ErrCodeTaken) {
			continue
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not create link")
			return
		}
		s.cache.Delete(r.Context(), l.Code)
		writeJSON(w, http.StatusCreated, s.out(l))
		return
	}
	writeErr(w, http.StatusInternalServerError, "could not allocate a code")
}

func (s *Server) listLinks(w http.ResponseWriter, r *http.Request) {
	links, err := s.store.ListLinks(r.Context(), keyID(r), 200)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not list links")
		return
	}
	out := make([]linkOut, len(links))
	for i, l := range links {
		out[i] = s.out(l)
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": out})
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 365 {
		days = 30
	}
	l, err := s.store.OwnedLink(r.Context(), keyID(r), r.PathValue("code"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "link not found")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load link")
		return
	}
	st, err := s.store.Stats(r.Context(), l, days, s.cfg.Now())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load stats")
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) deleteLink(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if err := s.store.DeleteLink(r.Context(), keyID(r), code); errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "link not found")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not delete link")
		return
	}
	s.cache.Delete(r.Context(), code) // otherwise the cache keeps redirecting for up to CacheTTL
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	rec, dropped := s.recorder.Stats()
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "clicks_recorded": rec, "clicks_dropped": dropped})
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(c int) { s.status = c; s.ResponseWriter.WriteHeader(c) }

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t := time.Now()
		sr := &statusRecorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(sr, r)
		slog.Info("http", "method", r.Method, "path", r.URL.Path, "status", sr.status, "ms", time.Since(t).Milliseconds())
	})
}

func recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("panic", "err", rec, "path", r.URL.Path)
				writeErr(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
