CREATE SCHEMA IF NOT EXISTS gateway;
SET search_path TO gateway;

-- Every question to a payer and its answer, word for word. A row is written before the question leaves.
CREATE TABLE IF NOT EXISTS checks (
  check_id     text PRIMARY KEY,          -- also the trace number the payer sends back
  agency_id    text NOT NULL,
  trip_id      text NOT NULL,
  payer_id     text NOT NULL,             -- Office Ally's number
  service_date date NOT NULL,
  asked_at     timestamptz NOT NULL,
  question     text NOT NULL,
  answered_at  timestamptz,
  answer       text,
  outcome      text NOT NULL DEFAULT 'asked' CHECK (outcome IN ('asked','covered','not_covered','plan_instead','refused','no_answer','unreadable'))
);
CREATE INDEX IF NOT EXISTS checks_trip ON checks (agency_id, trip_id, asked_at);
CREATE SEQUENCE IF NOT EXISTS control_numbers MAXVALUE 999999999 CYCLE;

-- What a person decided about a patient's coverage. It counts until someone decides again.
CREATE TABLE IF NOT EXISTS decisions (
  agency_id  text NOT NULL,
  trip_id    text NOT NULL,
  covers     jsonb NOT NULL,
  note       text NOT NULL,
  decided_by text NOT NULL CHECK (trim(decided_by) <> ''),
  decided_at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, trip_id)
);

CREATE TABLE IF NOT EXISTS approvals (
  agency_id    text NOT NULL,
  trip_id      text NOT NULL,
  payer_id     text NOT NULL,
  number       text NOT NULL CHECK (trim(number) <> ''),
  decision     text NOT NULL,
  valid_from   date NOT NULL,
  valid_to     date NOT NULL CHECK (valid_to >= valid_from),
  requested_by text NOT NULL DEFAULT '',
  recorded_by  text NOT NULL CHECK (trim(recorded_by) <> ''),
  PRIMARY KEY (agency_id, trip_id, payer_id)
);

-- Patients with no coverage found. They are looked up again until something turns up or time runs out.
CREATE TABLE IF NOT EXISTS watch (
  agency_id text NOT NULL,
  trip_id   text NOT NULL,
  question  jsonb NOT NULL,
  first_day date NOT NULL,
  tries     int NOT NULL DEFAULT 0,
  next_at   timestamptz,                  -- null when finished
  result    text NOT NULL DEFAULT 'watching' CHECK (result IN ('watching','found','gave_up','not_needed')),
  PRIMARY KEY (agency_id, trip_id)
);
CREATE INDEX IF NOT EXISTS watch_due ON watch (next_at) WHERE next_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS coverage_news (
  seq       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL,
  trip_id   text NOT NULL,
  found_at  timestamptz NOT NULL,
  coverage  jsonb NOT NULL
);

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
  status      text NOT NULL CHECK (status IN ('waiting','sent','delivered','needs_person','closed')),
  channel     text NOT NULL DEFAULT '' CHECK (channel IN ('','fax','mail')),
  sent_to     text NOT NULL DEFAULT '',
  document    bytea,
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
  kind        text NOT NULL CHECK (kind IN ('coverage','setup','bank','letter')),
  subject     text NOT NULL,
  trip_id     text NOT NULL DEFAULT '',
  text        text NOT NULL,
  opened_at   timestamptz NOT NULL,
  closed_at   timestamptz,
  closed_by   text NOT NULL DEFAULT '',
  note        text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS one_open_question ON questions (agency_id, kind, subject) WHERE closed_at IS NULL;
