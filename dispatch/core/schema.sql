-- Loaded Mile dispatch. Made-up data only.
-- The rules that must never break are constraints here, not only checks in Go.
CREATE EXTENSION IF NOT EXISTS btree_gist;

CREATE TABLE IF NOT EXISTS agencies (
  agency_id         text PRIMARY KEY,
  name              text NOT NULL,
  timezone          text NOT NULL,
  autopilot         boolean NOT NULL DEFAULT true,
  book_ahead_days   int NOT NULL DEFAULT 14 CHECK (book_ahead_days BETWEEN 1 AND 60),
  plan_ahead_hours  int NOT NULL DEFAULT 36 CHECK (plan_ahead_hours BETWEEN 1 AND 168),
  late_warn_minutes int NOT NULL DEFAULT 10 CHECK (late_warn_minutes BETWEEN 1 AND 120)
);

CREATE TABLE IF NOT EXISTS rates (
  agency_id      text NOT NULL REFERENCES agencies,
  level          text NOT NULL CHECK (level IN ('WC','BLS','ALS','CCT')),
  base_cents     bigint NOT NULL CHECK (base_cents >= 0),
  per_mile_cents bigint NOT NULL CHECK (per_mile_cents >= 0),
  PRIMARY KEY (agency_id, level)
);

CREATE TABLE IF NOT EXISTS staff (
  staff_id     text PRIMARY KEY,
  agency_id    text NOT NULL REFERENCES agencies,
  name         text NOT NULL,
  role         text NOT NULL CHECK (role IN ('dispatcher','crew')),
  cert         text NOT NULL DEFAULT 'NONE' CHECK (cert IN ('NONE','DRIVER','EMT','PARAMEDIC','CCP')),
  cert_expires date,
  active       boolean NOT NULL DEFAULT true,
  UNIQUE (agency_id, staff_id)
);

CREATE TABLE IF NOT EXISTS places (
  place_id  text NOT NULL,                -- agencies in one city list the same hospital, so a number counts within its agency only
  agency_id text NOT NULL REFERENCES agencies,
  name      text NOT NULL,
  kind      text NOT NULL CHECK (kind IN ('base','hospital','dialysis','nursing_home','clinic','residence','scene')),
  address   text NOT NULL DEFAULT '',
  lat       double precision NOT NULL CHECK (lat BETWEEN -90 AND 90),
  lon       double precision NOT NULL CHECK (lon BETWEEN -180 AND 180),
  UNIQUE (agency_id, place_id)
);

ALTER TABLE places DROP CONSTRAINT IF EXISTS places_pkey;  -- databases from before had one number for all agencies

CREATE TABLE IF NOT EXISTS vehicles (
  vehicle_id    text PRIMARY KEY,
  agency_id     text NOT NULL REFERENCES agencies,
  name          text NOT NULL,
  level         text NOT NULL CHECK (level IN ('WC','BLS','ALS','CCT')),
  max_weight_lb int NOT NULL CHECK (max_weight_lb > 0),
  base_id       text NOT NULL,
  status        text NOT NULL DEFAULT 'in_service' CHECK (status IN ('in_service','out_of_service')),
  status_note   text NOT NULL DEFAULT '',
  back_at       timestamptz,                 -- expected back in service, when known
  UNIQUE (agency_id, vehicle_id),
  FOREIGN KEY (agency_id, base_id) REFERENCES places (agency_id, place_id)
);

CREATE TABLE IF NOT EXISTS payers (
  payer_id  text PRIMARY KEY,
  agency_id text NOT NULL REFERENCES agencies,
  name      text NOT NULL,
  kind      text NOT NULL CHECK (kind IN ('medicare','medicaid','commercial','facility','self_pay')),
  auth_rule text NOT NULL CHECK (auth_rule IN ('never','repeat','non_emergency')),
  UNIQUE (agency_id, payer_id)
);

