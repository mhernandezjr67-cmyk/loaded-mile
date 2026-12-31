CREATE SCHEMA IF NOT EXISTS fleet;

CREATE TABLE IF NOT EXISTS fleet.agencies (
  agency_id text PRIMARY KEY, name text NOT NULL, settings jsonb NOT NULL, settings_version int NOT NULL DEFAULT 0,
  chart_seq bigint NOT NULL DEFAULT 0, dispatch_at timestamptz, charts_at timestamptz, trouble text NOT NULL DEFAULT '',
  dispatchers jsonb NOT NULL DEFAULT '[]');   -- the people dispatch takes a change from
CREATE TABLE IF NOT EXISTS fleet.marks (what text PRIMARY KEY, n bigint NOT NULL);   -- how far the crews' vehicle log was read

CREATE TABLE IF NOT EXISTS fleet.vehicles (
  vehicle_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES fleet.agencies, name text NOT NULL, level text NOT NULL DEFAULT '',
  in_dispatch boolean NOT NULL DEFAULT false, active boolean NOT NULL DEFAULT true,
  call_sign text NOT NULL DEFAULT '', vin text NOT NULL DEFAULT '', plate text NOT NULL DEFAULT '', make text NOT NULL DEFAULT '', model text NOT NULL DEFAULT '', year int, note text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'in_service' CHECK (status IN ('in_service','out_of_service')), status_note text NOT NULL DEFAULT '', status_at timestamptz NOT NULL, status_by text NOT NULL DEFAULT '',
  to_say boolean NOT NULL DEFAULT false,         -- dispatch has not heard about the status yet
  odometer_tenths bigint, odometer_at timestamptz, start_tenths bigint, start_at timestamptz);   -- start: when this program first knew the vehicle
CREATE INDEX IF NOT EXISTS vehicles_agency ON fleet.vehicles (agency_id);

-- Every odometer reading. Rows are only added.
CREATE TABLE IF NOT EXISTS fleet.readings (
  reading_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, vehicle_id text NOT NULL REFERENCES fleet.vehicles, at timestamptz NOT NULL, odometer_tenths bigint NOT NULL,
  source text NOT NULL, doubt text NOT NULL, UNIQUE (vehicle_id, at, odometer_tenths));

CREATE TABLE IF NOT EXISTS fleet.services (
  service_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES fleet.agencies, name text NOT NULL, every_miles bigint NOT NULL CHECK (every_miles>=0), every_days bigint NOT NULL CHECK (every_days>=0),
  warn_miles bigint NOT NULL, warn_days bigint NOT NULL, vehicles text[] NOT NULL DEFAULT '{}', active boolean NOT NULL DEFAULT true, added_at timestamptz NOT NULL, CHECK (every_miles>0 OR every_days>0));   -- vehicles: empty for all of them
