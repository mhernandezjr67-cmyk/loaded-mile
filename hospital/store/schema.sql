CREATE SCHEMA IF NOT EXISTS hospital;

CREATE TABLE IF NOT EXISTS hospital.meta (one bool PRIMARY KEY DEFAULT true CHECK (one), key_check bytea NOT NULL);

CREATE TABLE IF NOT EXISTS hospital.hospital (
	hospital_id text PRIMARY KEY,
	version int NOT NULL,
	body jsonb NOT NULL
);

-- One row for each message that may be about a patient of ours. What it says is sealed, and
-- the names are only there as keyed hashes. Rows nobody claims go away at keep_until.
CREATE TABLE IF NOT EXISTS hospital.event (
	event_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	hospital_id text NOT NULL,
	twin bytea NOT NULL,
	mrn bytea, visit bytea, old_mrn bytea, old_visit bytea, last_name bytea, birth bytea,
	nameless bool NOT NULL,
	sent_at timestamptz NOT NULL,
	got_at timestamptz NOT NULL,
	keep_until timestamptz NOT NULL,
	body bytea NOT NULL,
	UNIQUE (hospital_id, twin)
);
CREATE INDEX IF NOT EXISTS event_mrn ON hospital.event (hospital_id, mrn) WHERE mrn IS NOT NULL;
CREATE INDEX IF NOT EXISTS event_visit ON hospital.event (hospital_id, visit) WHERE visit IS NOT NULL;
CREATE INDEX IF NOT EXISTS event_old_mrn ON hospital.event (hospital_id, old_mrn) WHERE old_mrn IS NOT NULL;
CREATE INDEX IF NOT EXISTS event_old_visit ON hospital.event (hospital_id, old_visit) WHERE old_visit IS NOT NULL;
CREATE INDEX IF NOT EXISTS event_last ON hospital.event (hospital_id, last_name) WHERE last_name IS NOT NULL;
CREATE INDEX IF NOT EXISTS event_birth ON hospital.event (hospital_id, birth) WHERE birth IS NOT NULL;
CREATE INDEX IF NOT EXISTS event_nameless ON hospital.event (hospital_id, sent_at) WHERE nameless;
CREATE INDEX IF NOT EXISTS event_end ON hospital.event (keep_until);

CREATE TABLE IF NOT EXISTS hospital.trip (
	agency_id text NOT NULL, trip_id text NOT NULL,
	version bigint NOT NULL,
	hospital_id text NOT NULL,
	on_day date NOT NULL,
	state text NOT NULL,                -- waiting, asking or tied
	last_name bytea, birth bytea, mrn bytea, visit bytea,  -- to look for
	tied_mrn bytea, tied_visit bytea,   -- what it is tied to
	tied_by text NOT NULL DEFAULT '',
	nameless_at timestamptz,            -- when somebody without a name was brought
	ids jsonb NOT NULL DEFAULT '[]',    -- visits a person looked at: {"key": , "yes": }
	body jsonb NOT NULL,
	answer jsonb,
	choices jsonb,
	asked_at timestamptz,
	find text NOT NULL,
	PRIMARY KEY (agency_id, trip_id)
);
CREATE INDEX IF NOT EXISTS trip_last ON hospital.trip (hospital_id, last_name);
CREATE INDEX IF NOT EXISTS trip_birth ON hospital.trip (hospital_id, birth);
CREATE INDEX IF NOT EXISTS trip_mrn ON hospital.trip (hospital_id, mrn) WHERE mrn IS NOT NULL;
CREATE INDEX IF NOT EXISTS trip_visit ON hospital.trip (hospital_id, visit) WHERE visit IS NOT NULL;
CREATE INDEX IF NOT EXISTS trip_tied_mrn ON hospital.trip (hospital_id, tied_mrn) WHERE tied_mrn IS NOT NULL;
CREATE INDEX IF NOT EXISTS trip_tied_visit ON hospital.trip (hospital_id, tied_visit) WHERE tied_visit IS NOT NULL;
CREATE INDEX IF NOT EXISTS trip_nameless ON hospital.trip (hospital_id, nameless_at) WHERE nameless_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS trip_day ON hospital.trip (agency_id, state, on_day);

CREATE TABLE IF NOT EXISTS hospital.news (
	seq bigint PRIMARY KEY,
	agency_id text NOT NULL, trip_id text NOT NULL,
	at timestamptz NOT NULL,
	body jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS news_agency ON hospital.news (agency_id, seq);

CREATE TABLE IF NOT EXISTS hospital.count (
	hospital_id text NOT NULL, on_day date NOT NULL, what text NOT NULL, n bigint NOT NULL,
	last_at timestamptz NOT NULL, note text NOT NULL DEFAULT '',
	PRIMARY KEY (hospital_id, on_day, what)
);

CREATE TABLE IF NOT EXISTS hospital.log (
	log_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	agency_id text NOT NULL, about text NOT NULL, what text NOT NULL, detail jsonb NOT NULL,
	by text NOT NULL, at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS log_about ON hospital.log (agency_id, about, log_id);
