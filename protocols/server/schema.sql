CREATE SCHEMA IF NOT EXISTS protocols;

CREATE TABLE IF NOT EXISTS protocols.agencies (
  agency_id text PRIMARY KEY, name text NOT NULL, timezone text NOT NULL DEFAULT '', settings jsonb NOT NULL, version int NOT NULL DEFAULT 0, trouble text NOT NULL DEFAULT '');

CREATE TABLE IF NOT EXISTS protocols.people (
  agency_id text NOT NULL REFERENCES protocols.agencies, staff_id text NOT NULL, name text NOT NULL, level text NOT NULL, came date NOT NULL, active boolean NOT NULL DEFAULT true,
  in_dispatch boolean NOT NULL DEFAULT false, set_here boolean NOT NULL DEFAULT false,   -- the level was chosen here, so dispatch does not change it
  PRIMARY KEY (agency_id, staff_id));

CREATE TABLE IF NOT EXISTS protocols.docs (
  doc_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES protocols.agencies, kind text NOT NULL, section text NOT NULL, title text NOT NULL, subject text NOT NULL DEFAULT '', levels jsonb NOT NULL,
  last_day date, why_ended text NOT NULL DEFAULT '', UNIQUE (agency_id, doc_id));
CREATE INDEX IF NOT EXISTS docs_agency ON protocols.docs (agency_id);

-- A version without signed_at is the draft. There is one at most.
CREATE TABLE IF NOT EXISTS protocols.versions (
  version_id text PRIMARY KEY, doc_id text NOT NULL REFERENCES protocols.docs, number int NOT NULL, text text NOT NULL, questions jsonb NOT NULL DEFAULT '[]', from_date date NOT NULL, change text NOT NULL, must_read boolean NOT NULL,
  saves int NOT NULL DEFAULT 0, by_whom text NOT NULL, at timestamptz NOT NULL,
  print text NOT NULL DEFAULT '', signed_at timestamptz, signed_by text NOT NULL DEFAULT '', signed_name text NOT NULL DEFAULT '', signed_title text NOT NULL DEFAULT '', UNIQUE (doc_id, number));
CREATE UNIQUE INDEX IF NOT EXISTS versions_draft ON protocols.versions (doc_id) WHERE signed_at IS NULL;

CREATE TABLE IF NOT EXISTS protocols.files (
  version_id text PRIMARY KEY REFERENCES protocols.versions, name text NOT NULL, bytes bytea NOT NULL);

-- Somebody looked at a version again and left it as it is.
CREATE TABLE IF NOT EXISTS protocols.reviews (
  version_id text NOT NULL REFERENCES protocols.versions, at timestamptz NOT NULL, on_date date NOT NULL, by_whom text NOT NULL, note text NOT NULL);

CREATE TABLE IF NOT EXISTS protocols.reads (
  version_id text NOT NULL REFERENCES protocols.versions, agency_id text NOT NULL, staff_id text NOT NULL, read_at timestamptz NOT NULL, at timestamptz NOT NULL, by_whom text NOT NULL, on_paper boolean NOT NULL DEFAULT false,
  PRIMARY KEY (version_id, staff_id), FOREIGN KEY (agency_id, staff_id) REFERENCES protocols.people);
CREATE INDEX IF NOT EXISTS reads_staff ON protocols.reads (agency_id, staff_id);

CREATE TABLE IF NOT EXISTS protocols.events (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, staff_id text NOT NULL, detail text NOT NULL);
CREATE INDEX IF NOT EXISTS events_agency ON protocols.events (agency_id, seq);

CREATE OR REPLACE FUNCTION protocols.keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'these records cannot be changed or deleted'; END $$;
CREATE OR REPLACE FUNCTION protocols.keep_signed() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF OLD.signed_at IS NOT NULL THEN RAISE EXCEPTION 'a signed version cannot be changed or deleted'; END IF; RETURN CASE WHEN TG_OP='DELETE' THEN OLD ELSE NEW END; END $$;
CREATE OR REPLACE FUNCTION protocols.keep_file() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF EXISTS (SELECT 1 FROM protocols.versions WHERE version_id=coalesce(OLD.version_id, NEW.version_id) AND signed_at IS NOT NULL) THEN RAISE EXCEPTION 'the file of a signed version cannot be changed or deleted'; END IF; RETURN CASE WHEN TG_OP='DELETE' THEN OLD ELSE NEW END; END $$;
CREATE OR REPLACE TRIGGER events_keep BEFORE UPDATE OR DELETE ON protocols.events FOR EACH ROW EXECUTE FUNCTION protocols.keep();
CREATE OR REPLACE TRIGGER events_keep_all BEFORE TRUNCATE ON protocols.events EXECUTE FUNCTION protocols.keep();
CREATE OR REPLACE TRIGGER reads_keep BEFORE UPDATE OR DELETE ON protocols.reads FOR EACH ROW EXECUTE FUNCTION protocols.keep();
CREATE OR REPLACE TRIGGER versions_keep BEFORE UPDATE OR DELETE ON protocols.versions FOR EACH ROW EXECUTE FUNCTION protocols.keep_signed();
CREATE OR REPLACE TRIGGER files_keep BEFORE INSERT OR UPDATE OR DELETE ON protocols.files FOR EACH ROW EXECUTE FUNCTION protocols.keep_file();
