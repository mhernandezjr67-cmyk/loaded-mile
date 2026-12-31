# Intake

Takes in care reports from ambulance agencies that chart in **other software** (ESO, ImageTrend, Zoll and the like), checks that none is missing, and hands each one to billing as a trip in `claims`' words. Agencies that chart in our own `charting` do not need it.

It reads NEMSIS 3 files, versions 3.4 and 3.5, which every certified charting product can export. **Made-up data only.** No real vendor has sent it a file yet.

## Try it

Needs Go 1.26 or later and PostgreSQL 14 or later with an empty database.

    export INTAKE_DB=postgres://user@127.0.0.1:5432/intake
    cd intake
    go run . demo          # five made-up agencies, each with another product
    go run . serve         # http://127.0.0.1:8330

## Three ways in

| Way | For |
|---|---|
| **The NEMSIS web service**, `POST /nemsis` | Products already send to their state this way. Give the vendor our address, a user name and a password |
| **A folder**, `serve -drop FOLDER` | Products that drop files on a file server. One folder for each `agency_id`. A file is read once it has been still for a minute, then moved to `done` or `problems` with a receipt beside it |
| **By hand** | The **Files** page, or `intake load AGENCY FILE...`. A zip works too |

A file counts for the agency whose state number is inside it (`dAgency.02`). A file sent for the wrong agency is refused.

## What it does with a report

- **Every fact keeps its place in the file**: the element, the line and the value, so a biller can look it up.
- **What a report does not say stays empty.** Nothing is guessed. `claims` or a person asks.
- **A question stops a trip** only when the claim could be wrong without an answer: times that run backwards, a crew number nobody knows, a nursing home that may or may not be a skilled one, one trip charted twice. An answer needs a name and what it rests on.
- **One answer settles every trip it fits.** Say once what a building is or who has a crew number.
- **A corrected report never changes billing by itself.** If billing already has the trip and a fact changed, a person sees both values and decides. If only the narrative changed, nothing happens.
- **Two patients in one ambulance** are put together, whichever report comes first.
- **Social Security and driver's license numbers are removed** before anything is kept.
- **Missing reports.** Send the run list from dispatch every day. Every run ends with a report, a reason, or a place on the late list.

## For the other parts

**`app` can read intake today, with no change.** Intake answers at the same addresses as `charting` (`/api/v1/sign-in`, `/api/v1/agencies/{id}/trips`, `.../trips/{trip_id}`) and in the same shape. Tried with the app's own client. `coding` reads that shape too. What `app` still needs: it knows one charting address, so an agency must be able to name its own.

