-- The joined program's own books. Money is whole cents, dates are date, IDs are
-- text. Safe to run again.

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'join_app') THEN
    CREATE ROLE join_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT pg_has_role(current_user, 'join_app', 'SET') THEN
    EXECUTE format('GRANT join_app TO %I', current_user);
  END IF;
END $$;

CREATE SCHEMA IF NOT EXISTS app;
SET search_path = app;

-- Which agency something from outside belongs to. No patient facts here.
CREATE TABLE IF NOT EXISTS routes (
  kind text NOT NULL CHECK (kind IN ('agency','npi','file','claim','person_key')),
  key text NOT NULL, agency_id text NOT NULL,
  PRIMARY KEY (kind, key)
);
CREATE SEQUENCE IF NOT EXISTS file_control AS bigint START 1;

-- Files from outside that name no agency we know. A person sorts them.
CREATE TABLE IF NOT EXISTS unsorted (
  name text PRIMARY KEY, body bytea NOT NULL, why text NOT NULL,
  received_at timestamptz NOT NULL, settled_at timestamptz, settled_by text
);
-- Names already downloaded, so a mailbox that keeps old files costs nothing.
CREATE TABLE IF NOT EXISTS seen (name text PRIMARY KEY, at timestamptz NOT NULL);

CREATE TABLE IF NOT EXISTS trips (
  agency_id text NOT NULL, trip_id text NOT NULL,
  claim_id text NOT NULL,               -- the one number our books use for the whole trip
  stage text NOT NULL CHECK (stage IN ('waiting_for_chart','preparing','in_core','settling','closed')),
  outcome text NOT NULL DEFAULT '',
  service_date date, person text NOT NULL DEFAULT '',
  record jsonb NOT NULL,
  steps int NOT NULL DEFAULT 0,
  wake_at timestamptz,                  -- when to look again; empty means when something happens
  created_at timestamptz NOT NULL, closed_at timestamptz,
  PRIMARY KEY (agency_id, trip_id), UNIQUE (agency_id, claim_id),
  CHECK ((stage = 'closed') = (closed_at IS NOT NULL AND outcome <> ''))
);
CREATE INDEX IF NOT EXISTS trips_wake ON trips (agency_id, wake_at) WHERE wake_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS trips_person ON trips (agency_id, person, service_date);
CREATE INDEX IF NOT EXISTS trips_day ON trips (agency_id, service_date);
ALTER TABLE trips ADD COLUMN IF NOT EXISTS saved_at timestamptz NOT NULL DEFAULT now(); -- by the server's own clock, for what must be told apart from old work
CREATE INDEX IF NOT EXISTS trips_saved ON trips (agency_id, saved_at);
CREATE INDEX IF NOT EXISTS trips_open ON trips (agency_id, stage) WHERE stage <> 'closed';
CREATE INDEX IF NOT EXISTS trips_ask_stand ON trips (agency_id) WHERE record ? 'ask_stand';

-- Every step of every trip, in order. Nobody edits it.
CREATE TABLE IF NOT EXISTS steps (
  agency_id text NOT NULL, trip_id text NOT NULL, seq int NOT NULL,
  at timestamptz NOT NULL, saved_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  who text NOT NULL, what text NOT NULL, detail jsonb NOT NULL DEFAULT '{}',
  PRIMARY KEY (agency_id, trip_id, seq),
  FOREIGN KEY (agency_id, trip_id) REFERENCES trips
);

-- One row for each time core handed us something to send. Core asks about these
-- after a crash, so the answer is saved together with the work.
CREATE TABLE IF NOT EXISTS sends (
  agency_id text NOT NULL, send_id text NOT NULL,
  claim_id text NOT NULL, kind text NOT NULL, answer jsonb NOT NULL, at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, send_id)
);

