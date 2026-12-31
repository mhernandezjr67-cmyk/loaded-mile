CREATE SCHEMA IF NOT EXISTS events;
SET search_path TO events;

CREATE TABLE IF NOT EXISTS events (
  event_id  text PRIMARY KEY,
  agency_id text NOT NULL,
  state     jsonb NOT NULL,           -- what the acts come to. Can always be made again from them
  starts    timestamptz NOT NULL,
  acts      int NOT NULL
);
CREATE INDEX IF NOT EXISTS events_when ON events (agency_id, starts);

-- Everything a person did, in order. Rows are only added.
CREATE TABLE IF NOT EXISTS acts (
  event_id   text NOT NULL REFERENCES events,
  number     int NOT NULL,
  agency_id  text NOT NULL,
  message_id text NOT NULL,
  act        jsonb NOT NULL,
  by         text NOT NULL CHECK (by <> ''),
  at         timestamptz NOT NULL,
  PRIMARY KEY (event_id, number),
  UNIQUE (agency_id, message_id)
);

-- Quotes, invoices and credits as they were printed, byte for byte.
CREATE TABLE IF NOT EXISTS papers (
  agency_id text NOT NULL,
  number    text NOT NULL,
  event_id  text NOT NULL REFERENCES events,
  pdf       bytea NOT NULL,
  PRIMARY KEY (agency_id, number)
);

-- The next number of each kind and year. Numbers have no gaps, because an accountant asks about every gap.
CREATE TABLE IF NOT EXISTS numbers (
  agency_id text NOT NULL,
  kind      text NOT NULL,
  year      int NOT NULL,
  last      int NOT NULL,
  PRIMARY KEY (agency_id, kind, year)
);

CREATE OR REPLACE FUNCTION only_added() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'rows of % are only added', TG_TABLE_NAME; END $$;
CREATE OR REPLACE TRIGGER acts_only_added BEFORE UPDATE OR DELETE ON acts FOR EACH ROW EXECUTE FUNCTION only_added();
CREATE OR REPLACE TRIGGER papers_only_added BEFORE UPDATE OR DELETE ON papers FOR EACH ROW EXECUTE FUNCTION only_added();
