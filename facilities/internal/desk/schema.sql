-- Bills to hospitals, nursing homes and hospices. Money is whole cents, dates are
-- date, IDs are text. Safe to run again.

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'facilities_app') THEN
    CREATE ROLE facilities_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT pg_has_role(current_user, 'facilities_app', 'SET') THEN
    EXECUTE format('GRANT facilities_app TO %I', current_user);
  END IF;
END $$;

CREATE SCHEMA IF NOT EXISTS facilities;
SET search_path = facilities;

CREATE TABLE IF NOT EXISTS agencies (
  agency_id text PRIMARY KEY CHECK (agency_id ~ '^[A-Za-z0-9_-]{1,64}$'),
  name text NOT NULL, timezone text NOT NULL, remit_to text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '',
  bill_every text NOT NULL DEFAULT 'month' CHECK (bill_every IN ('week','month')),
  billed_through date NOT NULL,          -- trips' charges up to this day have been put on invoices
  last_number bigint NOT NULL DEFAULT 1000
);
CREATE TABLE IF NOT EXISTS api_keys (key_hash bytea PRIMARY KEY, agency_id text NOT NULL REFERENCES agencies, label text NOT NULL);
-- The Wall Street Journal prime rate on the first weekday of July before a Texas fiscal year, for public entities' interest.
CREATE TABLE IF NOT EXISTS prime_rates (fiscal_year int PRIMARY KEY, bps int NOT NULL CHECK (bps BETWEEN 0 AND 3000), source text NOT NULL);

CREATE TABLE IF NOT EXISTS messages (
  agency_id text NOT NULL REFERENCES agencies, message_id text NOT NULL,
  body_hash bytea NOT NULL, answer jsonb NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (agency_id, message_id)
);
CREATE TABLE IF NOT EXISTS facilities (
  agency_id text NOT NULL REFERENCES agencies, facility_id text NOT NULL, version bigint NOT NULL,
  name text NOT NULL, kind text NOT NULL CHECK (kind IN ('hospital','nursing_home','hospice','other')),
  public_entity boolean NOT NULL, monthly_board boolean NOT NULL, -- a county hospital, and one whose board meets once a month or less
  address text NOT NULL, email text NOT NULL, contact text NOT NULL, PRIMARY KEY (agency_id, facility_id)
);
-- facility_id '' is the agency's own price list, with what a trip costs it.
CREATE TABLE IF NOT EXISTS contracts (
  agency_id text NOT NULL REFERENCES agencies, contract_id text NOT NULL, facility_id text NOT NULL,
  starts_on date NOT NULL, ends_on date, terms jsonb NOT NULL, made_by text NOT NULL, made_by_name text NOT NULL, made_at timestamptz NOT NULL,
  approved_by text, approved_by_name text NOT NULL DEFAULT '', approved_at timestamptz, dropped_at timestamptz,
  PRIMARY KEY (agency_id, contract_id), CHECK (approved_by IS NULL OR approved_by <> made_by), CHECK (ends_on IS NULL OR ends_on >= starts_on)
);
CREATE UNIQUE INDEX IF NOT EXISTS contracts_one ON contracts (agency_id, facility_id, starts_on) WHERE approved_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS trips (
  agency_id text NOT NULL REFERENCES agencies, trip_id text NOT NULL, version bigint NOT NULL,
  service_date date NOT NULL, patient text NOT NULL, level text NOT NULL, miles_tenths int NOT NULL CHECK (miles_tenths >= 0),
  facts jsonb NOT NULL, verdict jsonb NOT NULL,
  state text NOT NULL CHECK (state IN ('insurer','question','proof','price','pay_back','ready','billed','changed')),
  facility_id text NOT NULL DEFAULT '', since date NOT NULL, PRIMARY KEY (agency_id, trip_id)
);
CREATE INDEX IF NOT EXISTS trips_state ON trips (agency_id, state, since) WHERE state <> 'insurer';
-- What people told us about a trip. It is laid over what the feed says, and outlives newer feeds.
CREATE TABLE IF NOT EXISTS answers (
  agency_id text NOT NULL, trip_id text NOT NULL, field text NOT NULL, value jsonb NOT NULL,
  why text NOT NULL, by_whom text NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (agency_id, trip_id, field),
  FOREIGN KEY (agency_id, trip_id) REFERENCES trips
);

