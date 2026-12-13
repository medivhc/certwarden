-- certwarden schema v2 (docs/DESIGN.md §5.2; v2 adds alert lifecycle state).
CREATE TABLE IF NOT EXISTS schema_migrations (
  version     INTEGER PRIMARY KEY,
  applied_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS dns_providers (
  name        TEXT PRIMARY KEY,
  kind        TEXT NOT NULL CHECK (kind IN ('manual','cloudflare','rfc2136','acmedns','exec')),
  config_enc  BLOB NOT NULL,
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS domains (
  name         TEXT PRIMARY KEY,
  zone         TEXT NOT NULL,
  dns_provider TEXT NOT NULL REFERENCES dns_providers(name) ON UPDATE CASCADE,
  created_at   TEXT NOT NULL,
  notes        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_domains_zone ON domains(zone);

CREATE TABLE IF NOT EXISTS acme_accounts (
  id                   TEXT PRIMARY KEY,
  ca_name              TEXT NOT NULL,
  directory_url        TEXT NOT NULL,
  email                TEXT NOT NULL,
  account_key_enc_path TEXT NOT NULL,
  kid                  TEXT NOT NULL DEFAULT '',
  status               TEXT NOT NULL DEFAULT 'active'
                       CHECK (status IN ('active','deactivated','revoked')),
  created_at           TEXT NOT NULL,
  UNIQUE (directory_url, email)
);

CREATE TABLE IF NOT EXISTS orders (
  id               TEXT PRIMARY KEY,
  account_id       TEXT NOT NULL REFERENCES acme_accounts(id),
  domains_json     TEXT NOT NULL,
  challenge_type   TEXT NOT NULL CHECK (challenge_type IN ('dns-01','http-01')),
  status           TEXT NOT NULL DEFAULT 'queued'
                   CHECK (status IN ('queued','awaiting_dns','processing','valid','invalid','expired','canceled')),
  acme_order_url   TEXT NOT NULL DEFAULT '',
  error            TEXT NOT NULL DEFAULT '',
  attempts         INTEGER NOT NULL DEFAULT 0,
  idempotency_key  TEXT NOT NULL DEFAULT '',
  trigger          TEXT NOT NULL DEFAULT 'manual'
                   CHECK (trigger IN ('manual','scheduler','agent','ari')),
  created_at       TEXT NOT NULL,
  updated_at       TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_orders_idem
  ON orders(idempotency_key) WHERE idempotency_key <> '';
CREATE INDEX IF NOT EXISTS idx_orders_status ON orders(status);

CREATE TABLE IF NOT EXISTS order_challenges (
  id                TEXT PRIMARY KEY,
  order_id          TEXT NOT NULL REFERENCES orders(id) ON DELETE CASCADE,
  identifier        TEXT NOT NULL,
  challenge_type    TEXT NOT NULL CHECK (challenge_type IN ('dns-01','http-01')),
  dns_provider      TEXT NOT NULL DEFAULT '',
  token             TEXT NOT NULL,
  key_authorization TEXT NOT NULL,
  txt_name          TEXT NOT NULL DEFAULT '',
  txt_value         TEXT NOT NULL DEFAULT '',
  status            TEXT NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending','presented','valid','invalid','cleaned')),
  error             TEXT NOT NULL DEFAULT '',
  validated_at      TEXT,
  UNIQUE (order_id, identifier, challenge_type)
);

CREATE TABLE IF NOT EXISTS certificates (
  id                 TEXT PRIMARY KEY,
  primary_domain     TEXT NOT NULL,
  key_type           TEXT NOT NULL CHECK (key_type IN ('ecdsa-p256','rsa-2048','rsa-4096')),
  issuer             TEXT NOT NULL,
  serial             TEXT NOT NULL,
  fingerprint_sha256 TEXT NOT NULL UNIQUE,
  not_before         TEXT NOT NULL,
  not_after          TEXT NOT NULL,
  status             TEXT NOT NULL DEFAULT 'active'
                     CHECK (status IN ('active','revoked','expired')),
  current_version    INTEGER NOT NULL DEFAULT 0,
  order_id           TEXT REFERENCES orders(id),
  created_at         TEXT NOT NULL,
  updated_at         TEXT NOT NULL,
  revoked_at         TEXT
);
CREATE INDEX IF NOT EXISTS idx_certs_not_after ON certificates(not_after);
CREATE INDEX IF NOT EXISTS idx_certs_status    ON certificates(status);

CREATE TABLE IF NOT EXISTS certificate_names (
  certificate_id TEXT NOT NULL REFERENCES certificates(id) ON DELETE CASCADE,
  name           TEXT NOT NULL,
  is_wildcard    INTEGER NOT NULL DEFAULT 0 CHECK (is_wildcard IN (0,1)),
  PRIMARY KEY (certificate_id, name)
);
CREATE INDEX IF NOT EXISTS idx_cert_names_name ON certificate_names(name);

CREATE TABLE IF NOT EXISTS certificate_versions (
  id                 TEXT PRIMARY KEY,
  certificate_id     TEXT NOT NULL REFERENCES certificates(id) ON DELETE CASCADE,
  version            INTEGER NOT NULL,
  cert_pem_path      TEXT NOT NULL,
  chain_pem_path     TEXT NOT NULL,
  fullchain_pem_path TEXT NOT NULL,
  privkey_enc_path   TEXT NOT NULL,
  key_wrap           TEXT NOT NULL,
  serial             TEXT NOT NULL,
  fingerprint_sha256 TEXT NOT NULL,
  not_before         TEXT NOT NULL,
  not_after          TEXT NOT NULL,
  issued_at          TEXT NOT NULL,
  order_id           TEXT REFERENCES orders(id),
  is_current         INTEGER NOT NULL DEFAULT 0 CHECK (is_current IN (0,1)),
  created_at         TEXT NOT NULL,
  UNIQUE (certificate_id, version)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_one_current_version
  ON certificate_versions(certificate_id) WHERE is_current = 1;
CREATE INDEX IF NOT EXISTS idx_versions_cert
  ON certificate_versions(certificate_id, version DESC);

CREATE TABLE IF NOT EXISTS agents (
  id                    TEXT PRIMARY KEY,
  name                  TEXT NOT NULL UNIQUE,
  signing_public_key    TEXT NOT NULL,
  encryption_public_key TEXT NOT NULL,
  status                TEXT NOT NULL DEFAULT 'active'
                        CHECK (status IN ('active','revoked')),
  version               TEXT NOT NULL DEFAULT '',
  created_at            TEXT NOT NULL,
  last_seen_at          TEXT,
  revoked_at            TEXT
);

CREATE TABLE IF NOT EXISTS agent_domain_grants (
  agent_id       TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  domain_pattern TEXT NOT NULL,
  created_at     TEXT NOT NULL,
  created_by     TEXT NOT NULL,
  PRIMARY KEY (agent_id, domain_pattern)
);
CREATE INDEX IF NOT EXISTS idx_grants_pattern ON agent_domain_grants(domain_pattern);

CREATE TABLE IF NOT EXISTS agent_tokens (
  id          TEXT PRIMARY KEY,
  agent_id    TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  kind        TEXT NOT NULL CHECK (kind IN ('enroll','refresh')),
  family_id   TEXT NOT NULL,
  token_hash  BLOB NOT NULL UNIQUE,
  expires_at  TEXT NOT NULL,
  used_at     TEXT,
  revoked_at  TEXT,
  replaced_by TEXT,
  created_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tokens_agent ON agent_tokens(agent_id, kind);

CREATE TABLE IF NOT EXISTS agent_cert_reports (
  agent_id           TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  certificate_id     TEXT NOT NULL REFERENCES certificates(id) ON DELETE CASCADE,
  version            INTEGER NOT NULL,
  fingerprint_sha256 TEXT NOT NULL,
  installed_at       TEXT NOT NULL,
  last_seen_at       TEXT NOT NULL,
  reload_status      TEXT NOT NULL DEFAULT 'pending'
                     CHECK (reload_status IN ('ok','failed','skipped','pending')),
  reload_error       TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (agent_id, certificate_id)
);

CREATE TABLE IF NOT EXISTS renewals (
  id             TEXT PRIMARY KEY,
  certificate_id TEXT NOT NULL REFERENCES certificates(id) ON DELETE CASCADE,
  trigger        TEXT NOT NULL CHECK (trigger IN ('scheduler','agent','manual','ari')),
  status         TEXT NOT NULL DEFAULT 'scheduled'
                 CHECK (status IN ('scheduled','running','succeeded','failed','skipped')),
  scheduled_at   TEXT NOT NULL,
  started_at     TEXT,
  finished_at    TEXT,
  error          TEXT NOT NULL DEFAULT '',
  created_at     TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_one_active_renewal
  ON renewals(certificate_id) WHERE status IN ('scheduled','running');
CREATE INDEX IF NOT EXISTS idx_renewals_due ON renewals(status, scheduled_at);

CREATE TABLE IF NOT EXISTS audit_log (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  at          TEXT NOT NULL,
  actor       TEXT NOT NULL,
  action      TEXT NOT NULL,
  target      TEXT NOT NULL,
  detail_json TEXT NOT NULL DEFAULT '{}',
  request_id  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_audit_at ON audit_log(at);

CREATE TABLE IF NOT EXISTS settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS alert_state (
  key              TEXT PRIMARY KEY,
  type             TEXT NOT NULL,
  certificate_id   TEXT NOT NULL DEFAULT '',
  rule             TEXT NOT NULL DEFAULT '',
  primary_domain   TEXT NOT NULL DEFAULT '',
  severity         TEXT NOT NULL DEFAULT '',
  status           TEXT NOT NULL DEFAULT 'firing'
                   CHECK (status IN ('firing','acknowledged','resolved')),
  first_seen_at    TEXT NOT NULL,
  last_seen_at     TEXT NOT NULL,
  last_notified_at TEXT,
  notify_count     INTEGER NOT NULL DEFAULT 0,
  ack_by           TEXT NOT NULL DEFAULT '',
  ack_note         TEXT NOT NULL DEFAULT '',
  ack_at           TEXT,
  resolved_at      TEXT,
  resolve_reason   TEXT NOT NULL DEFAULT '',
  updated_at       TEXT NOT NULL,
  event_json       TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS idx_alert_state_status ON alert_state(status);
CREATE INDEX IF NOT EXISTS idx_alert_state_certificate ON alert_state(certificate_id);
CREATE INDEX IF NOT EXISTS idx_alert_state_updated ON alert_state(updated_at);

CREATE TABLE IF NOT EXISTS alert_silences (
  id             TEXT PRIMARY KEY,
  type           TEXT NOT NULL DEFAULT '',
  certificate_id TEXT NOT NULL DEFAULT '',
  rule           TEXT NOT NULL DEFAULT '',
  primary_domain TEXT NOT NULL DEFAULT '',
  severity       TEXT NOT NULL DEFAULT '',
  created_by     TEXT NOT NULL DEFAULT '',
  note           TEXT NOT NULL DEFAULT '',
  created_at     TEXT NOT NULL,
  until          TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_alert_silences_until ON alert_silences(until);

