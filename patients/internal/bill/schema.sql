-- Patient billing. Money is whole cents (bigint). Dates are date. IDs are text.
-- Safe to run again.

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'patients_app') THEN
    CREATE ROLE patients_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  -- Let the login that runs the program switch to the limited role.
  IF NOT pg_has_role(current_user, 'patients_app', 'SET') THEN
    EXECUTE format('GRANT patients_app TO %I', current_user);
  END IF;
END $$;

CREATE SCHEMA IF NOT EXISTS patients;
SET search_path = patients;

CREATE TABLE IF NOT EXISTS agencies (
  agency_id text PRIMARY KEY CHECK (agency_id ~ '^[A-Za-z0-9_-]{1,64}$'),
  name text NOT NULL,
  phone text NOT NULL,
  address text NOT NULL,
  timezone text NOT NULL DEFAULT 'America/Chicago',
  statement_every_days int NOT NULL DEFAULT 30 CHECK (statement_every_days BETWEEN 14 AND 90),
  statements_before_final int NOT NULL DEFAULT 4 CHECK (statements_before_final BETWEEN 3 AND 12),
  collections_after_days int NOT NULL DEFAULT 120 CHECK (collections_after_days >= 120),
  plan_min_cents bigint NOT NULL DEFAULT 2500 CHECK (plan_min_cents > 0),
  plan_max_months int NOT NULL DEFAULT 24 CHECK (plan_max_months BETWEEN 2 AND 60)
);

-- Machine keys for the JSON interface. One key, one agency.
CREATE TABLE IF NOT EXISTS api_keys (
  key_hash bytea PRIMARY KEY,
  agency_id text NOT NULL REFERENCES agencies,
  label text NOT NULL
);

CREATE TABLE IF NOT EXISTS staff (
  staff_id text PRIMARY KEY,
  email text NOT NULL UNIQUE,
  name text NOT NULL,
  password_hash text NOT NULL,
  totp_secret text NOT NULL,
  last_totp_step bigint NOT NULL DEFAULT 0,
  failed int NOT NULL DEFAULT 0,
  locked_until timestamptz
);
CREATE TABLE IF NOT EXISTS staff_agencies (
  staff_id text NOT NULL REFERENCES staff,
  agency_id text NOT NULL REFERENCES agencies,
  role text NOT NULL CHECK (role IN ('biller','approver')),
  PRIMARY KEY (staff_id, agency_id)
);
CREATE TABLE IF NOT EXISTS staff_sessions (
  token_hash bytea PRIMARY KEY,
  staff_id text NOT NULL REFERENCES staff,
  expires_at timestamptz NOT NULL
);

-- A link with which a person sets their own password and authenticator app.
CREATE TABLE IF NOT EXISTS joins (
  token_hash bytea PRIMARY KEY,
  staff_id text NOT NULL REFERENCES staff,
  agency_id text NOT NULL REFERENCES agencies,
  totp_secret text NOT NULL,
  expires_at timestamptz NOT NULL
);

-- The code printed on a statement. It names a trip but holds nothing about the
-- patient, because it is read before we know which agency is asking.
CREATE TABLE IF NOT EXISTS bill_codes (
  code text PRIMARY KEY,
  agency_id text NOT NULL REFERENCES agencies,
  trip_id text NOT NULL,
  failed int NOT NULL DEFAULT 0,
  locked_until timestamptz,
  UNIQUE (agency_id, trip_id)
);
CREATE TABLE IF NOT EXISTS patient_sessions (
  token_hash bytea PRIMARY KEY,
  agency_id text NOT NULL,
  trip_id text NOT NULL,
  expires_at timestamptz NOT NULL
);

