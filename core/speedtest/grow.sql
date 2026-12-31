-- Trip numbers with two dashes are copies already.
-- Copies {from}'s trips into {to}, as numbers {first} to {last}. All or nothing.
BEGIN;
SET LOCAL search_path = core;
ALTER TABLE trips NO FORCE ROW LEVEL SECURITY; ALTER TABLE claims NO FORCE ROW LEVEL SECURITY;
ALTER TABLE sends NO FORCE ROW LEVEL SECURITY; ALTER TABLE tasks NO FORCE ROW LEVEL SECURITY;
ALTER TABLE outbox NO FORCE ROW LEVEL SECURITY; ALTER TABLE audit_log NO FORCE ROW LEVEL SECURITY;
INSERT INTO agencies (agency_id, name, npi, prices_cents, als_procedures) SELECT '{to}', '{to}', npi, prices_cents, als_procedures FROM agencies WHERE agency_id='{from}' ON CONFLICT DO NOTHING;
CREATE TEMP TABLE n ON COMMIT DROP AS SELECT '-' || i AS x, i FROM generate_series({first}, {last}) i;
INSERT INTO trips (agency_id, trip_id, stage, status, chart, fixes, state, chart_hash, person_key, patient_name, date_of_service, outcome, next_at, lease_token, stage_since, created_at)
 SELECT '{to}', trip_id||x, stage, status, chart, fixes, CASE WHEN state ? 'claim_id' THEN jsonb_set(state, '{claim_id}', to_jsonb((state->>'claim_id')||x)) ELSE state END,
 chart_hash, replace(person_key, '|', i||'|'), patient_name||i, date_of_service - i*20, outcome, next_at, lease_token, stage_since - i*20*interval '1 day', created_at - i*20*interval '1 day'
 FROM trips, n WHERE agency_id='{from}' AND trip_id !~ '-.*-';
INSERT INTO claims SELECT '{to}', claim_id||x, trip_id||x, payer_key, payer, frequency, CASE WHEN replaces='' THEN '' ELSE replaces||x END, lines, charge_cents, status, payer_ref,
 created_on, sent_on, answered_on, paid_cents, adjustment_cents, deductible_cents, coinsurance_cents, copay_cents, denial_reason, denial_text FROM claims, n WHERE agency_id='{from}' AND trip_id !~ '-.*-';
INSERT INTO sends SELECT '{to}', send_id||x, claim_id||x, kind, number, state, started_at, ended_at, ref, note FROM sends s, n WHERE agency_id='{from}'
 AND EXISTS (SELECT 1 FROM claims c WHERE c.agency_id=s.agency_id AND c.claim_id=s.claim_id AND c.trip_id !~ '-.*-');
INSERT INTO tasks (task_id, agency_id, trip_id, stage, reason, detail, opened_at, closed_at, closed_by, action, note, act_by)
 SELECT task_id||'-{to}'||x, '{to}', trip_id||x, stage, reason, detail, opened_at - i*interval '1 day', closed_at, closed_by, action, note, act_by FROM tasks, n WHERE agency_id='{from}' AND trip_id !~ '-.*-';
INSERT INTO outbox (event_id, agency_id, trip_id, type, body, created_at, acked_at)
 SELECT event_id||'-{to}'||x, '{to}', trip_id||x, type, body, created_at, acked_at FROM outbox, n WHERE agency_id='{from}' AND trip_id !~ '-.*-';
INSERT INTO audit_log (at, recorded_at, agency_id, trip_id, who, action, detail)
 SELECT at, recorded_at, '{to}', trip_id||x, who, action, detail FROM audit_log, n WHERE agency_id='{from}' AND trip_id !~ '-.*-';
ALTER TABLE trips FORCE ROW LEVEL SECURITY; ALTER TABLE claims FORCE ROW LEVEL SECURITY;
ALTER TABLE sends FORCE ROW LEVEL SECURITY; ALTER TABLE tasks FORCE ROW LEVEL SECURITY;
ALTER TABLE outbox FORCE ROW LEVEL SECURITY; ALTER TABLE audit_log FORCE ROW LEVEL SECURITY;
COMMIT;
