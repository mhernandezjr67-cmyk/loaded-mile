CREATE SCHEMA IF NOT EXISTS handback;
-- Every package that was ever made. The file itself goes after a few days; what was in it,
-- and that it was proved, stays.
CREATE TABLE IF NOT EXISTS handback.package (
  package_id text PRIMARY KEY,
  agency_id  text NOT NULL,
  state      text NOT NULL CHECK (state IN ('making', 'ready', 'not_proved', 'failed', 'gone')),
  made_by    text NOT NULL,
  asked_at   timestamptz NOT NULL,
  done_at    timestamptz,
  gone_at    timestamptz, -- when the file goes, or went
  result     jsonb,
  why        text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS package_agency ON handback.package (agency_id, asked_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS package_one ON handback.package (agency_id) WHERE state = 'making';
-- What is agreed about an agency that leaves.
CREATE TABLE IF NOT EXISTS handback.leaving (
  agency_id text PRIMARY KEY,
  body      jsonb NOT NULL,
  version   int NOT NULL
);
CREATE TABLE IF NOT EXISTS handback.log (
  log_id    bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL,
  what      text NOT NULL,
  detail    jsonb NOT NULL,
  by        text NOT NULL,
  at        timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS log_agency ON handback.log (agency_id, log_id DESC);
CREATE OR REPLACE FUNCTION handback.no_change() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'the log can not be changed'; END $$;
DROP TRIGGER IF EXISTS no_change ON handback.log;
CREATE TRIGGER no_change BEFORE UPDATE OR DELETE ON handback.log FOR EACH ROW EXECUTE FUNCTION handback.no_change();
