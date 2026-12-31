-- One sign-in for all of Loaded Mile, and the log of who looked at what.
-- IDs are text. Safe to run again.

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'access_app') THEN
    CREATE ROLE access_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT pg_has_role(current_user, 'access_app', 'SET') THEN
    EXECUTE format('GRANT access_app TO %I', current_user);
  END IF;
END $$;

CREATE SCHEMA IF NOT EXISTS access;
SET search_path = access;

CREATE TABLE IF NOT EXISTS agencies (
  agency_id text PRIMARY KEY CHECK (agency_id ~ '^[A-Za-z0-9_-]{1,64}$'),
  name text NOT NULL,
  timezone text NOT NULL DEFAULT 'America/Chicago'
);

CREATE TABLE IF NOT EXISTS people (
  user_id text PRIMARY KEY CHECK (user_id ~ '^[A-Za-z0-9_.@-]{1,64}$'),
  email text NOT NULL UNIQUE,
  name text NOT NULL,
  state text NOT NULL DEFAULT 'invited' CHECK (state IN ('invited','active','removed')),
  password_hash text NOT NULL DEFAULT '',
  secret bytea,                          -- the authenticator secret, encrypted with a key that is not in the database
  last_step bigint NOT NULL DEFAULT 0,   -- a code works once
  added_at timestamptz NOT NULL,
  seen_at timestamptz,                   -- the last sign-in
  removed_at timestamptz
);

-- What a person may do, and where. agency_id '*' is every agency, now and later.
CREATE TABLE IF NOT EXISTS grants (
  user_id text NOT NULL REFERENCES people,
  role text NOT NULL CHECK (role IN ('owner','biller','agency_manager','dispatcher','crew','auditor')),
  agency_id text NOT NULL,
  given_by text NOT NULL,
  given_at timestamptz NOT NULL,
  PRIMARY KEY (user_id, role, agency_id)
);

-- What another part calls this person, when it is not their user_id.
CREATE TABLE IF NOT EXISTS names (
  user_id text NOT NULL REFERENCES people,
  part text NOT NULL,
  agency_id text NOT NULL,
  their_id text NOT NULL,
  PRIMARY KEY (user_id, part, agency_id)
);

