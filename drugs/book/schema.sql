CREATE SCHEMA IF NOT EXISTS drugs;
SET search_path TO drugs;

-- Every record as it came. This is the log itself: nothing in it is ever changed or deleted, and a mistake is taken out
-- by another record that says so and why.
CREATE TABLE IF NOT EXISTS events (
  seq         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id   text NOT NULL,
  message_id  text NOT NULL,
  type        text NOT NULL CHECK (type IN ('receive','move','count','give','waste','send','finding','void')),
  at          timestamptz NOT NULL,       -- when it happened
  received_at timestamptz NOT NULL,       -- when we heard of it
  person_id   text NOT NULL,
  witness     text NOT NULL DEFAULT '',
  place_id    text NOT NULL DEFAULT '',
  to_place_id text NOT NULL DEFAULT '',
  trip_id     text NOT NULL DEFAULT '',
  body        jsonb NOT NULL,
  sha256      text NOT NULL,
  UNIQUE (agency_id, message_id)
);
CREATE INDEX IF NOT EXISTS events_counts ON events (agency_id, place_id, at) WHERE type = 'count';
CREATE INDEX IF NOT EXISTS events_trip ON events (agency_id, trip_id) WHERE trip_id <> '';
CREATE INDEX IF NOT EXISTS events_at ON events (agency_id, at);

CREATE TABLE IF NOT EXISTS event_vials (
  agency_id text NOT NULL,
  vial_id   text NOT NULL,
  seq       bigint NOT NULL REFERENCES events,
  amount    bigint NOT NULL DEFAULT 0,    -- thousandths of the unit
  PRIMARY KEY (agency_id, vial_id, seq)
);
CREATE INDEX IF NOT EXISTS event_vials_seq ON event_vials (seq);

CREATE TABLE IF NOT EXISTS voided (seq bigint PRIMARY KEY REFERENCES events, by_seq bigint NOT NULL REFERENCES events);

-- What the log says about each container today. It can be thrown away and made again from the log.
CREATE TABLE IF NOT EXISTS vials (
  agency_id  text NOT NULL,
  vial_id    text NOT NULL,
  item_id    text NOT NULL DEFAULT '',
  lot        text NOT NULL DEFAULT '',
  expires_on date,
  places     text[] NOT NULL DEFAULT '{}', -- wherever it ever was
  status     text NOT NULL,
  place_id   text NOT NULL DEFAULT '',
  remaining  bigint NOT NULL DEFAULT 0,
  given      bigint NOT NULL DEFAULT 0,
  wasted     bigint NOT NULL DEFAULT 0,
  trip_id    text NOT NULL DEFAULT '',
  seen_at    timestamptz,
  seen_by    text NOT NULL DEFAULT '',
  missed_at  timestamptz,
  opened_at  timestamptz,
  ended_at   timestamptz,
  PRIMARY KEY (agency_id, vial_id)
);
CREATE INDEX IF NOT EXISTS vials_place ON vials (agency_id, place_id) WHERE status IN ('stock','open');
CREATE INDEX IF NOT EXISTS vials_places ON vials USING gin (places);

CREATE TABLE IF NOT EXISTS questions (
  question_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id   text NOT NULL,
  kind        text NOT NULL,
  subject     text NOT NULL,
  vial_id     text NOT NULL DEFAULT '',
  text        text NOT NULL,
  happened_at timestamptz,
  due_on      date,
  opened_at   timestamptz NOT NULL,
  closed_at   timestamptz,
  closed_by   text NOT NULL DEFAULT '',
  note        text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS questions_open ON questions (agency_id, kind, subject) WHERE closed_at IS NULL;
CREATE INDEX IF NOT EXISTS questions_vial ON questions (agency_id, vial_id) WHERE vial_id <> '';

-- What charts say about controlled drugs, to hold against the log.
CREATE TABLE IF NOT EXISTS charts (
  agency_id text NOT NULL,
  trip_id   text NOT NULL,
  last_seq  bigint NOT NULL,
  date      date NOT NULL,
  doses     jsonb NOT NULL,
  PRIMARY KEY (agency_id, trip_id)
);

CREATE TABLE IF NOT EXISTS inventories (
  inventory_id text PRIMARY KEY,
  agency_id    text NOT NULL,
  date         date NOT NULL,
  made_at      timestamptz NOT NULL,
  made_by      text NOT NULL,
  body         jsonb NOT NULL,
  UNIQUE (agency_id, date)
);

CREATE OR REPLACE FUNCTION never_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% rows are never changed or deleted', TG_TABLE_NAME; END $$;
CREATE OR REPLACE TRIGGER events_kept BEFORE UPDATE OR DELETE ON events FOR EACH ROW EXECUTE FUNCTION never_changed();
CREATE OR REPLACE TRIGGER event_vials_kept BEFORE UPDATE OR DELETE ON event_vials FOR EACH ROW EXECUTE FUNCTION never_changed();
CREATE OR REPLACE TRIGGER voided_kept BEFORE UPDATE OR DELETE ON voided FOR EACH ROW EXECUTE FUNCTION never_changed();
CREATE OR REPLACE TRIGGER inventories_kept BEFORE UPDATE OR DELETE ON inventories FOR EACH ROW EXECUTE FUNCTION never_changed();