-- One patient balance per trip.
CREATE TABLE IF NOT EXISTS accounts (
  agency_id text NOT NULL REFERENCES agencies,
  trip_id text NOT NULL,
  claim_id text NOT NULL,
  person_key text NOT NULL,          -- same person across trips in one agency
  first_name text NOT NULL, last_name text NOT NULL, date_of_birth date NOT NULL,
  language text NOT NULL CHECK (language IN ('en','es')),
  email text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '',
  email_ok boolean NOT NULL DEFAULT false, text_ok boolean NOT NULL DEFAULT false,
  email_stopped boolean NOT NULL DEFAULT false, text_stopped boolean NOT NULL DEFAULT false, -- the patient said stop
  address jsonb NOT NULL,
  guardian_name text NOT NULL DEFAULT '',
  estate_rep text NOT NULL DEFAULT '',
  bill_to text NOT NULL DEFAULT 'patient' CHECK (bill_to IN ('patient','guardian','estate')),
  date_of_service date NOT NULL,
  balance_json jsonb NOT NULL,       -- the balance as it was sent to us
  as_of date NOT NULL,
  decision jsonb NOT NULL,
  billable_cents bigint NOT NULL CHECK (billable_cents >= 0),
  status text NOT NULL CHECK (status IN ('open','paid','closed','not_billable','collections')),
  cycle int NOT NULL DEFAULT 1,      -- a new cycle starts when the amount changes
  statements_sent int NOT NULL DEFAULT 0,
  first_statement_on date, last_statement_on date, due_on date,
  next_statement_on date,
  first_billed_on date,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, trip_id)
);
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS address_ours boolean NOT NULL DEFAULT false; -- given to us here, not by the sender
-- The last notice of this cycle went out. Empty on bills from before this column: then the count decides.
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS last_notice boolean;
-- For finding a patient on the phone (see Find).
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS name_key text GENERATED ALWAYS AS (lower(first_name || ' ' || last_name)) STORED;
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS phone_key text GENERATED ALWAYS AS (right(phone, 10)) STORED;
CREATE INDEX IF NOT EXISTS accounts_name ON accounts (agency_id, name_key text_pattern_ops);
CREATE INDEX IF NOT EXISTS accounts_last_name ON accounts (agency_id, person_key text_pattern_ops);
CREATE INDEX IF NOT EXISTS accounts_phone ON accounts (agency_id, phone_key);
CREATE INDEX IF NOT EXISTS accounts_claim ON accounts (agency_id, claim_id);
CREATE INDEX IF NOT EXISTS accounts_next ON accounts (agency_id, next_statement_on) WHERE status = 'open';
CREATE INDEX IF NOT EXISTS accounts_due ON accounts (agency_id, due_on) WHERE status = 'open';
DROP INDEX IF EXISTS accounts_person; -- accounts_last_name took its place

-- Every balance message we took, so a repeat gives the same answer.
CREATE TABLE IF NOT EXISTS intake (
  agency_id text NOT NULL, message_id text NOT NULL,
  body_hash bytea NOT NULL, answer json NOT NULL, received_at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, message_id)
);

