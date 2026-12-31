CREATE SCHEMA IF NOT EXISTS members;
CREATE TABLE IF NOT EXISTS members.program (
  agency_id text PRIMARY KEY,
  version   integer NOT NULL,
  body      jsonb NOT NULL
);
CREATE TABLE IF NOT EXISTS members.membership (
  agency_id     text NOT NULL REFERENCES members.program,
  membership_id text NOT NULL,
  period_id     text NOT NULL,
  cover_to      text NOT NULL,
  body          jsonb NOT NULL,
  made_by       text NOT NULL,
  made_at       timestamptz NOT NULL,
  PRIMARY KEY (agency_id, membership_id)
);
CREATE INDEX IF NOT EXISTS membership_period ON members.membership (agency_id, period_id);
CREATE TABLE IF NOT EXISTS members.person (
  agency_id     text NOT NULL,
  membership_id text NOT NULL,
  person_id     text NOT NULL,
  name_key      text NOT NULL,   -- the name as it is compared, without the birth date
  PRIMARY KEY (agency_id, membership_id, person_id),
  FOREIGN KEY (agency_id, membership_id) REFERENCES members.membership
);
CREATE INDEX IF NOT EXISTS person_name ON members.person (agency_id, name_key text_pattern_ops);
-- Money for memberships. Lines are only added; below zero is money given back.
CREATE TABLE IF NOT EXISTS members.payment (
  agency_id     text NOT NULL,
  payment_id    text NOT NULL,
  membership_id text NOT NULL,
  paid_on       text NOT NULL,
  cents         bigint NOT NULL,
  how           text NOT NULL,
  by            text NOT NULL,
  at            timestamptz NOT NULL,
  PRIMARY KEY (agency_id, payment_id),
  FOREIGN KEY (agency_id, membership_id) REFERENCES members.membership
);
CREATE INDEX IF NOT EXISTS payment_membership ON members.payment (agency_id, membership_id);
-- What was answered for each trip. A trip asked about again with other facts gets a new version.
CREATE TABLE IF NOT EXISTS members.answer (
  agency_id text NOT NULL,
  trip_id   text NOT NULL,
  version   integer NOT NULL,
  person_id text NOT NULL,
  period_id text NOT NULL,
  trip_date text NOT NULL,
  outcome   text NOT NULL,
  waive     bigint NOT NULL,
  medicare  boolean NOT NULL,
  insured   boolean NOT NULL,
  trip      jsonb NOT NULL,
  answer    jsonb NOT NULL,
  by        text NOT NULL,
  at        timestamptz NOT NULL,
  newest    boolean NOT NULL DEFAULT true,
  PRIMARY KEY (agency_id, trip_id, version)
);
CREATE INDEX IF NOT EXISTS answer_period ON members.answer (agency_id, period_id) WHERE newest AND outcome = 'waive';
CREATE INDEX IF NOT EXISTS answer_person ON members.answer (agency_id, person_id) WHERE newest AND outcome = 'waive';
CREATE TABLE IF NOT EXISTS members.log (
  line      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL,
  about     text NOT NULL,
  what      text NOT NULL,
  detail    jsonb NOT NULL,
  by        text NOT NULL,
  at        timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS log_about ON members.log (agency_id, about, line);