CREATE TABLE IF NOT EXISTS patients (
  patient_id text PRIMARY KEY,
  agency_id  text NOT NULL REFERENCES agencies,
  name       text NOT NULL,
  birth_date date,
  weight_lb  int CHECK (weight_lb > 0),
  payer_id   text,
  member_id  text NOT NULL DEFAULT '',
  UNIQUE (agency_id, patient_id),
  FOREIGN KEY (agency_id, payer_id) REFERENCES payers (agency_id, payer_id)
);

-- A PCS is only ever recorded from a paper somebody holds. Nothing in the code creates one by itself.
CREATE TABLE IF NOT EXISTS pcs (
  pcs_id      text PRIMARY KEY,
  agency_id   text NOT NULL REFERENCES agencies,
  patient_id  text NOT NULL,
  signer_name text NOT NULL CHECK (signer_name <> ''),
  signer_role text NOT NULL CHECK (signer_role IN ('MD','DO','NP','PA','CNS','RN','LPN','SW','CM','DP')),
  signed_date date NOT NULL,
  expires_date date NOT NULL,
  repeat_use  boolean NOT NULL,
  recorded_by text NOT NULL,
  UNIQUE (agency_id, pcs_id),
  CHECK (expires_date >= signed_date),
  CHECK (NOT repeat_use OR expires_date <= signed_date + 60),
  CHECK (NOT repeat_use OR signer_role IN ('MD','DO')),
  FOREIGN KEY (agency_id, patient_id) REFERENCES patients (agency_id, patient_id)
);

CREATE TABLE IF NOT EXISTS authorizations (
  auth_id     text PRIMARY KEY,
  agency_id   text NOT NULL REFERENCES agencies,
  patient_id  text NOT NULL,
  payer_id    text NOT NULL,
  auth_number text NOT NULL CHECK (auth_number <> ''),
  start_date  date NOT NULL,
  end_date    date NOT NULL CHECK (end_date >= start_date),
  trips_allowed int NOT NULL CHECK (trips_allowed > 0),
  recorded_by text NOT NULL,
  UNIQUE (agency_id, auth_id),
  FOREIGN KEY (agency_id, patient_id) REFERENCES patients (agency_id, patient_id),
  FOREIGN KEY (agency_id, payer_id) REFERENCES payers (agency_id, payer_id)
);

-- Weekly shift patterns; dated shifts are created from these ahead of time.
CREATE TABLE IF NOT EXISTS shift_patterns (
  pattern_id  text PRIMARY KEY,
  agency_id   text NOT NULL REFERENCES agencies,
  vehicle_id  text NOT NULL,
  crew        text[] NOT NULL CHECK (cardinality(crew) >= 1),
  weekdays    int[] NOT NULL CHECK (cardinality(weekdays) >= 1 AND weekdays <@ ARRAY[0,1,2,3,4,5,6]),
  start_local time NOT NULL,
  hours       int NOT NULL CHECK (hours BETWEEN 1 AND 24),
  start_date  date NOT NULL,
  end_date    date,
  FOREIGN KEY (agency_id, vehicle_id) REFERENCES vehicles (agency_id, vehicle_id)
);

CREATE TABLE IF NOT EXISTS shifts (
  shift_id     text PRIMARY KEY,
  agency_id    text NOT NULL REFERENCES agencies,
  vehicle_id   text NOT NULL,
  pattern_id   text REFERENCES shift_patterns,
  service_date date NOT NULL,
  start_at     timestamptz NOT NULL,
  end_at       timestamptz NOT NULL CHECK (end_at > start_at),
  status       text NOT NULL DEFAULT 'ready' CHECK (status IN ('ready','dropped')),
  drop_reason  text NOT NULL DEFAULT '',
  UNIQUE (agency_id, shift_id),
  UNIQUE (pattern_id, service_date),
  FOREIGN KEY (agency_id, vehicle_id) REFERENCES vehicles (agency_id, vehicle_id),
  CONSTRAINT vehicle_one_shift_at_a_time EXCLUDE USING gist
    (vehicle_id WITH =, tstzrange(start_at, end_at) WITH &&) WHERE (status = 'ready')
);

ALTER TABLE shifts ADD COLUMN IF NOT EXISTS held_for text NOT NULL DEFAULT '';  -- stands by at an event, so the plan leaves it alone