CREATE TABLE IF NOT EXISTS fleet.done (
  done_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, service_id text NOT NULL REFERENCES fleet.services, vehicle_id text NOT NULL REFERENCES fleet.vehicles, on_date date NOT NULL, odometer_tenths bigint NOT NULL, work_id text NOT NULL DEFAULT '', by_whom text NOT NULL, at timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS done_vehicle ON fleet.done (vehicle_id, service_id);

CREATE TABLE IF NOT EXISTS fleet.papers (
  paper_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES fleet.agencies, vehicle_id text REFERENCES fleet.vehicles, what text NOT NULL, number text NOT NULL, ends date NOT NULL, warn_days bigint NOT NULL, active boolean NOT NULL DEFAULT true);

CREATE TABLE IF NOT EXISTS fleet.work (
  work_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES fleet.agencies, vehicle_id text NOT NULL REFERENCES fleet.vehicles, what text NOT NULL, shop text NOT NULL DEFAULT '', status text NOT NULL CHECK (status IN ('open','done','cancelled')),
  opened_at timestamptz NOT NULL, opened_by text NOT NULL, done_on date, signed_by text NOT NULL DEFAULT '', closed_by text NOT NULL DEFAULT '', closed_at timestamptz, odometer_tenths bigint, parts_cents bigint NOT NULL DEFAULT 0, labor_cents bigint NOT NULL DEFAULT 0, note text NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS work_vehicle ON fleet.work (agency_id, status);

-- One row for one thing that is wrong, however often crews report it.
CREATE TABLE IF NOT EXISTS fleet.faults (
  fault_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES fleet.agencies, vehicle_id text NOT NULL REFERENCES fleet.vehicles, key text NOT NULL, label text NOT NULL, note text NOT NULL, must boolean NOT NULL,
  first_at timestamptz NOT NULL, last_at timestamptz NOT NULL, times int NOT NULL DEFAULT 1, reported_by text NOT NULL, ok_since timestamptz,   -- a crew found it all right after it was reported
  status text NOT NULL CHECK (status IN ('open','fixed','no_fault')), work_id text REFERENCES fleet.work, closed_at timestamptz, closed_by text NOT NULL DEFAULT '', closed_note text NOT NULL DEFAULT '', again text NOT NULL DEFAULT '');  -- again: the fault this one repeats soon after its repair
CREATE UNIQUE INDEX IF NOT EXISTS faults_one ON fleet.faults (vehicle_id, key) WHERE status='open';
CREATE INDEX IF NOT EXISTS faults_agency ON fleet.faults (agency_id, status);
CREATE TABLE IF NOT EXISTS fleet.reports (note_id text PRIMARY KEY, agency_id text NOT NULL, vehicle_id text NOT NULL, kind text NOT NULL, staff_id text NOT NULL, at timestamptz NOT NULL, problems int NOT NULL, body jsonb NOT NULL);
CREATE INDEX IF NOT EXISTS reports_vehicle ON fleet.reports (vehicle_id, at DESC);

CREATE TABLE IF NOT EXISTS fleet.costs (
  cost_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES fleet.agencies, vehicle_id text NOT NULL REFERENCES fleet.vehicles, on_date date NOT NULL, kind text NOT NULL CHECK (kind IN ('fuel','repair','tires','insurance','other')), cents bigint NOT NULL,
  gallons_thousandths bigint, note text NOT NULL, work_id text NOT NULL DEFAULT '', by_whom text NOT NULL, at timestamptz NOT NULL, undone boolean NOT NULL DEFAULT false);
CREATE INDEX IF NOT EXISTS costs_date ON fleet.costs (agency_id, on_date);

CREATE TABLE IF NOT EXISTS fleet.items (
  item_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES fleet.agencies, name text NOT NULL, unit text NOT NULL, codes text[] NOT NULL DEFAULT '{}', dated boolean NOT NULL, want_vehicle bigint NOT NULL DEFAULT 0, want_shelf bigint NOT NULL DEFAULT 0, least_shelf bigint NOT NULL DEFAULT 0,
  cents bigint NOT NULL DEFAULT 0, active boolean NOT NULL DEFAULT true, gtins text[] NOT NULL DEFAULT '{}');   -- gtins: the numbers in the bar codes of its packages
CREATE TABLE IF NOT EXISTS fleet.places (
  place_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES fleet.agencies, name text NOT NULL, vehicle_id text UNIQUE REFERENCES fleet.vehicles, active boolean NOT NULL DEFAULT true, counted_at timestamptz);
CREATE TABLE IF NOT EXISTS fleet.wants (place_id text NOT NULL REFERENCES fleet.places, item_id text NOT NULL REFERENCES fleet.items, want bigint NOT NULL, PRIMARY KEY (place_id, item_id));   -- where one place differs from the item's own number
CREATE TABLE IF NOT EXISTS fleet.lots (lot_id text PRIMARY KEY, item_id text NOT NULL REFERENCES fleet.items, lot text NOT NULL, expires date);
CREATE UNIQUE INDEX IF NOT EXISTS lots_one ON fleet.lots (item_id, lot, coalesce(expires, 'infinity'::date));
CREATE TABLE IF NOT EXISTS fleet.stock (place_id text NOT NULL REFERENCES fleet.places, lot_id text NOT NULL REFERENCES fleet.lots, n bigint NOT NULL CHECK (n>0), PRIMARY KEY (place_id, lot_id));

-- Every change of the stock. Rows are only added, and the stock is always their sum. A row
-- with no lot changes no stock: not_on_books is something used that the books did not
-- have, before_count something used before a count that is written down only now.
CREATE TABLE IF NOT EXISTS fleet.moves (
  move_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, at timestamptz NOT NULL, item_id text NOT NULL REFERENCES fleet.items, lot_id text REFERENCES fleet.lots, from_place text, to_place text, n bigint NOT NULL CHECK (n>0),
  why text NOT NULL CHECK (why IN ('received','moved','used','given_back','counted','expired','damaged','recalled','not_on_books','before_count')), by_whom text NOT NULL, trip_id text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS moves_item ON fleet.moves (agency_id, item_id, at);
CREATE INDEX IF NOT EXISTS moves_lot ON fleet.moves (lot_id);
CREATE INDEX IF NOT EXISTS moves_trip ON fleet.moves (agency_id, trip_id) WHERE trip_id<>'';
CREATE TABLE IF NOT EXISTS fleet.uses (agency_id text NOT NULL, trip_id text NOT NULL, item_id text NOT NULL REFERENCES fleet.items, place_id text NOT NULL REFERENCES fleet.places, n bigint NOT NULL, on_date date NOT NULL, PRIMARY KEY (agency_id, trip_id, item_id));  -- what the newest version of each chart used
-- What was ordered and has not come yet. left_n goes down as it is received.
CREATE TABLE IF NOT EXISTS fleet.orders (
  order_id text PRIMARY KEY, agency_id text NOT NULL REFERENCES fleet.agencies, item_id text NOT NULL REFERENCES fleet.items, n bigint NOT NULL CHECK (n>0), left_n bigint NOT NULL CHECK (left_n>=0), at timestamptz NOT NULL, by_whom text NOT NULL, closed text NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS orders_open ON fleet.orders (agency_id, item_id, at) WHERE left_n>0;

CREATE TABLE IF NOT EXISTS fleet.events (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, agency_id text NOT NULL, at timestamptz NOT NULL, who text NOT NULL, what text NOT NULL, vehicle_id text NOT NULL, detail text NOT NULL);
CREATE INDEX IF NOT EXISTS events_agency ON fleet.events (agency_id, seq);

CREATE OR REPLACE FUNCTION fleet.keep() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'these records cannot be changed or deleted'; END $$;
CREATE OR REPLACE TRIGGER readings_keep BEFORE UPDATE OR DELETE ON fleet.readings FOR EACH ROW EXECUTE FUNCTION fleet.keep();
CREATE OR REPLACE TRIGGER moves_keep BEFORE UPDATE OR DELETE ON fleet.moves FOR EACH ROW EXECUTE FUNCTION fleet.keep();
CREATE OR REPLACE TRIGGER moves_keep_all BEFORE TRUNCATE ON fleet.moves EXECUTE FUNCTION fleet.keep();
CREATE OR REPLACE TRIGGER events_keep BEFORE UPDATE OR DELETE ON fleet.events FOR EACH ROW EXECUTE FUNCTION fleet.keep();
CREATE OR REPLACE TRIGGER events_keep_all BEFORE TRUNCATE ON fleet.events EXECUTE FUNCTION fleet.keep();
