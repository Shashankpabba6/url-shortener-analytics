package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/analytics"
	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/cache"
	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/httpapi"
	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/store"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, env("DATABASE_URL", "postgresql://short:short@localhost:5432/short"))
	if err != nil {
		slog.Error("database", "err", err)
		os.Exit(1)
	}
	defer st.Close()
	if k := os.Getenv("BOOTSTRAP_API_KEY"); k != "" {
		if err := st.EnsureAPIKey(ctx, "bootstrap", k); err != nil {
			slog.Error("bootstrap key", "err", err)
			os.Exit(1)
		}
	}

	var c cache.Cache = cache.NewMemoryCache()
	var lim cache.Limiter = cache.NewMemoryLimiter()
	if url := os.Getenv("REDIS_URL"); url != "" {
		rc, err := cache.NewRedis(url)
		if err != nil {
			slog.Error("redis url", "err", err)
			os.Exit(1)
		}
		c, lim = cache.NewRedisCache(rc), cache.NewRedisLimiter(rc)
		slog.Info("using redis for cache + rate limits")
	} else {
		slog.Warn("REDIS_URL not set: using in-memory cache and limiter (fine for one instance)")
	}

	rec := analytics.NewRecorder(st, 50000, 500, time.Second)
	// DEMO_NOW pins "today" for the analytics window, so a seeded demo always looks the same
	now := time.Now
	if v := os.Getenv("DEMO_NOW"); v != "" {
		fixed, err := time.Parse("2006-01-02", v)
		if err != nil {
			slog.Error("DEMO_NOW must be YYYY-MM-DD", "err", err)
			os.Exit(1)
		}
		fixed = fixed.Add(20 * time.Hour)
		now = func() time.Time { return fixed }
		slog.Warn("analytics clock pinned", "now", fixed)
	}
	limit, _ := strconv.Atoi(env("CREATE_LIMIT_PER_MIN", "60"))
	api := httpapi.New(httpapi.Config{
		PublicBaseURL: env("PUBLIC_BASE_URL", "http://localhost:8080"),
		VisitorSalt:   env("VISITOR_SALT", "change-me"),
		TrustProxy:    env("TRUST_PROXY", "false") == "true",
		CreateLimit:   limit, CreateWindow: time.Minute,
		CacheTTL: time.Hour, NegativeTTL: time.Minute, Now: now,
	}, st, c, lim, rec)

	srv := &http.Server{
		Addr: ":" + env("PORT", "8000"), Handler: api.Routes(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
	}
	go func() {
		slog.Info("listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server", "err", err)
			stop()
		}
	}()
	<-ctx.Done()
	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx) // finish in-flight requests...
	rec.Close()                   // ...then flush buffered clicks
	r, d := rec.Stats()
	slog.Info("bye", "clicks_recorded", r, "clicks_dropped", d)
}