CREATE TABLE IF NOT EXISTS invoices (
  agency_id text NOT NULL, invoice_id text NOT NULL, facility_id text NOT NULL, through date NOT NULL,
  number bigint, issued_on date, received_on date, due_on date, interest_bps int NOT NULL DEFAULT 0,
  interest_from date, made_at timestamptz NOT NULL, approved_by text,
  PRIMARY KEY (agency_id, invoice_id), UNIQUE (agency_id, number), FOREIGN KEY (agency_id, facility_id) REFERENCES facilities,
  CHECK ((number IS NULL) = (issued_on IS NULL) AND (number IS NULL) = (due_on IS NULL))
);
CREATE TABLE IF NOT EXISTS charges (
  agency_id text NOT NULL, charge_id text NOT NULL, facility_id text NOT NULL, trip_id text NOT NULL DEFAULT '',
  kind text NOT NULL CHECK (kind IN ('trip','interest')), service_date date NOT NULL, patient text NOT NULL,
  lines jsonb NOT NULL, cents bigint NOT NULL CHECK (cents > 0), why text NOT NULL, laws jsonb NOT NULL,
  contract_id text NOT NULL, enclose text NOT NULL DEFAULT '', made_at timestamptz NOT NULL,
  invoice_id text, void_at timestamptz,
  released boolean NOT NULL DEFAULT false, -- credited in full, because the facility never owed it
  PRIMARY KEY (agency_id, charge_id),
  FOREIGN KEY (agency_id, invoice_id) REFERENCES invoices, FOREIGN KEY (agency_id, facility_id) REFERENCES facilities,
  CHECK (void_at IS NULL OR invoice_id IS NULL), CHECK ((kind = 'trip') = (trip_id <> ''))
);
-- One live charge for a trip, ever. A trip is billed again only after its charge was credited in full.
CREATE UNIQUE INDEX IF NOT EXISTS charges_one ON charges (agency_id, trip_id) WHERE kind = 'trip' AND void_at IS NULL AND NOT released;
CREATE INDEX IF NOT EXISTS charges_open ON charges (agency_id, facility_id) WHERE invoice_id IS NULL AND void_at IS NULL;
CREATE INDEX IF NOT EXISTS charges_invoice ON charges (agency_id, invoice_id);

