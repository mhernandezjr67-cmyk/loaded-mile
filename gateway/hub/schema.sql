CREATE SCHEMA IF NOT EXISTS gateway;
SET search_path TO gateway;

CREATE TABLE IF NOT EXISTS bank_files (
  file_id   text PRIMARY KEY,             -- the SHA-256 of its bytes
  name      text NOT NULL,
  read_at   timestamptz NOT NULL,
  status    text NOT NULL CHECK (status IN ('read','refused')),
  why       text NOT NULL DEFAULT '',
  lines     int NOT NULL DEFAULT 0,
  new_lines int NOT NULL DEFAULT 0
);

-- Every movement on every account we were shown. Nothing is thrown away, also not what is no deposit.
CREATE TABLE IF NOT EXISTS bank_lines (
  line_id   text PRIMARY KEY,
  agency_id text NOT NULL,
  file_id   text NOT NULL REFERENCES bank_files,
  account   text NOT NULL,                -- last four digits
  date      date NOT NULL,
  cents     bigint NOT NULL,
  type      text NOT NULL,
  trace     text NOT NULL,
  words     text NOT NULL,
  use       text NOT NULL CHECK (use IN ('deposit','takes_back','not_from_payer','money_out','question','replaced')),
  deposit_id text                         -- the deposit it made or changed
);
CREATE INDEX IF NOT EXISTS bank_lines_trace ON bank_lines (agency_id, trace) WHERE use = 'deposit';

-- What the billing program reads, in order. A second row for one deposit_id replaces the first.
CREATE TABLE IF NOT EXISTS deposits (
  seq          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  deposit_id   text NOT NULL,
  agency_id    text NOT NULL,
  date         date NOT NULL,
  amount_cents bigint NOT NULL CHECK (amount_cents >= 0),
  trace        text NOT NULL,
  made_by      text NOT NULL UNIQUE       -- the bank line behind it, so no line can count twice
);
CREATE INDEX IF NOT EXISTS deposits_agency ON deposits (agency_id, seq);

CREATE TABLE IF NOT EXISTS letters (
  letter_id   text PRIMARY KEY,
  agency_id   text NOT NULL,
  kind        text NOT NULL,
  body        jsonb NOT NULL,
  received_at timestamptz NOT NULL,
  since       timestamptz NOT NULL,       -- when it set out on this channel, to notice one that hangs
  status      text NOT NULL CHECK (status IN ('waiting','sent','delivered','needs_person','closed')),
  channel     text NOT NULL DEFAULT '' CHECK (channel IN ('','fax','mail')),
  sent_to     text NOT NULL DEFAULT '',
  document    bytea,
  enclosure   bytea,                      -- the papers that go with it, bound by the packets part. NULL: not asked yet
  enclosed    text[] NOT NULL DEFAULT '{}',
  sha256      text NOT NULL DEFAULT '',
  pages       int NOT NULL DEFAULT 0,
  tries       int NOT NULL DEFAULT 0,     -- on this channel
  round       int NOT NULL DEFAULT 1,     -- goes up when a person sends it again
  carrier_ref text NOT NULL DEFAULT '',
  next_at     timestamptz,
  delivered_at timestamptz,
  why         text NOT NULL DEFAULT '',
  CHECK (status <> 'delivered' OR (delivered_at IS NOT NULL AND sha256 <> '' AND carrier_ref <> ''))
);
ALTER TABLE letters ADD COLUMN IF NOT EXISTS enclosure bytea, ADD COLUMN IF NOT EXISTS enclosed text[] NOT NULL DEFAULT '{}'; -- for a database from before
CREATE INDEX IF NOT EXISTS letters_due ON letters (next_at) WHERE next_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS letter_history (
  entry_id  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  letter_id text NOT NULL REFERENCES letters,
  at        timestamptz NOT NULL,
  by        text NOT NULL,
  what      text NOT NULL
);

-- What waits for a person. One open question for each subject.
CREATE TABLE IF NOT EXISTS questions (
  question_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id   text NOT NULL,              -- '' when it belongs to the billing company itself
  kind        text NOT NULL CHECK (kind IN ('bank','letter')),
  subject     text NOT NULL,
  text        text NOT NULL,
  opened_at   timestamptz NOT NULL,
  closed_at   timestamptz,
  closed_by   text NOT NULL DEFAULT '',
  note        text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS one_open_question ON questions (agency_id, kind, subject) WHERE closed_at IS NULL;