-- One claim on its way to one payer. filing_id is the number the payer sees.
CREATE TABLE IF NOT EXISTS filings (
  agency_id text NOT NULL, filing_id text NOT NULL,
  trip_id text NOT NULL, core_claim text NOT NULL,
  payer_id text NOT NULL, cover int NOT NULL,        -- 0 first payer, 1 second
  attempt int NOT NULL,
  frequency text NOT NULL CHECK (frequency IN ('1','7')), replaces_payer_no text NOT NULL DEFAULT '',
  status text NOT NULL CHECK (status IN ('queued','in_file','sent','received','at_payer','accepted','refused','needs_person','crossed_over','answered','replaced','given_up')),
  engine_id text NOT NULL,               -- the claims part's own number for this trip and payer
  charge_cents bigint NOT NULL,
  flow jsonb,                            -- the claims part's record: every file and every reply
  refusals text[] NOT NULL DEFAULT '{}', -- reply files that said no and are not worked yet
  queued_at timestamptz NOT NULL, sent_on date, accepted_on date,
  heard int NOT NULL DEFAULT 0,          -- payer answers already used up; only a newer one counts
  answer jsonb,                          -- what we told core the payer decided
  PRIMARY KEY (agency_id, filing_id),
  FOREIGN KEY (agency_id, trip_id) REFERENCES trips
);
ALTER TABLE filings ADD COLUMN IF NOT EXISTS joined text NOT NULL DEFAULT ''; -- the claim that carries this one, when a payer wants a whole day on one claim
CREATE INDEX IF NOT EXISTS filings_joined ON filings (agency_id, joined) WHERE joined <> '';
-- NEVER BILL TWICE: one trip has at most one claim open or accepted with one payer.
CREATE UNIQUE INDEX IF NOT EXISTS filings_one_live ON filings (agency_id, trip_id, payer_id)
  WHERE status IN ('queued','in_file','sent','received','at_payer','accepted','refused','needs_person','crossed_over');
CREATE INDEX IF NOT EXISTS filings_status ON filings (agency_id, status);
CREATE INDEX IF NOT EXISTS filings_trip ON filings (agency_id, trip_id);
CREATE INDEX IF NOT EXISTS filings_core ON filings (agency_id, core_claim);

-- Claim files, byte for byte, saved before the first byte leaves.
CREATE TABLE IF NOT EXISTS files (
  agency_id text NOT NULL, name text NOT NULL,
  control bigint NOT NULL UNIQUE,
  body bytea NOT NULL, claims text[] NOT NULL,
  office_ally_file_id text NOT NULL DEFAULT '',
  status text NOT NULL CHECK (status IN ('ready','sending','unsure','sent','answered','stuck')),
  tries int NOT NULL DEFAULT 0, changed_at timestamptz NOT NULL, note text NOT NULL DEFAULT '',
  PRIMARY KEY (agency_id, name)
);
CREATE INDEX IF NOT EXISTS files_open ON files (agency_id, status) WHERE status IN ('ready','sending','unsure');

-- Everything that came back, kept as it came.
CREATE TABLE IF NOT EXISTS inbox (
  agency_id text NOT NULL, name text NOT NULL, body bytea NOT NULL,
  received_at timestamptz NOT NULL, done_at timestamptz, note text NOT NULL DEFAULT '',
  PRIMARY KEY (agency_id, name)
);
ALTER TABLE inbox ADD COLUMN IF NOT EXISTS wait_until timestamptz; -- a file that keeps failing steps aside for the others
CREATE INDEX IF NOT EXISTS inbox_new ON inbox (agency_id, received_at) WHERE done_at IS NULL;

CREATE TABLE IF NOT EXISTS papers (
  agency_id text NOT NULL, doc_id text NOT NULL, trip_id text NOT NULL, kind text NOT NULL,
  body jsonb NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (agency_id, doc_id)
);

