CREATE SCHEMA IF NOT EXISTS salestax;

CREATE TABLE IF NOT EXISTS salestax.company (one bool PRIMARY KEY DEFAULT true CHECK (one), version int NOT NULL, body jsonb NOT NULL);

CREATE TABLE IF NOT EXISTS salestax.customer (agency_id text PRIMARY KEY, version int NOT NULL, body jsonb NOT NULL);

-- Each invoice stays with the tax as it was worked out that day.
CREATE TABLE IF NOT EXISTS salestax.bill (
	invoice_id text PRIMARY KEY,
	agency_id text NOT NULL,
	on_day date NOT NULL,
	credits text REFERENCES salestax.bill,
	body jsonb NOT NULL,
	by text NOT NULL, at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS bill_day ON salestax.bill (on_day);
CREATE INDEX IF NOT EXISTS bill_agency ON salestax.bill (agency_id, on_day);
CREATE INDEX IF NOT EXISTS bill_credits ON salestax.bill (credits) WHERE credits IS NOT NULL;

-- Money on an invoice, or money that will never come (what = bad_debt).
CREATE TABLE IF NOT EXISTS salestax.payment (
	invoice_id text NOT NULL REFERENCES salestax.bill,
	payment_id text NOT NULL,
	what text NOT NULL,
	on_day date NOT NULL,
	cents bigint NOT NULL,
	seq bigint GENERATED ALWAYS AS IDENTITY,
	by text NOT NULL, at timestamptz NOT NULL,
	PRIMARY KEY (invoice_id, payment_id)
);

CREATE TABLE IF NOT EXISTS salestax.filed (
	period text NOT NULL, nth int NOT NULL,
	on_day date NOT NULL, confirmation text NOT NULL,
	body jsonb NOT NULL,
	by text NOT NULL, at timestamptz NOT NULL,
	PRIMARY KEY (period, nth)
);

CREATE TABLE IF NOT EXISTS salestax.log (
	log_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	about text NOT NULL, what text NOT NULL, detail jsonb NOT NULL, by text NOT NULL, at timestamptz NOT NULL
);
