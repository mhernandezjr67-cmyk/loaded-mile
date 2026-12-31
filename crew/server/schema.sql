CREATE SCHEMA IF NOT EXISTS crew;

CREATE TABLE IF NOT EXISTS crew.pins (
  staff_id text PRIMARY KEY, agency_id text NOT NULL, salt bytea NOT NULL, hash bytea NOT NULL);
CREATE TABLE IF NOT EXISTS crew.sessions (
  token_hash text PRIMARY KEY, agency_id text NOT NULL, staff_id text NOT NULL, phone_id text NOT NULL, expires_at timestamptz NOT NULL);

-- The last answer from dispatch, so phones keep working when dispatch or this server restarts.
CREATE TABLE IF NOT EXISTS crew.seen (
  agency_id text NOT NULL, what text NOT NULL, body jsonb NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (agency_id, what));

-- Everything a phone ever sent, exactly as sent. Rows are only added. Of a report only that there was one.
CREATE TABLE IF NOT EXISTS crew.actions (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL, action_id uuid NOT NULL UNIQUE, staff_id text NOT NULL, phone_id text NOT NULL, n bigint NOT NULL,
  kind text NOT NULL, at timestamptz NOT NULL, received_at timestamptz NOT NULL, body jsonb NOT NULL, state text NOT NULL, detail text NOT NULL);
CREATE OR REPLACE FUNCTION crew.keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'crew records cannot be changed or deleted'; END $$;
CREATE OR REPLACE TRIGGER actions_keep BEFORE UPDATE OR DELETE ON crew.actions FOR EACH ROW EXECUTE FUNCTION crew.keep();
CREATE OR REPLACE TRIGGER actions_keep_all BEFORE TRUNCATE ON crew.actions EXECUTE FUNCTION crew.keep();

-- One row for each step a crew took on a trip, whichever phone said it first.
CREATE TABLE IF NOT EXISTS crew.steps (
  agency_id text NOT NULL, trip_id text NOT NULL, shift_id text NOT NULL, step text NOT NULL, idx int NOT NULL,
  at timestamptz NOT NULL, staff_id text NOT NULL, action_id uuid NOT NULL, odometer_tenths bigint, odometer_note text NOT NULL DEFAULT '',
  state text NOT NULL CHECK (state IN ('taken','held','sent','refused')), detail text NOT NULL DEFAULT '',
  taken_at timestamptz NOT NULL, sent_at timestamptz,
  PRIMARY KEY (agency_id, trip_id, shift_id, step));
CREATE INDEX IF NOT EXISTS steps_open ON crew.steps (agency_id) WHERE state IN ('taken','held');

CREATE TABLE IF NOT EXISTS crew.vehicles (
  agency_id text NOT NULL, vehicle_id text NOT NULL, odometer_tenths bigint NOT NULL, at timestamptz NOT NULL, PRIMARY KEY (agency_id, vehicle_id));
CREATE TABLE IF NOT EXISTS crew.clock (
  agency_id text NOT NULL, shift_id text NOT NULL, staff_id text NOT NULL, in_at timestamptz NOT NULL, out_at timestamptz,
  CHECK (out_at >= in_at), PRIMARY KEY (shift_id, staff_id));
CREATE INDEX IF NOT EXISTS clock_who ON crew.clock (staff_id, in_at);
CREATE INDEX IF NOT EXISTS clock_on ON crew.clock (agency_id) WHERE out_at IS NULL;
CREATE TABLE IF NOT EXISTS crew.positions (
  agency_id text NOT NULL, shift_id text NOT NULL, staff_id text NOT NULL, at timestamptz NOT NULL, lat double precision NOT NULL, lon double precision NOT NULL, speed_mph double precision,
  PRIMARY KEY (shift_id, staff_id, at));
CREATE INDEX IF NOT EXISTS positions_when ON crew.positions (agency_id, at);
CREATE TABLE IF NOT EXISTS crew.legs (
  agency_id text NOT NULL, trip_id text NOT NULL, shift_id text NOT NULL, step text NOT NULL, at timestamptz NOT NULL, ratio double precision NOT NULL, PRIMARY KEY (trip_id, shift_id, step));
