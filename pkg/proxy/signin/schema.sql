-- Sign-in of the MCP gateway. Times are Unix seconds. Of tokens, codes and IDs only a SHA-256 hash is kept.
CREATE TABLE IF NOT EXISTS sign_ins (
  id TEXT PRIMARY KEY,
  client TEXT NOT NULL,
  redirect_uri TEXT NOT NULL,
  state TEXT NOT NULL,
  challenge TEXT NOT NULL,
  server TEXT NOT NULL,
  refreshes INTEGER NOT NULL,
  approved INTEGER NOT NULL DEFAULT 0,
  expires INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS sign_ins_expires ON sign_ins (expires);

-- What a person allowed one client to do as them, on one server. Delete a row to end it at once.
CREATE TABLE IF NOT EXISTS grants (
  id TEXT PRIMARY KEY,
  issuer TEXT NOT NULL,
  subject TEXT NOT NULL,
  claims TEXT NOT NULL,
  client TEXT NOT NULL,
  server TEXT NOT NULL,
  refreshes INTEGER NOT NULL,
  created INTEGER NOT NULL,
  expires INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS grants_expires ON grants (expires);

CREATE TABLE IF NOT EXISTS tokens (
  hash TEXT PRIMARY KEY,
  grant_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  redirect_uri TEXT NOT NULL DEFAULT '',
  challenge TEXT NOT NULL DEFAULT '',
  used INTEGER NOT NULL DEFAULT 0,
  expires INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS tokens_expires ON tokens (expires);