-- Money. A balance is the sum of its entries. Entries are never changed.
CREATE TABLE IF NOT EXISTS ledger (
  entry_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL, trip_id text NOT NULL,
  kind text NOT NULL CHECK (kind IN ('billed','payment','refund','write_off')),
  amount_cents bigint NOT NULL CHECK (amount_cents <> 0),
  once_key text NOT NULL,            -- the same payment can never post twice
  approval_id text,
  note text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL,
  FOREIGN KEY (agency_id, trip_id) REFERENCES accounts,
  UNIQUE (agency_id, once_key),
  CHECK (kind <> 'payment' OR amount_cents < 0),
  CHECK (kind <> 'write_off' OR (amount_cents < 0 AND approval_id IS NOT NULL)),
  CHECK (kind <> 'refund' OR (amount_cents > 0 AND approval_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS ledger_trip ON ledger (agency_id, trip_id);

CREATE TABLE IF NOT EXISTS pauses (
  pause_id text PRIMARY KEY,
  agency_id text NOT NULL, trip_id text NOT NULL,
  reason text NOT NULL CHECK (reason IN
    ('payer_pending','insurance_added','dispute','help_request','bankruptcy','death','needs_review','bad_address','card_photo')),
  opened_on date NOT NULL, opened_by text NOT NULL, detail text NOT NULL DEFAULT '',
  closed_on date, closed_by text, outcome text,
  FOREIGN KEY (agency_id, trip_id) REFERENCES accounts,
  CHECK ((closed_on IS NULL) = (closed_by IS NULL))
);
-- Reasons added after the first version.
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'pauses'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) LIKE '%card_photo%') THEN
    ALTER TABLE pauses DROP CONSTRAINT IF EXISTS pauses_reason_check;
    ALTER TABLE pauses ADD CONSTRAINT pauses_reason_check CHECK (reason IN
      ('payer_pending','insurance_added','dispute','help_request','bankruptcy','death','needs_review','bad_address','card_photo'));
  END IF;
END $$;
CREATE INDEX IF NOT EXISTS pauses_trip ON pauses (agency_id, trip_id);
CREATE UNIQUE INDEX IF NOT EXISTS pauses_one_open ON pauses (agency_id, trip_id, reason) WHERE closed_on IS NULL;

CREATE TABLE IF NOT EXISTS requests (   -- insurance, help and disputes from patients
  request_id text PRIMARY KEY,
  agency_id text NOT NULL, trip_id text NOT NULL,
  kind text NOT NULL CHECK (kind IN ('insurance','help','dispute','card')),
  body jsonb NOT NULL,
  status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','awaiting_approval','done')),
  answer text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL, closed_at timestamptz, closed_by text,
  FOREIGN KEY (agency_id, trip_id) REFERENCES accounts
);
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'requests'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) LIKE '%card%') THEN
    ALTER TABLE requests DROP CONSTRAINT IF EXISTS requests_kind_check;
    ALTER TABLE requests ADD CONSTRAINT requests_kind_check CHECK (kind IN ('insurance','help','dispute','card'));
  END IF;
END $$;
-- Pictures from a patient's phone, drawn again by package photo.
CREATE TABLE IF NOT EXISTS photos (
  photo_id text PRIMARY KEY,
  agency_id text NOT NULL, trip_id text NOT NULL,
  request_id text NOT NULL REFERENCES requests,
  jpeg bytea NOT NULL CHECK (octet_length(jpeg) < 8000000),
  added_at timestamptz NOT NULL, added_by text NOT NULL,
  FOREIGN KEY (agency_id, trip_id) REFERENCES accounts
);
CREATE INDEX IF NOT EXISTS photos_trip ON photos (agency_id, trip_id);
CREATE UNIQUE INDEX IF NOT EXISTS requests_one_open ON requests (agency_id, trip_id, kind) WHERE status <> 'done';

CREATE TABLE IF NOT EXISTS plans (
  plan_id text PRIMARY KEY,
  agency_id text NOT NULL, trip_id text NOT NULL,
  total_cents bigint NOT NULL CHECK (total_cents > 0),
  months int NOT NULL,
  status text NOT NULL CHECK (status IN ('active','done','broken','replaced')),
  created_at timestamptz NOT NULL,
  FOREIGN KEY (agency_id, trip_id) REFERENCES accounts
);
CREATE UNIQUE INDEX IF NOT EXISTS plans_one_active ON plans (agency_id, trip_id) WHERE status = 'active';
CREATE TABLE IF NOT EXISTS installments (
  agency_id text NOT NULL,
  plan_id text NOT NULL REFERENCES plans,
  number int NOT NULL,
  due_on date NOT NULL,
  amount_cents bigint NOT NULL CHECK (amount_cents > 0),
  paid_cents bigint NOT NULL DEFAULT 0 CHECK (paid_cents BETWEEN 0 AND amount_cents),
  notice_sent boolean NOT NULL DEFAULT false,
  late_notice_sent boolean NOT NULL DEFAULT false,
  PRIMARY KEY (plan_id, number)
);