CREATE TABLE IF NOT EXISTS crew.checks (
  check_id uuid PRIMARY KEY, agency_id text NOT NULL, shift_id text NOT NULL, vehicle_id text NOT NULL, staff_id text NOT NULL, at timestamptz NOT NULL, body jsonb NOT NULL);
CREATE TABLE IF NOT EXISTS crew.photos (
  photo_id uuid PRIMARY KEY, agency_id text NOT NULL, staff_id text NOT NULL, received_at timestamptz NOT NULL, jpeg bytea NOT NULL);
CREATE TABLE IF NOT EXISTS crew.messages (
  message_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, staff_id text NOT NULL, from_desk text NOT NULL DEFAULT '',
  at timestamptz NOT NULL, text text NOT NULL, read_at timestamptz);
CREATE INDEX IF NOT EXISTS messages_who ON crew.messages (agency_id, staff_id, message_id);
CREATE TABLE IF NOT EXISTS crew.emergencies (
  emergency_id uuid PRIMARY KEY, agency_id text NOT NULL, staff_id text NOT NULL, shift_id text NOT NULL, trip_id text NOT NULL, at timestamptz NOT NULL, received_at timestamptz NOT NULL,
  lat double precision, lon double precision, acked_by text, acked_at timestamptz, ended_at timestamptz, told int NOT NULL DEFAULT 0);
-- An emergency trip given to a crew, and whether anyone on the crew answered.
CREATE TABLE IF NOT EXISTS crew.calls (
  agency_id text NOT NULL, trip_id text NOT NULL, shift_id text NOT NULL, first_at timestamptz NOT NULL, acked_by text, acked_at timestamptz, told_at timestamptz, PRIMARY KEY (trip_id, shift_id));
-- What waits for a dispatcher to decide.
CREATE TABLE IF NOT EXISTS crew.items (
  item_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, kind text NOT NULL, key text NOT NULL, urgent boolean NOT NULL DEFAULT false,
  staff_id text NOT NULL DEFAULT '', shift_id text NOT NULL DEFAULT '', vehicle_id text NOT NULL DEFAULT '', trip_id text NOT NULL DEFAULT '',
  message text NOT NULL, detail jsonb NOT NULL DEFAULT '{}', opened_at timestamptz NOT NULL,
  closed_at timestamptz, closed_by text, decision text, note text, UNIQUE (agency_id, kind, key));
-- Texts and push messages that would have gone out. Nothing here is ever sent.
CREATE TABLE IF NOT EXISTS crew.outbox (
  outbox_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, to_staff text NOT NULL, at timestamptz NOT NULL, text text NOT NULL);
-- Who was shown a patient's details, and when the shared sign-in part was told.
CREATE TABLE IF NOT EXISTS crew.looks (
  agency_id text NOT NULL, staff_id text NOT NULL, trip_id text NOT NULL, day date NOT NULL, at timestamptz NOT NULL, told_at timestamptz, PRIMARY KEY (agency_id, staff_id, trip_id, day));
CREATE INDEX IF NOT EXISTS looks_new ON crew.looks (at) WHERE told_at IS NULL;
-- Pages of the protocols that somebody read, until the protocols part has them.
CREATE TABLE IF NOT EXISTS crew.reads (
  action_id uuid PRIMARY KEY, agency_id text NOT NULL, staff_id text NOT NULL, version_id text NOT NULL, answers jsonb NOT NULL, at timestamptz NOT NULL,
  state text NOT NULL DEFAULT 'taken' CHECK (state IN ('taken','sent','refused')), detail text NOT NULL DEFAULT '', UNIQUE (staff_id, version_id));
-- Reports of injuries and incidents, until the part that looks into them has them. Then the words go.
CREATE TABLE IF NOT EXISTS crew.reports (
  action_id uuid PRIMARY KEY, agency_id text NOT NULL, staff_id text NOT NULL, part text NOT NULL, at timestamptz NOT NULL, body jsonb NOT NULL,
  state text NOT NULL DEFAULT 'taken' CHECK (state IN ('taken','sent','refused')), detail text NOT NULL DEFAULT '');
