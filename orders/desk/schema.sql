-- Everything here can run again on tables that are there already.
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'orders_app') THEN
    CREATE ROLE orders_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT pg_has_role(current_user, 'orders_app', 'SET') THEN
    EXECUTE format('GRANT orders_app TO %I', current_user);
  END IF;
END $$;
CREATE SCHEMA IF NOT EXISTS orders;
SET search_path = orders;

CREATE TABLE IF NOT EXISTS agencies (
  agency_id text PRIMARY KEY CHECK (agency_id ~ '^[A-Za-z0-9_-]{1,64}$'),
  name text NOT NULL, timezone text NOT NULL, phone text NOT NULL,
  dispatch_id text NOT NULL,                 -- what dispatch calls this agency
  dispatcher text NOT NULL DEFAULT '',       -- the staff ID in dispatch that online orders are booked under
  notice_minutes int NOT NULL DEFAULT 60 CHECK (notice_minutes BETWEEN 0 AND 10080), -- a sooner ride is a phone call
  last_order bigint NOT NULL DEFAULT 1000, places_at timestamptz, watched_at timestamptz, trouble text NOT NULL DEFAULT ''
);
-- Places as dispatch knows them.
CREATE TABLE IF NOT EXISTS places (
  agency_id text NOT NULL REFERENCES agencies, place_id text NOT NULL, name text NOT NULL, kind text NOT NULL, gone boolean NOT NULL DEFAULT false, PRIMARY KEY (agency_id, place_id)
);
CREATE TABLE IF NOT EXISTS payers (
  agency_id text NOT NULL REFERENCES agencies, payer_id text NOT NULL, name text NOT NULL, kind text NOT NULL, gone boolean NOT NULL DEFAULT false, PRIMARY KEY (agency_id, payer_id)
);
CREATE TABLE IF NOT EXISTS facilities (
  agency_id text NOT NULL REFERENCES agencies, facility_id text NOT NULL, name text NOT NULL, place_id text NOT NULL, phone text NOT NULL DEFAULT '', active boolean NOT NULL DEFAULT true,
  PRIMARY KEY (agency_id, facility_id), FOREIGN KEY (agency_id, place_id) REFERENCES places
);
-- People at a facility who sign in here. A person belongs to one facility.
CREATE TABLE IF NOT EXISTS people (
  person_id text PRIMARY KEY, agency_id text NOT NULL, facility_id text NOT NULL, email text NOT NULL UNIQUE CHECK (email = lower(email)), name text NOT NULL,
  credential text NOT NULL DEFAULT '', leads boolean NOT NULL DEFAULT false, -- may add and remove people at this facility
  password_hash text NOT NULL, totp_secret text NOT NULL, last_step bigint NOT NULL DEFAULT 0, failed int NOT NULL DEFAULT 0, locked_until timestamptz, active boolean NOT NULL DEFAULT true,
  FOREIGN KEY (agency_id, facility_id) REFERENCES facilities
);
CREATE TABLE IF NOT EXISTS sessions (token_hash bytea PRIMARY KEY, person_id text NOT NULL REFERENCES people, used_at timestamptz NOT NULL, ends_at timestamptz NOT NULL);

-- Physicians who have no login. They get a link by mail to the address that is written here.
CREATE TABLE IF NOT EXISTS physicians (
  agency_id text NOT NULL, physician_id text NOT NULL, facility_id text NOT NULL, name text NOT NULL, credential text NOT NULL CHECK (credential IN ('MD','DO')), npi text NOT NULL, email text NOT NULL,
  active boolean NOT NULL DEFAULT true, by_whom text NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (agency_id, physician_id), FOREIGN KEY (agency_id, facility_id) REFERENCES facilities
);
CREATE TABLE IF NOT EXISTS patients (
  agency_id text NOT NULL, patient_id text NOT NULL, facility_id text NOT NULL, name text NOT NULL, born date NOT NULL, payer_id text NOT NULL DEFAULT '', member_id text NOT NULL DEFAULT '',
  physician_id text NOT NULL DEFAULT '', dispatch_patient text NOT NULL DEFAULT '', at timestamptz NOT NULL, PRIMARY KEY (agency_id, patient_id), FOREIGN KEY (agency_id, facility_id) REFERENCES facilities
);
CREATE UNIQUE INDEX IF NOT EXISTS patients_one ON patients (agency_id, facility_id, lower(name), born);

