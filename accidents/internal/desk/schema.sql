-- Accidents: who pays for the ambulance when somebody else's insurance should.
-- Money is whole cents, dates are date, IDs are text. Safe to run again.

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'accidents_app') THEN
    CREATE ROLE accidents_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT pg_has_role(current_user, 'accidents_app', 'SET') THEN
    EXECUTE format('GRANT accidents_app TO %I', current_user);
  END IF;
END $$;

CREATE SCHEMA IF NOT EXISTS accidents;
SET search_path = accidents;

CREATE TABLE IF NOT EXISTS agencies (
  agency_id text PRIMARY KEY CHECK (agency_id ~ '^[A-Za-z0-9_-]{1,64}$'),
  name text NOT NULL, timezone text NOT NULL, address text NOT NULL, phone text NOT NULL DEFAULT '', lien_on_form boolean NOT NULL DEFAULT false
);
CREATE TABLE IF NOT EXISTS api_keys (key_hash bytea PRIMARY KEY, agency_id text NOT NULL REFERENCES agencies, label text NOT NULL);
CREATE TABLE IF NOT EXISTS messages (
  agency_id text NOT NULL REFERENCES agencies, message_id text NOT NULL,
  body_hash bytea NOT NULL, answer jsonb NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (agency_id, message_id)
);

-- One accident of one patient. Its trips find it by the patient and the day it happened,
-- so the order in which they arrive does not matter.
CREATE TABLE IF NOT EXISTS cases (
  agency_id text NOT NULL REFERENCES agencies, case_id text NOT NULL, patient_id text NOT NULL,
  happened_on text NOT NULL,             -- the day, or the trip it belongs to while the day is not known
  facts jsonb NOT NULL DEFAULT '{}', lien jsonb NOT NULL DEFAULT '{}',
  state text NOT NULL DEFAULT 'none', asked_on date, open_cents bigint NOT NULL DEFAULT 0, made_at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, case_id), UNIQUE (agency_id, patient_id, happened_on)
);
CREATE INDEX IF NOT EXISTS cases_state ON cases (agency_id, state) WHERE state NOT IN ('none','done');
CREATE TABLE IF NOT EXISTS trips (
  agency_id text NOT NULL REFERENCES agencies, trip_id text NOT NULL, version bigint NOT NULL,
  patient_id text NOT NULL, patient text NOT NULL, service_date date NOT NULL, body jsonb NOT NULL,
  case_id text, plan jsonb NOT NULL DEFAULT '{}', state text NOT NULL DEFAULT 'none', told int NOT NULL DEFAULT 0, told_hash bytea, decided_on date NOT NULL,
  PRIMARY KEY (agency_id, trip_id), FOREIGN KEY (agency_id, case_id) REFERENCES cases
);
CREATE INDEX IF NOT EXISTS trips_patient ON trips (agency_id, patient_id);
CREATE INDEX IF NOT EXISTS trips_case ON trips (agency_id, case_id);
CREATE INDEX IF NOT EXISTS trips_open ON trips (agency_id, decided_on) WHERE state NOT IN ('none','done');
-- What people told us, about an accident or about one trip. It is laid over what the feed says.
CREATE TABLE IF NOT EXISTS answers (
  agency_id text NOT NULL REFERENCES agencies, about text NOT NULL, field text NOT NULL, value jsonb NOT NULL,
  why text NOT NULL, by_whom text NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (agency_id, about, field)
);
CREATE TABLE IF NOT EXISTS letters (
  agency_id text NOT NULL, letter_id text NOT NULL, case_id text NOT NULL, kind text NOT NULL, stage int NOT NULL,
  to_name text NOT NULL, to_address text NOT NULL, body jsonb NOT NULL, on_date date NOT NULL,
  PRIMARY KEY (agency_id, letter_id), UNIQUE (agency_id, case_id, kind, stage), FOREIGN KEY (agency_id, case_id) REFERENCES cases
);

CREATE TABLE IF NOT EXISTS liens (
  agency_id text NOT NULL, lien_id text NOT NULL, case_id text NOT NULL, notice jsonb NOT NULL, county text NOT NULL,
  made_at timestamptz NOT NULL,
  signed_by text, signed_name text NOT NULL DEFAULT '', signed_on date,       -- our notice to the county clerk
  filed_on date, instrument text NOT NULL DEFAULT '', clerk_told_us date,     -- the clerk recorded it, and we heard of it
  patient_told date, told_how text NOT NULL DEFAULT '',                       -- letter, or the paper signed at the scene
  end_why text NOT NULL DEFAULT '', end_signed_by text, end_signed_name text NOT NULL DEFAULT '', end_signed_on date, ended_on date,
  dropped_at timestamptz, dropped_why text NOT NULL DEFAULT '', dropped_by text NOT NULL DEFAULT '', -- before it was ever filed
  PRIMARY KEY (agency_id, lien_id), FOREIGN KEY (agency_id, case_id) REFERENCES cases,
  CHECK (filed_on IS NULL OR signed_on IS NOT NULL), CHECK (ended_on IS NULL OR (end_signed_on IS NOT NULL AND filed_on IS NOT NULL)),
  CHECK (end_signed_on IS NULL OR filed_on IS NOT NULL), CHECK (dropped_at IS NULL OR filed_on IS NULL), CHECK (clerk_told_us >= filed_on)
);
CREATE UNIQUE INDEX IF NOT EXISTS liens_one ON liens (agency_id, case_id) WHERE ended_on IS NULL AND dropped_at IS NULL;

