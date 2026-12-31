CREATE SCHEMA IF NOT EXISTS audits;
CREATE TABLE IF NOT EXISTS audits.review (
  agency_id text NOT NULL,
  case_id   text NOT NULL,
  body      jsonb NOT NULL,            -- the case without its claims and events
  closed    boolean NOT NULL DEFAULT false,
  made_by   text NOT NULL,
  made_at   timestamptz NOT NULL,
  PRIMARY KEY (agency_id, case_id)
);
CREATE INDEX IF NOT EXISTS review_open ON audits.review (agency_id) WHERE NOT closed;
CREATE TABLE IF NOT EXISTS audits.claim (
  agency_id text NOT NULL,
  case_id   text NOT NULL,
  n         integer NOT NULL,
  claim_id  text NOT NULL,
  body      jsonb NOT NULL,
  PRIMARY KEY (agency_id, case_id, claim_id),
  FOREIGN KEY (agency_id, case_id) REFERENCES audits.review
);
CREATE INDEX IF NOT EXISTS claim_by_id ON audits.claim (agency_id, claim_id);
CREATE TABLE IF NOT EXISTS audits.event (
  agency_id text NOT NULL,
  case_id   text NOT NULL,
  seq       integer NOT NULL,
  key       text,                      -- the sender's own name for it, so that sending twice adds it once
  body      jsonb NOT NULL,
  by        text NOT NULL,
  at        timestamptz NOT NULL,
  struck_by text,
  struck_at timestamptz,
  struck_why text,
  PRIMARY KEY (agency_id, case_id, seq),
  FOREIGN KEY (agency_id, case_id) REFERENCES audits.review
);
CREATE UNIQUE INDEX IF NOT EXISTS event_key ON audits.event (agency_id, case_id, key) WHERE key IS NOT NULL;
