CREATE SCHEMA IF NOT EXISTS safety;

CREATE TABLE IF NOT EXISTS safety.agencies (
  agency_id text PRIMARY KEY, name text NOT NULL, timezone text NOT NULL DEFAULT '', settings jsonb NOT NULL, version int NOT NULL DEFAULT 0, trouble text NOT NULL DEFAULT '');

CREATE TABLE IF NOT EXISTS safety.people (
  agency_id text NOT NULL REFERENCES safety.agencies, staff_id text NOT NULL, name text NOT NULL, job text NOT NULL DEFAULT '', active boolean NOT NULL DEFAULT true, PRIMARY KEY (agency_id, staff_id));

-- One thing that happened to one person. facts are what the rules look at, form is the rest.
CREATE TABLE IF NOT EXISTS safety.cases (
  case_id text PRIMARY KEY, agency_id text NOT NULL, staff_id text NOT NULL, happened_on date NOT NULL, number int,          -- on the log of its year
  facts jsonb NOT NULL, form jsonb NOT NULL, version int NOT NULL DEFAULT 0, by_whom text NOT NULL, at timestamptz NOT NULL, closed boolean NOT NULL DEFAULT false,
  report_id text,         -- from the screen that sent it, so that a second try makes no second case
  FOREIGN KEY (agency_id, staff_id) REFERENCES safety.people);
CREATE INDEX IF NOT EXISTS cases_day ON safety.cases (agency_id, happened_on);
CREATE UNIQUE INDEX IF NOT EXISTS cases_report ON safety.cases (agency_id, report_id);
CREATE UNIQUE INDEX IF NOT EXISTS cases_number ON safety.cases (agency_id, (extract(year FROM happened_on)), number);

-- Every earlier state of a case.
CREATE TABLE IF NOT EXISTS safety.versions (
  case_id text NOT NULL REFERENCES safety.cases, version int NOT NULL, staff_id text NOT NULL, facts jsonb NOT NULL, form jsonb NOT NULL, by_whom text NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (case_id, version));

-- What was done, for a case or for a year's log (of_id is the year then).
CREATE TABLE IF NOT EXISTS safety.done (
  agency_id text NOT NULL REFERENCES safety.agencies, of_id text NOT NULL, step text NOT NULL, done_at timestamptz NOT NULL, needed boolean NOT NULL DEFAULT true, note text NOT NULL DEFAULT '', by_whom text NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (agency_id, of_id, step));

CREATE TABLE IF NOT EXISTS safety.years (
  agency_id text NOT NULL REFERENCES safety.agencies, year int NOT NULL, people int NOT NULL DEFAULT 0, hours bigint NOT NULL DEFAULT 0, executive text NOT NULL DEFAULT '', title text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', PRIMARY KEY (agency_id, year));

CREATE TABLE IF NOT EXISTS safety.files (
  file_id text PRIMARY KEY, agency_id text NOT NULL, case_id text NOT NULL REFERENCES safety.cases, name text NOT NULL, type text NOT NULL, bytes bytea NOT NULL, by_whom text NOT NULL, at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS files_of ON safety.files (case_id);

CREATE TABLE IF NOT EXISTS safety.events (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, staff_id text NOT NULL, detail text NOT NULL);
CREATE INDEX IF NOT EXISTS events_agency ON safety.events (agency_id, seq);

CREATE OR REPLACE FUNCTION safety.keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'these records cannot be changed or deleted'; END $$;
CREATE OR REPLACE TRIGGER events_keep BEFORE UPDATE OR DELETE ON safety.events FOR EACH ROW EXECUTE FUNCTION safety.keep();
CREATE OR REPLACE TRIGGER events_keep_all BEFORE TRUNCATE ON safety.events EXECUTE FUNCTION safety.keep();
CREATE OR REPLACE TRIGGER versions_keep BEFORE UPDATE OR DELETE ON safety.versions FOR EACH ROW EXECUTE FUNCTION safety.keep();
CREATE OR REPLACE TRIGGER files_keep BEFORE UPDATE OR DELETE ON safety.files FOR EACH ROW EXECUTE FUNCTION safety.keep();
CREATE OR REPLACE TRIGGER cases_keep BEFORE DELETE ON safety.cases FOR EACH ROW EXECUTE FUNCTION safety.keep();
