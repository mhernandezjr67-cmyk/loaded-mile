CREATE SCHEMA IF NOT EXISTS quality;

CREATE TABLE IF NOT EXISTS quality.agencies (
  agency_id text PRIMARY KEY, name text NOT NULL, settings jsonb NOT NULL DEFAULT '{}', settings_version int NOT NULL DEFAULT 0,
  secret text NOT NULL,                  -- decides the random sample, so that nobody can tell ahead which chart is picked
  chart_seq bigint NOT NULL DEFAULT 0,   -- how far charting's list was read
  read_at timestamptz, read_error text NOT NULL DEFAULT '');

-- Who may see quality work. This list is separate from the billing side's on purpose.
CREATE TABLE IF NOT EXISTS quality.people (
  person_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES quality.agencies, user_id text NOT NULL, name text NOT NULL,
  role text NOT NULL CHECK (role IN ('director','reviewer','crew')), crew_id text NOT NULL DEFAULT '',
  salt bytea, hash bytea, active boolean NOT NULL DEFAULT true, UNIQUE (agency_id, user_id));
CREATE TABLE IF NOT EXISTS quality.sessions (token_hash text PRIMARY KEY, person_id text NOT NULL REFERENCES quality.people, expires_at timestamptz NOT NULL);

-- The names behind the crew numbers in the charts.
CREATE TABLE IF NOT EXISTS quality.crew (agency_id text NOT NULL REFERENCES quality.agencies, crew_id text NOT NULL, name text NOT NULL, PRIMARY KEY (agency_id, crew_id));

-- The newest version of each finished chart, without who the patient is.
CREATE TABLE IF NOT EXISTS quality.charts (
  agency_id text NOT NULL REFERENCES quality.agencies, trip_id text NOT NULL, version int NOT NULL, service_date date NOT NULL, run_number text NOT NULL,
  unit text NOT NULL, crew text[] NOT NULL, about text NOT NULL, has text[] NOT NULL, reasons jsonb NOT NULL, read_at timestamptz NOT NULL, PRIMARY KEY (agency_id, trip_id));
CREATE INDEX IF NOT EXISTS charts_date ON quality.charts (agency_id, service_date);
CREATE INDEX IF NOT EXISTS charts_crew ON quality.charts USING gin (crew);

-- Every version of a chart that was read. Rows are only added.
CREATE TABLE IF NOT EXISTS quality.files (agency_id text NOT NULL, trip_id text NOT NULL, version int NOT NULL, at timestamptz NOT NULL, file bytea NOT NULL, PRIMARY KEY (agency_id, trip_id, version));

-- How each chart did on each national measure it counts for.
CREATE TABLE IF NOT EXISTS quality.results (
  agency_id text NOT NULL, trip_id text NOT NULL, measure text NOT NULL, n smallint NOT NULL, service_date date NOT NULL, met boolean NOT NULL, grp text NOT NULL, why text NOT NULL,
  PRIMARY KEY (agency_id, trip_id, measure, n), FOREIGN KEY (agency_id, trip_id) REFERENCES quality.charts);
CREATE INDEX IF NOT EXISTS results_date ON quality.results (agency_id, service_date, measure);

CREATE TABLE IF NOT EXISTS quality.reviews (
  agency_id text NOT NULL, trip_id text NOT NULL, status text NOT NULL CHECK (status IN ('waiting','open','director','done')),
  reasons jsonb NOT NULL, first boolean NOT NULL, made_at timestamptz NOT NULL, due date NOT NULL,
  person_id text REFERENCES quality.people, opened_at timestamptz, saved_at timestamptz, version int,       -- the version of the chart that was looked at
  answers jsonb NOT NULL DEFAULT '[]', edits int NOT NULL DEFAULT 0, outcome text NOT NULL DEFAULT '' CHECK (outcome IN ('','good','learn','concern','not_needed')),
  sent_up_by text REFERENCES quality.people, done_at timestamptz, done_by text REFERENCES quality.people, news timestamptz, -- the crew answered since
  PRIMARY KEY (agency_id, trip_id), FOREIGN KEY (agency_id, trip_id) REFERENCES quality.charts);
CREATE INDEX IF NOT EXISTS reviews_status ON quality.reviews (agency_id, status, first DESC, due);

-- What people wrote. Rows are only added.
CREATE TABLE IF NOT EXISTS quality.notes (
  note_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, trip_id text NOT NULL, at timestamptz NOT NULL, person_id text NOT NULL REFERENCES quality.people,
  kind text NOT NULL CHECK (kind IN ('team','crew','answer')), body text NOT NULL);
CREATE INDEX IF NOT EXISTS notes_trip ON quality.notes (agency_id, trip_id);
CREATE TABLE IF NOT EXISTS quality.seen (note_id bigint NOT NULL REFERENCES quality.notes, person_id text NOT NULL REFERENCES quality.people, at timestamptz NOT NULL, PRIMARY KEY (note_id, person_id));

CREATE TABLE IF NOT EXISTS quality.tasks (
  task_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES quality.agencies, trip_id text NOT NULL DEFAULT '', crew_id text NOT NULL DEFAULT '', what text NOT NULL, due date NOT NULL,
  made_at timestamptz NOT NULL, made_by text NOT NULL REFERENCES quality.people, done_at timestamptz, done_by text REFERENCES quality.people, note text NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS tasks_agency ON quality.tasks (agency_id, done_at, due);

-- Months whose random sample was topped up.
CREATE TABLE IF NOT EXISTS quality.months (agency_id text NOT NULL, month text NOT NULL, at timestamptz NOT NULL, added int NOT NULL, PRIMARY KEY (agency_id, month));

-- Who did what and who looked at which chart. Rows are only added.
CREATE TABLE IF NOT EXISTS quality.events (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, at timestamptz NOT NULL, person_id text NOT NULL, what text NOT NULL, trip_id text NOT NULL, detail jsonb NOT NULL);
CREATE INDEX IF NOT EXISTS events_agency ON quality.events (agency_id, seq);

CREATE OR REPLACE FUNCTION quality.keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'these records cannot be changed or deleted'; END $$;
CREATE OR REPLACE TRIGGER files_keep BEFORE UPDATE OR DELETE ON quality.files FOR EACH ROW EXECUTE FUNCTION quality.keep();
CREATE OR REPLACE TRIGGER files_keep_all BEFORE TRUNCATE ON quality.files EXECUTE FUNCTION quality.keep();
CREATE OR REPLACE TRIGGER notes_keep BEFORE UPDATE OR DELETE ON quality.notes FOR EACH ROW EXECUTE FUNCTION quality.keep();
CREATE OR REPLACE TRIGGER events_keep BEFORE UPDATE OR DELETE ON quality.events FOR EACH ROW EXECUTE FUNCTION quality.keep();
CREATE OR REPLACE TRIGGER events_keep_all BEFORE TRUNCATE ON quality.events EXECUTE FUNCTION quality.keep();
