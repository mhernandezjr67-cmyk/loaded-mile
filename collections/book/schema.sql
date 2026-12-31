CREATE SCHEMA IF NOT EXISTS collections;
SET search_path TO collections;

-- One debt, once with a collection agency. A trip that comes back and goes again gets a new round and a new number.
CREATE TABLE IF NOT EXISTS accounts (
  account_ref  text PRIMARY KEY,          -- the number the collection agency sees. It says nothing about the trip
  agency_id    text NOT NULL,
  trip_id      text NOT NULL,
  round        int NOT NULL,
  claim_id     text NOT NULL,
  collector_id text NOT NULL DEFAULT '',
  status       text NOT NULL CHECK (status IN ('held','ready','placed','stopping','closed')),
  outcome      text NOT NULL DEFAULT '' CHECK (outcome IN ('','paid','recalled','returned','refused','withdrawn')),
  request      jsonb NOT NULL,
  reasons      jsonb NOT NULL DEFAULT '[]',
  allowed_by   text NOT NULL DEFAULT '',  -- who said yes to the reasons a person may allow
  allowed      jsonb NOT NULL DEFAULT '[]',
  received_at  timestamptz NOT NULL,
  placed_on    date,                      -- the day it went into a file
  accepted_on  date,                      -- the day they said they have it
  stopped_on   date,                      -- the day we asked for it back
  stop_reason  text NOT NULL DEFAULT '',
  closed_on    date,
  disputed_on  date,                      -- open while a person has not answered
  dispute      text NOT NULL DEFAULT '',
  UNIQUE (agency_id, trip_id, round),
  CHECK ((status = 'closed') = (closed_on IS NOT NULL)),
  CHECK (status NOT IN ('placed','stopping') OR (placed_on IS NOT NULL AND collector_id <> ''))
);
CREATE UNIQUE INDEX IF NOT EXISTS accounts_open ON accounts (agency_id, trip_id) WHERE status <> 'closed';
CREATE INDEX IF NOT EXISTS accounts_status ON accounts (agency_id, status);
CREATE INDEX IF NOT EXISTS accounts_newest ON accounts (agency_id, received_at DESC, account_ref);

-- Every message, so that one sent twice counts once.
CREATE TABLE IF NOT EXISTS messages (
  agency_id  text NOT NULL,
  message_id text NOT NULL,
  sha256     text NOT NULL,
  answer     jsonb NOT NULL,
  PRIMARY KEY (agency_id, message_id)
);

