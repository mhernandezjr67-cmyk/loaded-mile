-- The core of ambulance billing. Money is whole cents, dates are date, IDs are
-- text. Safe to run again.

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'core_app') THEN
    CREATE ROLE core_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT pg_has_role(current_user, 'core_app', 'SET') THEN
    EXECUTE format('GRANT core_app TO %I', current_user);
  END IF;
END $$;

CREATE SCHEMA IF NOT EXISTS core;
SET search_path = core;

CREATE TABLE IF NOT EXISTS agencies (
  agency_id text PRIMARY KEY CHECK (agency_id ~ '^[A-Za-z0-9_-]{1,64}$'),
  name text NOT NULL,
  timezone text NOT NULL DEFAULT 'America/Chicago',
  npi text NOT NULL DEFAULT '',
  prices_cents jsonb NOT NULL,          -- {"A0429": 115000, ...}; A0425 is for one mile
  als_procedures jsonb NOT NULL DEFAULT '[]', -- reserved for ALS staff in its State
  bls_procedures jsonb NOT NULL DEFAULT '[]'  -- the rest. When filled in, a procedure on neither list goes to a person
);
ALTER TABLE agencies ADD COLUMN IF NOT EXISTS bls_procedures jsonb NOT NULL DEFAULT '[]';
ALTER TABLE agencies ADD COLUMN IF NOT EXISTS plans jsonb NOT NULL DEFAULT '[]'; -- what its contracts say, once for every chart

CREATE TABLE IF NOT EXISTS users (
  user_id text PRIMARY KEY,
  email text NOT NULL UNIQUE,
  name text NOT NULL,
  password_hash text NOT NULL,
  totp_secret text NOT NULL,
  last_totp_step bigint NOT NULL DEFAULT 0,
  failed int NOT NULL DEFAULT 0,
  locked_until timestamptz,
  disabled boolean NOT NULL DEFAULT false
);
CREATE TABLE IF NOT EXISTS user_roles (
  user_id text NOT NULL REFERENCES users,
  agency_id text NOT NULL REFERENCES agencies,
  role text NOT NULL CHECK (role IN ('viewer','reviewer','biller','manager')),
  PRIMARY KEY (user_id, agency_id)
);
CREATE TABLE IF NOT EXISTS sessions (
  token_hash bytea PRIMARY KEY,
  user_id text NOT NULL REFERENCES users,
  expires_at timestamptz NOT NULL
);
-- A link with which a person sets their own password and authenticator app.
CREATE TABLE IF NOT EXISTS joins (
  token_hash bytea PRIMARY KEY,
  user_id text NOT NULL REFERENCES users,
  agency_id text NOT NULL REFERENCES agencies,
  totp_secret text NOT NULL,
  expires_at timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS api_keys (
  key_hash bytea PRIMARY KEY,
  agency_id text NOT NULL REFERENCES agencies,
  label text NOT NULL
);

-- One row per trip. The worker moves it from stage to stage.
CREATE TABLE IF NOT EXISTS trips (
  agency_id text NOT NULL REFERENCES agencies,
  trip_id text NOT NULL,
  seq bigint GENERATED ALWAYS AS IDENTITY, -- the order trips arrived in
  stage text NOT NULL CHECK (stage IN ('received','qa','authorization','insurance_review','coding','filing',
    'transmission','awaiting_payment','appeal','invoicing','finished')),
  status text NOT NULL CHECK (status IN ('moving','needs_person','finished')),
  chart jsonb NOT NULL,                 -- the trip as it was sent to us
  fixes jsonb NOT NULL DEFAULT '{}',    -- what we or a person added, laid over the chart
  state jsonb NOT NULL DEFAULT '{}',    -- where the work stands
  chart_hash bytea NOT NULL,
  person_key text NOT NULL, patient_name text NOT NULL,
  date_of_service date NOT NULL,
  outcome text NOT NULL DEFAULT '',     -- how it ended
  next_at timestamptz NOT NULL,         -- when the worker should look again
  attempts int NOT NULL DEFAULT 0,      -- failures in a row at this step
  failed_at timestamptz,                -- the last one, real time
  lease_token bigint NOT NULL DEFAULT 0,
  lease_until timestamptz NOT NULL DEFAULT '-infinity', -- real time, by the database clock
  dropped int NOT NULL DEFAULT 0,       -- times a worker died while holding this trip
  stage_since timestamptz NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, trip_id),
  CHECK ((status = 'finished') = (stage = 'finished' AND outcome <> '') OR status = 'needs_person')
);
CREATE INDEX IF NOT EXISTS trips_due ON trips (agency_id, next_at) WHERE status = 'moving';
CREATE INDEX IF NOT EXISTS trips_stage ON trips (agency_id, stage, status);

