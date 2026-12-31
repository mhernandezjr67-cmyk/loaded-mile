CREATE SCHEMA IF NOT EXISTS incidents;

CREATE TABLE IF NOT EXISTS incidents.agencies (
  agency_id text PRIMARY KEY, name text NOT NULL, timezone text NOT NULL DEFAULT '', settings jsonb NOT NULL, version int NOT NULL DEFAULT 0, trouble text NOT NULL DEFAULT '');

CREATE TABLE IF NOT EXISTS incidents.people (
  agency_id text NOT NULL REFERENCES incidents.agencies, staff_id text NOT NULL, name text NOT NULL, job text NOT NULL DEFAULT '', active boolean NOT NULL DEFAULT true, PRIMARY KEY (agency_id, staff_id));

CREATE TABLE IF NOT EXISTS incidents.vehicles (
  agency_id text NOT NULL REFERENCES incidents.agencies, vehicle_id text NOT NULL, name text NOT NULL, PRIMARY KEY (agency_id, vehicle_id));

-- facts are what the steps depend on, form what was reported, review what was found.
CREATE TABLE IF NOT EXISTS incidents.cases (
  case_id text PRIMARY KEY, agency_id text NOT NULL, happened_on date NOT NULL, number int NOT NULL,
  facts jsonb NOT NULL, form jsonb NOT NULL, review jsonb NOT NULL, version int NOT NULL DEFAULT 0, by_whom text NOT NULL, at timestamptz NOT NULL, closed boolean NOT NULL DEFAULT false,
  report_id text,         -- from the screen that sent it, so that a second try makes no second case
  FOREIGN KEY (agency_id) REFERENCES incidents.agencies);
CREATE INDEX IF NOT EXISTS cases_day ON incidents.cases (agency_id, happened_on);
CREATE UNIQUE INDEX IF NOT EXISTS cases_report ON incidents.cases (agency_id, report_id);
CREATE UNIQUE INDEX IF NOT EXISTS cases_number ON incidents.cases (agency_id, number);

-- Every earlier state of a case.
CREATE TABLE IF NOT EXISTS incidents.versions (
  case_id text NOT NULL REFERENCES incidents.cases, version int NOT NULL, facts jsonb NOT NULL, form jsonb NOT NULL, review jsonb NOT NULL, by_whom text NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (case_id, version));

-- What was done, for a case or for a year (of_id is the year then).
CREATE TABLE IF NOT EXISTS incidents.done (
  agency_id text NOT NULL REFERENCES incidents.agencies, of_id text NOT NULL, step text NOT NULL, done_at timestamptz NOT NULL, needed boolean NOT NULL DEFAULT true, note text NOT NULL DEFAULT '', by_whom text NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (agency_id, of_id, step));

CREATE TABLE IF NOT EXISTS incidents.files (
  file_id text PRIMARY KEY, agency_id text NOT NULL, case_id text NOT NULL REFERENCES incidents.cases, name text NOT NULL, type text NOT NULL, bytes bytea NOT NULL, by_whom text NOT NULL, at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS files_of ON incidents.files (case_id);

CREATE TABLE IF NOT EXISTS incidents.events (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, staff_id text NOT NULL, detail text NOT NULL);
CREATE INDEX IF NOT EXISTS events_agency ON incidents.events (agency_id, seq);

CREATE OR REPLACE FUNCTION incidents.keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'these records cannot be changed or deleted'; END $$;
CREATE OR REPLACE TRIGGER events_keep BEFORE UPDATE OR DELETE ON incidents.events FOR EACH ROW EXECUTE FUNCTION incidents.keep();
CREATE OR REPLACE TRIGGER events_keep_all BEFORE TRUNCATE ON incidents.events EXECUTE FUNCTION incidents.keep();
CREATE OR REPLACE TRIGGER versions_keep BEFORE UPDATE OR DELETE ON incidents.versions FOR EACH ROW EXECUTE FUNCTION incidents.keep();
CREATE OR REPLACE TRIGGER files_keep BEFORE UPDATE OR DELETE ON incidents.files FOR EACH ROW EXECUTE FUNCTION incidents.keep();
CREATE OR REPLACE TRIGGER cases_keep BEFORE DELETE ON incidents.cases FOR EACH ROW EXECUTE FUNCTION incidents.keep();