-- Write-offs, refunds and collections. A named person must decide, and not the
-- one who asked.
CREATE TABLE IF NOT EXISTS approvals (
  approval_id text PRIMARY KEY,
  agency_id text NOT NULL, trip_id text NOT NULL,
  kind text NOT NULL CHECK (kind IN ('write_off','refund','collections')),
  amount_cents bigint NOT NULL CHECK (amount_cents > 0),
  reason text NOT NULL,
  request_id text REFERENCES requests,
  closes_pause text,                 -- the pause that ends when this is approved
  asked_by text NOT NULL,            -- 'system' or a staff_id
  asked_at timestamptz NOT NULL,
  status text NOT NULL DEFAULT 'waiting' CHECK (status IN ('waiting','approved','declined','cancelled')),
  decided_by text REFERENCES staff, decided_at timestamptz, decided_note text NOT NULL DEFAULT '',
  FOREIGN KEY (agency_id, trip_id) REFERENCES accounts,
  CHECK (status NOT IN ('approved','declined') OR (decided_by IS NOT NULL AND decided_at IS NOT NULL)),
  CHECK (status <> 'approved' OR decided_by <> asked_by)
);
CREATE INDEX IF NOT EXISTS approvals_trip ON approvals (agency_id, trip_id);
CREATE UNIQUE INDEX IF NOT EXISTS approvals_one_waiting ON approvals (agency_id, trip_id, kind) WHERE status = 'waiting';

-- Letters, email and texts. Test mode only: nothing here leaves the machine.
CREATE TABLE IF NOT EXISTS messages (
  message_id text PRIMARY KEY,
  agency_id text NOT NULL, trip_id text NOT NULL,
  kind text NOT NULL CHECK (kind IN ('statement','reminder','plan_due','plan_late','answer','receipt')),
  channel text NOT NULL CHECK (channel IN ('mail','email','text')),
  language text NOT NULL, send_to text NOT NULL, subject text NOT NULL, body text NOT NULL,
  once_key text NOT NULL,            -- the same notice can never be made twice
  status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','test_sent','cancelled','merged')), -- merged: another one told the person
  created_on date NOT NULL, created_at timestamptz NOT NULL, sent_at timestamptz,
  FOREIGN KEY (agency_id, trip_id) REFERENCES accounts,
  UNIQUE (agency_id, once_key)
);
CREATE INDEX IF NOT EXISTS messages_trip ON messages (agency_id, trip_id);
CREATE INDEX IF NOT EXISTS messages_waiting ON messages (agency_id, trip_id) WHERE status = 'queued';
DROP INDEX IF EXISTS messages_queued; -- messages_waiting took its place

-- What we tell the rest of the system: refile this claim, payment posted, and so on.
CREATE TABLE IF NOT EXISTS outbox (
  seq bigint GENERATED ALWAYS AS IDENTITY,
  event_id text PRIMARY KEY,
  agency_id text NOT NULL, trip_id text NOT NULL,
  type text NOT NULL, body jsonb NOT NULL,
  created_at timestamptz NOT NULL, acked_at timestamptz
);
CREATE INDEX IF NOT EXISTS outbox_waiting ON outbox (agency_id, seq) WHERE acked_at IS NULL;

CREATE TABLE IF NOT EXISTS audit_log (
  audit_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  at timestamptz NOT NULL,
  agency_id text NOT NULL, trip_id text NOT NULL,
  who text NOT NULL, action text NOT NULL, detail jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS audit_trip ON audit_log (agency_id, trip_id);

-- One envelope for all the statements that go to one person on one day.
CREATE TABLE IF NOT EXISTS envelopes (
  envelope_id text PRIMARY KEY,
  agency_id text NOT NULL REFERENCES agencies,
  cover text NOT NULL,               -- its first page
  bills int NOT NULL CHECK (bills > 1),
  made_at timestamptz NOT NULL
);
ALTER TABLE messages ADD COLUMN IF NOT EXISTS envelope_id text REFERENCES envelopes;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'messages'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) LIKE '%merged%') THEN
    ALTER TABLE messages DROP CONSTRAINT IF EXISTS messages_status_check;
    ALTER TABLE messages ADD CONSTRAINT messages_status_check CHECK (status IN ('queued','test_sent','cancelled','merged'));
  END IF;
END $$;