That shape has no room for a second insurance, an authorization, the reasons on a certification, or whether the patient could sit, when the report says so. They are in [`feed`](#get-v1agenciesidfeed), which `app` could read instead.

| Part | What to know |
|---|---|
| `access` | Needs intake on its list of parts. Reading asks `trips.look`, changing asks `trips.work`. Agencies' settings and programs need `trips.work` for every agency. `/healthz`, `/nemsis` and `/api/v1/` have their own sign-in and must stay reachable without a pass |
| `app` | `relations` in `parts/chart.go` counts an uncle as someone who may sign, but not a **wife**, sister, brother or "other relative". Intake counts all relatives alike |
| `claims` | Procedure names are the official short names, such as `Vital signs, NOS`. Put those on the agency's `als_procedures` and `bls_procedures`, or every trip with one is held |
| `charting` | Its NEMSIS file leaves out whether the patient could sit, stand and walk. NEMSIS has a place for it: `ePayment.41` |
| `world` | Its charts carry the winter offset `-06:00` all year. Read by the real clock, summer trips are an hour later and 76 of 3,000 fall on another day |

## In

IDs are text named `agency_id` and `trip_id`. Dates are `YYYY-MM-DD`. There is no money here. An unknown field is an error, and every error is `{"code": "...", "error": "..."}`.

### Set up agencies: `intake setup agencies.json`

```json setup
{"agencies": [{
  "agency_id": "BAY", "name": "Bayline Sample EMS", "state": "TX", "state_numbers": ["900001"], "time_zone": "America/Chicago",
  "late_after_hours": 24, "wait_hours": 0,
  "als_calls": ["2301021"], "form_assigns": true, "form_releases": true,
  "custom": {"charted_miles": "eResponse.C01"},
  "staff": [{"numbers": ["880001", "E-17"], "name": "Ana Ruiz", "level": "9925007"}],
  "places": [{"codes": ["H1"], "name": "Sample Regional Hospital", "kind": "hospital", "address": {"street": "100 Main St", "city": "Houston", "state": "TX", "zip": "77002"}}]
}]}
```

| Field | Meaning |
|---|---|
| `state_numbers` | The agency's numbers with its state, as its files say them |
| `late_after_hours` | When a missing report counts as late. 24 when left out |
| `wait_hours` | Hold clear trips this long in case a correction comes. 0 when left out |
| `als_calls` | Dispatch reasons (NEMSIS `eDispatch.01`) that its own protocol answers with ALS |
| `form_assigns`, `form_releases` | What the agency's signature form says |
| `custom` | Elements only its product has, by what they mean: `charted_miles`, `standing_order`, `under_physician_care`, `pcs_received_date` or `dispatch_trip_id` |
| `staff`, `places` | Optional. An agency's own NEMSIS file (DEMDataSet) fills both |
| `kind` | `hospital`, `skilled_nursing`, `custodial_facility`, `dialysis_center`, `hospital_dialysis`, `physician_office`, `diagnostic_site`, `residence`, `scene` or `transfer_point` |

`PUT /v1/agencies/{id}` takes the same object without the lists. `PUT .../staff` takes `{"staff": [...]}` and `PUT .../places` takes `{"places": [...]}`.

### `PUT /v1/agencies/{id}/runs`

The run list. Sending it twice changes nothing.

```json runs
{"runs": [{"run_number": "2026-004411", "unit": "M3", "date": "2026-12-30", "sent_at": "2026-12-30T14:05:00-06:00", "trip_id": "", "cancelled": false, "note": ""}]}
```

`trip_id` is the id our `dispatch` gave the run. The trip then keeps it. Otherwise the id is the agency and the report's own number, such as `BAY-26-000123`. It never changes.

### `POST /v1/agencies/{id}/files?name=export.xml`

The body is the file. The answer has a receipt for each file:

```json receipt
{"files": [{"file_id": "f-5a2cce9b0b13443af37a", "handle": 208, "agency_id": "BAY", "name": "export.xml", "kind": "EMSDataSet", "software": "Pretend Charting Co", "taken": true, "code": "ok", "faults": [],
  "reports": [{"report_number": "26-000123", "uuid": "0b1c...", "result": "new", "version": 1, "trip_id": "BAY-26-000123", "status": "released"}]}]}
```

`code`: `ok`, `repeated`, `broken`, `refused`, `no_agency` or `not_allowed`. `result`: `new`, `corrected`, `repeated` or `refused`. `faults` name a line, an element and what is wrong.

### `POST /nemsis`

The web service the NEMSIS project describes: `SubmitData`, `RetrieveStatus` and `QueryLimit`, SOAP 1.1. Vendors use the project's own description file with our address.

| Code | When |
|---|---|
| `1`, `5` | Taken. `5` when one of our people has to answer something. The sender need do nothing |
| `101` | Some reports taken, others not. The answer names the lines |
| `-11` | Already here |
| `-12`, `-16` | Broken XML, or no report that can be used |
| `-1`, `-3` | Wrong sign-in, or an agency this sender may not send for |
| `-4`, `-5`, `-20`, `-30` | A wrong value, a wrong combination, our own fault, too large (64 MB) |

Files are not checked against the full NEMSIS schema or a state's rules. The state does that.

### `POST /v1/agencies/{id}/trips/{trip_id}/answers`

```json answer
{"action": "set", "code": "birth_date", "text": "", "field": "patient.birth_date", "value": "1950-05-05", "basis": "Driver's license, seen by the station chief"}
```

| `action` | Does |
|---|---|
| `set` | Sets a fact. `field` is its place in `claims`' trip. For a building send `place` and for a crew number `person`, as in the setup file, instead |
| `keep` | It is right as it is |
| `set_aside`, `bring_back` | Do not bill this trip, or do after all |
| `send_change`, `refuse_change` | For a trip that changed after billing got it |

### Programs that sign in

`POST /v1/programs` with `{"username": "eso-1", "name": "Their product", "kind": "sender", "agency_ids": ["BAY"]}` answers with a password, shown once. `kind` is `sender` for `/nemsis` or `reader` for the addresses like `charting`'s. `POST /v1/programs/{username}/stop` ends it at once.

## Out

### `GET /v1/agencies/{id}/feed?after=0`

What billing reads: every trip that may go on, in order. Lines are only added.

```json feed
{"lines": [{"seq": 1, "trip_id": "BAY-26-000123", "kind": "new", "at": "2026-12-31T12:00:00Z", "doc": {
  "trip": {"agency_id": "BAY", "trip_id": "BAY-26-000123", "date_of_service": "2026-12-30", "outcome": "transported"},
  "report_number": "26-000123", "report_version": 1, "run_number": "2026-004411", "incident_number": "I-9", "unit": "M3",
  "billable": true, "why_nobody_was_carried": "", "emergency": true, "payment_method": "medicare", "phone": "432-555-0100",
  "complaint": "", "narrative": "", "certified_reasons": null, "questions": [],
  "sources": {"date_of_service": [{"element": "eTimes.09", "title": "Unit Left Scene Date/Time", "value": "2026-12-30T14:31:00-06:00", "line": 53, "how": "the day the unit left with the patient"}]}}}],
 "next": 1, "more": false}
```

`kind`: `new`, `changed` (with `differences`: `field`, `was`, `now`) or `withdrawn` (with `reason`). `trip` is the trip in [`claims`' own words](../claims/README.md), shortened here. Insurance is what the crew wrote and has not been checked: `coverage` does that.

### Everything else

| Address | Gives |
|---|---|
| `GET /v1/agencies/{id}/summary` | Counts of runs, trips and questions. Each group adds up to its total |
| `GET .../trips?status=&find=&offset=&limit=` | `trips` and `total`. Status: `waiting`, `ready`, `released`, `changed` or `set_aside` |
| `GET .../trips/{trip_id}` | One trip: chart, sources, questions, answers, versions and everything that happened |
| `GET .../runs?state=late` | Runs by state: `reported`, `late`, `not_yet_due`, `excused` or `cancelled`. `POST .../runs/excuse` takes `run_key` and `reason` |
| `GET .../messages` | The daily note about missing reports. Nothing sends it yet |
| `GET .../files`, `.../files/{file_id}` | Files that came, and one as it was kept |

## Run it for real

- `ops` starts it as it is: `DATABASE_URL`, `ADDR` and `DATA_DIR` work too, and the folder for files is then `DATA_DIR/drop`.
- `LM_ACCESS_KEYS` names the key file of `access`. Without it the screen opens only on the computer it runs on.
- `/nemsis` and `/api/v1/sign-in` answer only over HTTPS, or from the same computer. Behind a proxy use `-behind-https`; the proxy must set `X-Forwarded-Proto` itself.
- Reports, the feed and the log can not be changed in the database. Back up the whole `intake` schema.

## Test it

    go test ./...
    INTAKE_TEST_DB=postgres://... go test -p 1 ./...     # also what needs PostgreSQL. It empties that database
    NEMSIS_SAMPLES=folder go test ./care                 # the NEMSIS project's own sample files
    INTAKE_DB=postgres://... go run . trial -calls 50000  # an empty database

### Results, 2026-12-31

**50,000 made-up calls** in the styles of five products, sent through the real web service by eight senders at once, in any order, with duplicates, corrections, shared ambulances, broken reports and calls nobody charted. The program never sees the answer key. On a machine with 2 processors:

| | Result |
|---|---:|
| Reports, files | 50,568 in 25,204 |
| Facts right, of those compared | 1,290,054 of 1,290,054 |
| Good reports that became one trip each | 50,084 of 50,084 |
| Trips with exactly the right questions | 50,084 of 50,084 |
| Handed on when clear, held when not | 49,132 of 49,132 |
| Trips charted twice, both handed on | 0 of 476 pairs |
| Corrections that matter, held for a person | 997 of 997 |
| Corrections that change nothing, let through | 510 of 510 |
| Missing reports found, and none falsely | 1,934 of 1,934 |
| Speed | 146 reports a second |

The same hand wrote the exports and the program, so real files will do worse. These checks do not share that weakness:

- **Our own charts.** 3,000 charts of `charting`, exported by its own code and read by intake, against `app`'s own reading of the same charts. Read through the shape of `charting`, every fact the file carries is the same but for: 310 reasons why a patient could not sign and 8 crew levels that only intake finds, 18 towns that need a ZIP the chart does not have, and 2 trips that left after midnight, which intake puts on the new day. `tools/crosscheck` repeats it.
- **The official samples.** All 726 sample reports of the NEMSIS project, versions 3.4 to 3.5.1, are read, and `claims` can read each result.
- **The official description of the web service**, with an independent SOAP client (`zeep`): every answer fits it, for good, repeated, broken and refused files.
- **`app` and `coding`, unchanged**, read made-up reports from intake over the network.
- **Killed 11 times** while 678 files came in: nothing lost, nothing twice.
- **1.8 million broken files** made by a fuzzer: no crash.

## Choices made

- **The day of service is the day the unit left with the patient**, in the agency's own time.
- **"Intravenous" goes on as `iv_push`**, as `app` does. NEMSIS has no word for push or drip. A dose per minute or hour counts as a drip. Whether a dose was a full one stays open, and nobody is asked, because the question would hint at a higher level.
- **Cities come from the ZIP.** NEMSIS writes a number from the Geological Survey. The list of ZIPs is from the npm package `zipcodes` ([license](care/ZIPS-LICENSE)).
- **The same report number with another name is not taken for a correction.** Both wait, because it could be one trip or two.
- **A crew signature stays a crew signature.** Intake never says that nobody else could sign.
- **The certification's signer works for nobody** as far as intake knows. NEMSIS has no place for it.

## Not there yet

- A real vendor's export. Ask the first agency for 50 reports with the names taken out, and its DEMDataSet.
- Reports from products with no NEMSIS export. `migrate` reads spreadsheets.
- Sending the daily note. `gateway` could.
- NEMSIS 3 only. Nothing of version 2.
