-- Everything lives in a schema of its own. Running this again changes nothing.
CREATE SCHEMA IF NOT EXISTS golive;
-- The points, as the parts wrote them. A new line whenever the words of one change or it goes away. The last one counts.
CREATE TABLE IF NOT EXISTS golive.seen (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  at timestamptz NOT NULL,
  id text NOT NULL,
  came text NOT NULL,                    -- the name its first words give it now. It keeps its old id when it is reworded
  gone boolean NOT NULL,
  own boolean NOT NULL,                  -- written by us, and not by a part
  doc jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS seen_last ON golive.seen (id, seq DESC);
-- What people wrote about them.
CREATE TABLE IF NOT EXISTS golive.events (
  seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  at timestamptz NOT NULL,
  by text NOT NULL,
  id text NOT NULL,                      -- a point, or role:lawyer
  what text NOT NULL,
  print text NOT NULL,                   -- the words of the point as they were then
  doc jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS events_of ON golive.events (id, seq);
CREATE OR REPLACE FUNCTION golive.refuse() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION '% is only added to', TG_TABLE_NAME; END $$;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['seen','events'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS keep ON golive.%I', t);
    EXECUTE format('CREATE TRIGGER keep BEFORE UPDATE OR DELETE ON golive.%I FOR EACH ROW EXECUTE FUNCTION golive.refuse()', t);
    EXECUTE format('DROP TRIGGER IF EXISTS keep_all ON golive.%I', t);
    EXECUTE format('CREATE TRIGGER keep_all BEFORE TRUNCATE ON golive.%I FOR EACH STATEMENT EXECUTE FUNCTION golive.refuse()', t);
  END LOOP;
END $$;
