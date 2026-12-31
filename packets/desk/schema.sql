CREATE SCHEMA IF NOT EXISTS packets;
SET search_path TO packets;

-- Papers that people added, such as a scanned physician certification. A paper is never changed. It can be taken out, with a reason.
CREATE TABLE IF NOT EXISTS documents (
  document_id text PRIMARY KEY,
  agency_id   text NOT NULL,
  trip_id     text NOT NULL DEFAULT '',   -- empty for a paper that is about no single trip, such as a contract
  kind        text NOT NULL,
  reference   text NOT NULL DEFAULT '',   -- the number a letter uses for it, when it has no trip
  title       text NOT NULL,
  date        date NOT NULL,
  signer      text NOT NULL DEFAULT '',
  file_name   text NOT NULL,
  pdf         bytea NOT NULL,
  pages       int NOT NULL,
  sha256      text NOT NULL,              -- of the file as it was added
  added_by    text NOT NULL,
  added_at    timestamptz NOT NULL,
  removed_at  timestamptz,
  removed_by  text NOT NULL DEFAULT '',
  removed_why text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS documents_trip ON documents (agency_id, trip_id, kind);

-- One letter and the papers that go with it.
CREATE TABLE IF NOT EXISTS packets (
  agency_id text NOT NULL,
  letter_id text NOT NULL,
  packet_id text NOT NULL UNIQUE,
  letter    jsonb NOT NULL,
  status    text NOT NULL CHECK (status IN ('waiting','ready','nothing')),
  missing   jsonb NOT NULL DEFAULT '[]',
  doubts    jsonb NOT NULL DEFAULT '[]',
  items     jsonb NOT NULL DEFAULT '[]',
  pdf       bytea,
  pages     int NOT NULL DEFAULT 0,
  sha256    text NOT NULL DEFAULT '',
  asked_at  timestamptz NOT NULL,
  made_at   timestamptz,
  PRIMARY KEY (agency_id, letter_id),
  CHECK (status <> 'ready' OR (pdf IS NOT NULL AND pages > 0 AND sha256 <> '' AND made_at IS NOT NULL))
);

-- What people decided about a letter. Rows are only added.
CREATE TABLE IF NOT EXISTS decisions (
  decision_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL,
  letter_id text NOT NULL,
  action    text NOT NULL CHECK (action IN ('compared','choose')),
  subject   text NOT NULL DEFAULT '',     -- the doubt that was looked at
  trip_id   text NOT NULL DEFAULT '',
  kinds     text[] NOT NULL DEFAULT '{}',
  by        text NOT NULL,
  at        timestamptz NOT NULL,
  note      text NOT NULL
);

-- Every paper that was handed over for sending, for the list of disclosures. Rows are only added.
CREATE TABLE IF NOT EXISTS releases (
  seq       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL,
  trip_id   text NOT NULL,
  letter_id text NOT NULL,
  packet_id text NOT NULL,
  payer_id  text NOT NULL,
  purpose   text NOT NULL,
  papers    text[] NOT NULL,
  sha256    text NOT NULL,
  at        timestamptz NOT NULL,
  UNIQUE (packet_id, trip_id)
);

CREATE OR REPLACE FUNCTION only_added() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'rows of % are only added', TG_TABLE_NAME; END $$;
CREATE OR REPLACE TRIGGER decisions_only_added BEFORE UPDATE OR DELETE ON decisions FOR EACH ROW EXECUTE FUNCTION only_added();
CREATE OR REPLACE TRIGGER releases_only_added BEFORE UPDATE OR DELETE ON releases FOR EACH ROW EXECUTE FUNCTION only_added();
CREATE OR REPLACE FUNCTION packet_stays() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF OLD.status = 'ready' THEN RAISE EXCEPTION 'a finished packet does not change'; END IF; RETURN NEW; END $$;
CREATE OR REPLACE TRIGGER packets_stay BEFORE UPDATE OR DELETE ON packets FOR EACH ROW EXECUTE FUNCTION packet_stays();
CREATE OR REPLACE FUNCTION document_stays() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF TG_OP = 'DELETE' OR OLD.removed_at IS NOT NULL OR (OLD.pdf, OLD.sha256, OLD.kind, OLD.trip_id, OLD.agency_id, OLD.date, OLD.signer) IS DISTINCT FROM (NEW.pdf, NEW.sha256, NEW.kind, NEW.trip_id, NEW.agency_id, NEW.date, NEW.signer)
  THEN RAISE EXCEPTION 'a paper does not change. Take it out and add another'; END IF; RETURN NEW; END $$;
CREATE OR REPLACE TRIGGER documents_stay BEFORE UPDATE OR DELETE ON documents FOR EACH ROW EXECUTE FUNCTION document_stays();
