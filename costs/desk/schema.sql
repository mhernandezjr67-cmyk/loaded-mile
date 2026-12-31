-- Everything here can run again on tables that are there already.
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'costs_app') THEN
    CREATE ROLE costs_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT pg_has_role(current_user, 'costs_app', 'SET') THEN
    EXECUTE format('GRANT costs_app TO %I', current_user);
  END IF;
END $$;

CREATE SCHEMA IF NOT EXISTS costs;
SET search_path = costs;

CREATE TABLE IF NOT EXISTS agencies (
  agency_id text PRIMARY KEY CHECK (agency_id ~ '^[A-Za-z0-9_-]{1,64}$'),
  name text NOT NULL, timezone text NOT NULL,
  owner text NOT NULL DEFAULT '' CHECK (owner IN ('', 'for_profit', 'nonprofit', 'government'))
);

-- One duty of one ambulance with its crew. A duty that was called off is gone, not deleted.
CREATE TABLE IF NOT EXISTS duties (
  agency_id text NOT NULL REFERENCES agencies, duty_id text NOT NULL, version bigint NOT NULL,
  day date NOT NULL, month text GENERATED ALWAYS AS (lpad(extract(year FROM day)::text, 4, '0') || '-' || lpad(extract(month FROM day)::text, 2, '0')) STORED,
  pool text NOT NULL, minutes bigint NOT NULL CHECK (minutes BETWEEN 0 AND 10000), gone boolean NOT NULL DEFAULT false,
  PRIMARY KEY (agency_id, duty_id)
);
CREATE INDEX IF NOT EXISTS duties_month ON duties (agency_id, month);

-- One call an ambulance went to. level is empty when nobody was carried. Miles are in tenths.
CREATE TABLE IF NOT EXISTS trips (
  agency_id text NOT NULL REFERENCES agencies, trip_id text NOT NULL, version bigint NOT NULL,
  day date NOT NULL, month text GENERATED ALWAYS AS (lpad(extract(year FROM day)::text, 4, '0') || '-' || lpad(extract(month FROM day)::text, 2, '0')) STORED,
  pool text NOT NULL, level text NOT NULL, minutes bigint NOT NULL CHECK (minutes >= 0), miles bigint NOT NULL CHECK (miles >= 0), empty_miles bigint NOT NULL CHECK (empty_miles >= 0),
  payer text NOT NULL, contract text NOT NULL, charge_cents bigint NOT NULL CHECK (charge_cents >= 0), paid_cents bigint NOT NULL, open_cents bigint NOT NULL CHECK (open_cents >= 0),
  gone boolean NOT NULL DEFAULT false,
  PRIMARY KEY (agency_id, trip_id)
);
CREATE INDEX IF NOT EXISTS trips_month ON trips (agency_id, month);

-- One cost, or money that is not for a ride. It may be for many months, and only partly for ambulances.
-- A cost is never changed or deleted by a person. It is taken back, and a new one is written.
CREATE TABLE IF NOT EXISTS lines (
  agency_id text NOT NULL REFERENCES agencies, line_id text NOT NULL, version bigint NOT NULL DEFAULT 1, kind text NOT NULL, pool text NOT NULL DEFAULT '',
  cents bigint NOT NULL, first_month text NOT NULL CHECK (first_month ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'), months int NOT NULL CHECK (months BETWEEN 1 AND 600),
  share_bps int NOT NULL DEFAULT 10000 CHECK (share_bps BETWEEN 0 AND 10000), note text NOT NULL DEFAULT '', source text NOT NULL,
  who text NOT NULL, at timestamptz NOT NULL, undone_by text, undone_at timestamptz, undone_why text,
  PRIMARY KEY (agency_id, line_id)
);

-- What a person said to a question about a month, such as why there was no fuel.
CREATE TABLE IF NOT EXISTS answers (
  agency_id text NOT NULL REFERENCES agencies, month text NOT NULL, question text NOT NULL, answer text NOT NULL, who text NOT NULL, at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, month, question)
);

CREATE TABLE IF NOT EXISTS approvals (
  agency_id text NOT NULL REFERENCES agencies, month text NOT NULL, number int NOT NULL, hash text NOT NULL, cost_cents bigint NOT NULL, rides int NOT NULL, who text NOT NULL, at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, month, number)
);

CREATE TABLE IF NOT EXISTS log (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL REFERENCES agencies, at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, about text NOT NULL
);
CREATE INDEX IF NOT EXISTS log_agency ON log (agency_id, id);

-- The other part that wants the lowest price that covers cost. One row an agency, sent until it took it.
CREATE TABLE IF NOT EXISTS sends (
  agency_id text PRIMARY KEY REFERENCES agencies, body jsonb NOT NULL, sent_at timestamptz, tries int NOT NULL DEFAULT 0, next_at timestamptz NOT NULL, trouble text NOT NULL DEFAULT ''
);

-- The other parts this one reads by itself, and how that goes.
CREATE TABLE IF NOT EXISTS sources (
  agency_id text NOT NULL REFERENCES agencies, name text NOT NULL, at timestamptz, until text NOT NULL DEFAULT '', trouble text NOT NULL DEFAULT '', PRIMARY KEY (agency_id, name)
);

CREATE OR REPLACE FUNCTION no_change() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION '% is only ever added to', TG_TABLE_NAME; END $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['log', 'approvals'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS no_change ON %I; CREATE TRIGGER no_change BEFORE UPDATE OR DELETE OR TRUNCATE ON %I FOR EACH STATEMENT EXECUTE FUNCTION no_change()', t, t);
  END LOOP;
  FOREACH t IN ARRAY ARRAY['duties', 'trips', 'lines', 'answers', 'approvals', 'log', 'sends', 'sources'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY; ALTER TABLE %I FORCE ROW LEVEL SECURITY; DROP POLICY IF EXISTS own ON %I; CREATE POLICY own ON %I USING (agency_id = current_setting(''costs.agency_id'', true)) WITH CHECK (agency_id = current_setting(''costs.agency_id'', true))', t, t, t, t);
  END LOOP;
END $$;
GRANT USAGE ON SCHEMA costs TO costs_app;
GRANT SELECT, INSERT, UPDATE ON ALL TABLES IN SCHEMA costs TO costs_app;
REVOKE UPDATE ON log, approvals FROM costs_app;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA costs TO costs_app;