-- Requests a person made once for several of their bills, and what staff asked for them.
ALTER TABLE requests ADD COLUMN IF NOT EXISTS group_id text NOT NULL DEFAULT '';
ALTER TABLE approvals ADD COLUMN IF NOT EXISTS group_id text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS requests_group ON requests (agency_id, group_id) WHERE group_id <> '';
CREATE INDEX IF NOT EXISTS approvals_group ON approvals (agency_id, group_id) WHERE group_id <> '';

-- Nobody edits the audit log or the ledger, not even the table owner.
CREATE OR REPLACE FUNCTION refuse_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% is append-only', TG_TABLE_NAME; END $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['audit_log','ledger'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS no_change ON %I', t);
    EXECUTE format('CREATE TRIGGER no_change BEFORE UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION refuse_change()', t);
    EXECUTE format('DROP TRIGGER IF EXISTS no_truncate ON %I', t);
    EXECUTE format('CREATE TRIGGER no_truncate BEFORE TRUNCATE ON %I FOR EACH STATEMENT EXECUTE FUNCTION refuse_change()', t);
  END LOOP;
END $$;

-- The last line of defense: while any pause is open, the database itself
-- refuses to make or send a bill, or to approve collections.
CREATE OR REPLACE FUNCTION refuse_while_paused() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_TABLE_NAME = 'messages' THEN
    IF NEW.kind IN ('answer','receipt') OR NEW.status = 'cancelled' THEN RETURN NEW; END IF;
  ELSIF TG_TABLE_NAME = 'approvals' THEN
    IF NEW.kind <> 'collections' OR NEW.status IN ('cancelled','declined') THEN RETURN NEW; END IF;
  END IF;
  IF EXISTS (SELECT 1 FROM patients.pauses p WHERE p.agency_id = NEW.agency_id
             AND p.trip_id = NEW.trip_id AND p.closed_on IS NULL) THEN
    RAISE EXCEPTION 'billing is paused for this trip';
  END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS paused ON messages;
CREATE TRIGGER paused BEFORE INSERT OR UPDATE ON messages FOR EACH ROW EXECUTE FUNCTION refuse_while_paused();
DROP TRIGGER IF EXISTS paused ON approvals;
CREATE TRIGGER paused BEFORE INSERT OR UPDATE ON approvals FOR EACH ROW EXECUTE FUNCTION refuse_while_paused();

-- Write-offs and refunds must match a real, approved request.
CREATE OR REPLACE FUNCTION needs_approval() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.kind IN ('write_off','refund') AND NOT EXISTS (
    SELECT 1 FROM patients.approvals a WHERE a.approval_id = NEW.approval_id AND a.agency_id = NEW.agency_id
      AND a.trip_id = NEW.trip_id AND a.kind = NEW.kind AND a.status = 'approved'
      AND a.amount_cents = abs(NEW.amount_cents)) THEN
    RAISE EXCEPTION '% needs an approved request', NEW.kind;
  END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS approved ON ledger;
CREATE TRIGGER approved BEFORE INSERT ON ledger FOR EACH ROW EXECUTE FUNCTION needs_approval();

-- Each agency sees only its own rows.
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['accounts','intake','ledger','pauses','requests','plans','installments',
                           'approvals','messages','outbox','audit_log','photos','envelopes'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('DROP POLICY IF EXISTS own_agency ON %I', t);
    EXECUTE format('CREATE POLICY own_agency ON %I USING (agency_id = current_setting(''app.agency_id'', true))
                    WITH CHECK (agency_id = current_setting(''app.agency_id'', true))', t);
  END LOOP;
END $$;

GRANT USAGE ON SCHEMA patients TO patients_app;
GRANT SELECT, INSERT, UPDATE ON ALL TABLES IN SCHEMA patients TO patients_app;
GRANT DELETE ON staff_sessions, patient_sessions, joins, staff_agencies, api_keys TO patients_app;
REVOKE UPDATE ON audit_log, ledger FROM patients_app;
GRANT USAGE ON ALL SEQUENCES IN SCHEMA patients TO patients_app;
