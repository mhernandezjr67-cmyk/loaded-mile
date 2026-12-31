-- The billing company's side with its agencies. Money is whole cents, dates are
-- date, IDs are text. Safe to run again.

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'clients_app') THEN
    CREATE ROLE clients_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT pg_has_role(current_user, 'clients_app', 'SET') THEN
    EXECUTE format('GRANT clients_app TO %I', current_user);
  END IF;
END $$;

CREATE SCHEMA IF NOT EXISTS clients;
SET search_path = clients;

CREATE TABLE IF NOT EXISTS agencies (
  agency_id text PRIMARY KEY CHECK (agency_id ~ '^[A-Za-z0-9_-]{1,64}$'),
  name text NOT NULL, contact text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '',
  timezone text NOT NULL DEFAULT 'America/Chicago',
  close_day int NOT NULL DEFAULT 5 CHECK (close_day BETWEEN 1 AND 28), -- last month closes on this day
  closed_through date NOT NULL CHECK (extract(day FROM closed_through) = 1) -- first day of the last closed month
);

-- Machine keys for the JSON interface. One key, one agency.
CREATE TABLE IF NOT EXISTS api_keys (
  key_hash bytea PRIMARY KEY, agency_id text NOT NULL REFERENCES agencies, label text NOT NULL
);

-- People. side says who they work for: us, or one of the agencies.
CREATE TABLE IF NOT EXISTS people (
  person_id text PRIMARY KEY, email text NOT NULL UNIQUE CHECK (email = lower(email)), name text NOT NULL,
  side text NOT NULL, role text NOT NULL,
  password_hash text NOT NULL, totp_secret text NOT NULL,
  last_step bigint NOT NULL DEFAULT 0, failed int NOT NULL DEFAULT 0, locked_until timestamptz,
  active boolean NOT NULL DEFAULT true,
  CHECK ((side = 'company' AND role IN ('manager','biller')) OR (side = 'agency' AND role IN ('agency_manager','agency_staff')))
);
CREATE TABLE IF NOT EXISTS people_agencies (
  person_id text NOT NULL REFERENCES people, agency_id text NOT NULL REFERENCES agencies, PRIMARY KEY (person_id, agency_id)
);
CREATE TABLE IF NOT EXISTS sessions (
  token_hash bytea PRIMARY KEY, person_id text NOT NULL REFERENCES people,
  used_at timestamptz NOT NULL, ends_at timestamptz NOT NULL
);

-- People from the shared sign-in who approved something. Only their names are kept here.
CREATE TABLE IF NOT EXISTS names (person_id text PRIMARY KEY, name text NOT NULL);

-- What an agency pays us. A month uses the newest approved contract that had started by its first day.
CREATE TABLE IF NOT EXISTS contracts (
  agency_id text NOT NULL REFERENCES agencies, contract_id text NOT NULL,
  starts_on date NOT NULL CHECK (extract(day FROM starts_on) = 1),
  terms jsonb NOT NULL, made_by text NOT NULL, made_at timestamptz NOT NULL,
  approved_by text, approved_at timestamptz, dropped_at timestamptz,
  PRIMARY KEY (agency_id, contract_id),
  CHECK (approved_by IS NULL OR approved_by <> made_by)
);
CREATE UNIQUE INDEX IF NOT EXISTS contracts_one ON contracts (agency_id, starts_on) WHERE approved_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS messages (
  agency_id text NOT NULL REFERENCES agencies, message_id text NOT NULL,
  body_hash bytea NOT NULL, answer jsonb NOT NULL, at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, message_id)
);

CREATE TABLE IF NOT EXISTS trips (
  agency_id text NOT NULL REFERENCES agencies, trip_id text NOT NULL, version bigint NOT NULL,
  service_date date, patient text NOT NULL, unit text NOT NULL, from_name text NOT NULL, to_name text NOT NULL,
  payer text NOT NULL, payer_kind text NOT NULL,
  status text NOT NULL CHECK (status IN ('waiting_for_chart','checking','waiting_for_paper','sent','denied','patient_billed','closed','not_billed')),
  reason text NOT NULL, PRIMARY KEY (agency_id, trip_id),
  CHECK (status <> 'not_billed' OR reason <> '')
);
CREATE INDEX IF NOT EXISTS trips_day ON trips (agency_id, service_date DESC, trip_id);

