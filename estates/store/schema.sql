CREATE SCHEMA IF NOT EXISTS estates;
CREATE TABLE IF NOT EXISTS estates.settings (
  agency_id text PRIMARY KEY,
  body      jsonb NOT NULL
);
-- One death or one bankruptcy of one patient.
CREATE TABLE IF NOT EXISTS estates.matter (
  agency_id  text NOT NULL,
  matter_id  text NOT NULL,
  patient_id text NOT NULL,
  kind       text NOT NULL,
  version    integer NOT NULL,
  closed     boolean NOT NULL DEFAULT false,
  name_key   text NOT NULL,
  body       jsonb NOT NULL,
  PRIMARY KEY (agency_id, matter_id)
);
CREATE INDEX IF NOT EXISTS matter_patient ON estates.matter (agency_id, patient_id);
CREATE INDEX IF NOT EXISTS matter_open ON estates.matter (agency_id) WHERE NOT closed;
CREATE INDEX IF NOT EXISTS matter_name ON estates.matter (agency_id, name_key text_pattern_ops);
-- What a patient with a matter owes. may, paid and off are what the other parts were told last.
CREATE TABLE IF NOT EXISTS estates.debt (
  agency_id  text NOT NULL,
  trip_id    text NOT NULL,
  patient_id text NOT NULL,
  body       jsonb NOT NULL,
  may        text NOT NULL DEFAULT '',
  paid       bigint NOT NULL DEFAULT 0,
  off        bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (agency_id, trip_id)
);
CREATE INDEX IF NOT EXISTS debt_patient ON estates.debt (agency_id, patient_id);
-- What was done and what came. A mistake is taken back, never deleted.
CREATE TABLE IF NOT EXISTS estates.event (
  agency_id text NOT NULL,
  matter_id text NOT NULL,
  event_id  text NOT NULL,
  line      bigint GENERATED ALWAYS AS IDENTITY,
  body      jsonb NOT NULL,
  back_by   text,
  back_at   timestamptz,
  PRIMARY KEY (agency_id, matter_id, event_id),
  FOREIGN KEY (agency_id, matter_id) REFERENCES estates.matter
);
CREATE TABLE IF NOT EXISTS estates.news (
  agency_id text NOT NULL,
  seq       bigint NOT NULL,
  body      jsonb NOT NULL,
  PRIMARY KEY (agency_id, seq)
);
CREATE TABLE IF NOT EXISTS estates.log (
  line      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL,
  about     text NOT NULL,
  what      text NOT NULL,
  detail    jsonb NOT NULL,
  by        text NOT NULL,
  at        timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS log_about ON estates.log (agency_id, about, line);