CREATE TABLE IF NOT EXISTS orders (
  agency_id text NOT NULL, order_id text NOT NULL, number bigint NOT NULL, facility_id text NOT NULL, patient_id text NOT NULL,
  origin_id text NOT NULL, destination_id text NOT NULL, pickup_at timestamptz NOT NULL, appointment_at timestamptz, return_at timestamptz, will_call boolean NOT NULL DEFAULT false,
  weekdays int[] NOT NULL DEFAULT '{}', until date,               -- a ride that repeats
  reason text NOT NULL, answers jsonb NOT NULL, advice jsonb NOT NULL, paper jsonb NOT NULL,
  state text NOT NULL CHECK (state IN ('draft','placed','booked','refused','cancelling','cancelled','done')),
  sent_at timestamptz,                                            -- a booking may have reached dispatch from this moment on
  repeat_id text NOT NULL DEFAULT '', trouble text NOT NULL DEFAULT '', tries int NOT NULL DEFAULT 0, next_at timestamptz,
  statement_id text NOT NULL DEFAULT '', by_whom text NOT NULL, by_id text NOT NULL, made_at timestamptz NOT NULL, placed_at timestamptz, version int NOT NULL DEFAULT 1,
  PRIMARY KEY (agency_id, order_id), UNIQUE (agency_id, number), FOREIGN KEY (agency_id, facility_id) REFERENCES facilities, FOREIGN KEY (agency_id, patient_id) REFERENCES patients
);
CREATE INDEX IF NOT EXISTS orders_open ON orders (agency_id, state) WHERE state NOT IN ('done','cancelled','draft');
CREATE INDEX IF NOT EXISTS orders_facility ON orders (agency_id, facility_id, pickup_at);
-- Every set of answers, also the ones that were changed after somebody saw what follows from them.
CREATE TABLE IF NOT EXISTS answers (
  agency_id text NOT NULL, order_id text NOT NULL, version int NOT NULL, answers jsonb NOT NULL, vehicle text NOT NULL, by_whom text NOT NULL, at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, order_id, version), FOREIGN KEY (agency_id, order_id) REFERENCES orders
);
-- One way of one order, as dispatch reports it.
CREATE TABLE IF NOT EXISTS rides (
  agency_id text NOT NULL, trip_id text NOT NULL, order_id text NOT NULL, leg text NOT NULL, day date NOT NULL, status text NOT NULL, pickup_at timestamptz NOT NULL, eta timestamptz, vehicle text NOT NULL DEFAULT '',
  done_at timestamptz, seen_at timestamptz NOT NULL, PRIMARY KEY (agency_id, trip_id), FOREIGN KEY (agency_id, order_id) REFERENCES orders
);
CREATE INDEX IF NOT EXISTS rides_order ON rides (agency_id, order_id);