-- What the payments part remembers, one row for each thing, so many trips can be
-- worked at once. A posting is only ever added.
CREATE TABLE IF NOT EXISTS postings (
  agency_id text NOT NULL, posting_id text NOT NULL, seq bigint GENERATED ALWAYS AS IDENTITY,
  trip_id text NOT NULL, claim_id text NOT NULL, payer_id text NOT NULL, trace text NOT NULL,
  paid_cents bigint NOT NULL, body jsonb NOT NULL,
  PRIMARY KEY (agency_id, posting_id)
);
CREATE INDEX IF NOT EXISTS postings_claim ON postings (agency_id, claim_id);
CREATE INDEX IF NOT EXISTS postings_trip ON postings (agency_id, trip_id);
-- A column of its own: with rows kept apart by agency, the database uses no index on something inside body.
ALTER TABLE postings ADD COLUMN IF NOT EXISTS payer_no text GENERATED ALWAYS AS (body->>'payer_claim_number') STORED;
DROP INDEX IF EXISTS postings_payer_no;
CREATE INDEX IF NOT EXISTS postings_by_payer_no ON postings (agency_id, payer_no);
CREATE INDEX IF NOT EXISTS postings_trace ON postings (agency_id, trace);
CREATE TABLE IF NOT EXISTS payments (
  agency_id text NOT NULL, payment_id text NOT NULL, seq bigint GENERATED ALWAYS AS IDENTITY,
  payer_id text NOT NULL, trace text NOT NULL, amount_cents bigint NOT NULL, status text NOT NULL,
  body jsonb NOT NULL, PRIMARY KEY (agency_id, payment_id)
);
CREATE INDEX IF NOT EXISTS payments_trace ON payments (agency_id, trace);
CREATE TABLE IF NOT EXISTS deposits (
  agency_id text NOT NULL, deposit_id text NOT NULL, date date NOT NULL,
  amount_cents bigint NOT NULL, trace text NOT NULL, -- below zero: the bank took money back
  PRIMARY KEY (agency_id, deposit_id)
);
ALTER TABLE deposits DROP CONSTRAINT IF EXISTS deposits_amount_cents_check;
CREATE INDEX IF NOT EXISTS deposits_trace ON deposits (agency_id, trace);
-- Checks that went to the bank together. The bank shows one sum.
CREATE TABLE IF NOT EXISTS slips (
  agency_id text NOT NULL, slip_id text NOT NULL, date date NOT NULL, amount_cents bigint NOT NULL, traces text[] NOT NULL,
  deposit_id text NOT NULL DEFAULT '', -- the deposit it was, once found and split
  PRIMARY KEY (agency_id, slip_id)
);