CREATE TABLE IF NOT EXISTS devices (
  device_hash bytea PRIMARY KEY,
  user_id text NOT NULL REFERENCES people,
  first_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
  session_id text PRIMARY KEY,           -- not secret; it is what the log shows
  token_hash bytea NOT NULL UNIQUE,
  user_id text NOT NULL REFERENCES people,
  made_at timestamptz NOT NULL,
  used_at timestamptz NOT NULL,          -- the last thing the person did themself
  ends_at timestamptz NOT NULL,
  checked_at timestamptz NOT NULL,       -- the last time they typed a code
  address text NOT NULL,
  browser text NOT NULL
);
-- Each part of the program has its own cookie. All of them end with the session.
CREATE TABLE IF NOT EXISTS doors (
  token_hash bytea PRIMARY KEY,
  session_id text NOT NULL REFERENCES sessions ON DELETE CASCADE,
  part text NOT NULL
);
CREATE TABLE IF NOT EXISTS passes_in (    -- one-time codes that carry a sign-in to a part
  code_hash bytea PRIMARY KEY,
  session_id text NOT NULL REFERENCES sessions ON DELETE CASCADE,
  part text NOT NULL,
  state_hash bytea NOT NULL,             -- ties the code to the browser that asked
  expires_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS tries (
  what text PRIMARY KEY,
  failed int NOT NULL,
  since timestamptz NOT NULL,
  locked_until timestamptz
);

CREATE TABLE IF NOT EXISTS links (        -- one-time links for a first password, a new one, or a new phone
  token_hash bytea PRIMARY KEY,
  user_id text NOT NULL REFERENCES people,
  kind text NOT NULL CHECK (kind IN ('invite','password','phone')),
  made_by text NOT NULL,
  expires_at timestamptz NOT NULL,
  draft bytea                            -- the new authenticator secret, encrypted, until it is confirmed
);
CREATE TABLE IF NOT EXISTS spare_codes (
  user_id text NOT NULL REFERENCES people,
  code_hash bytea NOT NULL,
  PRIMARY KEY (user_id, code_hash)
);

CREATE TABLE IF NOT EXISTS passkeys (      -- the public half only
  credential_id bytea PRIMARY KEY,
  user_id text NOT NULL REFERENCES people,
  public_key bytea NOT NULL,
  count bigint NOT NULL,                 -- how often the device says it was used
  label text NOT NULL,
  added_at timestamptz NOT NULL,
  used_at timestamptz
);
CREATE TABLE IF NOT EXISTS challenges (    -- numbers a device was asked to sign
  challenge_hash bytea PRIMARY KEY,
  user_id text NOT NULL,                 -- empty when nobody is signed in yet
  expires_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS emergencies (
  emergency_id text PRIMARY KEY,
  user_id text NOT NULL REFERENCES people,
  agency_id text NOT NULL REFERENCES agencies,
  reason text NOT NULL,
  starts_at timestamptz NOT NULL,
  ends_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS alerts (
  alert_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  once text NOT NULL UNIQUE,             -- the same thing is told once
  at timestamptz NOT NULL,
  kind text NOT NULL,
  user_id text NOT NULL DEFAULT '',
  agency_id text NOT NULL DEFAULT '',
  what text NOT NULL,
  closed_at timestamptz,
  closed_by text NOT NULL DEFAULT '',
  note text NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS outbox (       -- letters to people. Nothing is sent: there is no live mode
  mail_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  at timestamptz NOT NULL,
  email text NOT NULL,
  subject text NOT NULL,
  body text NOT NULL
);

CREATE TABLE IF NOT EXISTS services (     -- keys for the other parts
  key_hash bytea PRIMARY KEY,
  part text NOT NULL,
  made_at timestamptz NOT NULL
);

-- The log. Each line carries the fingerprint of the line before it, so a line that
-- is changed, added in the middle or taken out breaks every fingerprint after it.
CREATE TABLE IF NOT EXISTS log (
  seq bigint PRIMARY KEY,
  at timestamptz NOT NULL,
  user_id text NOT NULL,
  session_id text NOT NULL,
  agency_id text NOT NULL,
  trip_id text NOT NULL,
  part text NOT NULL,
  action text NOT NULL,                  -- look, list, change, changed, refused, sign_in, and so on
  what text NOT NULL,
  trips text[] NOT NULL,                 -- every trip a list showed, as agency_id/trip_id
  emergency text NOT NULL,
  address text NOT NULL,
  before bytea NOT NULL,
  hash bytea NOT NULL
);
CREATE INDEX IF NOT EXISTS log_trip ON log (agency_id, trip_id, seq) WHERE trip_id <> '';
CREATE INDEX IF NOT EXISTS log_who ON log (user_id, seq);
CREATE INDEX IF NOT EXISTS log_shown ON log USING gin (trips);
CREATE INDEX IF NOT EXISTS log_at ON log (at);

CREATE TABLE IF NOT EXISTS log_end (one boolean PRIMARY KEY DEFAULT true CHECK (one), seq bigint NOT NULL, hash bytea NOT NULL);
INSERT INTO log_end (seq, hash) VALUES (0, sha256('loaded mile access log')) ON CONFLICT DO NOTHING;

-- A signed statement of where the log ended. A copy is kept in a file outside the database.
CREATE TABLE IF NOT EXISTS seals (
  seq bigint PRIMARY KEY,
  hash bytea NOT NULL,
  at timestamptz NOT NULL,
  key_id text NOT NULL,
  signature bytea NOT NULL
);

-- Length before value, so two different lines can never have the same bytes.
CREATE OR REPLACE FUNCTION part_of(v text) RETURNS bytea LANGUAGE sql IMMUTABLE STRICT AS
  $$ SELECT convert_to(octet_length(convert_to(v, 'UTF8')) || ':' || v, 'UTF8') $$;

CREATE OR REPLACE FUNCTION chain() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = access, pg_temp AS $$
DECLARE last record;
BEGIN
  -- Locking this row puts every line in one order, whoever writes it.
  SELECT seq, hash INTO STRICT last FROM log_end FOR UPDATE;
  NEW.seq := last.seq + 1;
  NEW.before := last.hash;
  NEW.at := date_trunc('microseconds', NEW.at);
  NEW.hash := sha256(NEW.before || part_of(NEW.seq::text) || part_of((extract(epoch FROM NEW.at) * 1000000)::bigint::text)
    || part_of(NEW.user_id) || part_of(NEW.session_id) || part_of(NEW.agency_id) || part_of(NEW.trip_id) || part_of(NEW.part)
    || part_of(NEW.action) || part_of(NEW.what) || part_of(array_to_string(NEW.trips, E'\n')) || part_of(NEW.emergency) || part_of(NEW.address));
  UPDATE log_end SET seq = NEW.seq, hash = NEW.hash;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS chain ON log;
CREATE TRIGGER chain BEFORE INSERT ON log FOR EACH ROW EXECUTE FUNCTION chain();

CREATE OR REPLACE FUNCTION refuse_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'the % cannot be changed', TG_TABLE_NAME; END $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['log','seals'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS no_change ON %I', t);
    EXECUTE format('CREATE TRIGGER no_change BEFORE UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION refuse_change()', t);
    EXECUTE format('DROP TRIGGER IF EXISTS no_truncate ON %I', t);
    EXECUTE format('CREATE TRIGGER no_truncate BEFORE TRUNCATE ON %I FOR EACH STATEMENT EXECUTE FUNCTION refuse_change()', t);
  END LOOP;
END $$;

-- Somebody must always be able to let people in.
CREATE OR REPLACE FUNCTION keep_an_owner() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = access, pg_temp AS $$
BEGIN
  PERFORM pg_advisory_xact_lock(7203141);
  IF EXISTS (SELECT 1 FROM grants WHERE role = 'owner') OR EXISTS (SELECT 1 FROM people WHERE state = 'active') THEN
    IF NOT EXISTS (SELECT 1 FROM grants JOIN people USING (user_id) WHERE role = 'owner' AND agency_id = '*' AND state <> 'removed') THEN
      RAISE EXCEPTION 'there must be an owner' USING ERRCODE = 'LM001';
    END IF;
  END IF;
  RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS keep_an_owner ON grants;
CREATE CONSTRAINT TRIGGER keep_an_owner AFTER UPDATE OR DELETE ON grants DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION keep_an_owner();
DROP TRIGGER IF EXISTS keep_an_owner ON people;
CREATE CONSTRAINT TRIGGER keep_an_owner AFTER UPDATE OF state ON people DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION keep_an_owner();

-- Reading the log or the alerts shows only the agencies the reader may see. The
-- program names them first; if it forgets, nothing is shown.
CREATE OR REPLACE FUNCTION may_see(agency text) RETURNS boolean LANGUAGE sql STABLE AS
  $$ SELECT coalesce(current_setting('access.see', true), '') = '*' OR agency = ANY (string_to_array(coalesce(current_setting('access.see', true), ''), ',')) $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['log','alerts'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('DROP POLICY IF EXISTS see ON %I', t);
    EXECUTE format('CREATE POLICY see ON %I FOR SELECT USING (may_see(agency_id))', t);
    EXECUTE format('DROP POLICY IF EXISTS add ON %I', t);
    EXECUTE format('CREATE POLICY add ON %I FOR INSERT WITH CHECK (true)', t);
  END LOOP;
END $$;
DROP POLICY IF EXISTS close ON alerts;
CREATE POLICY close ON alerts FOR UPDATE USING (may_see(agency_id));

GRANT USAGE ON SCHEMA access TO access_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA access TO access_app;
REVOKE UPDATE, DELETE ON log, seals, outbox, emergencies FROM access_app;
REVOKE INSERT, UPDATE, DELETE ON log_end FROM access_app;
REVOKE DELETE ON people, alerts, agencies FROM access_app;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA access TO access_app;
