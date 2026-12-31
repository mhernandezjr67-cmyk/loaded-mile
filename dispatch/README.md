# Loaded Mile dispatch

Ambulance call taking, scheduling and live dispatch. Go, PostgreSQL and a browser screen.

**Made-up data only.** Every agency, person and place in the sample data is invented. There is no real sign-in yet (see [Before real use](#before-real-use)), so do not put real patients in it or open it to a network.

## Run it

Needs Go 1.26 or newer and PostgreSQL 13 or newer.

    createdb loadedmile_dispatch
    export DATABASE_URL=postgres://localhost/loadedmile_dispatch
    cd dispatch
    go run . seed        # two sample agencies, only into an empty database
    go run . serve       # http://127.0.0.1:8090

`serve` creates the tables it needs, and runs the autopilot every 30 seconds (`-every`) and after every change.

## What it does by itself

| Job | How |
|---|---|
| Repeat rides | Creates both legs 14 days ahead. A ride back waits for the patient's ready call. |
| Weekly shifts | Creates dated shifts 14 days ahead. |
| Crew and vehicle | Places every non-emergency trip due in the next 36 hours, weighing driving time, lateness, level of care, weight limit, crew certificates and shift end. |
| Late trips | Works out each unit's day again on every pass and warns before a pickup is missed. |
| Dropouts | When a crew or vehicle drops out, takes its trips off, plans them again and names spare vehicles or free staff. |
| Billing papers | Links a PCS or authorization that is already on file to the trips it covers, and lists what is missing. |

It never does these:

- **Give an emergency to a unit.** It suggests; a dispatcher confirms. The database itself refuses an emergency with a unit and no dispatcher's name. The same goes for a relief crew when a vehicle fails with a patient aboard.
- **Move a trip a dispatcher placed**, unless that unit can no longer do it.
- **Create, sign or extend a PCS or authorization.** Somebody records the paper they hold.
- **Refuse a ride because paperwork is missing.** The gap is listed instead.

## Shared rules

- IDs are text: `agency_id`, `trip_id`, `claim_id`. The other ids are text too.
- Money is whole cents (`quote_cents`). Distance is whole tenths of a mile (`miles_loaded_tenths`: 74 is 7.4 miles).
- Dates are `YYYY-MM-DD` in the agency's time zone. Exact moments are RFC 3339 with an offset, `2026-12-31T13:30:00-06:00`. Repeating clock times are `HH:MM` local, and stay at that clock time when the clocks change.
- `weekdays` are numbers, 0 is Sunday.
- `level` is `WC`, `BLS`, `ALS` or `CCT`. `priority` is `scheduled`, `urgent` (today) or `emergency`.

## API

Every address below starts with `/api/agencies/{agency_id}`. Send and receive JSON. Changes need the header `X-User-Id` with a dispatcher's `staff_id`; a crew member may send trip steps for their own trip. A field name the API does not know is an error.

Errors have one shape, with status 400, 403, 404, 409 or 500:

```json
{"error": {"code": "not_a_dispatcher", "message": "Only an active dispatcher of this agency can do that."}}
```

Where the output is `{"ok": true}`, read the trip or board again to see the result.

### Trips

| Method and address | Input | Output |
|---|---|---|
| `POST /openings` | [Opening question](#opening-question) | `{"requested_ok": false, "other_times": ["2026-12-31T10:00:00-06:00"]}` |
| `POST /trips` | [Booking](#booking) | `{"trips": [Trip], "suggestions": [Suggestion]}`, one trip per leg |
| `GET /trips/{trip_id}` | | `{"trip": Trip, "events": [{"at", "actor", "kind", "detail"}]}` |
| `PATCH /trips/{trip_id}` | Any of `priority`, `level`, `pickup_at`, `appointment_at`, `destination_id`, `patient_id`, `reason`, `why_ambulance`, `payer_id`, `member_id` | `{"ok": true}` |
| `GET /trips/{trip_id}/suggestions` | | `{"suggestions": [Suggestion]}`, best first |
| `POST /trips/{trip_id}/assign` | `{"shift_id": "SHF-..."}` | `{"ok": true}`. For an emergency this is the confirmation. |
| `POST /trips/{trip_id}/unassign` | none | `{"ok": true}` |
| `POST /trips/{trip_id}/ready` | none | `{"ok": true}`. The patient on a will-call ride is ready now. |
| `POST /trips/{trip_id}/status` | `{"status": "transporting", "odometer_tenths": 10000}` | `{"ok": true}` |
| `POST /trips/{trip_id}/cancel` | `{"reason": "Patient refused", "handed_to": ""}` | `{"ok": true}`. Name a service in `handed_to` when it took the patient. |

Trip steps go in order: `booked`, `assigned`, `enroute`, `on_scene`, `transporting`, `arrived`, `completed`. The odometer is read at `transporting` and `arrived`. `cancelled` is possible until the patient is loaded.

#### Opening question

```json
{"level": "BLS", "origin_id": "PLC-CEDAR-HOME2", "destination_id": "PLC-CEDAR-CLIN1", "pickup_at": "2026-12-31T11:00:00-06:00", "weight_lb": 180}
```

#### Booking

```json
{
  "priority": "scheduled",
  "level": "BLS",
  "patient_id": "PAT-CEDAR-041",
  "caller_name": "Sample Caller",
  "caller_phone": "555-0100",
  "origin_id": "PLC-CEDAR-HOME2",
  "destination_id": "PLC-CEDAR-CLIN1",
  "pickup_at": "2026-12-31T13:30:00-06:00",
  "appointment_at": "2026-12-31T14:30:00-06:00",
  "return": {"pickup_at": "2026-12-31T16:00:00-06:00", "will_call": true},
  "reason": "Wound care that cannot be done at the home",
  "why_ambulance": "Cannot sit up, stage 4 wound",
  "payer_id": "PAY-CEDAR-MCR",
  "member_id": "TEST100041",
  "allow_duplicate": false
}
```

- Needed: `priority`, `level`, `origin_id` (or `new_origin`), `destination_id`, and unless it is an emergency, a patient. `scheduled` also needs `pickup_at`.
- Instead of `patient_id`: `"new_patient": {"name": "Avery Testwood", "birth_date": "1950-02-03", "weight_lb": 180}`.
- Instead of `origin_id`: `"new_origin": {"name": "12 Sample Lane", "kind": "scene", "address": "12 Sample Lane", "lat": 31.45, "lon": -98.2}`.
- With no `payer_id`, the insurance on the patient's file is used.

#### Trip

```json
{
  "trip_id": "TRP-26NWPCMFSBJT", "agency_id": "AGY-CEDAR", "claim_id": null,
  "repeat_id": null, "round_id": "RND-5PMDMRLDSSMQ", "leg": "out",
  "service_date": "2026-12-31", "priority": "scheduled", "level": "BLS",
  "patient_id": "PAT-CEDAR-041", "patient_name": "Casey Mockridge", "weight_lb": 279,
  "caller_name": "Sample Caller", "caller_phone": "555-0100",
  "origin_id": "PLC-CEDAR-HOME2", "origin_name": "Stone Creek Nursing", "origin_lat": 31.4411, "origin_lon": -98.1973,
  "destination_id": "PLC-CEDAR-CLIN1", "destination_name": "Westside Wound Clinic", "destination_lat": 31.4512, "destination_lon": -98.1688,
  "pickup_at": "2026-12-31T13:30:00-06:00", "appointment_at": "2026-12-31T14:30:00-06:00", "will_call": false,
  "reason": "Wound care that cannot be done at the home", "why_ambulance": "Cannot sit up, stage 4 wound",
  "payer_id": "PAY-CEDAR-MCR", "payer_name": "Medicare (sample)", "payer_kind": "medicare", "member_id": "TEST100041",
  "pcs_id": null, "auth_id": null, "auth_number": null, "auth_from": null, "auth_to": null,
  "miles_estimated_tenths": 144, "miles_loaded_tenths": null, "quote_cents": 59564,
  "status": "booked", "shift_id": null, "vehicle_name": null, "assigned_by": null, "needs_relief": false,
  "confirmed_by": null, "confirmed_at": null,
  "enroute_at": null, "on_scene_at": null, "transporting_at": null, "arrived_at": null, "completed_at": null,
  "cancelled_at": null, "cancel_reason": "", "created_at": "2026-12-30T14:45:11-06:00",
  "billing_gaps": [{"code": "pcs_missing", "message": "No valid PCS covers 2026-12-31"}],
  "projected_pickup_at": null, "projected_done_at": null, "late_minutes": 0
}
```

`auth_number` is the plan's own number for the approval that covers this ride, valid from `auth_from` to `auth_to`. Each ride of a series has it, also the way back, so a claim can name it. `null` means that no approval is on file for this ride.

A place number (`place_id`) counts within its agency. Two agencies can list the same hospital under the same number. Every other number is for one agency only.

`assigned_by` is `autopilot` or a `staff_id`. `miles_loaded_tenths` comes only from odometer readings and stays `null` when one is missing. `quote_cents` is an estimate for the caller, not a charge. The `projected_` fields are filled on the board and on one trip, not in the billing feed.

Gap codes: `patient_missing`, `payer_missing`, `member_id_missing`, `pcs_missing`, `auth_missing`, `reason_missing`, `why_ambulance_missing`, `mileage_missing`.

#### Suggestion

```json
{
  "shift_id": "SHF-FCBHWRCOAPEA", "vehicle_name": "Basic-1", "level": "BLS", "ok": true,
  "crew": [{"staff_id": "CRW-CEDAR-03", "name": "Casey Pretenda", "cert": "EMT", "cert_expires": "2027-07-20"}],
  "arrive_at": "2026-12-31T13:30:00-06:00", "late_minutes": 0, "displaces_trip_ids": [], "reasons": ["on time"]
}
```

### Board and lists

| Method and address | Input | Output |
|---|---|---|
| `GET /api/agencies` (whole address) | | `{"agencies": [Agency]}` |
| `GET /board?date=YYYY-MM-DD` | `date` is optional, today if left out | `{"agency": Agency, "now", "date", "trips": [Trip], "units": [Unit], "alerts": [Alert]}` |
| `GET /setup` | | `{"agency", "staff", "places", "vehicles", "payers", "patients", "shift_patterns"}`. With `?patients=no` the patients stay out |
| `GET /patients?q=rosa 1950` | | `{"patients": [{"id", "name", "kind", "payer_id", "member_id"}]}`, up to 30. Every word is in the name or the birth date (`kind`) |
| `POST /autopilot` | `{"on": false}` | `{"ok": true}`. When off, trips wait for a person; shifts, repeat trips and warnings carry on. |

```json
{"agency_id": "AGY-CEDAR", "name": "Cedar Fork EMS (sample)", "timezone": "America/Chicago", "autopilot": true, "book_ahead_days": 14, "plan_ahead_hours": 36, "late_warn_minutes": 10}
```

Unit (a crew in a vehicle for one shift). `level` is what the vehicle and crew can do together:

```json
{
  "shift_id": "SHF-3OPQZKPVZLJ4", "vehicle_id": "VEH-CEDAR-01", "vehicle_name": "Basic-1", "vehicle_level": "BLS", "level": "BLS", "max_weight_lb": 500,
  "crew": [{"staff_id": "CRW-CEDAR-01", "name": "Jules Exampleton", "cert": "EMT", "cert_expires": "2027-07-18"}],
  "start_at": "2026-12-30T05:00:00-06:00", "end_at": "2026-12-30T17:00:00-06:00", "service_date": "2026-12-30",
  "status": "ready", "vehicle_out": false, "vehicle_back_at": null, "note": "", "on_duty": true, "trip_ids": []
}
```

Alert. `subject_id` is a trip, shift, repeat ride or shift pattern. `severity` is `critical`, `warning` or `task`:

```json
{"alert_id": 2, "kind": "paperwork", "subject_id": "RPT-CEDAR-05", "severity": "warning", "message": "Lane Testwood, Residence 2 to Hilltop Kidney Center on 2026-12-31: No valid PCS covers 2026-12-31.", "opened_at": "2026-12-30T14:45:09-06:00"}
```

Kinds: `confirm_emergency`, `relief_needed`, `not_moving`, `no_crew`, `late`, `crew_problem`, `paperwork`.

### Repeat rides, shifts and vehicles

| Method and address | Input | Output |
|---|---|---|
| `GET /repeats` | | `{"repeats": [Repeat ride with patient_name, origin_name, destination_name, active]}` |
| `POST /repeats` | [Repeat ride](#repeat-ride) | `{"repeat_id": "RPT-..."}` |
| `POST /repeats/{repeat_id}/skip` | `{"date": "2027-01-04", "reason": "In hospital"}` | `{"ok": true}` |
| `POST /repeats/{repeat_id}/end` | `{"date": "2027-01-29", "reason": "Moved away"}`, the last day to ride | `{"ok": true}` |
| `GET /staff` | | `{"agency_id", "staff": [{"staff_id", "name", "role", "cert", "cert_expires"}]}`, everybody who works here now |
| `POST /shift-patterns` | `{"vehicle_id": "VEH-CEDAR-01", "crew": ["CRW-CEDAR-01", "CRW-CEDAR-02"], "weekdays": [1, 2, 3], "start_local": "07:00", "hours": 12, "start_date": "2027-01-04", "end_date": null}` | `{"pattern_id": "PTN-..."}` |
| `POST /shift-patterns/{pattern_id}/end` | `{"end_date": "2027-01-02"}`, the last day it makes shifts for | `{"ok": true}`. Shifts that are there already stay |
| `GET /shifts?from=2026-12-01&to=2026-12-31` | | `{"agency_id", "shifts": [{"shift_id", "vehicle_id", "vehicle_name", "vehicle_level", "base_id", "service_date", "start_at", "end_at", "status", "drop_reason", "held_for", "crew": [staff_id], "pattern_id"}]}`. All shifts that began on these days, past ones and dropped ones too |
| `POST /shifts` | `{"vehicle_id": "VEH-CEDAR-09", "crew": ["CRW-CEDAR-29"], "start_at": "2027-01-04T07:00:00-06:00", "end_at": "2027-01-04T19:00:00-06:00", "held_for": ""}`. `held_for` names an event it stands by at: the plan gives it no trips, and for an emergency it is offered last, with that reason | `{"shift_id": "SHF-..."}` |
| `POST /shifts/{shift_id}/drop` | `{"reason": "Crew sick"}` | [Plan result](#plan-result) |
| `POST /shifts/{shift_id}/crew` | `{"off_staff_id": "CRW-CEDAR-01", "on_staff_id": "CRW-CEDAR-29", "reason": "Sick"}`, either may be `""` | Plan result |
| `POST /shifts/{shift_id}/vehicle` | `{"vehicle_id": "VEH-CEDAR-09"}` | Plan result |
| `POST /vehicles/{vehicle_id}/status` | `{"status": "out_of_service", "note": "Flat tire", "back_at": null, "odometer_tenths": null, "lat": null, "lon": null}` or `{"status": "in_service"}` | Plan result |

When a vehicle stops with a patient aboard, send `odometer_tenths`, `lat` and `lon` if known. Without the odometer the loaded miles become a billing gap. Without a position the relief crew is planned to the halfway point.

#### Repeat ride

```json
{"patient_id": "PAT-CEDAR-020", "origin_id": "PLC-CEDAR-HOME1", "destination_id": "PLC-CEDAR-DIAL1", "level": "BLS", "weekdays": [1, 3, 5], "pickup_local": "06:20", "appointment_local": "07:20", "return_local": "11:20", "reason": "Dialysis three times a week for end-stage kidney disease", "why_ambulance": "Cannot sit upright, needs a stretcher", "start_date": "2027-01-04", "end_date": null}
```

#### Plan result

```json
{"repeat_trips_created": 0, "shifts_created": 0, "assigned": 4, "moved": 1, "released": 5, "unplaced": 1, "alerts_open": 9}
```

### Papers and billing

| Method and address | Input | Output |
|---|---|---|
| `POST /pcs` | `{"patient_id": "PAT-CEDAR-041", "signer_name": "Dr. Sample", "signer_role": "MD", "signed_date": "2026-12-28", "expires_date": "2027-02-26", "repeat_use": true}` | `{"pcs_id": "PCS-..."}` |
| `POST /authorizations` | `{"patient_id": "PAT-CEDAR-041", "payer_id": "PAY-CEDAR-MCR", "auth_number": "PA-TEST-1", "start_date": "2027-01-01", "end_date": "2027-02-28", "trips_allowed": 40}`, each way counts as one | `{"auth_id": "AUT-..."}` |
| `GET /billing?from=2026-12-01&to=2026-12-31` | | `{"agency_id", "from", "to", "counts": {"ready", "completed_with_gaps", "cancelled", "open", "billed"}, "trips": [Trip]}` |
| `POST /trips/{trip_id}/claim` | `{"claim_id": "CLM-1"}` | `{"ok": true}`. Completed trips only, and it cannot be changed to another claim. |

The billing feed holds every trip of the dates asked for, cancelled ones included, so each can be billed or explained. Signer roles: `MD DO NP PA CNS RN LPN SW CM DP`. A repeat-use PCS needs `MD` or `DO` and lasts at most 60 days.

## Tests

    createdb dispatch_test && createdb dispatch_sim
    TEST_DATABASE_URL=postgres://localhost/dispatch_test go test ./...      # wipes that database
    DATABASE_URL=postgres://localhost/dispatch_sim go run . simulate -days 30 -seed 1 -out report.json
    node screentest/screen.js http://127.0.0.1:8090                         # needs Playwright and a freshly seeded server

Without `TEST_DATABASE_URL`, the tests that need PostgreSQL are skipped. `simulate` needs an empty database and takes several minutes. Add `-calm` for a month without breakdowns, sick calls or cancellations.

### Results

30 simulated days, 2027-03-01 to 2027-03-30, for both sample agencies. The clocks change on March 14. Full reports are in `sim/results/`.

| Month | Agency | Trips | Breakdowns / crews out / people sick | Cancelled | Booked rides on time | Same-day rides on time | Ready call to pickup (median) | Emergencies to outside help | Turned away | Rules broken |
|---|---|---|---|---|---|---|---|---|---|---|
| 1 | AGY-MESA | 613 | 9 / 4 / 17 | 197 | 88.8% | 68.1% | 10 min | 10 | 33 | 0 |
| 1 | AGY-CEDAR | 1118 | 16 / 8 / 16 | 140 | 85.1% | 78.3% | 20 min | 6 | 20 | 0 |
| 2 | AGY-MESA | 611 | 13 / 11 / 15 | 167 | 89.9% | 74.5% | 20 min | 19 | 35 | 0 |
| 2 | AGY-CEDAR | 1063 | 8 / 7 / 10 | 156 | 91.3% | 79.7% | 15 min | 3 | 4 | 0 |
| calm | AGY-MESA | 631 | 0 / 0 / 0 | 34 | 83.1% | 61.3% | 25 min | 13 | 16 | 0 |
| calm | AGY-CEDAR | 1098 | 0 / 0 / 0 | 10 | 89% | 66.9% | 20 min | 1 | 7 | 0 |

On time means within 15 minutes. "Turned away" means nobody could go for three hours and the caller went elsewhere. The sample fleets are small and busy on purpose; most late rides follow an emergency that took their crew. Travel times in the simulation are the same estimate the planner uses plus random delay, so these figures test the logic and do not predict a real service.

Rules are checked by separate SQL every five simulated minutes, among them: no emergency on a unit without a dispatcher, no crew on two trips at once, no trip left on a dropped crew, broken vehicle or ended shift, no crew below the level or certificates a trip needs, no unstaffed or overdue trip without a warning, every repeat ride present exactly once at the right clock time, no authorization used past its limit, and a second autopilot pass that changes nothing.

## Before real use

- **Sign-in.** Alone, `X-User-Id` says who is acting but proves nothing. For real people, put it behind [`access`](../access) and set `LM_ACCESS_KEYS` to that program's `data/keys/public.txt`. Then every request needs a pass the gate signed, and a person sees and changes only the agencies in it. `/healthz` stays open. The `crew` part has no pass: give both a long random `LM_DISPATCH_KEY` and start crew with `-dispatch http://crew:KEY@127.0.0.1:8090`.
- **Travel times** are straight-line distance times 1.3 at average speeds. There is no map, traffic or live vehicle position; a unit is assumed to be at its last drop-off.
- **Addresses** typed during a call have no map lookup. The screen uses the position of the closest known place.
- **Paperwork rules** are a simple version (see `core/paper.go`). Someone who knows each payer's rules should check them.
- **Not built:** sending two units to one trip, texting or paging crews, a crew phone app, 911 call scripts, and staff vacation requests.

The Atkinson Hyperlegible fonts are under the SIL Open Font License, in `api/atkinson-next.txt` and `api/atkinson-mono.txt`.
