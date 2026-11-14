CREATE TABLE IF NOT EXISTS api_keys (
    id         bigserial PRIMARY KEY,
    name       text NOT NULL,
    key_hash   text NOT NULL UNIQUE,          -- sha256 of the key; the key itself is never stored
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS links (
    id          bigserial PRIMARY KEY,
    code        text NOT NULL UNIQUE,
    url         text NOT NULL,
    api_key_id  bigint NOT NULL REFERENCES api_keys(id),
    custom      boolean NOT NULL DEFAULT false,
    expires_at  timestamptz,
    deleted_at  timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- one row per click; no raw IPs - only a salted, daily-rotating visitor hash
CREATE TABLE IF NOT EXISTS clicks (
    link_id      bigint NOT NULL REFERENCES links(id) ON DELETE CASCADE,
    clicked_at   timestamptz NOT NULL,
    visitor      text NOT NULL,
    referrer     text NOT NULL DEFAULT '',
    device       text NOT NULL,
    browser      text NOT NULL,
    country      text NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS clicks_link_time ON clicks (link_id, clicked_at);
CREATE INDEX IF NOT EXISTS links_key ON links (api_key_id, created_at DESC);
