CREATE SCHEMA IF NOT EXISTS links;
-- Every trip as it was when it was last carried.
CREATE TABLE IF NOT EXISTS links.seen (
  agency_id text NOT NULL,
  trip_id   text NOT NULL,
  person    text NOT NULL,
  print     text NOT NULL,
  PRIMARY KEY (agency_id, trip_id)
);
CREATE INDEX IF NOT EXISTS seen_person ON links.seen (agency_id, person);
-- What waits to be sent, and what was sent last. hash is that of the last message the part took.
CREATE TABLE IF NOT EXISTS links.sent (
  agency_id text NOT NULL,
  part      text NOT NULL,
  about     text NOT NULL,
  hash      text NOT NULL,
  at        timestamptz NOT NULL,
  PRIMARY KEY (agency_id, part, about)
);
-- A message a part refused. It is tried again when the trip changes, or once a day.
CREATE TABLE IF NOT EXISTS links.refused (
  agency_id text NOT NULL,
  part      text NOT NULL,
  about     text NOT NULL,
  why       text NOT NULL,
  hash      text NOT NULL,
  at        timestamptz NOT NULL,
  PRIMARY KEY (agency_id, part, about)
);
-- How far the news of a part was read.
CREATE TABLE IF NOT EXISTS links.cursor (
  agency_id text NOT NULL,
  part      text NOT NULL,
  seq       bigint NOT NULL,
  PRIMARY KEY (agency_id, part)
);
-- The newest thing a part said about a trip.
CREATE TABLE IF NOT EXISTS links.said (
  agency_id text NOT NULL,
  part      text NOT NULL,
  trip_id   text NOT NULL,
  body      jsonb NOT NULL,
  at        timestamptz NOT NULL,
  PRIMARY KEY (agency_id, part, trip_id)
);
-- People with a death or a bankruptcy in estates: what they owe is carried there. told_by is
-- the trip over which a hospital told of the death.
CREATE TABLE IF NOT EXISTS links.matter (
  agency_id text NOT NULL,
  person    text NOT NULL,
  told_by   text NOT NULL DEFAULT '',
  PRIMARY KEY (agency_id, person)
);
-- Where two parts do not agree, and only a person can put it right.
CREATE TABLE IF NOT EXISTS links.found (
  agency_id text NOT NULL,
  trip_id   text NOT NULL,
  kind      text NOT NULL,
  body      jsonb NOT NULL,
  opened_at timestamptz NOT NULL,
  closed_at timestamptz,
  aside_by  text,
  aside_why text,
  aside_at  timestamptz,
  PRIMARY KEY (agency_id, trip_id, kind)
);
CREATE INDEX IF NOT EXISTS found_open ON links.found (agency_id) WHERE closed_at IS NULL;