-- The dispatch log, kept apart from trips, so comparing the two can find a trip nobody billed.
CREATE TABLE IF NOT EXISTS runs (
  agency_id text NOT NULL REFERENCES agencies, run_id text NOT NULL, version bigint NOT NULL,
  service_date date NOT NULL, time text NOT NULL, unit text NOT NULL, call text NOT NULL,
  outcome text NOT NULL CHECK (outcome IN ('transported','cancelled','refused','no_patient','standby','other_unit')),
  trip_id text NOT NULL, reason text NOT NULL DEFAULT '', reason_by text NOT NULL DEFAULT '',
  PRIMARY KEY (agency_id, run_id)
);
CREATE INDEX IF NOT EXISTS runs_day ON runs (agency_id, service_date);
CREATE INDEX IF NOT EXISTS runs_trip ON runs (agency_id, trip_id);

-- Money, once per event, never changed. period is the statement month it belongs
-- to: its own month, or the first open one when that month was already closed.
CREATE TABLE IF NOT EXISTS entries (
  agency_id text NOT NULL REFERENCES agencies, entry_id text NOT NULL, trip_id text NOT NULL,
  on_date date NOT NULL, period date NOT NULL CHECK (extract(day FROM period) = 1),
  kind text NOT NULL CHECK (kind IN ('charge','payer_payment','patient_payment','contractual','written_off','collections','payer_adjustment')),
  payer text NOT NULL, payer_kind text NOT NULL,
  cents bigint NOT NULL CHECK (cents <> 0), saved_at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, entry_id), CHECK (period >= date_trunc('month', on_date))
);
CREATE INDEX IF NOT EXISTS entries_period ON entries (agency_id, period);
CREATE INDEX IF NOT EXISTS entries_trip ON entries (agency_id, trip_id);

-- Papers we need from an agency, and what it sent.
CREATE TABLE IF NOT EXISTS requests (
  agency_id text NOT NULL REFERENCES agencies, request_id text NOT NULL,
  trip_id text NOT NULL, run_id text NOT NULL, kind text NOT NULL, why text NOT NULL,
  asked_on date NOT NULL, due_on date NOT NULL,
  status text NOT NULL CHECK (status IN ('open','sent','accepted','cancelled')),
  note text NOT NULL DEFAULT '', PRIMARY KEY (agency_id, request_id), CHECK (trip_id <> '' OR run_id <> '')
);
CREATE INDEX IF NOT EXISTS requests_open ON requests (agency_id, due_on) WHERE status IN ('open','sent');
CREATE TABLE IF NOT EXISTS files (
  agency_id text NOT NULL, file_id text NOT NULL, request_id text NOT NULL,
  name text NOT NULL, type text NOT NULL, sha256 text NOT NULL, body bytea NOT NULL,
  note text NOT NULL, sent_by text NOT NULL, sent_at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, file_id), UNIQUE (agency_id, request_id, sha256),
  FOREIGN KEY (agency_id, request_id) REFERENCES requests
);

-- A closed month. Never changed: a correction goes into the next month.
CREATE TABLE IF NOT EXISTS statements (
  agency_id text NOT NULL REFERENCES agencies, period date NOT NULL,
  opening_cents bigint NOT NULL, closing_cents bigint NOT NULL, collected_cents bigint NOT NULL,
  body jsonb NOT NULL, closed_at timestamptz NOT NULL, PRIMARY KEY (agency_id, period)
);

