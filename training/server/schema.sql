CREATE SCHEMA IF NOT EXISTS training;

CREATE TABLE IF NOT EXISTS training.agencies (
  agency_id text PRIMARY KEY, name text NOT NULL, timezone text NOT NULL DEFAULT '', dispatch_at timestamptz, trouble text NOT NULL DEFAULT '');

CREATE TABLE IF NOT EXISTS training.people (
  agency_id text NOT NULL REFERENCES training.agencies, staff_id text NOT NULL, name text NOT NULL, level text NOT NULL DEFAULT 'emt', hired_on date, birth_date date,
  in_dispatch boolean NOT NULL DEFAULT false, active boolean NOT NULL DEFAULT true, email text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '',
  way text NOT NULL DEFAULT 'education', way_done date,           -- how they renew the state's certificate, and when a course or an exam was passed
  dispatch_level text NOT NULL DEFAULT '', dispatch_until date,   -- what dispatch plans with
  PRIMARY KEY (agency_id, staff_id));

-- What a person has to hold.
CREATE TABLE IF NOT EXISTS training.kinds (
  agency_id text NOT NULL REFERENCES training.agencies, kind_id text NOT NULL, place int NOT NULL, kind jsonb NOT NULL, PRIMARY KEY (agency_id, kind_id));

CREATE TABLE IF NOT EXISTS training.classes (
  class_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES training.agencies, title text NOT NULL, on_date date NOT NULL, starts text NOT NULL DEFAULT '', lasts int NOT NULL DEFAULT 0, place text NOT NULL DEFAULT '', teacher text NOT NULL DEFAULT '',
  approval text NOT NULL DEFAULT '', kinds text[] NOT NULL DEFAULT '{}', areas jsonb NOT NULL DEFAULT '{}', status text NOT NULL DEFAULT 'planned' CHECK (status IN ('planned','held','cancelled')),
  invited text[] NOT NULL DEFAULT '{}', came text[] NOT NULL DEFAULT '{}', note text NOT NULL DEFAULT '', version int NOT NULL DEFAULT 0);

-- What a person holds, and every hour of class. Nothing is deleted: a mistake is taken back.
CREATE TABLE IF NOT EXISTS training.papers (
  paper_id text PRIMARY KEY, agency_id text NOT NULL, staff_id text NOT NULL, kind_id text NOT NULL, number text NOT NULL DEFAULT '', from_date date /* not known when nobody said it */, to_date date, level text NOT NULL DEFAULT '', declined boolean NOT NULL DEFAULT false,
  checked_on date, checked_by text NOT NULL DEFAULT '', class_id text REFERENCES training.classes, note text NOT NULL DEFAULT '', by_whom text NOT NULL, at timestamptz NOT NULL, undone boolean NOT NULL DEFAULT false, CHECK (to_date>=from_date),
  FOREIGN KEY (agency_id, staff_id) REFERENCES training.people, FOREIGN KEY (agency_id, kind_id) REFERENCES training.kinds);
CREATE INDEX IF NOT EXISTS papers_person ON training.papers (agency_id, staff_id) WHERE NOT undone;

CREATE TABLE IF NOT EXISTS training.credits (
  credit_id text PRIMARY KEY, agency_id text NOT NULL, staff_id text NOT NULL, title text NOT NULL, on_date date NOT NULL, area text NOT NULL, minutes int NOT NULL CHECK (minutes>0), approval text NOT NULL DEFAULT '',
  class_id text REFERENCES training.classes, by_whom text NOT NULL, at timestamptz NOT NULL, undone boolean NOT NULL DEFAULT false, FOREIGN KEY (agency_id, staff_id) REFERENCES training.people);
CREATE INDEX IF NOT EXISTS credits_person ON training.credits (agency_id, staff_id) WHERE NOT undone;

-- A scan or a photo of a card, a certificate or a sign-in sheet.
CREATE TABLE IF NOT EXISTS training.files (
  file_id text PRIMARY KEY, agency_id text NOT NULL, of_id text NOT NULL, name text NOT NULL, type text NOT NULL, bytes bytea NOT NULL, by_whom text NOT NULL, at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS files_of ON training.files (agency_id, of_id);

-- Who was planned to work when, from dispatch.
CREATE TABLE IF NOT EXISTS training.shifts (
  agency_id text NOT NULL, shift_id text NOT NULL, staff_id text NOT NULL, service_date date NOT NULL, start_at timestamptz NOT NULL, end_at timestamptz NOT NULL, vehicle text NOT NULL DEFAULT '', PRIMARY KEY (agency_id, shift_id, staff_id));
CREATE INDEX IF NOT EXISTS shifts_when ON training.shifts (agency_id, service_date);

CREATE TABLE IF NOT EXISTS training.events (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, staff_id text NOT NULL, detail text NOT NULL);
CREATE INDEX IF NOT EXISTS events_agency ON training.events (agency_id, seq);

CREATE OR REPLACE FUNCTION training.keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'these records cannot be changed or deleted'; END $$;
CREATE OR REPLACE TRIGGER events_keep BEFORE UPDATE OR DELETE ON training.events FOR EACH ROW EXECUTE FUNCTION training.keep();
CREATE OR REPLACE TRIGGER events_keep_all BEFORE TRUNCATE ON training.events EXECUTE FUNCTION training.keep();
CREATE OR REPLACE TRIGGER files_keep BEFORE UPDATE OR DELETE ON training.files FOR EACH ROW EXECUTE FUNCTION training.keep();
CREATE OR REPLACE TRIGGER papers_keep BEFORE DELETE ON training.papers FOR EACH ROW EXECUTE FUNCTION training.keep();
CREATE OR REPLACE TRIGGER credits_keep BEFORE DELETE ON training.credits FOR EACH ROW EXECUTE FUNCTION training.keep();
