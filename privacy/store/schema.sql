-- Everything lives in a schema of its own. Running this again changes nothing.
CREATE SCHEMA IF NOT EXISTS privacy;
CREATE TABLE IF NOT EXISTS privacy.agencies (
  agency_id text PRIMARY KEY,
  doc jsonb NOT NULL
);
CREATE TABLE IF NOT EXISTS privacy.trips (
  agency_id text NOT NULL REFERENCES privacy.agencies,
  trip_id text NOT NULL,
  dob text NOT NULL,
  service_date text NOT NULL,
  gone boolean NOT NULL DEFAULT false,   -- its papers were destroyed
  doc jsonb NOT NULL,
  PRIMARY KEY (agency_id, trip_id)
);
CREATE INDEX IF NOT EXISTS trips_dob ON privacy.trips (agency_id, dob);
CREATE INDEX IF NOT EXISTS trips_day ON privacy.trips (agency_id, service_date) WHERE NOT gone;
CREATE TABLE IF NOT EXISTS privacy.requests (
  agency_id text NOT NULL REFERENCES privacy.agencies,
  request_id text NOT NULL,
  dob text NOT NULL,
  doc jsonb NOT NULL,                    -- as it came. It never changes
  PRIMARY KEY (agency_id, request_id)
);
CREATE INDEX IF NOT EXISTS requests_dob ON privacy.requests (agency_id, dob);
CREATE TABLE IF NOT EXISTS privacy.request_events (
  agency_id text NOT NULL,
  request_id text NOT NULL,
  seq int NOT NULL,
  at timestamptz NOT NULL,
  doc jsonb NOT NULL,
  PRIMARY KEY (agency_id, request_id, seq),
  FOREIGN KEY (agency_id, request_id) REFERENCES privacy.requests
);
CREATE TABLE IF NOT EXISTS privacy.lists_given (   -- the very list a patient got (45 CFR 164.528(d))
  agency_id text NOT NULL,
  request_id text NOT NULL,
  given_on text NOT NULL,
  dob text NOT NULL,
  doc jsonb NOT NULL,
  PRIMARY KEY (agency_id, request_id),
  FOREIGN KEY (agency_id, request_id) REFERENCES privacy.requests
);
CREATE TABLE IF NOT EXISTS privacy.sent (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL REFERENCES privacy.agencies,
  source text NOT NULL,
  source_id text NOT NULL,
  trip_id text NOT NULL,
  dob text NOT NULL,                     -- empty until the trip is known
  day text NOT NULL,
  at timestamptz NOT NULL,
  doc jsonb NOT NULL,
  UNIQUE (agency_id, source, source_id)
);
CREATE INDEX IF NOT EXISTS sent_dob ON privacy.sent (agency_id, dob);
CREATE INDEX IF NOT EXISTS sent_trip ON privacy.sent (agency_id, trip_id);
CREATE TABLE IF NOT EXISTS privacy.sent_struck (   -- a line typed in wrongly. It stays readable
  seq bigint PRIMARY KEY REFERENCES privacy.sent,
  by text NOT NULL,
  why text NOT NULL,
  at timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS privacy.pauses (
  agency_id text NOT NULL REFERENCES privacy.agencies,
  pause_id text NOT NULL,
  dob text NOT NULL,
  doc jsonb NOT NULL,
  PRIMARY KEY (agency_id, pause_id)
);
CREATE TABLE IF NOT EXISTS privacy.holds (
  agency_id text NOT NULL REFERENCES privacy.agencies,
  hold_id text NOT NULL,
  doc jsonb NOT NULL,
  PRIMARY KEY (agency_id, hold_id)
);
CREATE TABLE IF NOT EXISTS privacy.batches (
  agency_id text NOT NULL REFERENCES privacy.agencies,
  batch_id text NOT NULL,
  doc jsonb NOT NULL,
  PRIMARY KEY (agency_id, batch_id)
);
CREATE TABLE IF NOT EXISTS privacy.breaches (
  breach_id text PRIMARY KEY,
  doc jsonb NOT NULL                     -- without its events
);
CREATE TABLE IF NOT EXISTS privacy.breach_events (
  breach_id text NOT NULL REFERENCES privacy.breaches,
  seq int NOT NULL,
  at timestamptz NOT NULL,
  doc jsonb NOT NULL,
  PRIMARY KEY (breach_id, seq)
);
CREATE TABLE IF NOT EXISTS privacy.pulled (        -- how far each other part was read
  agency_id text NOT NULL,
  source text NOT NULL,
  after bigint NOT NULL,
  PRIMARY KEY (agency_id, source)
);
CREATE TABLE IF NOT EXISTS privacy.did (           -- who changed what else, such as settings and holds
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id text NOT NULL,
  at timestamptz NOT NULL,
  by text NOT NULL,
  what text NOT NULL,
  doc jsonb NOT NULL
);
CREATE OR REPLACE FUNCTION privacy.refuse() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% is only added to', TG_TABLE_NAME; END $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['requests','request_events','lists_given','sent_struck','breach_events','did'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS keep ON privacy.%I', t);
    EXECUTE format('CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON privacy.%I FOR EACH ROW EXECUTE FUNCTION privacy.refuse()', t);
  END LOOP;
END $$;
-- A line of what was sent learns whose it was when its trip becomes known. Nothing else in it changes.
CREATE OR REPLACE FUNCTION privacy.sent_keeps() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'UPDATE' AND OLD.dob = '' AND (NEW.seq, NEW.agency_id, NEW.source, NEW.source_id, NEW.trip_id, NEW.day, NEW.at) = (OLD.seq, OLD.agency_id, OLD.source, OLD.source_id, OLD.trip_id, OLD.day, OLD.at)
     AND NEW.doc - 'patient' = OLD.doc - 'patient' THEN RETURN NEW; END IF;
  RAISE EXCEPTION 'sent is only added to';
END $$;
DROP TRIGGER IF EXISTS keep ON privacy.sent;
CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON privacy.sent FOR EACH ROW EXECUTE FUNCTION privacy.sent_keeps();