-- Our bills to agencies. One for each month, and credit notes against them.
CREATE TABLE IF NOT EXISTS invoices (
  agency_id text NOT NULL, invoice_id text NOT NULL, period date NOT NULL,
  kind text NOT NULL CHECK (kind IN ('invoice','credit')), credits text NOT NULL DEFAULT '', why text NOT NULL DEFAULT '',
  number bigint UNIQUE,                  -- given on approval, without gaps
  lines jsonb NOT NULL, total_cents bigint NOT NULL CHECK (total_cents >= 0),
  carried_cents bigint NOT NULL DEFAULT 0 CHECK (carried_cents <= 0), -- credit that goes to the next month
  contract_id text NOT NULL DEFAULT '', made_by text NOT NULL, made_at timestamptz NOT NULL,
  approved_by text, issued_on date, due_on date, dropped_at timestamptz, -- only a credit note can be dropped
  PRIMARY KEY (agency_id, invoice_id),
  FOREIGN KEY (agency_id, period) REFERENCES statements,
  CHECK ((number IS NULL) = (issued_on IS NULL) AND (number IS NULL) = (approved_by IS NULL)),
  CHECK (approved_by IS NULL OR approved_by <> made_by), CHECK ((kind = 'credit') = (credits <> '')),
  CHECK (dropped_at IS NULL OR (kind = 'credit' AND number IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS invoices_one_a_month ON invoices (agency_id, period) WHERE kind = 'invoice';
CREATE TABLE IF NOT EXISTS receipts (
  agency_id text NOT NULL, receipt_id text NOT NULL, invoice_id text NOT NULL,
  on_date date NOT NULL, cents bigint NOT NULL CHECK (cents > 0), reference text NOT NULL,
  by_whom text NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (agency_id, receipt_id),
  UNIQUE (agency_id, invoice_id, reference), FOREIGN KEY (agency_id, invoice_id) REFERENCES invoices
);
CREATE TABLE IF NOT EXISTS counters (name text PRIMARY KEY, value bigint NOT NULL);
INSERT INTO counters VALUES ('invoice', 1000) ON CONFLICT DO NOTHING;

-- Messages for other parts and for people. There is no live mail: they are kept here.
CREATE TABLE IF NOT EXISTS outbox (
  agency_id text NOT NULL REFERENCES agencies, event_id text NOT NULL, seq bigint GENERATED ALWAYS AS IDENTITY,
  type text NOT NULL, body jsonb NOT NULL, at timestamptz NOT NULL, taken_at timestamptz,
  PRIMARY KEY (agency_id, event_id)
);
CREATE INDEX IF NOT EXISTS outbox_new ON outbox (agency_id, seq) WHERE taken_at IS NULL;

-- Who did or opened what.
CREATE TABLE IF NOT EXISTS log (
  agency_id text NOT NULL REFERENCES agencies, seq bigint GENERATED ALWAYS AS IDENTITY,
  at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, about text NOT NULL, detail jsonb NOT NULL DEFAULT '{}',
  PRIMARY KEY (agency_id, seq)
);
CREATE INDEX IF NOT EXISTS log_about ON log (agency_id, about);

CREATE OR REPLACE FUNCTION refuse_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% cannot be changed', TG_TABLE_NAME; END $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['entries','statements','receipts','files','log','messages'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS no_change ON %I', t);
    EXECUTE format('CREATE TRIGGER no_change BEFORE UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION refuse_change()', t);
    EXECUTE format('DROP TRIGGER IF EXISTS no_truncate ON %I', t);
    EXECUTE format('CREATE TRIGGER no_truncate BEFORE TRUNCATE ON %I FOR EACH STATEMENT EXECUTE FUNCTION refuse_change()', t);
  END LOOP;
END $$;
-- An invoice that has a number is final. So are the amounts of a draft.
CREATE OR REPLACE FUNCTION keep_invoice() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' OR OLD.number IS NOT NULL OR
     (NEW.agency_id, NEW.invoice_id, NEW.period, NEW.kind, NEW.credits, NEW.lines, NEW.total_cents, NEW.carried_cents, NEW.contract_id, NEW.made_by)
     IS DISTINCT FROM (OLD.agency_id, OLD.invoice_id, OLD.period, OLD.kind, OLD.credits, OLD.lines, OLD.total_cents, OLD.carried_cents, OLD.contract_id, OLD.made_by)
  THEN RAISE EXCEPTION 'an invoice cannot be changed'; END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS keep ON invoices;
CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON invoices FOR EACH ROW EXECUTE FUNCTION keep_invoice();
CREATE OR REPLACE FUNCTION keep_contract() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' OR OLD.approved_at IS NOT NULL OR (NEW.terms, NEW.starts_on, NEW.made_by) IS DISTINCT FROM (OLD.terms, OLD.starts_on, OLD.made_by)
  THEN RAISE EXCEPTION 'a contract cannot be changed; make a new one'; END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS keep ON contracts;
CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON contracts FOR EACH ROW EXECUTE FUNCTION keep_contract();

-- KEEP AGENCIES APART: the database shows each connection only the agency it named.
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['contracts','messages','trips','runs','entries','requests','files','statements','invoices','receipts','outbox','log'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('DROP POLICY IF EXISTS own_agency ON %I', t);
    EXECUTE format('CREATE POLICY own_agency ON %I USING (agency_id = current_setting(''clients.agency_id'', true)) WITH CHECK (agency_id = current_setting(''clients.agency_id'', true))', t);
  END LOOP;
END $$;

GRANT USAGE ON SCHEMA clients TO clients_app;
GRANT SELECT, INSERT, UPDATE ON ALL TABLES IN SCHEMA clients TO clients_app;
REVOKE UPDATE ON entries, statements, receipts, files, log, messages FROM clients_app;
GRANT DELETE ON sessions, people_agencies TO clients_app;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA clients TO clients_app;
