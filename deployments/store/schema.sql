CREATE SCHEMA IF NOT EXISTS deployments;
CREATE TABLE IF NOT EXISTS deployments.settings (
  agency_id text PRIMARY KEY,
  version   integer NOT NULL,
  body      jsonb NOT NULL
);
CREATE TABLE IF NOT EXISTS deployments.mission (
  agency_id  text NOT NULL,
  mission_id text NOT NULL,
  version    integer NOT NULL,
  body       jsonb NOT NULL,
  PRIMARY KEY (agency_id, mission_id)
);
-- What each person wrote on a mission.
CREATE TABLE IF NOT EXISTS deployments.diary (
  agency_id  text NOT NULL,
  mission_id text NOT NULL,
  person_id  text NOT NULL,
  body       jsonb NOT NULL,
  PRIMARY KEY (agency_id, mission_id, person_id),
  FOREIGN KEY (agency_id, mission_id) REFERENCES deployments.mission
);
-- Receipts, drives, hours at home, backfill and pay stubs.
CREATE TABLE IF NOT EXISTS deployments.item (
  agency_id  text NOT NULL,
  mission_id text NOT NULL,
  kind       text NOT NULL,
  item_id    text NOT NULL,
  body       jsonb NOT NULL,
  PRIMARY KEY (agency_id, mission_id, kind, item_id),
  FOREIGN KEY (agency_id, mission_id) REFERENCES deployments.mission
);
CREATE TABLE IF NOT EXISTS deployments.file (
  agency_id text NOT NULL,
  file_id   text NOT NULL,
  name      text NOT NULL,
  type      text NOT NULL,
  body      bytea NOT NULL,
  by        text NOT NULL,
  at        timestamptz NOT NULL,
  PRIMARY KEY (agency_id, file_id)
);
CREATE TABLE IF NOT EXISTS deployments.packet (
  agency_id  text NOT NULL,
  mission_id text NOT NULL,
  number     integer NOT NULL,
  body       jsonb NOT NULL,
  PRIMARY KEY (agency_id, mission_id, number),
  FOREIGN KEY (agency_id, mission_id) REFERENCES deployments.mission
);
-- Every packet as it went out, also those that were corrected later.
CREATE TABLE IF NOT EXISTS deployments.sent (
  agency_id  text NOT NULL,
  mission_id text NOT NULL,
  number     integer NOT NULL,
  round      integer NOT NULL,
  zip        bytea NOT NULL,
  PRIMARY KEY (agency_id, mission_id, number, round)
);
CREATE TABLE IF NOT EXISTS deployments.log (
  line      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL,
  about     text NOT NULL,
  what      text NOT NULL,
  detail    jsonb NOT NULL,
  by        text NOT NULL,
  at        timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS log_about ON deployments.log (agency_id, about, line);
CREATE OR REPLACE FUNCTION deployments.keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'this can not be changed'; END $$;
CREATE OR REPLACE TRIGGER keep BEFORE UPDATE OR DELETE ON deployments.log FOR EACH ROW EXECUTE FUNCTION deployments.keep();
CREATE OR REPLACE TRIGGER keep BEFORE UPDATE OR DELETE ON deployments.sent FOR EACH ROW EXECUTE FUNCTION deployments.keep();
