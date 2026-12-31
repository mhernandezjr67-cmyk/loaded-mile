CREATE SCHEMA IF NOT EXISTS response;
SET search_path TO response;

-- What every file or program said about a call, word for word. Rows are only added.
CREATE TABLE IF NOT EXISTS versions (
  seq         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id   text NOT NULL,
  contract_id text NOT NULL,
  call_id     text NOT NULL,
  facts       jsonb NOT NULL,
  source      text NOT NULL,               -- the name of the file, or dispatch
  by          text NOT NULL,
  at          timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS versions_call ON versions (agency_id, contract_id, call_id, seq);

-- A call as it stands now: its last version with people's corrections on top. Can always be made again from the rows that are only added.
CREATE TABLE IF NOT EXISTS calls (
  agency_id   text NOT NULL,
  contract_id text NOT NULL,
  call_id     text NOT NULL,
  received    timestamptz,
  complete    timestamptz,
  dispatched  timestamptz,
  arrived     timestamptz,
  cancelled   timestamptz,
  category    text NOT NULL,
  changes     jsonb NOT NULL,
  zone        text NOT NULL,
  unit        text NOT NULL,
  doubt       text NOT NULL,
  leave_out   boolean NOT NULL DEFAULT false,
  pause       int NOT NULL DEFAULT 0,
  fixed       boolean NOT NULL DEFAULT false,
  first_time  timestamptz NOT NULL,        -- the earliest time that is known
  PRIMARY KEY (agency_id, contract_id, call_id)
);
CREATE INDEX IF NOT EXISTS calls_when ON calls (agency_id, contract_id, first_time);

-- A person corrects one time, category or zone, and says why. Rows are only added; the last one for a field counts.
CREATE TABLE IF NOT EXISTS fixes (
  seq         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  message_id  text NOT NULL,
  agency_id   text NOT NULL,
  contract_id text NOT NULL,
  call_id     text NOT NULL,
  field       text NOT NULL CHECK (field IN ('received','complete','dispatched','arrived','cancelled','category','zone','times')),
  was         text NOT NULL,
  value       text NOT NULL,
  proof       text NOT NULL CHECK (proof <> ''),
  by          text NOT NULL CHECK (by <> ''),
  at          timestamptz NOT NULL,
  UNIQUE (agency_id, message_id)
);
CREATE INDEX IF NOT EXISTS fixes_call ON fixes (agency_id, contract_id, call_id, seq);

-- What the agency asked the city to forgive, and what the city said. Rows are only added.
CREATE TABLE IF NOT EXISTS exemptions (
  exemption_id text PRIMARY KEY,
  message_id  text NOT NULL,
  agency_id   text NOT NULL,
  contract_id text NOT NULL,
  call_id     text NOT NULL,
  cause       text NOT NULL,
  words       text NOT NULL CHECK (words <> ''),
  pause       int NOT NULL DEFAULT 0 CHECK (pause >= 0),   -- 0: leave the call out
  asked_by    text NOT NULL CHECK (asked_by <> ''),
  asked_at    timestamptz NOT NULL,
  UNIQUE (agency_id, message_id)
);
CREATE INDEX IF NOT EXISTS exemptions_call ON exemptions (agency_id, contract_id, call_id);
CREATE TABLE IF NOT EXISTS answers (
  seq          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  exemption_id text NOT NULL REFERENCES exemptions,
  granted      boolean NOT NULL,
  who          text NOT NULL CHECK (who <> ''),            -- the person at the city
  on_day       date NOT NULL,
  words        text NOT NULL,
  by           text NOT NULL CHECK (by <> ''),
  at           timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS answers_of ON answers (exemption_id, seq);

-- A report as it was made for the city, byte for byte. A corrected one is a new row with the next number.
CREATE TABLE IF NOT EXISTS reports (
  report_id   text PRIMARY KEY,
  message_id  text NOT NULL,
  agency_id   text NOT NULL,
  contract_id text NOT NULL,
  period      text NOT NULL,
  number      int NOT NULL,
  body        jsonb NOT NULL,
  pdf         bytea NOT NULL,
  csv         bytea NOT NULL,
  mark        text NOT NULL,                -- a fingerprint of all figures, to notice when the calls changed afterwards
  note        text NOT NULL,
  made_by     text NOT NULL CHECK (made_by <> ''),
  made_at     timestamptz NOT NULL,
  UNIQUE (agency_id, contract_id, period, number),
  UNIQUE (agency_id, message_id)
);
CREATE TABLE IF NOT EXISTS sent (
  report_id text PRIMARY KEY REFERENCES reports,
  how       text NOT NULL CHECK (how <> ''),
  by        text NOT NULL CHECK (by <> ''),
  at        timestamptz NOT NULL
);

CREATE OR REPLACE FUNCTION only_added() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'rows of % are only added', TG_TABLE_NAME; END $$;
CREATE OR REPLACE TRIGGER versions_only_added BEFORE UPDATE OR DELETE ON versions FOR EACH ROW EXECUTE FUNCTION only_added();
CREATE OR REPLACE TRIGGER fixes_only_added BEFORE UPDATE OR DELETE ON fixes FOR EACH ROW EXECUTE FUNCTION only_added();
CREATE OR REPLACE TRIGGER exemptions_only_added BEFORE UPDATE OR DELETE ON exemptions FOR EACH ROW EXECUTE FUNCTION only_added();
CREATE OR REPLACE TRIGGER answers_only_added BEFORE UPDATE OR DELETE ON answers FOR EACH ROW EXECUTE FUNCTION only_added();
CREATE OR REPLACE TRIGGER reports_only_added BEFORE UPDATE OR DELETE ON reports FOR EACH ROW EXECUTE FUNCTION only_added();
CREATE OR REPLACE TRIGGER sent_only_added BEFORE UPDATE OR DELETE ON sent FOR EACH ROW EXECUTE FUNCTION only_added();
