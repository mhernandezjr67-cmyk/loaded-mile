-- Everything lives in a schema of its own. Running this again changes nothing.
CREATE SCHEMA IF NOT EXISTS safeguards;
-- Whatever a person writes down. A change is a new line with the same kind and id, and the last one counts.
CREATE TABLE IF NOT EXISTS safeguards.entries (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  at timestamptz NOT NULL,
  by text NOT NULL,
  kind text NOT NULL,
  id text NOT NULL,
  version int NOT NULL,
  doc jsonb NOT NULL,
  UNIQUE (kind, id, version)
);
-- What the other parts showed, once a day and whenever it changed.
CREATE TABLE IF NOT EXISTS safeguards.proofs (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  at timestamptz NOT NULL,
  source text NOT NULL,
  trouble text NOT NULL,                 -- why it could not be read. Then doc is null
  doc jsonb
);
CREATE INDEX IF NOT EXISTS proofs_last ON safeguards.proofs (source, seq DESC);
-- Where everything stood at the end of each day, so that an old day can be shown.
CREATE TABLE IF NOT EXISTS safeguards.days (
  day text PRIMARY KEY,
  at timestamptz NOT NULL,
  doc jsonb NOT NULL
);
CREATE OR REPLACE FUNCTION safeguards.refuse() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% is only added to', TG_TABLE_NAME; END $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['entries','proofs','days'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS keep ON safeguards.%I', t);
    EXECUTE format('CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON safeguards.%I FOR EACH ROW EXECUTE FUNCTION safeguards.refuse()', t);
    EXECUTE format('DROP TRIGGER IF EXISTS keep_all ON safeguards.%I', t);
    EXECUTE format('CREATE TRIGGER keep_all BEFORE TRUNCATE ON safeguards.%I FOR EACH STATEMENT EXECUTE FUNCTION safeguards.refuse()', t);
  END LOOP;
END $$;
