CREATE SCHEMA IF NOT EXISTS hours;

CREATE TABLE IF NOT EXISTS hours.agencies (
  agency_id text PRIMARY KEY, name text NOT NULL, timezone text NOT NULL DEFAULT '', settings jsonb NOT NULL, version int NOT NULL DEFAULT 0, dispatch_at timestamptz, crew_at timestamptz, trouble text NOT NULL DEFAULT '');

CREATE TABLE IF NOT EXISTS hours.people (
  agency_id text NOT NULL REFERENCES hours.agencies, staff_id text NOT NULL, name text NOT NULL, in_dispatch boolean NOT NULL DEFAULT false, active boolean NOT NULL DEFAULT true,
  exempt boolean NOT NULL DEFAULT false,        -- no overtime, because of the job they do; a person decides that
  agreed_on date, agreed_until date,            -- the agreement to leave sleep out of 24-hour duties
  kind text NOT NULL DEFAULT '', payroll_id text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '', PRIMARY KEY (agency_id, staff_id));

-- What an hour is worth, from a day on. A new rate is a new row.
CREATE TABLE IF NOT EXISTS hours.rates (
  agency_id text NOT NULL, staff_id text NOT NULL, kind text NOT NULL, from_date date NOT NULL, cents bigint NOT NULL CHECK (cents>0), by_whom text NOT NULL, at timestamptz NOT NULL,
  PRIMARY KEY (agency_id, staff_id, kind, from_date), FOREIGN KEY (agency_id, staff_id) REFERENCES hours.people);

-- Who was planned to work when, from dispatch.
CREATE TABLE IF NOT EXISTS hours.shifts (
  agency_id text NOT NULL, shift_id text NOT NULL, staff_id text NOT NULL, start_at timestamptz NOT NULL, end_at timestamptz NOT NULL, vehicle text NOT NULL DEFAULT '',
  not_worked boolean NOT NULL DEFAULT false,     -- a person said that they did not come
  PRIMARY KEY (agency_id, shift_id, staff_id));
CREATE INDEX IF NOT EXISTS shifts_when ON hours.shifts (agency_id, start_at);

-- Who came to which class, from the training part. Class time is work, unless a person says
-- why it was not.
CREATE TABLE IF NOT EXISTS hours.classes (
  agency_id text NOT NULL, class_id text NOT NULL, staff_id text NOT NULL, title text NOT NULL, from_at timestamptz NOT NULL, to_at timestamptz NOT NULL, not_work text NOT NULL DEFAULT '', PRIMARY KEY (agency_id, class_id, staff_id));

-- One time on duty. phone_from and phone_to are what the crew pressed, whatever a person
-- changed since.
CREATE TABLE IF NOT EXISTS hours.duties (
  duty_id text PRIMARY KEY, agency_id text NOT NULL, staff_id text NOT NULL, shift_id text NOT NULL DEFAULT '', kind text NOT NULL DEFAULT '', from_at timestamptz NOT NULL, to_at timestamptz,
  phone_from timestamptz, phone_to timestamptz, fixed boolean NOT NULL DEFAULT false, removed boolean NOT NULL DEFAULT false, long boolean NOT NULL DEFAULT false, off jsonb NOT NULL DEFAULT '[]', okayed text[] NOT NULL DEFAULT '{}',
  phone_news boolean NOT NULL DEFAULT false,     -- the phone sent another time after a person had fixed this one
  CHECK (to_at>=from_at), FOREIGN KEY (agency_id, staff_id) REFERENCES hours.people);
CREATE INDEX IF NOT EXISTS duties_when ON hours.duties (agency_id, from_at);
CREATE TABLE IF NOT EXISTS hours.calls (agency_id text NOT NULL, shift_id text NOT NULL, trip_id text NOT NULL, from_at timestamptz NOT NULL, to_at timestamptz, PRIMARY KEY (agency_id, shift_id, trip_id));

-- Every change a person made to a time, with the reason. Rows are only added.
CREATE TABLE IF NOT EXISTS hours.fixes (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, duty_id text NOT NULL, who text NOT NULL, at timestamptz NOT NULL, before jsonb, after jsonb NOT NULL, why text NOT NULL);
CREATE INDEX IF NOT EXISTS fixes_duty ON hours.fixes (duty_id);

-- Pay that is not for time on duty.
CREATE TABLE IF NOT EXISTS hours.others (
  other_id text PRIMARY KEY, agency_id text NOT NULL, staff_id text NOT NULL, on_date date NOT NULL, kind text NOT NULL, minutes bigint NOT NULL DEFAULT 0, cents bigint NOT NULL, from_date date, to_date date, note text NOT NULL,
  by_whom text NOT NULL, at timestamptz NOT NULL, undone boolean NOT NULL DEFAULT false, FOREIGN KEY (agency_id, staff_id) REFERENCES hours.people);
CREATE INDEX IF NOT EXISTS others_when ON hours.others (agency_id, on_date);

-- A pay period that a person approved, with every number as it was.
CREATE TABLE IF NOT EXISTS hours.periods (
  agency_id text NOT NULL REFERENCES hours.agencies, start_date date NOT NULL, end_date date NOT NULL, approved_by text NOT NULL, approved_at timestamptz NOT NULL, slips jsonb NOT NULL, from_at timestamptz NOT NULL, to_at timestamptz NOT NULL,
  settings jsonb NOT NULL, people jsonb NOT NULL, -- the setup of that day, and what it said about each person: a later change does not reach back
  PRIMARY KEY (agency_id, start_date));

CREATE TABLE IF NOT EXISTS hours.events (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, staff_id text NOT NULL, detail text NOT NULL);
CREATE INDEX IF NOT EXISTS events_agency ON hours.events (agency_id, seq);

CREATE OR REPLACE FUNCTION hours.keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'these records cannot be changed or deleted'; END $$;
CREATE OR REPLACE TRIGGER fixes_keep BEFORE UPDATE OR DELETE ON hours.fixes FOR EACH ROW EXECUTE FUNCTION hours.keep();
CREATE OR REPLACE TRIGGER fixes_keep_all BEFORE TRUNCATE ON hours.fixes EXECUTE FUNCTION hours.keep();
CREATE OR REPLACE TRIGGER periods_keep BEFORE UPDATE OR DELETE ON hours.periods FOR EACH ROW EXECUTE FUNCTION hours.keep();
CREATE OR REPLACE TRIGGER periods_keep_all BEFORE TRUNCATE ON hours.periods EXECUTE FUNCTION hours.keep();
CREATE OR REPLACE TRIGGER rates_keep BEFORE DELETE ON hours.rates FOR EACH ROW EXECUTE FUNCTION hours.keep();
CREATE OR REPLACE TRIGGER events_keep BEFORE UPDATE OR DELETE ON hours.events FOR EACH ROW EXECUTE FUNCTION hours.keep();
CREATE OR REPLACE TRIGGER events_keep_all BEFORE TRUNCATE ON hours.events EXECUTE FUNCTION hours.keep();