-- Money. What is still with the collection agency is the sum of an account's rows. Rows are never changed.
CREATE TABLE IF NOT EXISTS entries (
  entry_id    bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  account_ref text NOT NULL REFERENCES accounts,
  date        date NOT NULL,
  kind        text NOT NULL CHECK (kind IN ('placed','adjusted','paid_direct','collected','taken_back')),
  cents       bigint NOT NULL CHECK (cents <> 0),
  once_key    text NOT NULL UNIQUE,
  made_at     timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS entries_account ON entries (account_ref);

-- What the collection agency says it collected, with its part.
CREATE TABLE IF NOT EXISTS payments (
  agency_id    text NOT NULL,
  collector_id text NOT NULL,
  payment_ref  text NOT NULL,             -- their number for the payment
  kind         text NOT NULL CHECK (kind IN ('PAYMENT','REVERSAL')),
  account_ref  text NOT NULL,
  date         date NOT NULL,
  cents        bigint NOT NULL,
  fee_cents    bigint NOT NULL,           -- what they kept
  right_fee    bigint NOT NULL,           -- what the contract says
  file_id      text NOT NULL,
  known        boolean NOT NULL,          -- false: no such account of ours, so nobody's debt went down
  PRIMARY KEY (agency_id, collector_id, payment_ref, kind)
);
CREATE INDEX IF NOT EXISTS payments_account ON payments (account_ref);

-- A payment that came undone before we heard of it, because the files came in the wrong order.
CREATE TABLE IF NOT EXISTS early (
  agency_id    text NOT NULL,
  collector_id text NOT NULL,
  payment_ref  text NOT NULL,
  line         jsonb NOT NULL,
  file_id      text NOT NULL,
  PRIMARY KEY (agency_id, collector_id, payment_ref)
);

-- Lines on their way to a collection agency. file_no is empty until a file takes them.
CREATE TABLE IF NOT EXISTS outbox (
  line_id      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id    text NOT NULL,
  collector_id text NOT NULL,
  account_ref  text NOT NULL REFERENCES accounts,
  type         text NOT NULL,
  body         jsonb NOT NULL,
  file_no      bigint
);
CREATE INDEX IF NOT EXISTS outbox_new ON outbox (agency_id, collector_id, line_id) WHERE file_no IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS outbox_place ON outbox (account_ref) WHERE type = 'PLACE';
CREATE UNIQUE INDEX IF NOT EXISTS outbox_recall ON outbox (account_ref) WHERE type = 'RECALL';

CREATE TABLE IF NOT EXISTS files_out (
  agency_id    text NOT NULL,
  collector_id text NOT NULL,
  file_no      bigint NOT NULL,
  date         date NOT NULL,
  lines        int NOT NULL,
  body         bytea NOT NULL,
  put_at       timestamptz,               -- when it lay in the folder for them
  PRIMARY KEY (agency_id, collector_id, file_no)
);

CREATE TABLE IF NOT EXISTS files_in (
  file_id      text PRIMARY KEY,          -- agency, collection agency and the SHA-256 of its bytes
  agency_id    text NOT NULL,
  collector_id text NOT NULL,
  file_no      bigint,
  name         text NOT NULL,
  read_at      timestamptz NOT NULL,
  status       text NOT NULL CHECK (status IN ('read','refused')),
  why          text NOT NULL DEFAULT '',
  lines        int NOT NULL DEFAULT 0,
  date         date,
  gross_cents  bigint NOT NULL DEFAULT 0,
  fee_cents    bigint NOT NULL DEFAULT 0,
  net_cents    bigint NOT NULL DEFAULT 0, -- what they say they sent to the bank
  carry_cents  bigint NOT NULL DEFAULT 0, -- below zero: what they may still keep, because payments came undone
  trace        text NOT NULL DEFAULT '',
  deposit_id   text UNIQUE,               -- the bank line that brought it
  banked_on    date
);
CREATE UNIQUE INDEX IF NOT EXISTS files_in_no ON files_in (agency_id, collector_id, file_no) WHERE status = 'read';

CREATE TABLE IF NOT EXISTS deposits (     -- what the bank says, as the gateway part hands it over
  agency_id  text NOT NULL,
  deposit_id text NOT NULL,
  seq        bigint NOT NULL,
  date       date NOT NULL,
  cents      bigint NOT NULL,
  trace      text NOT NULL,
  PRIMARY KEY (agency_id, deposit_id)
);

-- News for the billing side, oldest first, until it says it has it.
CREATE TABLE IF NOT EXISTS events (
  event_id  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL,
  type      text NOT NULL,
  trip_id   text NOT NULL,
  body      jsonb NOT NULL,
  acked_at  timestamptz
);
CREATE INDEX IF NOT EXISTS events_new ON events (agency_id, event_id) WHERE acked_at IS NULL;

CREATE TABLE IF NOT EXISTS questions (
  question_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id   text NOT NULL,
  kind        text NOT NULL,
  subject     text NOT NULL,
  text        text NOT NULL,
  due_on      date,
  opened_at   timestamptz NOT NULL,
  closed_at   timestamptz,
  closed_by   text NOT NULL DEFAULT '',
  note        text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS questions_open ON questions (agency_id, kind, subject) WHERE closed_at IS NULL;

-- Who did what, and when.
CREATE TABLE IF NOT EXISTS steps (
  step_id     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  account_ref text NOT NULL REFERENCES accounts,
  at          timestamptz NOT NULL,
  by          text NOT NULL,
  what        text NOT NULL,
  words       text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS steps_account ON steps (account_ref, step_id);

CREATE OR REPLACE FUNCTION never_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% rows are never changed or deleted', TG_TABLE_NAME; END $$;
CREATE OR REPLACE TRIGGER entries_kept BEFORE UPDATE OR DELETE ON entries FOR EACH ROW EXECUTE FUNCTION never_changed();
CREATE OR REPLACE TRIGGER payments_kept BEFORE UPDATE OR DELETE ON payments FOR EACH ROW EXECUTE FUNCTION never_changed();
CREATE OR REPLACE TRIGGER steps_kept BEFORE UPDATE OR DELETE ON steps FOR EACH ROW EXECUTE FUNCTION never_changed();
CREATE OR REPLACE TRIGGER files_out_kept BEFORE DELETE ON files_out FOR EACH ROW EXECUTE FUNCTION never_changed();

-- The last guard: no line that asks to collect may be made for a debt that was stopped, closed or never cleared.
CREATE OR REPLACE FUNCTION may_go() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE s text;
BEGIN
  SELECT status INTO s FROM collections.accounts WHERE account_ref = NEW.account_ref;
  IF NEW.type = 'PLACE' AND s <> 'placed' THEN RAISE EXCEPTION 'account % is % and may not be placed', NEW.account_ref, s; END IF;
  RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER outbox_may_go BEFORE INSERT ON outbox FOR EACH ROW EXECUTE FUNCTION may_go();