CREATE TABLE IF NOT EXISTS shift_crew (
  shift_id  text NOT NULL,
  agency_id text NOT NULL,
  staff_id  text NOT NULL,
  start_at  timestamptz NOT NULL,
  end_at    timestamptz NOT NULL,
  active    boolean NOT NULL DEFAULT true,
  PRIMARY KEY (shift_id, staff_id),
  FOREIGN KEY (agency_id, shift_id) REFERENCES shifts (agency_id, shift_id),
  FOREIGN KEY (agency_id, staff_id) REFERENCES staff (agency_id, staff_id),
  CONSTRAINT person_one_shift_at_a_time EXCLUDE USING gist
    (staff_id WITH =, tstzrange(start_at, end_at) WITH &&) WHERE (active)
);

CREATE TABLE IF NOT EXISTS repeat_rides (
  repeat_id      text PRIMARY KEY,
  agency_id      text NOT NULL REFERENCES agencies,
  patient_id     text NOT NULL,
  origin_id      text NOT NULL,
  destination_id text NOT NULL,
  level          text NOT NULL CHECK (level IN ('WC','BLS','ALS','CCT')),
  weekdays       int[] NOT NULL CHECK (cardinality(weekdays) >= 1 AND weekdays <@ ARRAY[0,1,2,3,4,5,6]),
  pickup_local   time NOT NULL,
  appointment_local time NOT NULL,
  return_local   time,
  reason         text NOT NULL,
  why_ambulance  text NOT NULL DEFAULT '',
  start_date     date NOT NULL,
  end_date       date,
  active         boolean NOT NULL DEFAULT true,
  FOREIGN KEY (agency_id, patient_id) REFERENCES patients (agency_id, patient_id),
  FOREIGN KEY (agency_id, origin_id) REFERENCES places (agency_id, place_id),
  FOREIGN KEY (agency_id, destination_id) REFERENCES places (agency_id, place_id)
);

CREATE TABLE IF NOT EXISTS repeat_skips (
  repeat_id    text NOT NULL REFERENCES repeat_rides,
  service_date date NOT NULL,
  reason       text NOT NULL CHECK (reason <> ''),
  PRIMARY KEY (repeat_id, service_date)
);