CREATE TABLE IF NOT EXISTS disputes (
  agency_id text NOT NULL, dispute_id text NOT NULL, charge_id text NOT NULL, reason text NOT NULL, says text NOT NULL,
  opened_on date NOT NULL, opened_by text NOT NULL,
  outcome text CHECK (outcome IN ('stands','reduced','released')), note text NOT NULL DEFAULT '', closed_on date, closed_by text,
  PRIMARY KEY (agency_id, dispute_id), FOREIGN KEY (agency_id, charge_id) REFERENCES charges, CHECK ((outcome IS NULL) = (closed_on IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS disputes_one ON disputes (agency_id, charge_id) WHERE outcome IS NULL;
CREATE TABLE IF NOT EXISTS credits (
  agency_id text NOT NULL, credit_id text NOT NULL, charge_id text NOT NULL, dispute_id text NOT NULL DEFAULT '',
  cents bigint NOT NULL CHECK (cents > 0), why text NOT NULL, release boolean NOT NULL DEFAULT false, -- the facility never owed it
  number bigint, issued_on date, made_by text NOT NULL, made_by_name text NOT NULL, made_at timestamptz NOT NULL,
  approved_by text, dropped_at timestamptz,
  PRIMARY KEY (agency_id, credit_id), UNIQUE (agency_id, number), FOREIGN KEY (agency_id, charge_id) REFERENCES charges,
  CHECK ((number IS NULL) = (approved_by IS NULL) AND (number IS NULL) = (issued_on IS NULL)), CHECK (approved_by IS NULL OR approved_by <> made_by)
);
CREATE TABLE IF NOT EXISTS payments (
  agency_id text NOT NULL, payment_id text NOT NULL, facility_id text NOT NULL, on_date date NOT NULL,
  cents bigint NOT NULL CHECK (cents <> 0), reference text NOT NULL, undoes text NOT NULL DEFAULT '', -- a returned check, or money sent back
  why text NOT NULL DEFAULT '', by_whom text NOT NULL, at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, payment_id), FOREIGN KEY (agency_id, facility_id) REFERENCES facilities
);
CREATE UNIQUE INDEX IF NOT EXISTS payments_one ON payments (agency_id, facility_id, reference) WHERE undoes = '';
CREATE UNIQUE INDEX IF NOT EXISTS payments_undone ON payments (agency_id, undoes) WHERE undoes <> '' AND why <> 'refund';
-- Which charge a payment paid. A negative row takes money off a charge again.
CREATE TABLE IF NOT EXISTS applied (
  agency_id text NOT NULL, seq bigint GENERATED ALWAYS AS IDENTITY, payment_id text NOT NULL, charge_id text NOT NULL,
  cents bigint NOT NULL CHECK (cents <> 0), on_date date NOT NULL, PRIMARY KEY (agency_id, seq),
  FOREIGN KEY (agency_id, payment_id) REFERENCES payments, FOREIGN KEY (agency_id, charge_id) REFERENCES charges
);
CREATE INDEX IF NOT EXISTS applied_charge ON applied (agency_id, charge_id);
CREATE INDEX IF NOT EXISTS applied_payment ON applied (agency_id, payment_id);
-- Interest already put on an invoice: for which charge, and how much in all so far.
CREATE TABLE IF NOT EXISTS interest_booked (
  agency_id text NOT NULL, charge_id text NOT NULL, through date NOT NULL, cents bigint NOT NULL CHECK (cents > 0), interest_charge text NOT NULL,
  PRIMARY KEY (agency_id, charge_id, through), FOREIGN KEY (agency_id, interest_charge) REFERENCES charges
);
CREATE TABLE IF NOT EXISTS notices (
  agency_id text NOT NULL, invoice_id text NOT NULL, stage int NOT NULL, on_date date NOT NULL, cents bigint NOT NULL,
  PRIMARY KEY (agency_id, invoice_id, stage), FOREIGN KEY (agency_id, invoice_id) REFERENCES invoices
);
-- What a trip costs the agency, worked out from its books by the costs part.
CREATE TABLE IF NOT EXISTS measured (
  agency_id text PRIMARY KEY REFERENCES agencies, cost_cents jsonb NOT NULL, mile_cents bigint NOT NULL, months jsonb NOT NULL, at timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS outbox (
  agency_id text NOT NULL REFERENCES agencies, event_id text NOT NULL, seq bigint GENERATED ALWAYS AS IDENTITY,
  type text NOT NULL, body jsonb NOT NULL, at timestamptz NOT NULL, taken_at timestamptz, PRIMARY KEY (agency_id, event_id)
);
CREATE INDEX IF NOT EXISTS outbox_new ON outbox (agency_id, seq) WHERE taken_at IS NULL;
CREATE TABLE IF NOT EXISTS log (
  agency_id text NOT NULL REFERENCES agencies, seq bigint GENERATED ALWAYS AS IDENTITY,
  at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, about text NOT NULL, detail jsonb NOT NULL DEFAULT '{}', PRIMARY KEY (agency_id, seq)
);
CREATE INDEX IF NOT EXISTS log_about ON log (agency_id, about);

CREATE OR REPLACE FUNCTION refuse_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% cannot be changed', TG_TABLE_NAME; END $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['payments','applied','interest_booked','notices','log','messages'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS no_change ON %I', t);
    EXECUTE format('CREATE TRIGGER no_change BEFORE UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION refuse_change()', t);
    EXECUTE format('DROP TRIGGER IF EXISTS no_truncate ON %I', t);
    EXECUTE format('CREATE TRIGGER no_truncate BEFORE TRUNCATE ON %I FOR EACH STATEMENT EXECUTE FUNCTION refuse_change()', t);
  END LOOP;
END $$;
-- A charge can be put on one invoice, or voided before that. Its amount never changes, and a
-- charge on an invoice with a number stays there.
CREATE OR REPLACE FUNCTION keep_charge() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' OR OLD.void_at IS NOT NULL OR (OLD.released AND NOT NEW.released) OR
     (NEW.agency_id, NEW.charge_id, NEW.facility_id, NEW.trip_id, NEW.kind, NEW.lines, NEW.cents, NEW.contract_id, NEW.service_date)
     IS DISTINCT FROM (OLD.agency_id, OLD.charge_id, OLD.facility_id, OLD.trip_id, OLD.kind, OLD.lines, OLD.cents, OLD.contract_id, OLD.service_date)
     OR (OLD.invoice_id IS NOT NULL AND EXISTS (SELECT 1 FROM facilities.invoices i WHERE i.agency_id=OLD.agency_id AND i.invoice_id=OLD.invoice_id AND i.number IS NOT NULL)
         AND (NEW.void_at IS NOT NULL OR NEW.invoice_id IS DISTINCT FROM OLD.invoice_id))
  THEN RAISE EXCEPTION 'a charge cannot be changed'; END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS keep ON charges;
CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON charges FOR EACH ROW EXECUTE FUNCTION keep_charge();
CREATE OR REPLACE FUNCTION keep_numbered() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' AND OLD.number IS NULL AND TG_TABLE_NAME = 'invoices' THEN RETURN OLD; END IF;
  IF TG_OP = 'DELETE' OR (OLD.number IS NOT NULL AND to_jsonb(NEW) - 'received_on' - 'interest_from' - 'due_on' IS DISTINCT FROM to_jsonb(OLD) - 'received_on' - 'interest_from' - 'due_on')
  THEN RAISE EXCEPTION '% with a number cannot be changed', TG_TABLE_NAME; END IF;
  RETURN NEW;
END $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['invoices','credits'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS keep ON %I', t);
    EXECUTE format('CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION keep_numbered()', t);
  END LOOP;
END $$;
CREATE OR REPLACE FUNCTION keep_contract() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' OR (NEW.terms, NEW.starts_on, NEW.made_by, NEW.facility_id) IS DISTINCT FROM (OLD.terms, OLD.starts_on, OLD.made_by, OLD.facility_id)
     OR (OLD.approved_at IS NOT NULL AND (NEW.approved_by, NEW.approved_at, NEW.dropped_at) IS DISTINCT FROM (OLD.approved_by, OLD.approved_at, OLD.dropped_at))
  THEN RAISE EXCEPTION 'a contract cannot be changed; make a new one'; END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS keep ON contracts;
CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON contracts FOR EACH ROW EXECUTE FUNCTION keep_contract();

-- KEEP AGENCIES APART: the database shows each connection only the agency it named.
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['messages','facilities','contracts','trips','answers','invoices','charges','disputes','credits','payments','applied','interest_booked','notices','outbox','measured','log'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('DROP POLICY IF EXISTS own_agency ON %I', t);
    EXECUTE format('CREATE POLICY own_agency ON %I USING (agency_id = current_setting(''facilities.agency_id'', true)) WITH CHECK (agency_id = current_setting(''facilities.agency_id'', true))', t);
  END LOOP;
END $$;

GRANT USAGE ON SCHEMA facilities TO facilities_app;
GRANT SELECT, INSERT, UPDATE ON ALL TABLES IN SCHEMA facilities TO facilities_app;
GRANT DELETE ON invoices TO facilities_app; -- an empty draft
REVOKE UPDATE ON payments, applied, interest_booked, notices, log, messages FROM facilities_app;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA facilities TO facilities_app;