-- A claim is frozen when it is made. A fix makes a new claim.
CREATE TABLE IF NOT EXISTS claims (
  agency_id text NOT NULL, claim_id text NOT NULL,
  trip_id text NOT NULL,
  payer_key text NOT NULL,              -- payer kind and member number
  payer jsonb NOT NULL,
  frequency text NOT NULL CHECK (frequency IN ('1','7')), -- 1 original, 7 replaces an answered claim
  replaces text NOT NULL DEFAULT '',
  lines jsonb NOT NULL,
  charge_cents bigint NOT NULL CHECK (charge_cents > 0),
  status text NOT NULL CHECK (status IN ('ready','sent','rejected','paid','denied','appealed','replaced')),
  payer_ref text NOT NULL DEFAULT '',
  created_on date NOT NULL, sent_on date, answered_on date,
  paid_cents bigint NOT NULL DEFAULT 0, adjustment_cents bigint NOT NULL DEFAULT 0,
  deductible_cents bigint NOT NULL DEFAULT 0, coinsurance_cents bigint NOT NULL DEFAULT 0, copay_cents bigint NOT NULL DEFAULT 0,
  denial_reason text NOT NULL DEFAULT '', denial_text text NOT NULL DEFAULT '',
  PRIMARY KEY (agency_id, claim_id),
  FOREIGN KEY (agency_id, trip_id) REFERENCES trips
);
-- NEVER BILL TWICE, part 1: one original claim per trip per payer, and one
-- replacement per claim. A claim the clearinghouse refused never counted.
CREATE UNIQUE INDEX IF NOT EXISTS claims_one_original ON claims (agency_id, trip_id, payer_key) WHERE frequency = '1' AND status <> 'rejected';
CREATE UNIQUE INDEX IF NOT EXISTS claims_one_replacement ON claims (agency_id, replaces) WHERE replaces <> '' AND status <> 'rejected';
ALTER TABLE claims ADD COLUMN IF NOT EXISTS forwarded boolean NOT NULL DEFAULT false; -- its payer passed it on to the next one
ALTER TABLE claims ADD COLUMN IF NOT EXISTS forwarded_from text NOT NULL DEFAULT ''; -- we never sent this one: the payer of that claim did
ALTER TABLE claims ADD COLUMN IF NOT EXISTS made bigint GENERATED ALWAYS AS IDENTITY; -- two claims can be made on one day; this keeps their order
CREATE UNIQUE INDEX IF NOT EXISTS claims_forwarded ON claims (agency_id, forwarded_from) WHERE forwarded_from <> '';
CREATE INDEX IF NOT EXISTS claims_trip ON claims (agency_id, trip_id);

-- Every try at sending something. The row is saved BEFORE anything is sent, so
-- after a crash we know a send may have happened and ask before doing it again.
CREATE TABLE IF NOT EXISTS sends (
  agency_id text NOT NULL, send_id text NOT NULL,
  claim_id text NOT NULL,
  kind text NOT NULL CHECK (kind IN ('claim','appeal')),
  number int NOT NULL DEFAULT 1,        -- first appeal, second appeal
  state text NOT NULL CHECK (state IN ('sending','accepted','rejected','not_received')),
  started_at timestamptz NOT NULL DEFAULT clock_timestamp(), -- real time, by the database clock
  ended_at timestamptz,
  ref text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '',
  PRIMARY KEY (agency_id, send_id),
  FOREIGN KEY (agency_id, claim_id) REFERENCES claims
);
-- NEVER BILL TWICE, part 2: while one send is open or accepted, there can be no other.
CREATE UNIQUE INDEX IF NOT EXISTS sends_one_live ON sends (agency_id, claim_id, kind, number) WHERE state IN ('sending','accepted');

-- Work for a person. At most one open per trip.
CREATE TABLE IF NOT EXISTS tasks (
  task_id text PRIMARY KEY,
  agency_id text NOT NULL, trip_id text NOT NULL,
  stage text NOT NULL, reason text NOT NULL, detail text NOT NULL,
  opened_at timestamptz NOT NULL,
  taken_by text REFERENCES users, 
  closed_at timestamptz, closed_by text, action text, note text NOT NULL DEFAULT '',
  FOREIGN KEY (agency_id, trip_id) REFERENCES trips
);
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS act_by date; -- after this day the claim or the appeal is too late
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS aside_until date; -- a person will look again on this day
CREATE UNIQUE INDEX IF NOT EXISTS tasks_one_open ON tasks (agency_id, trip_id) WHERE closed_at IS NULL;
CREATE INDEX IF NOT EXISTS tasks_open ON tasks (agency_id, stage, opened_at) WHERE closed_at IS NULL;

CREATE TABLE IF NOT EXISTS intake (
  agency_id text NOT NULL, message_id text NOT NULL,
  body_hash bytea NOT NULL, answer json NOT NULL, received_at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, message_id)
);

