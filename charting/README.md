# Charting

A patient care report app for ambulance crews. It runs in a tablet's browser, keeps working with no internet, and sends its entries to a Go server later.

**Made-up data only.** Every agency, person and chart in this folder is invented. This is not ready for real patients: see [CERTIFICATION.md](CERTIFICATION.md).

## Run it

Needs Go 1.26 or newer.

    cd charting
    ./build.sh
    ./charting -sample-charts

Open <http://127.0.0.1:8090>. Sign in as `BAY-101`, `BAY-102`, `CFA-201` or `NLM-301` with PIN `246810`. Billing's sample sign-in is `BILL-1` with PIN `135791`; it reads finished charts through the addresses below and cannot use the tablet app.

| Option | What it does |
|---|---|
| `-addr 0.0.0.0:8443` | address to listen on |
| `-tls-cert`, `-tls-key` | HTTPS files. **Tablets need HTTPS** with a certificate they trust. Without it, browsers allow offline use only on the server's own computer |
| `-data DIR` | where the database goes (`data`) |
| `-agencies FILE` | your agencies file, described below |
| `-sample-charts` | adds five made-up charts |
| `-nemsis-check "python3 -I tools/check_nemsis.py --json"` | lets the server run the official NEMSIS check |
| `ACCESS_URL`, `LM_ACCESS_KEY` (settings) | the shared sign-in part and the key from `access service-key charting`. Without the key, the agencies file alone decides who may chart |

On an iPad, add the page to the Home Screen. Safari can clear a website's storage after about a week without use; Home Screen apps are kept.

## How it keeps everything

- Every entry is saved on the tablet first, then sent. An entry leaves the tablet's waiting list only after the server's stored copy has come back.
- Nothing is edited in place. Each change is a new entry that names the entries it replaces. The database refuses to change, replace or delete an entry.
- Two tablets, different fields: both are kept. Same field, different values, neither had seen the other: both are kept and shown, and a person picks. The chart cannot be finished until they do.
- Removing something needs a reason and keeps it in the history. If another tablet changed it at the same time, the app asks which is right.
- An entry the server cannot accept is kept on the tablet and in the server's `refused` list, with the reason.
- Unfinished typing is saved about a fifth of a second after the last key. After a dead battery it comes back as an entry by the person who typed it.
- Each person's entries are sent under that person's own sign-in, even on a shared tablet.

**People who leave.** With the shared sign-in, charting asks [`access`](../access) at most once a minute whether each person may still chart. Each crew member needs their `user_id` from the agencies file under **People > Names in other parts** there (part `charting`), or their dispatch `staff_id` if it is the same.

- **Removed there:** their PIN and open session stop within about a minute of the tablet's next contact, and the tablet closes their screen. What they charted before that still belongs in the chart, so their tablet can send it for 7 days. Entries made later, or sent later, are kept aside with the reason (`/refused`).
- **Only their job taken away:** they are out too, and their unsent entries wait on the tablet until they are let in again.
- **A tablet with no connection** cannot know yet. It finds out at its next contact and then remembers.
- **`access` does not answer:** its last answer stands, so a crew keeps working and a removed person stays out. Someone it never let in must wait.
- **Office sign-ins** such as `BILL-1` are used by other programs, which `access` does not know. They stop only when a person with that name is removed there.
- Every opened chart is passed on to the log in `access`.

**Locking.** Finishing a chart records exactly which entries it contains. After that, an entry changes the chart only as a correction with who, when and why, shown beside the old value. An entry from another tablet that was not in the finished chart waits as a *late entry* until someone adds it or leaves it out, with a reason. If two tablets both finish the same chart, the first one the server receives counts, and anything only the other one had becomes a late entry.

## Questions before finishing

The app points out blanks and facts that disagree, such as odometer readings that go backwards or a medication with no dose. Each question says what the chart shows and asks what happened. It gives no example answers and never mentions payment. A crew member can fill in the fact or leave it and say why in their own words; the answer travels with the chart. The level of service is never asked, because that is a billing decision.

These must be known before finishing: unit, type of service, dispatch reason, response mode, dispatched time, back in service time, patient contact, and a crew signature. NEMSIS has no way to leave the first seven blank.

The questions are in `chart/ask.go`. `TestQuestionsStayNeutral` fails if one uses words about billing, payers or medical necessity, or tells the crew what to write.

## Shared rules

