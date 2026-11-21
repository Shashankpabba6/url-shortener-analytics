# Snip: URL Shortener with Privacy-Friendly Analytics

A production-shaped link shortener: a **Go** API (stdlib `net/http`, `pgx`, `go-redis`), **PostgreSQL**,
**Redis**, and a **React + TypeScript** analytics dashboard, all behind nginx in Docker Compose.

![dashboard](docs/dashboard.png)

## What it does

- shorten any http(s) URL to a random 7-character base62 code, or a **custom alias**, with optional **expiry**
- **302 redirects** served from a Redis cache, with *negative* caching for unknown codes
- click analytics: per-day series, unique visitors, referrers, devices, browsers, countries
- dashboard to create, inspect and delete links (it lives under `/dashboard/`, so every other path can be a short code)
- API-key auth (keys stored as SHA-256 hashes) and **rate-limited** link creation

## Design decisions

**The redirect path never waits on analytics.** Clicks go into a buffered channel and a background worker
writes them in batches with Postgres `COPY` (every second or 500 clicks). If the database is slow and the buffer
fills, clicks are **dropped and counted** (`/healthz` reports `clicks_dropped`) instead of slowing down every
redirect. A test jams the sink and checks that 1,000 `Record` calls still return immediately. On shutdown the
server stops taking requests first, *then* flushes the buffer.

**302, not 301.** Browsers cache 301s forever. Repeat clicks would never reach the server to be counted, and a
link could never be changed or disabled. Redirects also send `Cache-Control: private, max-age=0`.

**Caching.** Cache entries carry the destination, link id and expiry, and a cached link's TTL is capped at its
expiry time. Unknown codes are negatively cached for a minute, so a bot hammering random codes doesn't hammer
the database. Creating an alias or deleting a link **invalidates** the cache immediately (both are tested). Without
that, a deleted link keeps redirecting for up to an hour. If Redis isn't configured, an in-memory cache and
limiter take over, which is fine for a single instance.

**Rate limiting** uses Redis fixed windows (`INCR` + `EXPIRE` in a transaction) and returns
`X-RateLimit-Remaining` and `Retry-After`. If Redis is down it **fails open**: a cache outage shouldn't take the API
down. That's tested with a killed Redis.

**Privacy.** No raw IP addresses are stored. A visitor is
`sha256(secret salt | day | ip | user-agent)`, which is enough to count unique visitors per day but can't link
the same person across days. Referrers are reduced to the host, since full URLs can carry tokens. Countries come
from a CDN header (`CF-IPCountry`), not a bundled GeoIP database.

**Bots don't count.** Link-preview fetchers (Slack, WhatsApp, Facebook), crawlers, curl and headless browsers
are still redirected, but not recorded. Otherwise every link shared in a chat gets inflated numbers.

**Safe destinations.** Only absolute http(s) URLs are accepted. Our own domain is refused (redirect loops), as are
localhost, `.local` and private / loopback / link-local IPs, so the shortener can't bounce people to intranet addresses.
`javascript:` URLs are rejected.

**Codes** come from `crypto/rand` and can't be enumerated. 62⁷ ≈ 3.5 trillion codes, with a retry on the rare
collision. Aliases can't shadow routes (`api`, `dashboard`, `healthz`, ...).

## API

```
POST   /api/links                 {"url": "...", "alias": "spring-sale", "expires_in_days": 30}   -> 201
GET    /api/links                 your links with click counts
GET    /api/links/{code}/stats?days=30
DELETE /api/links/{code}          soft delete + cache invalidation
GET    /{code}                    302 to the destination (404 unknown, 410 expired)
GET    /healthz                   db ping + clicks recorded / dropped
```
All `/api` routes need an `X-API-Key` header.

```bash
curl -X POST localhost:8080/api/links -H 'X-API-Key: demo-key-change-me' -H 'content-type: application/json' \
     -d '{"url":"https://github.com/Shashankpabba6","alias":"my-github"}'
# {"code":"my-github","short_url":"http://localhost:8080/my-github", ...}
curl -I localhost:8080/my-github      # 302, X-Cache: MISS ... then HIT
```

## Run it

```bash
make up     # postgres + redis + api + nginx/dashboard -> http://localhost:8080 (API key: demo-key-change-me)
make demo   # seed 3 links with 30 days of realistic clicks
            # (set DEMO_NOW=YYYY-MM-DD on both to pin "today" - the screenshots use 2026-11-20)
make test   # go test against a separate test database (the integration tests drop tables!)
make down
```

## Tests

`go test -race ./...` (CI also checks `gofmt` and `go vet`):

| package | covers |
|---|---|
| `shortener` | 10k random codes are unique with the right charset, alias rules and reserved names, URL validation (`javascript:`, own domain, localhost, private IPv4/IPv6, length) |
| `analytics` | user-agent → device/browser, bot detection, referrer host only, visitor hash rotates daily and depends on the salt, `X-Forwarded-For` only trusted behind our proxy, recorder batching + flush on close, **never blocks when the DB is stuck**, no panic after close |
| `cache` | Redis (via miniredis) and memory caches, including negative entries and TTL expiry, limiters allow exactly N per window, **Redis outage fails open** |
| `httpapi` (real Postgres) | shorten → redirect → cache HIT → bots ignored → stats breakdowns, alias creation clears the negative cache, duplicate alias 409, validation 422s, expiry 410, delete stops redirects immediately, auth 401s, rate limit 429 |

**Bugs caught by running it for real:**
- **nginx redirect:** nginx's `return 302 /dashboard/` built an absolute URL from its *container* port, sending
  browsers from `:8080` to `:80`. curl was happy (it doesn't follow redirects), but Chrome wasn't. Fixed with
  `absolute_redirect off`.
- **Test database:** the Compose test service first pointed at the *app* database, and the integration tests
  drop tables. It now uses its own `short_test` database, created by a Postgres init script.

## Layout

```
api/
  cmd/server        main: config, graceful shutdown
  cmd/demo          seeds demo links + 30 days of clicks
  internal/shortener  codes, alias + URL validation
  internal/analytics  UA parsing, visitor hashing, async click recorder
  internal/cache      Redis + memory cache and rate limiter
  internal/store      Postgres (pgx): links, keys, COPY click inserts, stats queries
  internal/httpapi    routes, middleware
  migrations/         embedded SQL
web/                React dashboard (SVG chart, no chart library)
```