CREATE TABLE IF NOT EXISTS offers (
  agency_id text NOT NULL, offer_id text NOT NULL, case_id text NOT NULL, from_name text NOT NULL,
  cents bigint NOT NULL CHECK (cents > 0), open_cents bigint NOT NULL CHECK (open_cents >= cents), rest text NOT NULL CHECK (rest IN ('forgive','patient')),
  split jsonb NOT NULL, paid_before bigint NOT NULL, why text NOT NULL, made_by text NOT NULL, made_by_name text NOT NULL, made_at timestamptz NOT NULL,
  approved_by text, approved_by_name text NOT NULL DEFAULT '', approved_at timestamptz, refused_at timestamptz, paid_on date,
  PRIMARY KEY (agency_id, offer_id), FOREIGN KEY (agency_id, case_id) REFERENCES cases,
  CHECK (approved_by IS NULL OR approved_by <> made_by OR cents = open_cents), CHECK (approved_at IS NULL OR refused_at IS NULL), CHECK (paid_on IS NULL OR approved_at IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS offers_one ON offers (agency_id, case_id) WHERE refused_at IS NULL AND paid_on IS NULL;

CREATE TABLE IF NOT EXISTS outbox (
  agency_id text NOT NULL REFERENCES agencies, event_id text NOT NULL, seq bigint GENERATED ALWAYS AS IDENTITY,
  type text NOT NULL, body jsonb NOT NULL, at timestamptz NOT NULL, taken_at timestamptz, PRIMARY KEY (agency_id, event_id)
);
CREATE INDEX IF NOT EXISTS outbox_new ON outbox (agency_id, seq) WHERE taken_at IS NULL;
CREATE TABLE IF NOT EXISTS log (
  agency_id text NOT NULL REFERENCES agencies, seq bigint GENERATED ALWAYS AS IDENTITY,
  at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, about text NOT NULL, detail jsonb NOT NULL DEFAULT '{}', PRIMARY KEY (agency_id, seq)
);
CREATE INDEX IF NOT EXISTS log_about ON log (agency_id, about);

CREATE OR REPLACE FUNCTION refuse_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% cannot be changed', TG_TABLE_NAME; END $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['letters','log','messages'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS no_change ON %I', t);
    EXECUTE format('CREATE TRIGGER no_change BEFORE UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION refuse_change()', t);
    EXECUTE format('DROP TRIGGER IF EXISTS no_truncate ON %I', t);
    EXECUTE format('CREATE TRIGGER no_truncate BEFORE TRUNCATE ON %I FOR EACH STATEMENT EXECUTE FUNCTION refuse_change()', t);
  END LOOP;
END $$;
-- A lien goes one way. What was signed stays as it was signed, and an ended or dropped lien is closed for good.
CREATE OR REPLACE FUNCTION keep_lien() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' OR OLD.ended_on IS NOT NULL OR OLD.dropped_at IS NOT NULL OR (NEW.agency_id, NEW.lien_id, NEW.case_id) IS DISTINCT FROM (OLD.agency_id, OLD.lien_id, OLD.case_id)
     OR (OLD.signed_on IS NOT NULL AND (NEW.notice, NEW.county, NEW.signed_by, NEW.signed_on) IS DISTINCT FROM (OLD.notice, OLD.county, OLD.signed_by, OLD.signed_on))
     OR (OLD.filed_on IS NOT NULL AND (NEW.filed_on, NEW.instrument, NEW.clerk_told_us) IS DISTINCT FROM (OLD.filed_on, OLD.instrument, OLD.clerk_told_us))
     OR (OLD.patient_told IS NOT NULL AND (NEW.patient_told, NEW.told_how) IS DISTINCT FROM (OLD.patient_told, OLD.told_how))
     OR (OLD.end_signed_on IS NOT NULL AND (NEW.end_signed_on, NEW.end_signed_by, NEW.end_why) IS DISTINCT FROM (OLD.end_signed_on, OLD.end_signed_by, OLD.end_why))
  THEN RAISE EXCEPTION 'this lien cannot be changed that way'; END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS keep ON liens;
CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON liens FOR EACH ROW EXECUTE FUNCTION keep_lien();
CREATE OR REPLACE FUNCTION keep_offer() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' OR OLD.refused_at IS NOT NULL OR OLD.paid_on IS NOT NULL
     OR (NEW.case_id, NEW.from_name, NEW.cents, NEW.open_cents, NEW.rest, NEW.split, NEW.paid_before, NEW.made_by) IS DISTINCT FROM (OLD.case_id, OLD.from_name, OLD.cents, OLD.open_cents, OLD.rest, OLD.split, OLD.paid_before, OLD.made_by)
     OR (OLD.approved_at IS NOT NULL AND (NEW.approved_at, NEW.approved_by) IS DISTINCT FROM (OLD.approved_at, OLD.approved_by))
  THEN RAISE EXCEPTION 'an offer cannot be changed; write down a new one'; END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS keep ON offers;
CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON offers FOR EACH ROW EXECUTE FUNCTION keep_offer();

-- KEEP AGENCIES APART: the database shows each connection only the agency it named.
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['messages','cases','trips','answers','letters','liens','offers','outbox','log'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('DROP POLICY IF EXISTS own_agency ON %I', t);
    EXECUTE format('CREATE POLICY own_agency ON %I USING (agency_id = current_setting(''accidents.agency_id'', true)) WITH CHECK (agency_id = current_setting(''accidents.agency_id'', true))', t);
  END LOOP;
END $$;

GRANT USAGE ON SCHEMA accidents TO accidents_app;
GRANT SELECT, INSERT, UPDATE ON ALL TABLES IN SCHEMA accidents TO accidents_app;
REVOKE UPDATE ON letters, log, messages FROM accidents_app;
GRANT DELETE ON answers TO accidents_app; -- an answer moves with its trip to another accident
GRANT USAGE ON ALL SEQUENCES IN SCHEMA accidents TO accidents_app;
