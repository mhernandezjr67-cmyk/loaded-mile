-- Everything lives in a schema of its own. Running this again changes nothing.
CREATE SCHEMA IF NOT EXISTS calls;
-- What a caller can be found by, copied from the books. It can be thrown away and made again.
CREATE TABLE IF NOT EXISTS calls.found (
  agency_id text NOT NULL, trip_id text NOT NULL,
  person text NOT NULL,                  -- the same for all trips of somebody at one agency
  last text NOT NULL, first text NOT NULL, born text NOT NULL, day text NOT NULL,
  words text[] NOT NULL,                 -- the name, without accents
  phones text[] NOT NULL, numbers text[] NOT NULL,
  PRIMARY KEY (agency_id, trip_id)
);
CREATE INDEX IF NOT EXISTS found_person ON calls.found (agency_id, person);
CREATE INDEX IF NOT EXISTS found_born ON calls.found (born);
CREATE INDEX IF NOT EXISTS found_words ON calls.found USING gin (words);
CREATE INDEX IF NOT EXISTS found_phones ON calls.found USING gin (phones);
CREATE INDEX IF NOT EXISTS found_numbers ON calls.found USING gin (numbers);
CREATE TABLE IF NOT EXISTS calls.marks (agency_id text PRIMARY KEY, since timestamptz NOT NULL, whole_at timestamptz NOT NULL);
-- A call. Once it has ended, it never changes.
CREATE TABLE IF NOT EXISTS calls.calls (
  call_id text PRIMARY KEY,
  out boolean NOT NULL,                  -- we called them
  payer_key text NOT NULL DEFAULT '',    -- a call to an insurer about its claims
  caller jsonb NOT NULL,
  started_at timestamptz NOT NULL, by text NOT NULL,
  agency_id text NOT NULL DEFAULT '', person text NOT NULL DEFAULT '', patient text NOT NULL DEFAULT '',
  facts jsonb NOT NULL DEFAULT '[]',     -- which answers matched. Never the answers
  proof text NOT NULL DEFAULT '',
  told text NOT NULL DEFAULT 'nothing',  -- the most that could be said on this call
  reasons text[] NOT NULL DEFAULT '{}', note text NOT NULL DEFAULT '', outcome text NOT NULL DEFAULT '',
  talk jsonb NOT NULL DEFAULT '{}',
  back_id text NOT NULL DEFAULT '',      -- the promise that this call keeps
  ended_at timestamptz
);
CREATE INDEX IF NOT EXISTS calls_person ON calls.calls (agency_id, person, started_at DESC) WHERE person <> '';
CREATE INDEX IF NOT EXISTS calls_day ON calls.calls (started_at DESC);
CREATE INDEX IF NOT EXISTS calls_open ON calls.calls (started_at) WHERE ended_at IS NULL;
-- What somebody added later.
CREATE TABLE IF NOT EXISTS calls.notes (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  call_id text NOT NULL REFERENCES calls.calls, at timestamptz NOT NULL, by text NOT NULL, text text NOT NULL
);
CREATE INDEX IF NOT EXISTS notes_call ON calls.notes (call_id, seq);
-- A call back that was promised.
CREATE TABLE IF NOT EXISTS calls.backs (
  back_id text PRIMARY KEY, call_id text NOT NULL REFERENCES calls.calls,
  agency_id text NOT NULL, person text NOT NULL, patient text NOT NULL, kind text NOT NULL,
  doc jsonb NOT NULL, tries int NOT NULL DEFAULT 0,
  done_at timestamptz, done_by text NOT NULL DEFAULT '', done_how text NOT NULL DEFAULT '', in_time boolean
);
CREATE INDEX IF NOT EXISTS backs_open ON calls.backs (agency_id) WHERE done_at IS NULL;
-- What an insurer said about a claim. The newest line about a claim counts.
CREATE TABLE IF NOT EXISTS calls.said (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  call_id text NOT NULL REFERENCES calls.calls,
  agency_id text NOT NULL, filing_id text NOT NULL, trip_id text NOT NULL, payer_key text NOT NULL,
  doc jsonb NOT NULL, again_on text NOT NULL, work text NOT NULL,
  at timestamptz NOT NULL, by text NOT NULL,
  done_at timestamptz, done_by text NOT NULL DEFAULT '', done_note text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS said_claim ON calls.said (agency_id, filing_id, seq DESC);
CREATE INDEX IF NOT EXISTS said_work ON calls.said (agency_id) WHERE work <> '' AND done_at IS NULL;
-- How to reach an insurer. A change is a new line.
CREATE TABLE IF NOT EXISTS calls.insurers (
  payer_key text NOT NULL, version int NOT NULL, at timestamptz NOT NULL, by text NOT NULL, doc jsonb NOT NULL,
  PRIMARY KEY (payer_key, version)
);
CREATE OR REPLACE FUNCTION calls.refuse() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% is only added to', TG_TABLE_NAME; END $$;
CREATE OR REPLACE FUNCTION calls.frozen() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF OLD.ended_at IS NOT NULL THEN RAISE EXCEPTION 'a call that has ended cannot be changed'; END IF;
  RETURN NEW;
END $$;
-- An answer stays as it was given. Only that its work is done may be written beside it, once.
CREATE OR REPLACE FUNCTION calls.said_once() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF OLD.done_at IS NOT NULL OR (to_jsonb(NEW) - 'done_at' - 'done_by' - 'done_note') <> (to_jsonb(OLD) - 'done_at' - 'done_by' - 'done_note') THEN RAISE EXCEPTION 'what an insurer said cannot be changed'; END IF;
  RETURN NEW;
END $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['notes','insurers'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS keep ON calls.%I', t);
    EXECUTE format('CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON calls.%I FOR EACH ROW EXECUTE FUNCTION calls.refuse()', t);
  END LOOP;
  FOREACH t IN ARRAY ARRAY['calls','said','backs'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS keep ON calls.%I', t);
    EXECUTE format('CREATE TRIGGER keep BEFORE DELETE ON calls.%I FOR EACH ROW EXECUTE FUNCTION calls.refuse()', t);
  END LOOP;
  DROP TRIGGER IF EXISTS frozen ON calls.calls;
  CREATE TRIGGER frozen BEFORE UPDATE ON calls.calls FOR EACH ROW EXECUTE FUNCTION calls.frozen();
  DROP TRIGGER IF EXISTS once ON calls.said;
  CREATE TRIGGER once BEFORE UPDATE ON calls.said FOR EACH ROW EXECUTE FUNCTION calls.said_once();
  FOREACH t IN ARRAY ARRAY['notes','insurers','calls','said','backs'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS keep_all ON calls.%I', t);
    EXECUTE format('CREATE TRIGGER keep_all BEFORE TRUNCATE ON calls.%I FOR EACH STATEMENT EXECUTE FUNCTION calls.refuse()', t);
  END LOOP;
END $$;