CREATE TABLE IF NOT EXISTS trips (
  trip_id        text PRIMARY KEY,
  agency_id      text NOT NULL REFERENCES agencies,
  claim_id       text,                       -- written only by billing
  repeat_id      text REFERENCES repeat_rides,
  round_id       text,                       -- shared by the two legs of a round trip
  leg            text NOT NULL DEFAULT 'out' CHECK (leg IN ('out','return')),
  service_date   date NOT NULL,
  priority       text NOT NULL CHECK (priority IN ('emergency','urgent','scheduled')),
  level          text NOT NULL CHECK (level IN ('WC','BLS','ALS','CCT')),
  patient_id     text,
  caller_name    text NOT NULL DEFAULT '',
  caller_phone   text NOT NULL DEFAULT '',
  origin_id      text NOT NULL,
  destination_id text NOT NULL,
  pickup_at      timestamptz NOT NULL,       -- expected time when will_call is true
  appointment_at timestamptz,
  will_call      boolean NOT NULL DEFAULT false,
  reason         text NOT NULL DEFAULT '',
  why_ambulance  text NOT NULL DEFAULT '',
  payer_id       text,
  member_id      text NOT NULL DEFAULT '',
  pcs_id         text,
  auth_id        text,
  miles_estimated_tenths int NOT NULL CHECK (miles_estimated_tenths >= 0),
  odometer_start_tenths  bigint,
  odometer_end_tenths    bigint,
  relief_miles_tenths    int NOT NULL DEFAULT 0 CHECK (relief_miles_tenths >= 0), -- loaded miles on a vehicle that failed
  miles_unknown          boolean NOT NULL DEFAULT false, -- that vehicle's reading was not taken
  quote_cents    bigint NOT NULL CHECK (quote_cents >= 0),
  status         text NOT NULL DEFAULT 'booked' CHECK (status IN
                 ('booked','assigned','enroute','on_scene','transporting','arrived','completed','cancelled')),
  shift_id       text,
  assigned_by    text,                       -- 'autopilot' or a staff_id
  needs_relief   boolean NOT NULL DEFAULT false, -- crew lost mid-trip
  meet_lat       double precision,
  meet_lon       double precision,
  -- Who confirmed, and when. Required for emergencies and relief crews.
  confirmed_by   text,
  confirmed_at   timestamptz,
  enroute_at     timestamptz,
  on_scene_at    timestamptz,
  transporting_at timestamptz,
  arrived_at     timestamptz,
  completed_at   timestamptz,
  cancelled_at   timestamptz,
  cancel_reason  text NOT NULL DEFAULT '',
  created_at     timestamptz NOT NULL,
  UNIQUE (agency_id, trip_id),
  FOREIGN KEY (agency_id, patient_id) REFERENCES patients (agency_id, patient_id),
  FOREIGN KEY (agency_id, origin_id) REFERENCES places (agency_id, place_id),
  FOREIGN KEY (agency_id, destination_id) REFERENCES places (agency_id, place_id),
  FOREIGN KEY (agency_id, payer_id) REFERENCES payers (agency_id, payer_id),
  FOREIGN KEY (agency_id, pcs_id) REFERENCES pcs (agency_id, pcs_id),
  FOREIGN KEY (agency_id, auth_id) REFERENCES authorizations (agency_id, auth_id),
  FOREIGN KEY (agency_id, shift_id) REFERENCES shifts (agency_id, shift_id),
  FOREIGN KEY (agency_id, confirmed_by) REFERENCES staff (agency_id, staff_id),
  CONSTRAINT different_places CHECK (origin_id <> destination_id),
  CONSTRAINT odometer_forward CHECK (odometer_end_tenths >= odometer_start_tenths),
  CONSTRAINT person_confirms_emergency CHECK
    (shift_id IS NULL OR NOT (priority = 'emergency' OR needs_relief)
     OR (confirmed_by IS NOT NULL AND confirmed_at IS NOT NULL AND assigned_by = confirmed_by)),
  CONSTRAINT open_has_no_crew CHECK (status <> 'booked' OR shift_id IS NULL),
  CONSTRAINT working_has_crew CHECK (status IN ('booked','cancelled') OR shift_id IS NOT NULL),
  CONSTRAINT cancel_has_reason CHECK (status <> 'cancelled' OR cancel_reason <> '')
);
-- One outbound and one return per repeat ride per day, however many times the generator runs.
CREATE UNIQUE INDEX IF NOT EXISTS one_leg_per_day ON trips (repeat_id, service_date, leg) WHERE repeat_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS trips_open ON trips (agency_id, pickup_at) WHERE status NOT IN ('completed','cancelled');
CREATE INDEX IF NOT EXISTS trips_by_date ON trips (agency_id, service_date);
CREATE INDEX IF NOT EXISTS trips_by_shift ON trips (shift_id, completed_at) WHERE shift_id IS NOT NULL; -- the board asks each shift for its last drop-off
CREATE INDEX IF NOT EXISTS trips_by_auth ON trips (auth_id) WHERE auth_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS alerts (
  alert_id   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id  text NOT NULL REFERENCES agencies,
  kind       text NOT NULL CHECK (kind IN ('confirm_emergency','relief_needed','not_moving','late','no_crew','crew_problem','paperwork')),
  subject_id text NOT NULL,                  -- trip_id, shift_id or repeat_id
  severity   text NOT NULL CHECK (severity IN ('critical','warning','task')),
  message    text NOT NULL,
  opened_at  timestamptz NOT NULL,
  closed_at  timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS one_open_alert ON alerts (agency_id, kind, subject_id) WHERE closed_at IS NULL;

-- Everything that happens, who did it and when. Rows are only added.
CREATE TABLE IF NOT EXISTS events (
  event_id   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  agency_id  text NOT NULL REFERENCES agencies,
  at         timestamptz NOT NULL,
  actor      text NOT NULL,
  kind       text NOT NULL,
  subject_id text NOT NULL,
  detail     text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS events_subject ON events (agency_id, subject_id, event_id);
