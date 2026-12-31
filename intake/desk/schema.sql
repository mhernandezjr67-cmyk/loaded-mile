CREATE SCHEMA IF NOT EXISTS intake;

CREATE TABLE IF NOT EXISTS intake.agency (
	agency_id text PRIMARY KEY,
	doc       jsonb NOT NULL
);

CREATE TABLE IF NOT EXISTS intake.staff (
	agency_id text NOT NULL,
	person_id text NOT NULL,
	doc       jsonb NOT NULL,
	source    text NOT NULL,
	PRIMARY KEY (agency_id, person_id)
);

CREATE TABLE IF NOT EXISTS intake.place (
	agency_id text NOT NULL,
	place_id  text NOT NULL,
	doc       jsonb NOT NULL,
	source    text NOT NULL,
	PRIMARY KEY (agency_id, place_id)
);

-- Who may send files or read trips without the sign-in: other programs.
CREATE TABLE IF NOT EXISTS intake.program (
	username  text PRIMARY KEY,
	kind      text NOT NULL CHECK (kind IN ('sender', 'reader')),
	secret    text NOT NULL,
	agencies  text[] NOT NULL,
	name      text NOT NULL,
	active    boolean NOT NULL DEFAULT true,
	made_by   text NOT NULL,
	made_at   timestamptz NOT NULL DEFAULT now(),
	last_used timestamptz
);

CREATE TABLE IF NOT EXISTS intake.file (
	file_id   text PRIMARY KEY,
	number    bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
	agency_id text NOT NULL,
	at        timestamptz NOT NULL,
	channel   text NOT NULL,
	sender    text NOT NULL,
	name      text NOT NULL,
	kind      text NOT NULL,
	software  text NOT NULL,
	version   text NOT NULL,
	size      bigint NOT NULL,
	body      bytea NOT NULL,
	result    jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS file_agency ON intake.file (agency_id, number DESC);

-- Every version of every report that ever arrived. Nothing here is changed.
CREATE TABLE IF NOT EXISTS intake.report (
	agency_id  text NOT NULL,
	report_key text NOT NULL,
	version    int  NOT NULL,
	uuid       text NOT NULL,
	number     text NOT NULL,
	hash       text NOT NULL,
	file_id    text NOT NULL REFERENCES intake.file,
	at         timestamptz NOT NULL,
	body       bytea NOT NULL,
	PRIMARY KEY (agency_id, report_key, version)
);
CREATE INDEX IF NOT EXISTS report_number ON intake.report (agency_id, number);
CREATE INDEX IF NOT EXISTS report_uuid ON intake.report (agency_id, uuid) WHERE uuid <> '';

CREATE TABLE IF NOT EXISTS intake.trip (
	agency_id   text NOT NULL,
	trip_id     text NOT NULL,
	report_key  text NOT NULL,
	version     int  NOT NULL,
	status      text NOT NULL CHECK (status IN ('waiting', 'ready', 'released', 'changed', 'set_aside')),
	day         text NOT NULL,
	run         text NOT NULL,
	incident    text NOT NULL,
	report      text NOT NULL,              -- the report's own number
	unit        text NOT NULL,
	patient     text NOT NULL,
	billable    boolean NOT NULL,
	first_at    timestamptz NOT NULL,
	updated_at  timestamptz NOT NULL,
	asks        text[] NOT NULL DEFAULT '{}', -- the codes of its open questions
	chart       jsonb NOT NULL,              -- as the report, the answers and the other reports of the run make it
	answers     jsonb NOT NULL DEFAULT '[]',
	aside       text NOT NULL DEFAULT '',
	released    jsonb,                       -- the trip as it was handed on last
	released_at timestamptz,
	PRIMARY KEY (agency_id, trip_id),
	UNIQUE (agency_id, report_key)
);
CREATE INDEX IF NOT EXISTS trip_status ON intake.trip (agency_id, status, day);
-- The summary counts from this one alone, without opening a chart.
CREATE INDEX IF NOT EXISTS trip_counts ON intake.trip (agency_id, status) INCLUDE (billable, run, incident, asks);
CREATE INDEX IF NOT EXISTS trip_day ON intake.trip (agency_id, day, trip_id);
CREATE INDEX IF NOT EXISTS trip_run ON intake.trip (agency_id, run) WHERE run <> '';
CREATE INDEX IF NOT EXISTS trip_report ON intake.trip (agency_id, report);
CREATE INDEX IF NOT EXISTS trip_incident ON intake.trip (agency_id, incident) WHERE incident <> '';

-- What dispatch says happened. Every line must end with a report or a reason.
CREATE TABLE IF NOT EXISTS intake.run (
	agency_id text NOT NULL,
	run_key   text NOT NULL,
	run       text NOT NULL,
	unit      text NOT NULL,
	day       text NOT NULL,
	sent_at   timestamptz,
	trip_id   text NOT NULL,              -- the id our dispatch gave it, when it did
	needs     boolean NOT NULL,           -- false when it was called off
	excused   text NOT NULL DEFAULT '',
	excused_by text NOT NULL DEFAULT '',
	doc       jsonb NOT NULL,
	PRIMARY KEY (agency_id, run_key)
);
CREATE INDEX IF NOT EXISTS run_number ON intake.run (agency_id, run);

-- What billing reads, in order. Lines are only added.
CREATE TABLE IF NOT EXISTS intake.feed (
	agency_id text NOT NULL,
	seq       bigint NOT NULL,
	trip_id   text NOT NULL,
	kind      text NOT NULL CHECK (kind IN ('new', 'changed', 'withdrawn')),
	at        timestamptz NOT NULL,
	doc       jsonb NOT NULL,
	PRIMARY KEY (agency_id, seq)
);
CREATE INDEX IF NOT EXISTS feed_trip ON intake.feed (agency_id, trip_id, seq DESC);

CREATE TABLE IF NOT EXISTS intake.message (
	agency_id text NOT NULL,
	day       text NOT NULL,
	kind      text NOT NULL,
	at        timestamptz NOT NULL,
	body      jsonb NOT NULL,
	PRIMARY KEY (agency_id, day, kind)
);

CREATE TABLE IF NOT EXISTS intake.log (
	line      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	agency_id text NOT NULL,
	trip_id   text NOT NULL,
	at        timestamptz NOT NULL,
	who       text NOT NULL,
	what      text NOT NULL,
	detail    jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS log_trip ON intake.log (agency_id, trip_id, line);

CREATE OR REPLACE FUNCTION intake.only_added() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	RAISE EXCEPTION 'intake.% is only added to', TG_TABLE_NAME;
END $$;
CREATE OR REPLACE TRIGGER only_added BEFORE UPDATE OR DELETE ON intake.log FOR EACH ROW EXECUTE FUNCTION intake.only_added();
CREATE OR REPLACE TRIGGER only_added BEFORE UPDATE OR DELETE ON intake.report FOR EACH ROW EXECUTE FUNCTION intake.only_added();
CREATE OR REPLACE TRIGGER only_added BEFORE UPDATE OR DELETE ON intake.feed FOR EACH ROW EXECUTE FUNCTION intake.only_added();
