// Package store is the Postgres data layer.
package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Shashankpabba6/url-shortener-analytics/api/internal/analytics"
	"github.com/Shashankpabba6/url-shortener-analytics/api/migrations"
)

var (
	ErrCodeTaken = errors.New("code already in use")
	ErrNotFound  = errors.New("not found")
)

type Link struct {
	ID        int64      `json:"id"`
	Code      string     `json:"code"`
	URL       string     `json:"url"`
	Custom    bool       `json:"custom"`
	ExpiresAt *time.Time `json:"expires_at"`
	CreatedAt time.Time  `json:"created_at"`
	Clicks    int64      `json:"clicks"`
}

type Store struct{ db *pgxpool.Pool }

func Open(ctx context.Context, dsn string) (*Store, error) {
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{db}
	if err := s.migrate(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() { s.db.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.db.Ping(ctx) }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, `CREATE TABLE IF NOT EXISTS _migrations (name text PRIMARY KEY, applied_at timestamptz DEFAULT now())`); err != nil {
		return err
	}
	files, _ := fs.Glob(migrations.FS, "*.sql")
	sort.Strings(files)
	for _, f := range files {
		var done bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM _migrations WHERE name = $1)`, f).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		sql, _ := migrations.FS.ReadFile(f)
		err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO _migrations (name) VALUES ($1)`, f)
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", f, err)
		}
	}
	return nil
}

func HashKey(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

// EnsureAPIKey registers a key (used to bootstrap the first key from an env var).
func (s *Store) EnsureAPIKey(ctx context.Context, name, key string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO api_keys (name, key_hash) VALUES ($1, $2) ON CONFLICT (key_hash) DO NOTHING`, name, HashKey(key))
	return err
}

func (s *Store) APIKeyID(ctx context.Context, key string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `SELECT id FROM api_keys WHERE key_hash = $1`, HashKey(key)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

func (s *Store) CreateLink(ctx context.Context, keyID int64, code, url string, custom bool, expiresAt *time.Time) (Link, error) {
	var l Link
	err := s.db.QueryRow(ctx, `
		INSERT INTO links (code, url, api_key_id, custom, expires_at) VALUES ($1, $2, $3, $4, $5)
		RETURNING id, code, url, custom, expires_at, created_at`, code, url, keyID, custom, expiresAt).
		Scan(&l.ID, &l.Code, &l.URL, &l.Custom, &l.ExpiresAt, &l.CreatedAt)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return Link{}, ErrCodeTaken
	}
	return l, err
}

// Resolve is the redirect lookup (cache misses only).
func (s *Store) Resolve(ctx context.Context, code string) (Link, error) {
	var l Link
	err := s.db.QueryRow(ctx, `SELECT id, code, url, custom, expires_at, created_at FROM links
		WHERE code = $1 AND deleted_at IS NULL`, code).Scan(&l.ID, &l.Code, &l.URL, &l.Custom, &l.ExpiresAt, &l.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Link{}, ErrNotFound
	}
	return l, err
}

func (s *Store) ListLinks(ctx context.Context, keyID int64, limit int) ([]Link, error) {
	rows, err := s.db.Query(ctx, `
		SELECT l.id, l.code, l.url, l.custom, l.expires_at, l.created_at, (SELECT count(*) FROM clicks c WHERE c.link_id = l.id)
		FROM links l WHERE l.api_key_id = $1 AND l.deleted_at IS NULL ORDER BY l.created_at DESC, l.id DESC LIMIT $2`, keyID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Link, error) {
		var l Link
		err := r.Scan(&l.ID, &l.Code, &l.URL, &l.Custom, &l.ExpiresAt, &l.CreatedAt, &l.Clicks)
		return l, err
	})
}

func (s *Store) DeleteLink(ctx context.Context, keyID int64, code string) error {
	t, err := s.db.Exec(ctx, `UPDATE links SET deleted_at = now() WHERE code = $1 AND api_key_id = $2 AND deleted_at IS NULL`, code, keyID)
	if err == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// OwnedLink returns the link only if it belongs to keyID (stats are private to the owner).
func (s *Store) OwnedLink(ctx context.Context, keyID int64, code string) (Link, error) {
	l, err := s.Resolve(ctx, code)
	if err != nil {
		return l, err
	}
	var owner int64
	if err := s.db.QueryRow(ctx, `SELECT api_key_id FROM links WHERE id = $1`, l.ID).Scan(&owner); err != nil {
		return l, err
	}
	if owner != keyID {
		return Link{}, ErrNotFound
	}
	return l, nil
}

// InsertClicks bulk-loads a batch with COPY (one round trip for hundreds of rows).
func (s *Store) InsertClicks(ctx context.Context, clicks []analytics.Click) error {
	_, err := s.db.CopyFrom(ctx, pgx.Identifier{"clicks"},
		[]string{"link_id", "clicked_at", "visitor", "referrer", "device", "browser", "country"},
		pgx.CopyFromSlice(len(clicks), func(i int) ([]any, error) {
			c := clicks[i]
			return []any{c.LinkID, c.ClickedAt, c.Visitor, c.Referrer, c.Device, c.Browser, c.Country}, nil
		}))
	return err
}

type Count struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

type Stats struct {
	Link     Link    `json:"link"`
	Total    int64   `json:"total_clicks"`
	Unique   int64   `json:"unique_visitors"`
	Daily    []Count `json:"daily"`
	Referrer []Count `json:"referrers"`
	Device   []Count `json:"devices"`
	Browser  []Count `json:"browsers"`
	Country  []Count `json:"countries"`
}

// Stats covers the `days` days up to and including `until`.
func (s *Store) Stats(ctx context.Context, l Link, days int, until time.Time) (Stats, error) {
	st := Stats{Link: l}
	since := until.AddDate(0, 0, -days)
	// unique visitors = distinct (day, visitor-hash): the hash rotates daily by design
	if err := s.db.QueryRow(ctx, `SELECT count(*), count(DISTINCT (date_trunc('day', clicked_at), visitor))
		FROM clicks WHERE link_id = $1 AND clicked_at >= $2 AND clicked_at <= $3`, l.ID, since, until).Scan(&st.Total, &st.Unique); err != nil {
		return st, err
	}
	q := func(sql string) ([]Count, error) {
		rows, err := s.db.Query(ctx, sql, l.ID, since, until)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[Count])
	}
	var err error
	if st.Daily, err = q(`SELECT to_char(d, 'YYYY-MM-DD'), coalesce(n, 0) FROM generate_series(date_trunc('day', $2::timestamptz), date_trunc('day', $3::timestamptz), interval '1 day') d
		LEFT JOIN (SELECT date_trunc('day', clicked_at) AS day, count(*) AS n FROM clicks
		           WHERE link_id = $1 AND clicked_at >= $2 AND clicked_at <= $3 GROUP BY 1) c ON c.day = d ORDER BY d`); err != nil {
		return st, err
	}
	// col is always one of the constant column names below, never user input
	top := func(col, empty string) ([]Count, error) {
		return q(fmt.Sprintf(`SELECT CASE WHEN %[1]s = '' THEN '%[2]s' ELSE %[1]s END, count(*) FROM clicks
			WHERE link_id = $1 AND clicked_at >= $2 AND clicked_at <= $3 GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 10`, col, empty))
	}
	if st.Referrer, err = top("referrer", "(direct)"); err != nil {
		return st, err
	}
	if st.Device, err = top("device", "(unknown)"); err != nil {
		return st, err
	}
	if st.Browser, err = top("browser", "(unknown)"); err != nil {
		return st, err
	}
	st.Country, err = top("country", "(unknown)")
	return st, err
}
