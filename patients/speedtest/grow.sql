-- Copies one agency's bills, as numbers 1 to {copies}. Trip numbers with an x
-- are copies already. All or nothing.
BEGIN;
SET LOCAL search_path = patients;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['accounts','ledger','pauses','requests','plans','installments','approvals','messages','outbox','audit_log'] LOOP
    EXECUTE format('ALTER TABLE %I NO FORCE ROW LEVEL SECURITY', t);
  END LOOP;
END $$;
ALTER TABLE messages DISABLE TRIGGER USER; ALTER TABLE approvals DISABLE TRIGGER USER;
CREATE TEMP TABLE n ON COMMIT DROP AS SELECT 'x' || i AS x, i FROM generate_series(1, {copies}) i;
DO $$ DECLARE cols text; BEGIN -- every column the database does not work out by itself
  SELECT string_agg(quote_ident(attname), ', ' ORDER BY attnum) INTO cols FROM pg_attribute
    WHERE attrelid = 'accounts'::regclass AND attnum > 0 AND NOT attisdropped AND attgenerated = '';
  EXECUTE format('INSERT INTO accounts (%1$s) SELECT %1$s FROM (SELECT (jsonb_populate_record(a, jsonb_build_object(''trip_id'', trip_id||x, ''claim_id'', claim_id||x,
    ''person_key'', person_key||x, ''last_name'', last_name||i))).* FROM accounts a, n WHERE agency_id=''{agency}'' AND trip_id !~ ''x'') r', cols);
END $$;
INSERT INTO bill_codes (code, agency_id, trip_id) SELECT upper(substr(md5(code||x), 1, 10)), agency_id, trip_id||x FROM bill_codes, n WHERE agency_id='{agency}' AND trip_id !~ 'x' ON CONFLICT DO NOTHING;
INSERT INTO pauses SELECT (jsonb_populate_record(p, jsonb_build_object('trip_id', trip_id||x, 'pause_id', pause_id||x))).* FROM pauses p, n WHERE agency_id='{agency}' AND trip_id !~ 'x';
INSERT INTO requests SELECT (jsonb_populate_record(p, jsonb_build_object('trip_id', trip_id||x, 'request_id', request_id||x))).* FROM requests p, n WHERE agency_id='{agency}' AND trip_id !~ 'x';
INSERT INTO plans SELECT (jsonb_populate_record(p, jsonb_build_object('trip_id', trip_id||x, 'plan_id', plan_id||x))).* FROM plans p, n WHERE agency_id='{agency}' AND trip_id !~ 'x';
INSERT INTO installments SELECT (jsonb_populate_record(p, jsonb_build_object('plan_id', plan_id||x))).* FROM installments p, n WHERE agency_id='{agency}' AND plan_id IN (SELECT plan_id FROM plans WHERE trip_id !~ 'x');
INSERT INTO approvals SELECT (jsonb_populate_record(p, jsonb_build_object('trip_id', trip_id||x, 'approval_id', approval_id||x, 'request_id', request_id||x))).* FROM approvals p, n WHERE agency_id='{agency}' AND trip_id !~ 'x';
INSERT INTO ledger (agency_id, trip_id, kind, amount_cents, once_key, approval_id, note, created_at)
 SELECT agency_id, trip_id||x, kind, amount_cents, once_key||x, approval_id||x, note, created_at FROM ledger, n WHERE agency_id='{agency}' AND trip_id !~ 'x';
INSERT INTO messages SELECT (jsonb_populate_record(p, jsonb_build_object('trip_id', trip_id||x, 'message_id', message_id||x, 'once_key', replace(once_key, trip_id, trip_id||x)||CASE WHEN once_key ~ trip_id THEN '' ELSE x END))).* FROM messages p, n WHERE agency_id='{agency}' AND trip_id !~ 'x';
INSERT INTO outbox (event_id, agency_id, trip_id, type, body, created_at, acked_at) SELECT event_id||x, agency_id, trip_id||x, type, body, created_at, acked_at FROM outbox, n WHERE agency_id='{agency}' AND trip_id !~ 'x';
INSERT INTO audit_log (at, agency_id, trip_id, who, action, detail) SELECT at, agency_id, trip_id||x, who, action, detail FROM audit_log, n WHERE agency_id='{agency}' AND trip_id !~ 'x';
ALTER TABLE messages ENABLE TRIGGER USER; ALTER TABLE approvals ENABLE TRIGGER USER;
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['accounts','ledger','pauses','requests','plans','installments','approvals','messages','outbox','audit_log'] LOOP
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
  END LOOP;
END $$;
COMMIT;
