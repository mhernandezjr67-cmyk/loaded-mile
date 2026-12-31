CREATE SCHEMA IF NOT EXISTS veterans;
-- Every trip billing sent. active is false once there is nothing left to do or to watch.
CREATE TABLE IF NOT EXISTS veterans.trip (
  agency_id  text NOT NULL,
  trip_id    text NOT NULL,
  patient_id text NOT NULL,
  version    bigint NOT NULL,
  day        text NOT NULL,
  name_key   text NOT NULL,
  body       jsonb NOT NULL,
  stay       jsonb NOT NULL DEFAULT '{}',
  active     boolean NOT NULL,
  stage      text NOT NULL,
  may        text NOT NULL,
  first      text NOT NULL,
  PRIMARY KEY (agency_id, trip_id)
);
CREATE INDEX IF NOT EXISTS trip_patient ON veterans.trip (agency_id, patient_id);
CREATE INDEX IF NOT EXISTS trip_active ON veterans.trip (agency_id) WHERE active;
CREATE INDEX IF NOT EXISTS trip_stage ON veterans.trip (agency_id, stage, day DESC);
CREATE INDEX IF NOT EXISTS trip_name ON veterans.trip (agency_id, name_key text_pattern_ops);
-- What is known of a person at VA. One for all of the person's trips.
CREATE TABLE IF NOT EXISTS veterans.person (
  agency_id  text NOT NULL,
  patient_id text NOT NULL,
  body       jsonb NOT NULL,
  by         text NOT NULL,
  at         timestamptz NOT NULL,
  PRIMARY KEY (agency_id, patient_id)
);
-- What happened with VA. A mistake is taken back, never deleted.
CREATE TABLE IF NOT EXISTS veterans.event (
  agency_id text NOT NULL,
  trip_id   text NOT NULL,
  event_id  text NOT NULL,
  line      bigint GENERATED ALWAYS AS IDENTITY,
  body      jsonb NOT NULL,
  back_by   text,
  back_at   timestamptz,
  PRIMARY KEY (agency_id, trip_id, event_id),
  FOREIGN KEY (agency_id, trip_id) REFERENCES veterans.trip
);
-- What other parts read: whether a veteran may be billed, and whom to bill first.
CREATE TABLE IF NOT EXISTS veterans.news (
  agency_id text NOT NULL,
  seq       bigint NOT NULL,
  body      jsonb NOT NULL,
  PRIMARY KEY (agency_id, seq)
);
CREATE TABLE IF NOT EXISTS veterans.log (
  line      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL,
  about     text NOT NULL,
  what      text NOT NULL,
  detail    jsonb NOT NULL,
  by        text NOT NULL,
  at        timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS log_about ON veterans.log (agency_id, about, line);
