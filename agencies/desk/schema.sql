-- Ambulance agencies: what we know about each, who approved it, and which parts have it.
-- Safe to run again. This part belongs to the billing office, so it is not split by agency.

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'agencies_app') THEN
    CREATE ROLE agencies_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT pg_has_role(current_user, 'agencies_app', 'SET') THEN
    EXECUTE format('GRANT agencies_app TO %I', current_user);
  END IF;
END $$;

CREATE SCHEMA IF NOT EXISTS agencies;
SET search_path = agencies;

-- Every version of every profile is kept. One draft at a time waits for a second person.
CREATE TABLE IF NOT EXISTS versions (
  agency_id text NOT NULL CHECK (agency_id ~ '^[A-Z][A-Z0-9]{1,11}$'), version int NOT NULL CHECK (version > 0), body jsonb NOT NULL, why text NOT NULL,
  made_by text NOT NULL, made_by_name text NOT NULL, made_at timestamptz NOT NULL,
  approved_by text, approved_by_name text NOT NULL DEFAULT '', approved_at timestamptz, dropped_at timestamptz,
  PRIMARY KEY (agency_id, version), CHECK (approved_by <> made_by), CHECK ((approved_by IS NULL) = (approved_at IS NULL)), CHECK (approved_at IS NULL OR dropped_at IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS versions_draft ON versions (agency_id) WHERE approved_at IS NULL AND dropped_at IS NULL;
-- Two agencies never share an NPI. The check is on what is approved or waits for approval.
CREATE TABLE IF NOT EXISTS agencies (
  agency_id text PRIMARY KEY, version int, npi text NOT NULL UNIQUE, name text NOT NULL, -- version is the approved one
  started_by text NOT NULL DEFAULT '', started_at timestamptz
);
CREATE TABLE IF NOT EXISTS parts (
  agency_id text NOT NULL REFERENCES agencies, part text NOT NULL,
  version int NOT NULL DEFAULT 0,                              -- the profile it was last given
  state text NOT NULL CHECK (state IN ('waiting','written','away','trying','broken')),
  note text NOT NULL DEFAULT '', at timestamptz NOT NULL, tries int NOT NULL DEFAULT 0,
  checked_at timestamptz, differences jsonb NOT NULL DEFAULT '[]', PRIMARY KEY (agency_id, part)
);
CREATE TABLE IF NOT EXISTS steps (
  agency_id text NOT NULL REFERENCES agencies, step text NOT NULL, note text NOT NULL,
  done_by text NOT NULL, done_at timestamptz NOT NULL, PRIMARY KEY (agency_id, step)
);
CREATE TABLE IF NOT EXISTS outbox (
  event_id text PRIMARY KEY, seq bigint GENERATED ALWAYS AS IDENTITY, type text NOT NULL, agency_id text NOT NULL, body jsonb NOT NULL, at timestamptz NOT NULL, taken_at timestamptz
);
CREATE TABLE IF NOT EXISTS log (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, detail jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS log_agency ON log (agency_id, seq);

CREATE OR REPLACE FUNCTION refuse_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% cannot be changed', TG_TABLE_NAME; END $$;
DROP TRIGGER IF EXISTS no_change ON log;
CREATE TRIGGER no_change BEFORE UPDATE OR DELETE ON log FOR EACH ROW EXECUTE FUNCTION refuse_change();
DROP TRIGGER IF EXISTS no_truncate ON log;
CREATE TRIGGER no_truncate BEFORE TRUNCATE ON log FOR EACH STATEMENT EXECUTE FUNCTION refuse_change();
CREATE OR REPLACE FUNCTION keep_version() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' OR OLD.approved_at IS NOT NULL OR OLD.dropped_at IS NOT NULL
     OR (NEW.agency_id, NEW.version, NEW.body, NEW.why, NEW.made_by, NEW.made_at) IS DISTINCT FROM (OLD.agency_id, OLD.version, OLD.body, OLD.why, OLD.made_by, OLD.made_at)
  THEN RAISE EXCEPTION 'a version cannot be changed; make a new one'; END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS keep ON versions;
CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON versions FOR EACH ROW EXECUTE FUNCTION keep_version();

GRANT USAGE ON SCHEMA agencies TO agencies_app;
GRANT SELECT, INSERT, UPDATE ON ALL TABLES IN SCHEMA agencies TO agencies_app;
REVOKE UPDATE ON log FROM agencies_app;
GRANT DELETE ON steps TO agencies_app;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA agencies TO agencies_app;