- `agency_id`, `trip_id` and `claim_id` are text. This app creates `trip_id` on the tablet, like `261230-K7QF2MJ`: the date, six random characters and a check character. A ride booked in `dispatch` keeps dispatch's own ID, like `TRP-26NWPCMFSBJT`: open `/#trip=TRP-26NWPCMFSBJT` or type it when starting the chart. It never creates a `claim_id`; billing does, and can match on `agency_id` with `trip_id`.
- A trip is identified by `agency_id` **and** `trip_id` together.
- Dates are `YYYY-MM-DD`. Times are `2026-12-30T14:07:00-06:00`: local time to the minute, with its distance from UTC.
- Money would be whole cents. This app has no money fields.
- `null` means blank. Fields are always present in the output.

## Input: the agencies file

```json
{
  "sample": true,
  "agencies": [{
    "agency_id": "BAY", "name": "Bayline EMS", "state": "TX",
    "nemsis_state_id": "TX-000101", "nemsis_agency_number": "000101",
    "units": [{"unit_id": "BAY-M4", "call_sign": "Medic 4", "vehicle_number": "2104", "capability": "2207015"}],
    "crew": [{"user_id": "BAY-101", "first_name": "Jude", "last_name": "Okafor", "level": "9925007", "state_id": "900101", "pin": "246810"}]
  }],
  "billing_users": [{"user_id": "BILL-1", "first_name": "Sample", "last_name": "Biller", "agency_ids": ["BAY"], "pin": "135791"}],
  "areas": [{"zip": "77062", "city": "Houston", "state": "TX", "county": "48201"}]
}
```

`capability` is a NEMSIS eResponse.07 code and `level` an eCrew.02 code. PINs are 6 to 12 digits; the database keeps only a slow hash of them, but this file holds them in plain text, so protect it. `areas` fills in blank city, state and county boxes from a ZIP code. `sample` shows the sample sign-ins on the first screen.

## Server addresses

All answers are JSON except the NEMSIS file. Send `Authorization: Bearer TOKEN` on everything except the first two. Errors look like this, with a matching HTTP status:

```json
{"error": {"code": "not_allowed", "message": "You do not have access to that."}}
```

Codes: `sign_in` and `wrong` (401), `not_allowed` (403, or 401 when `access` no longer lets this person in), `no_answer` (503, `access` is away and never let this person in), `not_found` (404), `cannot_export` (409), `too_big` (413), `wait` (429), `server_error` (500), and `bad_json`, `missing`, `bad_date`, `bad_status` (400).

### `GET /api/v1/hello`

```json
{"app": "loaded-mile-charting", "version": "0.1.0", "sample": true, "server_time": "2026-12-30T20:56:12Z"}
```

### `POST /api/v1/sign-in`

```json
{"user_id": "BAY-101", "pin": "246810", "device_id": "tablet-5f1c2a90-1b7e"}
```

Answer. The session lasts 30 days. Five tries a minute for each `user_id`.

```json
{
  "token": "kD3...", "expires_at": "2027-01-29T20:56:12Z", "server_time": "2026-12-30T20:56:12Z",
  "user": {"user_id": "BAY-101", "name": "Jude Okafor", "role": "crew", "agency_ids": ["BAY"], "level": "9925007"},
  "agencies": [{"agency_id": "BAY", "name": "Bayline EMS", "state": "TX", "nemsis_state_id": "TX-000101", "nemsis_agency_number": "000101", "units": [], "crew": []}],
  "areas": [{"zip": "77062", "city": "Houston", "state": "TX", "county": "48201"}]
}
```

`role` is `crew` or `billing`. `POST /api/v1/sign-out` ends the session and answers `{"signed_out": true}`.

### `POST /api/v1/sync` (crew only)

Sends entries and asks for new ones. Up to 1,000 entries and 16 MB at a time.

```json
{
  "device_time": "2026-12-30T20:07:31Z",
  "events": [{
    "event_id": "7bc9e4b7-1bce-4839-91cd-31c1b9d9a5ef",
    "agency_id": "BAY", "trip_id": "261230-K7QF2MJ", "device_id": "tablet-5f1c2a90-1b7e", "user_id": "BAY-101",
    "kind": "edit", "made_at": "2026-12-30T14:07:00-06:00",
    "changes": [
      {"path": "mileage/odo_scene", "value": 48213.4, "replaces": []},
      {"path": "vitals/3f9a1c20-77ab/hr", "value": 96},
      {"path": "patient/middle_name", "value": null, "replaces": ["439b6a1b-5275-400f-b8db-1256bed73bbb"]}
    ]
  }],
  "pull": [{"agency_id": "BAY", "trip_id": "261230-K7QF2MJ", "after": 0}]
}
```

