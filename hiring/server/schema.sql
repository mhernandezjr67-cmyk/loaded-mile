CREATE SCHEMA IF NOT EXISTS hiring;

CREATE TABLE IF NOT EXISTS hiring.agencies (
  agency_id text PRIMARY KEY, name text NOT NULL, timezone text NOT NULL DEFAULT '', settings jsonb NOT NULL, version int NOT NULL DEFAULT 0, trouble text NOT NULL DEFAULT '',
  staff jsonb, shifts jsonb);  -- what dispatch said last; NULL while it never did

CREATE TABLE IF NOT EXISTS hiring.openings (
  opening_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES hiring.agencies, title text NOT NULL, job text NOT NULL, wanted int NOT NULL, words text NOT NULL DEFAULT '', since date NOT NULL, closed_on date);

-- facts are what the steps depend on, form the rest of what is known about somebody.
CREATE TABLE IF NOT EXISTS hiring.people (
  person_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES hiring.agencies, name text NOT NULL, opening_id text REFERENCES hiring.openings, facts jsonb NOT NULL, form jsonb NOT NULL,
  version int NOT NULL DEFAULT 0, by_whom text NOT NULL, at timestamptz NOT NULL, erased_at timestamptz);
CREATE INDEX IF NOT EXISTS people_agency ON hiring.people (agency_id);

-- Every earlier state of a person's page, until it is erased.
CREATE TABLE IF NOT EXISTS hiring.versions (
  person_id text NOT NULL REFERENCES hiring.people, version int NOT NULL, name text NOT NULL, facts jsonb NOT NULL, form jsonb NOT NULL, by_whom text NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (person_id, version));

CREATE TABLE IF NOT EXISTS hiring.done (
  person_id text NOT NULL REFERENCES hiring.people, step text NOT NULL, done_on date NOT NULL, needed boolean NOT NULL DEFAULT true, note text NOT NULL DEFAULT '', by_whom text NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (person_id, step));

CREATE TABLE IF NOT EXISTS hiring.notes (
  note_id text PRIMARY KEY, person_id text NOT NULL REFERENCES hiring.people, words text NOT NULL, by_whom text NOT NULL, at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS notes_of ON hiring.notes (person_id);

CREATE TABLE IF NOT EXISTS hiring.files (
  file_id text PRIMARY KEY, person_id text NOT NULL REFERENCES hiring.people, name text NOT NULL, type text NOT NULL, bytes bytea NOT NULL, by_whom text NOT NULL, at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS files_of ON hiring.files (person_id);

CREATE TABLE IF NOT EXISTS hiring.events (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, staff_id text NOT NULL, detail text NOT NULL);
CREATE INDEX IF NOT EXISTS events_agency ON hiring.events (agency_id, seq);

CREATE OR REPLACE FUNCTION hiring.keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'these records cannot be changed or deleted'; END $$;
CREATE OR REPLACE TRIGGER events_keep BEFORE UPDATE OR DELETE ON hiring.events FOR EACH ROW EXECUTE FUNCTION hiring.keep();
CREATE OR REPLACE TRIGGER events_keep_all BEFORE TRUNCATE ON hiring.events EXECUTE FUNCTION hiring.keep();
-- Papers can only go once the person's page is erased, which is allowed when their time is over.
CREATE OR REPLACE FUNCTION hiring.keep_papers() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF TG_OP = 'DELETE' AND EXISTS (SELECT 1 FROM hiring.people WHERE person_id = OLD.person_id AND erased_at IS NOT NULL) THEN RETURN OLD; END IF;
  RAISE EXCEPTION 'these records cannot be changed or deleted'; END $$;
CREATE OR REPLACE TRIGGER versions_keep BEFORE UPDATE OR DELETE ON hiring.versions FOR EACH ROW EXECUTE FUNCTION hiring.keep_papers();
CREATE OR REPLACE TRIGGER files_keep BEFORE UPDATE OR DELETE ON hiring.files FOR EACH ROW EXECUTE FUNCTION hiring.keep_papers();
CREATE OR REPLACE TRIGGER notes_keep BEFORE UPDATE OR DELETE ON hiring.notes FOR EACH ROW EXECUTE FUNCTION hiring.keep_papers();
CREATE OR REPLACE TRIGGER people_keep BEFORE DELETE ON hiring.people FOR EACH ROW EXECUTE FUNCTION hiring.keep();