-- A certification. Its words never change. When an answer changes, it is void and a new one is written.
CREATE TABLE IF NOT EXISTS statements (
  agency_id text NOT NULL, statement_id text NOT NULL, order_id text NOT NULL, patient_id text NOT NULL, words text NOT NULL, words_hash text NOT NULL, physician_only boolean NOT NULL, before_ride boolean NOT NULL, made_at timestamptz NOT NULL,
  void_at timestamptz, void_why text NOT NULL DEFAULT '',
  signed_at timestamptz, signer jsonb, how text NOT NULL DEFAULT '' CHECK (how IN ('','login','link','paper')), oath text NOT NULL DEFAULT '', signed_hash text NOT NULL DEFAULT '', late text NOT NULL DEFAULT '', good_until date,
  refused_at timestamptz, refused_by text NOT NULL DEFAULT '', refused_why text NOT NULL DEFAULT '',
  pcs_id text NOT NULL DEFAULT '', filed_at timestamptz,          -- in dispatch
  PRIMARY KEY (agency_id, statement_id), FOREIGN KEY (agency_id, order_id) REFERENCES orders,
  CHECK ((signed_at IS NULL) = (signer IS NULL)), CHECK (signed_at IS NULL OR refused_at IS NULL)
);
-- Links for physicians. Only a fingerprint is kept here. The link itself stands in the outbox until the mail is taken.
CREATE TABLE IF NOT EXISTS links (
  token_hash bytea PRIMARY KEY, agency_id text NOT NULL, statement_id text NOT NULL, physician_id text NOT NULL, email text NOT NULL, made_at timestamptz NOT NULL, ends_at timestamptz NOT NULL, used_at timestamptz,
  FOREIGN KEY (agency_id, statement_id) REFERENCES statements
);
-- Every time somebody was asked for a signature. With the certified mail receipt it is the proof that Medicare takes after 21 days.
CREATE TABLE IF NOT EXISTS tries (
  agency_id text NOT NULL, statement_id text NOT NULL, n int NOT NULL, at timestamptz NOT NULL, how text NOT NULL, whom text NOT NULL, by_whom text NOT NULL, note text NOT NULL DEFAULT '',
  PRIMARY KEY (agency_id, statement_id, n), FOREIGN KEY (agency_id, statement_id) REFERENCES statements
);
-- Messages for other parts, and mail for people. Nothing leaves by itself.
CREATE TABLE IF NOT EXISTS outbox (
  agency_id text NOT NULL REFERENCES agencies, event_id text NOT NULL, seq bigint GENERATED ALWAYS AS IDENTITY, type text NOT NULL, body jsonb NOT NULL, at timestamptz NOT NULL, taken_at timestamptz, PRIMARY KEY (agency_id, event_id)
);
CREATE INDEX IF NOT EXISTS outbox_new ON outbox (seq) WHERE taken_at IS NULL;
CREATE TABLE IF NOT EXISTS log (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL REFERENCES agencies, facility_id text NOT NULL DEFAULT '', at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, about text NOT NULL
);
CREATE INDEX IF NOT EXISTS log_about ON log (agency_id, about);

CREATE OR REPLACE FUNCTION no_change() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION '% is only ever added to', TG_TABLE_NAME; END $$;
-- What was signed stays as it was signed.
CREATE OR REPLACE FUNCTION keep_statement() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF TG_OP = 'DELETE' OR (NEW.words, NEW.words_hash, NEW.order_id, NEW.patient_id, NEW.physician_only, NEW.made_at) IS DISTINCT FROM (OLD.words, OLD.words_hash, OLD.order_id, OLD.patient_id, OLD.physician_only, OLD.made_at)
     OR OLD.signed_at IS NOT NULL AND (NEW.signed_at, NEW.signer, NEW.how, NEW.oath, NEW.signed_hash, NEW.late, NEW.good_until) IS DISTINCT FROM (OLD.signed_at, OLD.signer, OLD.how, OLD.oath, OLD.signed_hash, OLD.late, OLD.good_until)
     OR OLD.void_at IS NOT NULL AND NEW.signed_at IS DISTINCT FROM OLD.signed_at
  THEN RAISE EXCEPTION 'a certification cannot be changed'; END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS keep ON statements;
CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON statements FOR EACH ROW EXECUTE FUNCTION keep_statement();
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['log','answers','tries'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS no_change ON %I; CREATE TRIGGER no_change BEFORE UPDATE OR DELETE OR TRUNCATE ON %I FOR EACH STATEMENT EXECUTE FUNCTION no_change()', t, t);
  END LOOP;
  -- KEEP AGENCIES APART: the database shows each connection only the agency it named. people, sessions and links are read before an agency is known.
  FOREACH t IN ARRAY ARRAY['places','payers','facilities','physicians','patients','orders','answers','rides','statements','tries','log'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY; ALTER TABLE %I FORCE ROW LEVEL SECURITY; DROP POLICY IF EXISTS own ON %I; CREATE POLICY own ON %I USING (agency_id = current_setting(''orders.agency_id'', true)) WITH CHECK (agency_id = current_setting(''orders.agency_id'', true))', t, t, t, t);
  END LOOP;
END $$;
GRANT USAGE ON SCHEMA orders TO orders_app;
GRANT SELECT, INSERT, UPDATE ON ALL TABLES IN SCHEMA orders TO orders_app;
GRANT DELETE ON sessions TO orders_app;
REVOKE UPDATE ON log, answers, tries FROM orders_app;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA orders TO orders_app;