| Entry field | Meaning |
|---|---|
| `event_id` | a new lower-case UUID. Sending the same entry twice is safe |
| `kind` | `edit` before finishing, `close` to finish, `amend` for a correction |
| `made_at` | the tablet's clock when it was entered |
| `changes` | fields to set. `path` is `section/field`, or `section/item_id/field` in lists. Coded fields take the code alone, such as `"9919001"`, or a list of codes. To remove an item, set its `removed` field to the reason |
| `replaces` | the `event_id`s whose value the person was looking at |
| `includes` | `close` only: every edit that is part of the finished chart |
| `answers` | `close` only: what the crew said about facts left open |
| `reason` | `amend` only, and required |
| `settles` | `amend` only: late entries this decides on. With `changes` they are added, without they are left out |

```json
{
  "event_id": "c94991ee-86a7-4fe1-8e08-1b4ee8d0adce", "agency_id": "BAY", "trip_id": "261230-K7QF2MJ", "device_id": "tablet-5f1c2a90-1b7e",
  "user_id": "BAY-101", "kind": "close", "made_at": "2026-12-30T15:10:00-06:00",
  "includes": ["7bc9e4b7-1bce-4839-91cd-31c1b9d9a5ef"],
  "answers": [{"question_id": "missing:patient/birth_date", "question": "The patient's date of birth is blank. What is it?", "answer": "He could not tell us and had no ID"}]
}
```

```json
{
  "event_id": "11f0ab42-0c1d-4a7e-9a53-5a8c0a4e7d10", "agency_id": "BAY", "trip_id": "261230-K7QF2MJ", "device_id": "tablet-5f1c2a90-1b7e",
  "user_id": "BAY-101", "kind": "amend", "made_at": "2026-12-30T16:02:00-06:00", "reason": "Read the odometer wrong",
  "changes": [{"path": "mileage/odo_scene", "value": 48214.4, "replaces": ["7bc9e4b7-1bce-4839-91cd-31c1b9d9a5ef"]}]
}
```

Answer. `status` is `stored`, `already_stored` or `refused` (with `reason`). Entries are on the server's disk before this is sent. When `more` is true, ask again with the highest `seq` received.

```json
{
  "server_time": "2026-12-30T20:07:31.2Z",
  "results": [{"event_id": "7bc9e4b7-1bce-4839-91cd-31c1b9d9a5ef", "status": "stored"}],
  "records": [{
    "event_id": "7bc9e4b7-1bce-4839-91cd-31c1b9d9a5ef", "agency_id": "BAY", "trip_id": "261230-K7QF2MJ", "device_id": "tablet-5f1c2a90-1b7e",
    "user_id": "BAY-101", "kind": "edit", "made_at": "2026-12-30T14:07:00-06:00",
    "changes": [{"path": "mileage/odo_scene", "value": 48213.4}],
    "user_name": "Jude Okafor", "seq": 41, "received_at": "2026-12-30T20:07:31.187Z", "clock_offset_ms": -187
  }],
  "more": false,
  "ended": false
}
```

`clock_offset_ms` is the tablet's clock minus the server's when the entry arrived.

### `GET /api/v1/agencies/{agency_id}/trips`

Optional: `status=open` or `finished`, `from` and `to` (trip dates), `after_seq`. Billing sees finished trips only. **To pick up new charts and later corrections, keep the highest `last_seq` you have seen and send it as `after_seq`.**

```json
{
  "agency_id": "BAY",
  "trips": [{
    "agency_id": "BAY", "trip_id": "261228-SMPLA1", "service_date": "2026-12-28", "status": "finished", "run_number": "26-104417", "unit_id": "BAY-M4",
    "patient_initials": "D.H.", "loaded_miles": 6.4, "last_seq": 26, "needs_review": [], "same_run_as": []
  }]
}
```

`same_run_as` lists other trips with the same date and dispatch number: two patients, or one chart started twice.

`needs_review` says why nobody should rely on a chart yet. Wait until it is empty.

| Value | Meaning |
|---|---|
| `not_finished` | still being written |
| `conflicts` | two different corrections to one field |
| `late_entries_waiting` | someone must add or leave out a late entry |
| `entries_not_received` | part of the finished chart is still on a tablet |

### `GET /api/v1/agencies/{agency_id}/trips/{trip_id}`

The whole chart. Every section below is present; this example is shortened. Each read is recorded.