-- Insurance a patient added while the trip was busy: a claim still out, or a
-- person on it. Kept here until the trip is free.
CREATE TABLE IF NOT EXISTS held_events (
  seq bigint GENERATED ALWAYS AS IDENTITY,
  agency_id text NOT NULL, event_id text NOT NULL,
  trip_id text NOT NULL,
  body json NOT NULL,
  held_at timestamptz NOT NULL, done_at timestamptz,
  PRIMARY KEY (agency_id, event_id),
  FOREIGN KEY (agency_id, trip_id) REFERENCES trips
);
CREATE INDEX IF NOT EXISTS held_waiting ON held_events (agency_id, trip_id, seq) WHERE done_at IS NULL;

CREATE TABLE IF NOT EXISTS outbox (
  seq bigint GENERATED ALWAYS AS IDENTITY,
  event_id text PRIMARY KEY,
  agency_id text NOT NULL, trip_id text NOT NULL,
  type text NOT NULL, body json NOT NULL,
  created_at timestamptz NOT NULL, acked_at timestamptz
);
CREATE INDEX IF NOT EXISTS outbox_waiting ON outbox (agency_id, seq) WHERE acked_at IS NULL;

-- Outside services, for the "is something down?" line on the work page.
CREATE TABLE IF NOT EXISTS services (
  name text PRIMARY KEY,
  down_since timestamptz, last_error text NOT NULL DEFAULT '',
  last_ok timestamptz                   -- real time, by the database clock
);

CREATE TABLE IF NOT EXISTS audit_log (
  audit_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  at timestamptz NOT NULL,
  recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(), -- the database's own clock
  agency_id text NOT NULL, trip_id text NOT NULL DEFAULT '',
  who text NOT NULL, action text NOT NULL, detail jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS audit_trip ON audit_log (agency_id, trip_id, audit_id);
CREATE INDEX IF NOT EXISTS audit_who ON audit_log (agency_id, audit_id);

-- Columns added after the first version.
ALTER TABLE trips ADD COLUMN IF NOT EXISTS failed_at timestamptz;
ALTER TABLE services ADD COLUMN IF NOT EXISTS last_ok timestamptz;
ALTER TABLE trips ADD COLUMN IF NOT EXISTS name_key text GENERATED ALWAYS AS (lower(patient_name)) STORED;

-- For speed with many trips. PostgreSQL will not use an index for LIKE behind
-- row security, so names are looked up as a range (see Find).
CREATE INDEX IF NOT EXISTS trips_due_stage ON trips (agency_id, stage, next_at) WHERE status = 'moving';
CREATE INDEX IF NOT EXISTS trips_by_person ON trips (agency_id, person_key text_pattern_ops, date_of_service);
CREATE INDEX IF NOT EXISTS trips_by_name ON trips (agency_id, name_key text_pattern_ops);
CREATE INDEX IF NOT EXISTS audit_by ON audit_log (agency_id, who, audit_id);
DROP INDEX IF EXISTS trips_person; -- trips_by_person took its place

-- Nobody edits the audit log, not even the table owner.
CREATE OR REPLACE FUNCTION refuse_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% cannot be changed', TG_TABLE_NAME; END $$;
DROP TRIGGER IF EXISTS no_change ON audit_log;
CREATE TRIGGER no_change BEFORE UPDATE OR DELETE ON audit_log FOR EACH ROW EXECUTE FUNCTION refuse_change();
DROP TRIGGER IF EXISTS no_truncate ON audit_log;
CREATE TRIGGER no_truncate BEFORE TRUNCATE ON audit_log FOR EACH STATEMENT EXECUTE FUNCTION refuse_change();

-- What was billed never changes after the claim is made.
CREATE OR REPLACE FUNCTION keep_claim() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF (NEW.trip_id, NEW.payer_key, NEW.payer, NEW.frequency, NEW.replaces, NEW.lines, NEW.charge_cents)
     IS DISTINCT FROM (OLD.trip_id, OLD.payer_key, OLD.payer, OLD.frequency, OLD.replaces, OLD.lines, OLD.charge_cents) THEN
    RAISE EXCEPTION 'a claim cannot be changed after it is made';
  END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS keep ON claims;
CREATE TRIGGER keep BEFORE UPDATE ON claims FOR EACH ROW EXECUTE FUNCTION keep_claim();

-- Each agency sees only its own rows.
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['trips','claims','sends','tasks','intake','held_events','outbox','audit_log'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('DROP POLICY IF EXISTS own_agency ON %I', t);
    EXECUTE format('CREATE POLICY own_agency ON %I USING (agency_id = current_setting(''app.agency_id'', true))
                    WITH CHECK (agency_id = current_setting(''app.agency_id'', true))', t);
  END LOOP;
END $$;

GRANT USAGE ON SCHEMA core TO core_app;
GRANT SELECT, INSERT, UPDATE ON ALL TABLES IN SCHEMA core TO core_app;
GRANT DELETE ON sessions, joins, user_roles, api_keys TO core_app;
REVOKE UPDATE ON audit_log FROM core_app;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA core TO core_app;