-- What a person must look at. Core and patient billing keep their own lists.
CREATE TABLE IF NOT EXISTS asks (
  ask_id text PRIMARY KEY, agency_id text NOT NULL, trip_id text NOT NULL DEFAULT '',
  code text NOT NULL, subject text NOT NULL, why text NOT NULL, amount_cents bigint NOT NULL DEFAULT 0,
  actions text[] NOT NULL, body jsonb NOT NULL DEFAULT '{}',
  opened_at timestamptz NOT NULL, closed_at timestamptz, closed_by text, action text, note text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS asks_one_open ON asks (agency_id, trip_id, code, subject) WHERE closed_at IS NULL;
CREATE INDEX IF NOT EXISTS asks_trip ON asks (agency_id, trip_id);
CREATE INDEX IF NOT EXISTS asks_subject ON asks (agency_id, code, subject, closed_at);

-- THE BOOKS: double entry. Every entry set adds up to zero. NEVER POST TWICE:
-- once_key names the one event behind it.
CREATE TABLE IF NOT EXISTS txns (
  agency_id text NOT NULL, txn_id bigint GENERATED ALWAYS AS IDENTITY,
  once_key text NOT NULL, trip_id text NOT NULL DEFAULT '', kind text NOT NULL,
  date date NOT NULL, memo text NOT NULL DEFAULT '', saved_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (agency_id, txn_id), UNIQUE (agency_id, once_key)
);
CREATE TABLE IF NOT EXISTS entries (
  agency_id text NOT NULL, txn_id bigint NOT NULL, trip_id text NOT NULL DEFAULT '',
  account text NOT NULL CHECK (account IN ('owed','charges','payer_cash_due','bank','card_payments','contractual','written_off','collections','payer_adjustments')),
  cents bigint NOT NULL CHECK (cents <> 0),
  PRIMARY KEY (agency_id, txn_id, account),
  FOREIGN KEY (agency_id, txn_id) REFERENCES txns
);
CREATE INDEX IF NOT EXISTS entries_trip ON entries (agency_id, trip_id, account);

CREATE OR REPLACE FUNCTION must_balance() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE n numeric; BEGIN
  SELECT sum(cents) INTO n FROM app.entries WHERE agency_id = NEW.agency_id AND txn_id = NEW.txn_id;
  IF n <> 0 THEN RAISE EXCEPTION 'entry set % is off by % cents', NEW.txn_id, n; END IF;
  RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS balance ON entries;
CREATE CONSTRAINT TRIGGER balance AFTER INSERT ON entries DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION must_balance();

-- Messages to other parts and to payers. Saved first, delivered after. Whoever
-- receives one treats a second copy as the same message.
CREATE TABLE IF NOT EXISTS outbox (
  agency_id text NOT NULL, message_id text NOT NULL, seq bigint GENERATED ALWAYS AS IDENTITY,
  kind text NOT NULL, trip_id text NOT NULL DEFAULT '', body jsonb NOT NULL,
  made_at timestamptz NOT NULL, next_at timestamptz NOT NULL, tries int NOT NULL DEFAULT 0,
  done_at timestamptz, error text NOT NULL DEFAULT '',
  PRIMARY KEY (agency_id, message_id)
);
CREATE INDEX IF NOT EXISTS outbox_open ON outbox (agency_id, next_at) WHERE done_at IS NULL;

-- Events other parts told us about, each taken once. Patient billing's events are
-- kept for core too, because that part hands each event out only once.
CREATE TABLE IF NOT EXISTS events (
  agency_id text NOT NULL, event_id text NOT NULL, seq bigint GENERATED ALWAYS AS IDENTITY,
  source text NOT NULL, type text NOT NULL, trip_id text NOT NULL, body jsonb NOT NULL,
  at timestamptz NOT NULL, core_took_it boolean NOT NULL DEFAULT true,
  PRIMARY KEY (agency_id, event_id)
);
CREATE INDEX IF NOT EXISTS events_for_core ON events (agency_id, seq) WHERE NOT core_took_it;

CREATE TABLE IF NOT EXISTS cursors (agency_id text NOT NULL, name text NOT NULL, value text NOT NULL, PRIMARY KEY (agency_id, name));
-- One line for each trip of the list the mailroom ties papers to.
CREATE TABLE IF NOT EXISTS mail_lines (agency_id text NOT NULL, trip_id text NOT NULL, service_date date NOT NULL, body jsonb NOT NULL, PRIMARY KEY (agency_id, trip_id));
CREATE TABLE IF NOT EXISTS briefs (agency_id text NOT NULL, date date NOT NULL, body jsonb NOT NULL, PRIMARY KEY (agency_id, date));
-- What people said about a plan's contract. A new answer is a new row.
CREATE TABLE IF NOT EXISTS plan_terms (agency_id text NOT NULL, term_id bigint GENERATED ALWAYS AS IDENTITY, payer_id text NOT NULL, what text NOT NULL, body jsonb NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (agency_id, term_id));
CREATE TABLE IF NOT EXISTS idle (one boolean PRIMARY KEY DEFAULT true CHECK (one), clock timestamptz NOT NULL, at timestamptz NOT NULL);

-- Some rows can never change.
CREATE OR REPLACE FUNCTION refuse_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% cannot be changed', TG_TABLE_NAME; END $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['steps','postings','txns','entries'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS no_change ON %I', t);
    EXECUTE format('CREATE TRIGGER no_change BEFORE UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION refuse_change()', t);
    EXECUTE format('DROP TRIGGER IF EXISTS no_truncate ON %I', t);
    EXECUTE format('CREATE TRIGGER no_truncate BEFORE TRUNCATE ON %I FOR EACH STATEMENT EXECUTE FUNCTION refuse_change()', t);
  END LOOP;
END $$;
-- The bytes of a claim file never change after they are saved.
CREATE OR REPLACE FUNCTION keep_bytes() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.body IS DISTINCT FROM OLD.body OR NEW.control <> OLD.control THEN RAISE EXCEPTION 'a claim file cannot be changed'; END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS keep ON files;
CREATE TRIGGER keep BEFORE UPDATE ON files FOR EACH ROW EXECUTE FUNCTION keep_bytes();

-- KEEP AGENCIES APART: the database itself shows each agency only its own rows.
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['trips','steps','sends','filings','files','inbox','papers','postings','payments','deposits','asks','txns','entries','outbox','events','cursors','briefs','plan_terms','slips','mail_lines'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('DROP POLICY IF EXISTS own_agency ON %I', t);
    EXECUTE format('CREATE POLICY own_agency ON %I USING (agency_id = current_setting(''app.agency_id'', true)) WITH CHECK (agency_id = current_setting(''app.agency_id'', true))', t);
  END LOOP;
END $$;

GRANT USAGE ON SCHEMA app TO join_app;
GRANT SELECT, INSERT, UPDATE ON ALL TABLES IN SCHEMA app TO join_app;
REVOKE UPDATE ON steps, postings, txns, entries FROM join_app;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA app TO join_app;