```json
{
  "agency_id": "BAY", "trip_id": "261228-SMPLA1", "service_date": "2026-12-28", "status": "finished", "last_seq": 26, "needs_review": [],
  "loaded_miles": 6.4, "loaded_miles_from": "odometer",
  "patient": {"last_name": "Hargrove", "first_name": "Denise", "birth_date": "1958-03-14", "sex": {"code": "9919001", "label": "Female"}, "middle_name": null},
  "vitals": [{"item_id": "bbbb01", "time": "2026-12-28T14:15:00-06:00", "sbp": 158, "dbp": 92, "hr": 96, "gcs_total": 15}],
  "finished": {
    "event_id": "c94991ee-86a7-4fe1-8e08-1b4ee8d0adce", "user_id": "BAY-101", "user_name": "Jude Okafor", "made_at": "2026-12-28T15:40:00-06:00",
    "answers": [{"question_id": "missing:patient/birth_date", "question": "The patient's date of birth is blank. What is it?", "answer": "Not known"}]
  },
  "open_questions": [{"question_id": "conflict:mileage/trip_meter", "kind": "conflict", "question": "The odometer readings are 8.7 miles apart and the trip meter says 12. Which is right?", "paths": ["mileage/odo_scene", "mileage/odo_destination", "mileage/trip_meter"]}],
  "amendments": [{
    "event_id": "7bc9e4b7-1bce-4839-91cd-31c1b9d9a5ef", "user_id": "BAY-101", "user_name": "Jude Okafor", "made_at": "2026-12-28T15:41:00-06:00", "received_at": "2026-12-28T21:41:10.371Z",
    "reason": "Read the wrong line of the odometer log",
    "changes": [{"path": "mileage/odo_end", "label": "Mileage: Odometer, end", "from": 48220.1, "to": 48220.6}]
  }],
  "late_entries": [{
    "event_id": "0a0a0a0a-0000-4000-8000-000000000000", "user_id": "BAY-102", "user_name": "Tilda Lindqvist", "made_at": "2026-12-28T15:00:00-06:00", "received_at": "2026-12-28T22:00:00.000Z",
    "decision": "left_out", "changes": [{"path": "patient/first_name", "label": "Patient: First name", "from": "Denise", "to": "Hector"}]
  }],
  "conflicts": [], "missing_events": [], "removed_items": ["vitals/bbbb09"]
}
```

- `loaded_miles` is the difference between the pickup and destination odometer readings, or the trip meter when a reading is blank. It is `null` rather than a guess when the readings go backwards.
- `decision` is `waiting`, `accepted`, `left_out` or `same_as_chart`.
- A `conflicts` item has `kind` (`two_values` or `removed_and_changed`), `path`, `label` and `versions`.

### `GET .../trips/{trip_id}/history`

`{"agency_id", "trip_id", "records": [...]}` with every entry ever made, in the `records` format above.

### `GET .../trips/{trip_id}/nemsis`

The chart as a NEMSIS 3.5.1 EMSDataSet XML file. Answers 409 `cannot_export` until the chart is finished and `needs_review` is empty.

### `GET .../trips/{trip_id}/nemsis/check`

Runs the official check. When the checker is not set up or fails to run, `checked` is `false` and `passed` is `null`; it never reports a pass that did not happen.

```json
{
  "nemsis_version": "3.5.1.251001CP2", "checked": true, "passed": true, "reason": "",
  "report": {
    "passed": true, "structure_errors": [], "rule_errors": [],
    "rule_warnings": [{"rules": "national", "rule_id": "nemSch_example", "message": "Race should be recorded when Patient Evaluation/Care is \"Patient Evaluated and Care Provided\"."}],
    "rules_applied": {"national": 114}
  }
}
```

### `GET /api/v1/agencies/{agency_id}/refused`

```json
{"agency_id": "BAY", "refused": [{"received_at": "2026-12-30T20:07:31.187Z", "synced_by": "BAY-101", "reason": "there is no field \"patient/nothing\"", "entry": {}}]}
```

