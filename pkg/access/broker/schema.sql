-- Grants of the access broker. Times are Unix seconds, and 0 is not yet.
CREATE TABLE IF NOT EXISTS access_grants (
  id TEXT PRIMARY KEY,
  policy TEXT NOT NULL,
  role TEXT NOT NULL,
  -- What the role was when somebody asked. A grant does not carry over to another.
  digest TEXT NOT NULL,
  issuer TEXT NOT NULL,
  subject TEXT NOT NULL,
  client TEXT NOT NULL,
  claims TEXT NOT NULL,
  device TEXT NOT NULL,
  access TEXT NOT NULL,
  reason TEXT NOT NULL,
  seconds INTEGER NOT NULL CHECK (seconds >= 60),
  state TEXT NOT NULL CHECK (state IN ('requested', 'approved', 'active', 'denied', 'revoked', 'expired')),
  confirms INTEGER NOT NULL,
  confirmed INTEGER NOT NULL DEFAULT 0,
  approves INTEGER NOT NULL,
  approved INTEGER NOT NULL DEFAULT 0,
  approver_issuer TEXT NOT NULL DEFAULT '',
  approver_subject TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL,
  -- While requested, when the request is over. After that, when the grant is.
  ends INTEGER NOT NULL,
  -- The last change, which the triggers below record.
  event TEXT NOT NULL,
  event_at INTEGER NOT NULL,
  event_issuer TEXT NOT NULL,
  event_subject TEXT NOT NULL,
  event_rules TEXT NOT NULL,
  CHECK (state NOT IN ('approved', 'active') OR ((confirms = 0 OR confirmed > 0) AND (approves = 0 OR approved > 0)))
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS access_grants_holder ON access_grants (issuer, subject);
CREATE INDEX IF NOT EXISTS access_grants_ends ON access_grants (state, ends);

CREATE TABLE IF NOT EXISTS access_events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  grant_id TEXT NOT NULL,
  event TEXT NOT NULL,
  at INTEGER NOT NULL,
  issuer TEXT NOT NULL,
  subject TEXT NOT NULL,
  rules TEXT NOT NULL,
  state TEXT NOT NULL,
  ends INTEGER NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS access_events_grant ON access_events (grant_id);

-- Who ended all that a person or a device had, sign-ins too. Each grant that it ended has a row in access_events as well.
CREATE TABLE IF NOT EXISTS access_revocations (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  at INTEGER NOT NULL,
  issuer TEXT NOT NULL,
  subject TEXT NOT NULL,
  person TEXT NOT NULL,
  device TEXT NOT NULL,
  CHECK (person <> '' OR device <> '')
) STRICT;

-- A trigger is part of the statement that sets it off, so a change that cannot be recorded does not happen. D1 has no
-- transactions that a program could use for that.
CREATE TRIGGER IF NOT EXISTS access_grants_requested AFTER INSERT ON access_grants BEGIN
  INSERT INTO access_events (grant_id, event, at, issuer, subject, rules, state, ends)
  VALUES (NEW.id, NEW.event, NEW.event_at, NEW.event_issuer, NEW.event_subject, NEW.event_rules, NEW.state, NEW.ends);
END;
CREATE TRIGGER IF NOT EXISTS access_grants_changed AFTER UPDATE ON access_grants BEGIN
  INSERT INTO access_events (grant_id, event, at, issuer, subject, rules, state, ends)
  VALUES (NEW.id, NEW.event, NEW.event_at, NEW.event_issuer, NEW.event_subject, NEW.event_rules, NEW.state, NEW.ends);
END;
CREATE TRIGGER IF NOT EXISTS access_grants_kept BEFORE DELETE ON access_grants BEGIN
  SELECT RAISE(ABORT, 'access_grants is append-only');
END;
CREATE TRIGGER IF NOT EXISTS access_events_fixed BEFORE UPDATE ON access_events BEGIN
  SELECT RAISE(ABORT, 'access_events is append-only');
END;
CREATE TRIGGER IF NOT EXISTS access_events_kept BEFORE DELETE ON access_events BEGIN
  SELECT RAISE(ABORT, 'access_events is append-only');
END;

CREATE TRIGGER IF NOT EXISTS access_revocations_fixed BEFORE UPDATE ON access_revocations BEGIN
  SELECT RAISE(ABORT, 'access_revocations is append-only');
END;
CREATE TRIGGER IF NOT EXISTS access_revocations_kept BEFORE DELETE ON access_revocations BEGIN
  SELECT RAISE(ABORT, 'access_revocations is append-only');
END;

-- Proofs that a device has used, until they are too old to be used again.
CREATE TABLE IF NOT EXISTS access_proofs (
  device TEXT NOT NULL,
  id TEXT NOT NULL,
  expires INTEGER NOT NULL,
  PRIMARY KEY (device, id)
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS access_proofs_expires ON access_proofs (expires);
