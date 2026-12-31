CREATE SCHEMA IF NOT EXISTS state;

-- What the agency tells its states about itself. record is the whole DEMDataSet as JSON.
CREATE TABLE IF NOT EXISTS state.agencies (
  agency_id text PRIMARY KEY, name text NOT NULL DEFAULT '', version bigint NOT NULL DEFAULT 0, record jsonb NOT NULL DEFAULT '{}',
  changed_at timestamptz NOT NULL, changed_by text NOT NULL,
  chart_seq bigint NOT NULL DEFAULT 0,   -- how far charting's list was read
  read_at timestamptz, read_error text NOT NULL DEFAULT '');

-- Every version ever saved. Rows are only added.
CREATE TABLE IF NOT EXISTS state.versions (
  agency_id text NOT NULL, version bigint NOT NULL, record jsonb NOT NULL, at timestamptz NOT NULL, by_whom text NOT NULL, note text NOT NULL,
  PRIMARY KEY (agency_id, version));

-- Who changed a setting or pressed a button. Rows are only added.
CREATE TABLE IF NOT EXISTS state.events (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, detail text NOT NULL);

CREATE OR REPLACE FUNCTION state.keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'these records cannot be changed or deleted'; END $$;
CREATE OR REPLACE TRIGGER versions_keep BEFORE UPDATE OR DELETE ON state.versions FOR EACH ROW EXECUTE FUNCTION state.keep();
CREATE OR REPLACE TRIGGER versions_keep_all BEFORE TRUNCATE ON state.versions EXECUTE FUNCTION state.keep();
CREATE OR REPLACE TRIGGER events_keep BEFORE UPDATE OR DELETE ON state.events FOR EACH ROW EXECUTE FUNCTION state.keep();
CREATE OR REPLACE TRIGGER events_keep_all BEFORE TRUNCATE ON state.events EXECUTE FUNCTION state.keep();

-- A state's own setup file: what it asks for, and its own questions.
CREATE TABLE IF NOT EXISTS state.setups (
  state_code text PRIMARY KEY, record jsonb NOT NULL, effective text NOT NULL, at timestamptz NOT NULL, by_whom text NOT NULL);

-- Where one agency sends. password is sealed with a key that is not in the database.
CREATE TABLE IF NOT EXISTS state.places (
  place_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES state.agencies, state_code text NOT NULL, name text NOT NULL,
  url text NOT NULL, username text NOT NULL, password bytea, organization text NOT NULL, version text NOT NULL, extra bytea,
  active boolean NOT NULL DEFAULT false, send_charts boolean NOT NULL, send_agency boolean NOT NULL,
  from_date date NOT NULL, days int NOT NULL CHECK (days BETWEEN 1 AND 3650), empty_months boolean NOT NULL DEFAULT false,
  stopped text NOT NULL DEFAULT '',      -- why nothing is sent until a person looks
  fails int NOT NULL DEFAULT 0, rest_until timestamptz, trouble text NOT NULL DEFAULT '', trouble_since timestamptz,
  limit_kb int, limit_at timestamptz, last_ok timestamptz);
CREATE INDEX IF NOT EXISTS places_agency ON state.places (agency_id);

-- Every finished chart charting told us about.
CREATE TABLE IF NOT EXISTS state.charts (
  agency_id text NOT NULL, trip_id text NOT NULL, seq bigint NOT NULL, service_date date NOT NULL, run_number text NOT NULL,
  ready boolean NOT NULL, why text NOT NULL DEFAULT '', found_at timestamptz NOT NULL, PRIMARY KEY (agency_id, trip_id));

-- One row for each version of a file for each place.
CREATE TABLE IF NOT EXISTS state.sends (
  send_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, place_id text NOT NULL REFERENCES state.places, agency_id text NOT NULL,
  kind text NOT NULL CHECK (kind IN ('agency','chart')), subject text NOT NULL, version bigint NOT NULL, service_date date,
  status text NOT NULL CHECK (status IN ('waiting','sending','pending','accepted','already','partly','refused','held','too_big','lost','replaced')),
  code int, said text NOT NULL DEFAULT '', handle text NOT NULL DEFAULT '', messages jsonb NOT NULL DEFAULT '[]', more int NOT NULL DEFAULT 0,
  hash text NOT NULL DEFAULT '', bytes bigint NOT NULL DEFAULT 0, checked text NOT NULL DEFAULT '',
  tries int NOT NULL DEFAULT 0, asks int NOT NULL DEFAULT 0, unsure boolean NOT NULL DEFAULT false, lost_once boolean NOT NULL DEFAULT false,
  next_at timestamptz NOT NULL, made_at timestamptz NOT NULL, sent_at timestamptz, done_at timestamptz,
  UNIQUE (place_id, kind, subject, version));
CREATE INDEX IF NOT EXISTS sends_due ON state.sends (place_id, next_at) WHERE status IN ('waiting','sending','pending');
CREATE INDEX IF NOT EXISTS sends_subject ON state.sends (agency_id, kind, subject);
CREATE INDEX IF NOT EXISTS sends_status ON state.sends (agency_id, status, service_date);

-- Every request that went to a state, and what came back. Rows are only added.
CREATE TABLE IF NOT EXISTS state.requests (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, place_id text NOT NULL, send_id bigint, at timestamptz NOT NULL, what text NOT NULL,
  code int, result text NOT NULL, ms int NOT NULL);
CREATE INDEX IF NOT EXISTS requests_send ON state.requests (send_id);
CREATE OR REPLACE TRIGGER requests_keep BEFORE UPDATE OR DELETE ON state.requests FOR EACH ROW EXECUTE FUNCTION state.keep();
CREATE OR REPLACE TRIGGER requests_keep_all BEFORE TRUNCATE ON state.requests EXECUTE FUNCTION state.keep();

-- Months with no runs that a person has reported to the state.
CREATE TABLE IF NOT EXISTS state.empty_months (
  place_id text NOT NULL REFERENCES state.places, month text NOT NULL, at timestamptz NOT NULL, by_whom text NOT NULL, note text NOT NULL, PRIMARY KEY (place_id, month));