## NEMSIS

    tools/fetch_nemsis.sh
    pip install lxml saxonche
    python3 -I tools/check_nemsis.py --self-test
    ./charting samples -out /tmp/samples
    python3 -I tools/check_nemsis.py /tmp/samples/*.xml

`fetch_nemsis.sh` downloads one exact version of the public files and refuses anything else. The check uses their schemas (structure) and national Schematron file (business rules), compiled by the official kit. `--self-test` first proves it: ten official files must pass, and two official broken files must fail. Add a state's rules with `--rules FILE.sch`.

A blank is exported as *Not Recorded* when it could have been known, and *Not Applicable* when it could not, such as a destination on a refusal.

Not in the XML, only in the JSON: city names (NEMSIS wants a GNIS number), free-text history, allergies and home medicines, whether the patient could sit, stand or walk, other findings, the trip meter, standing orders, whether a dose was the full protocol dose, who the certification's signer works for, whether the physician could sign, whether someone else there could have signed for the patient, reasons, answers and corrections. The date on a physician certification statement is exported as midnight, because NEMSIS wants a time there.

What certification still needs is in [CERTIFICATION.md](CERTIFICATION.md).

## Test

    go test ./...
    NEMSIS_REQUIRED=1 go test ./nemsis      # fails instead of skipping if the official files are not here
    node test/e2e.js                        # needs Playwright; run ./build.sh first
    BROWSER=webkit node test/e2e.js         # the engine iPads use

`test/e2e.js` drives the real app against the real server: a whole chart, lost internet (including an answer lost after the server saved), two tablets, a dead battery (the browser is killed mid-sentence, then 12 times at random moments) and a server killed 8 times while receiving.

These kill programs, not power. The app asks the browser and the database to flush every save to disk, but a real tablet losing power has not been tested.

## New facts for the claims side

Added on 2026-12-30 because `claims` needs them and `app/README.md` says the chart did not hold them. Each is `null` until the crew says. `app/parts/chart.go` does not read them yet.

| Chart field | Claims field |
|---|---|
| `trip.standing_order` | `call.repetitive` |
| `medications[].full_dose` | `care.medications[].full_protocol_dose` |
| `transport.pcs_received_date` | `pcs.obtained_date` |
| `transport.pcs_signer_employer` | `pcs.signer_employer` |
| `transport.pcs_signer_knows_patient` | `pcs.signer_knows_patient` |
| `transport.pcs_physician_could_sign` | `pcs.attending_physician_could_not_sign`, the other way round |
| `signatures[].others_able`, when a crew member signed for the patient | `signature.nobody_else_could_sign`, the other way round |

The app now asks about the last two when they are blank and matter. It never asks about the dose, because the question alone would hint at a higher level of service.

## Known limits

- Two tablets that both start a chart for one call make two charts. The app points this out when they share a date and dispatch number, but cannot join them. Open the first chart by its trip ID on the second tablet instead.
- People are added and removed in the agencies file, with a restart. If someone is removed while entries of theirs are still on a tablet, those entries stay on the tablet.
- Finished charts stay on the tablet, and nothing on it is encrypted by the app.
- The server's `reads` table records who opened a chart, but there is no screen for it.
- Built for Windows, macOS and Linux, but run and tested only on Linux. The app was tested in Chromium and WebKit, not on a real iPad or Android tablet.

## Folders

| Folder | Holds |
|---|---|
| `chart/` | fields, merging, locking and questions. The server and the tablet run this same code |
| `server/` | storage, sign-in, sync and outputs |
| `nemsis/`, `tools/` | the NEMSIS export and its check |
| `web/`, `wasm/` | the tablet app |
| `setup/`, `sample/` | the agencies file and made-up data |

The fonts are under the SIL Open Font License; see `web/fonts/`.

## Fields

In the chart output each section is a key. In `sync`, the same names make up the `path`. The choices for each coded field are in `chart/codes.json`.

**`trip`** (one object)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `service_date` | Trip date | date | not exported |
| `run_number` | Dispatch number | text | eResponse.03 |
| `unit` | Unit | `unit_id` | eResponse.13 |
| `service_type` | Type of service requested | `{code, label}` | eResponse.05 |
| `dispatch_reason` | Reason given by dispatch | `{code, label}` | eDispatch.01 |
| `response_mode` | How the unit responded | `{code, label}` | eResponse.23 |
| `standing_order` | Part of a standing order or repeat schedule | `{code, label}` | not exported |
| `response_details` | Response details | list of `{code, label}` | eResponse.24 |
| `emd` | Emergency medical dispatch done | `{code, label}` | eDispatch.02 |
| `delay_dispatch` | Dispatch delay | list of `{code, label}` | eResponse.08 |
| `delay_response` | Response delay | list of `{code, label}` | eResponse.09 |
| `delay_scene` | Scene delay | list of `{code, label}` | eResponse.10 |
| `delay_transport` | Transport delay | list of `{code, label}` | eResponse.11 |
| `delay_turnaround` | Turnaround delay | list of `{code, label}` | eResponse.12 |

**`crew`** (a list; each item also has `item_id`)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `user_id` | Name | `user_id` | eCrew.01 |
| `level` | Certification | `{code, label}` | eCrew.02 |
| `roles` | Role on this trip | list of `{code, label}` | eCrew.03 |

**`times`** (one object)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `call_received` | Call received | time | eTimes.01 |
| `dispatched` | Unit dispatched | time | eTimes.03 |
| `en_route` | En route | time | eTimes.05 |
| `at_scene` | Arrived on scene | time | eTimes.06 |
| `at_patient` | Reached the patient | time | eTimes.07 |
| `left_scene` | Left the scene | time | eTimes.09 |
| `at_destination` | Arrived at destination | time | eTimes.11 |
| `transfer_of_care` | Handed over care | time | eTimes.12 |
| `available` | Back in service | time | eTimes.13 |

**`patient`** (one object)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `last_name` | Last name | text | ePatient.02 |
| `first_name` | First name | text | ePatient.03 |
| `middle_name` | Middle name | text | ePatient.04 |
| `birth_date` | Date of birth | date | ePatient.17 |
| `sex` | Sex | `{code, label}` | ePatient.25 |
| `age` | Age, if date of birth is not known | number, 1 to 120 | ePatient.15 |
| `age_units` | Age counted in | `{code, label}` | ePatient.16 |
| `race` | Race and ethnicity | list of `{code, label}` | ePatient.14 |
| `weight_kg` | Estimated weight | number, 0.1 to 999.9, up to 1 decimals, kg | eExam.01 |
| `address` | Home street address | text | ePatient.05 |
| `home_zip` | ZIP code | `77062` or `77062-1234` | ePatient.09 |
| `home_city` | City | text | not exported |
| `home_state` | State | `TX` | ePatient.08 |
| `home_county` | County FIPS code | `48201` | ePatient.07 |
| `phone` | Phone | `281-555-0142` | ePatient.18 |

**`coverage`** (one object)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `payment_method` | Coverage the patient reported | `{code, label}` | ePayment.01 |
| `payer_name` | Name on the card | text | ePayment.10 |
| `member_id` | Member number | text | ePayment.18 |
| `group_id` | Group number | text | ePayment.17 |
| `relationship` | Patient's relationship to the insured | `{code, label}` | ePayment.22 |

**`situation`** (one object)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `complaint` | Chief complaint, in the patient's words | text | eSituation.04 |
| `onset` | Symptoms began | time | eSituation.01 |
| `last_known_well` | Last known well | time | eSituation.18 |
| `symptom` | Main symptom | `{code, label}` | eSituation.09 |
| `other_symptoms` | Other symptoms | list of `{code, label}` | eSituation.10 |
| `impression` | Primary impression | `{code, label}` | eSituation.11 |
| `other_impressions` | Other impressions | list of `{code, label}` | eSituation.12 |
| `acuity` | Condition when first seen | `{code, label}` | eSituation.13 |
| `body_area` | Body area of the complaint | `{code, label}` | eSituation.07 |
| `organ_system` | Organ system | `{code, label}` | eSituation.08 |
| `possible_injury` | Possible injury | `{code, label}` | eSituation.02 |
| `injury_cause` | Cause of injury | list of `{code, label}` | eInjury.01 |
| `triage_high` | Trauma criteria, high risk | list of `{code, label}` | eInjury.03 |
| `triage_moderate` | Trauma criteria, moderate risk | list of `{code, label}` | eInjury.04 |
| `cardiac_arrest` | Cardiac arrest | `{code, label}` | eArrest.01 |
| `barriers` | Barriers to care | list of `{code, label}` | eHistory.01 |
| `substance_use` | Alcohol or drug use signs | list of `{code, label}` | eHistory.17 |
| `history` | Medical history | text | not exported |
| `allergies` | Allergies | text | not exported |
| `home_medications` | Medicines taken at home | text | not exported |
| `patients_at_scene` | Patients at the scene | `{code, label}` | eScene.06 |
| `mass_casualty` | Mass casualty incident | `{code, label}` | eScene.07 |
| `triage_class` | Triage class | `{code, label}` | eScene.08 |
| `first_unit` | First EMS unit on scene | `{code, label}` | eScene.01 |
| `protocol` | Protocol used | `{code, label}` | eProtocols.01 |

**`arrest`** (one object)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `cause` | Cause of the arrest | `{code, label}` | eArrest.02 |
| `attempted` | Resuscitation by EMS | list of `{code, label}` | eArrest.03 |
| `witnessed` | Witnessed by | list of `{code, label}` | eArrest.04 |
| `aed_before` | AED used before EMS arrived | `{code, label}` | eArrest.07 |
| `cpr_type` | CPR given | list of `{code, label}` | eArrest.09 |
| `first_rhythm` | First monitored rhythm | `{code, label}` | eArrest.11 |
| `rosc` | Return of circulation | list of `{code, label}` | eArrest.12 |
| `time` | Time of arrest | time | eArrest.14 |
| `stopped_reason` | Why CPR stopped | `{code, label}` | eArrest.16 |
| `rhythm_at_destination` | Rhythm at destination | list of `{code, label}` | eArrest.17 |
| `ended` | How the arrest ended | `{code, label}` | eArrest.18 |
| `first_cpr` | Who started CPR | `{code, label}` | eArrest.20 |
| `first_aed` | Who applied the AED | `{code, label}` | eArrest.21 |
| `first_shock` | Who gave the first shock | `{code, label}` | eArrest.22 |

**`vitals`** (a list; each item also has `item_id`)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `time` | Time taken | time | eVitals.01 |
| `sbp` | Systolic | number, 0 to 500, mmHg | eVitals.06 |
| `dbp` | Diastolic | number, 0 to 500, mmHg | eVitals.07 |
| `hr` | Heart rate | number, 0 to 500, /min | eVitals.10 |
| `rr` | Breathing rate | number, 0 to 300, /min | eVitals.14 |
| `spo2` | SpO2 | number, 0 to 100, % | eVitals.12 |
| `etco2` | ETCO2 | number, 0 to 760, mmHg | eVitals.16 |
| `glucose` | Glucose | number, 0 to 2000, mg/dL | eVitals.18 |
| `temp_f` | Temperature | number, 32 to 122, up to 1 decimals, °F | eVitals.24 |
| `pain` | Pain, 0 to 10 | number, 0 to 10 | eVitals.27 |
| `avpu` | Responsiveness | `{code, label}` | eVitals.26 |
| `gcs_eye` | GCS eye | `{code, label}` | eVitals.19 |
| `gcs_verbal` | GCS verbal | `{code, label}` | eVitals.20 |
| `gcs_motor` | GCS motor | `{code, label}` | eVitals.21 |
| `rhythm` | Heart rhythm | list of `{code, label}` | eVitals.03 |
| `ecg_type` | ECG type | `{code, label}` | eVitals.04 |
| `ecg_method` | ECG read by | list of `{code, label}` | eVitals.05 |
| `gcs_qualifier` | GCS notes | list of `{code, label}` | eVitals.22 |
| `stroke_result` | Stroke screen result | `{code, label}` | eVitals.29 |
| `stroke_scale` | Stroke screen used | `{code, label}` | eVitals.30 |
| `reperfusion` | Reperfusion checklist | `{code, label}` | eVitals.31 |
| `before_arrival` | Taken before this crew arrived | `{code, label}` | eVitals.02 |

**`exams`** (a list; each item also has `item_id`)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `time` | Time | time | eExam.03 |
| `mental` | Mental status | list of `{code, label}` | eExam.19 |
| `skin` | Skin | list of `{code, label}` | eExam.04 |
| `lung_side` | Lung finding side | `{code, label}` | eExam.22 |
| `lungs` | Lungs | list of `{code, label}` | eExam.23 |
| `neuro` | Neurological | list of `{code, label}` | eExam.20 |
| `could_sit` | Could sit up | `{code, label}` | not exported |
| `could_stand` | Could stand | `{code, label}` | not exported |
| `could_walk` | Could walk | `{code, label}` | not exported |
| `notes` | Other findings | text | not exported |

**`treatments`** (a list; each item also has `item_id`)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `time` | Time done | time | eProcedures.01 |
| `procedure` | Treatment | `{code, label}` | eProcedures.03 |
| `attempts` | Attempts | number, 1 to 10 | eProcedures.05 |
| `successful` | Successful | `{code, label}` | eProcedures.06 |
| `response` | Patient's response | `{code, label}` | eProcedures.08 |
| `complications` | Complications | list of `{code, label}` | eProcedures.07 |
| `by` | Done by | `user_id` | eProcedures.09 |
| `by_role` | Role, if not this crew | `{code, label}` | eProcedures.10 |
| `before_arrival` | Done before this crew arrived | `{code, label}` | eProcedures.02 |

**`medications`** (a list; each item also has `item_id`)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `time` | Time given | time | eMedications.01 |
| `medication` | Medication | `{code, label}` | eMedications.03 |
| `dose` | Dose | number, 0.001 to 999999, up to 3 decimals | eMedications.05 |
| `dose_unit` | Dose unit | `{code, label}` | eMedications.06 |
| `route` | Route | `{code, label}` | eMedications.04 |
| `full_dose` | Full dose under the protocol | `{code, label}` | not exported |
| `response` | Patient's response | `{code, label}` | eMedications.07 |
| `complications` | Complications | list of `{code, label}` | eMedications.08 |
| `by` | Given by | `user_id` | eMedications.09 |
| `by_role` | Role, if not this crew | `{code, label}` | eMedications.10 |
| `before_arrival` | Given before this crew arrived | `{code, label}` | eMedications.02 |

**`transport`** (one object)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `contact` | Patient contact | `{code, label}` | eDisposition.27 |
| `evaluation` | Evaluation and care | `{code, label}` | eDisposition.28 |
| `crew_outcome` | What the crew did | `{code, label}` | eDisposition.29 |
| `outcome` | Transport outcome | `{code, label}` | eDisposition.30 |
| `pickup_type` | Pickup place type | `{code, label}` | eScene.09 |
| `pickup_name` | Pickup place name | text | eScene.13 |
| `pickup_address` | Pickup street address | text | eScene.15 |
| `pickup_zip` | ZIP code | `77062` or `77062-1234` | eScene.19 |
| `pickup_city` | City | text | not exported |
| `pickup_state` | State | `TX` | eScene.18 |
| `pickup_county` | County FIPS code | `48201` | eScene.21 |
| `destination_type` | Destination type | `{code, label}` | eDisposition.21 |
| `destination_name` | Destination name | text | eDisposition.01 |
| `destination_address` | Destination street address | text | eDisposition.03 |
| `destination_zip` | ZIP code | `77062` or `77062-1234` | eDisposition.07 |
| `destination_city` | City | text | not exported |
| `destination_state` | State | `TX` | eDisposition.05 |
| `destination_county` | County FIPS code | `48201` | eDisposition.06 |
| `destination_reason` | Why this destination | list of `{code, label}` | eDisposition.20 |
| `transfer_reason` | Reason for the transfer | `{code, label}` | eSituation.20 |
| `transfer_notes` | Transfer reason, as given | text | eSituation.19 |
| `moved_to_ambulance` | How the patient got to the ambulance | `{code, label}` | eDisposition.13 |
| `position` | Position during transport | list of `{code, label}` | eDisposition.14 |
| `moved_from_ambulance` | How the patient left the ambulance | `{code, label}` | eDisposition.15 |
| `method` | Vehicle used | `{code, label}` | eDisposition.16 |
| `mode` | Driving mode from the scene | `{code, label}` | eDisposition.17 |
| `mode_details` | Driving details | list of `{code, label}` | eDisposition.18 |
| `patients_in_unit` | Patients in this unit | number, 1 to 100 | eDisposition.11 |
| `final_acuity` | Condition at handover | `{code, label}` | eDisposition.19 |
| `care_level` | Highest care given under protocol | `{code, label}` | eDisposition.32 |
| `inpatient_unit` | Hospital unit receiving the patient | `{code, label}` | eDisposition.22 |
| `hospital_capability` | Hospital capability | list of `{code, label}` | eDisposition.23 |
| `prealert` | Hospital team alerted | `{code, label}` | eDisposition.24 |
| `prealert_time` | Time of the alert | time | eDisposition.25 |
| `pcs` | Physician certification statement on hand | `{code, label}` | ePayment.02 |
| `pcs_date` | Date on the statement | date | ePayment.03 |
| `pcs_signer_type` | Who signed the statement | `{code, label}` | ePayment.05 |
| `pcs_signer_last` | Signer's last name | text | ePayment.06 |
| `pcs_signer_first` | Signer's first name | text | ePayment.07 |
| `pcs_received_date` | Date the statement was received | date | not exported |
| `pcs_signer_employer` | Who the signer works for | `{code, label}` | not exported |
| `pcs_signer_knows_patient` | Signer knows the patient's condition | `{code, label}` | not exported |
| `pcs_physician_could_sign` | The physician was able to sign | `{code, label}` | not exported |

**`mileage`** (one object)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `odo_start` | Odometer, start | number, 0 to 999999.9, up to 1 decimals, mi | eResponse.19 |
| `odo_scene` | Odometer, at pickup | number, 0 to 999999.9, up to 1 decimals, mi | eResponse.20 |
| `odo_destination` | Odometer, at destination | number, 0 to 999999.9, up to 1 decimals, mi | eResponse.21 |
| `odo_end` | Odometer, end | number, 0 to 999999.9, up to 1 decimals, mi | eResponse.22 |
| `trip_meter` | Trip meter, pickup to destination | number, 0 to 9999.9, up to 1 decimals, mi | not exported |

**`narrative`** (one object)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `text` | Narrative | text | eNarrative.01 |

**`signatures`** (a list; each item also has `item_id`)

| Field | Meaning | Value | NEMSIS |
|---|---|---|---|
| `signer` | Who is signing | `{code, label}` | eOther.12 |
| `reasons` | What the signature is for | list of `{code, label}` | eOther.13 |
| `status` | Signed or not | `{code, label}` | eOther.15 |
| `relationship` | Relationship to the patient | `{code, label}` | eOther.14 |
| `last_name` | Signer's last name | text | eOther.20 |
| `first_name` | Signer's first name | text | eOther.21 |
| `user_id` | Crew member | `user_id` | not exported |
| `time` | Time | time | eOther.19 |
| `strokes` | Signature | drawing | eOther.18 |
| `others_able` | Someone else there could have signed for the patient | `{code, label}` | not exported |
| `notes` | Notes | text | not exported |
