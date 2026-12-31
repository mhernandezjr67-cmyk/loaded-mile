# Approvals

Asks private plans to approve planned ambulance rides **before** they are driven. A ride driven without the approval its plan wants is refused, and nobody can put that right later.

`dispatch` knows the rides, and `coverage` knows how to ask a plan by computer (278). Neither knows the diagnosis, the full addresses or the physician's certification. This part lists the rides that still need a plan's yes, fills in what is known, and shows a person what is missing. When that person says so, it asks the plan and writes the number into `dispatch`.

**It never asks by itself.** Every question goes because a named person pressed the button. Made-up data only, and there is no live mode.

Medicare's program for repeating rides is the `series` part. Medicaid takes these from the hospital or nursing home on its own form. Neither is asked from here.

## Run it

Needs Go 1.26 or newer, and `dispatch` and `coverage` running.

    go run . serve -config approvals.example.json      # then open http://127.0.0.1:8997

| Setting | Meaning |
| --- | --- |
| `test` | Must be `true` |
| `dispatch_url`, `dispatch_user` | Where dispatch is, and the name for reading its billing list (`billing`) |
| `dispatchers` | For each agency, the staff ID of the dispatcher in whose name an approval is written. Dispatch takes it from nobody else. Left out: `DSP-` and the agency's ID |
| `coverage_url` | Where coverage is |
| `app_setup` | The joined program's `setup.json`: the agencies, their plans, and whether a plan wants approvals (`authorization_for_non_emergency`) |
| `days_ahead`, `every` | How far ahead to look (30), and how often (`2m`) |

Without a config file, and with `LM_TEST` set, it takes `DISPATCH_URL`, `COVERAGE_URL` and `APP_SETUP`. When something is missing it still opens and says what.

`-data` or `DATA_DIR` is where `approvals.json` is kept: the questions, and what people typed in. With `LM_ACCESS_KEYS` people need `bills.look` to read and `bills.work` to change anything, and other programs use `LM_APPROVALS_KEY`. With `LM_TRIAL` it asks nobody.

## How it works

1. **Which rides.** Planned, not cancelled, and without an approval in dispatch, when dispatch says one is missing or the plan's contract wants one.
2. **One question for a series.** All rides of one patient between the same two places in the next 30 days go in one question. Rides booked later make a new one.
3. **What is typed in is kept,** finished or not: the patient's facts for the next time, and a place's address for everybody who rides there.
4. **Asking.** The question is saved before it goes. If the answer is lost or the program dies, the same question is sent again under the same number, and coverage never asks the plan twice.
5. **The plan's answer.** An approval goes into dispatch, which ties it to the rides. When the plan is still looking, or the answer is not clear, it is asked once a day where the request stands, if it answers that by computer. A person can always enter what the letter or the phone call says. After a no, the rides are back on the list and may be asked about again.

What must be there before anything goes: name, birth date, sex, member number, 1 to 12 diagnosis codes, why an ambulance is needed, both addresses, and a signed certification that says so. For more than two rides it may be at most 60 days old at the first one.

## JSON interface

IDs are text, miles are tenths, dates are `YYYY-MM-DD`. Errors are `{"code", "message"}`: 403 not allowed, 404 no such thing, 409 somebody was faster, 422 something is missing or another part refused, 503 try again.

| Call | In | Out |
| --- | --- | --- |
| `GET /v1/work` | | `{"series": [Series], "requests": [Request], "dispatch_read_on", "dispatch_trouble"}` |
| `POST /v1/look` | | The same, after reading dispatch again now |
| `GET /v1/series/{series_id}` | | `{"series", "patient", "places"}` |
| `PUT /v1/series/{series_id}` | `{"by", "patient", "places"}`, as they came | The same, with what is still `missing` |
| `POST /v1/series/{series_id}/ask` | `{"by": "Dana Whitlow"}` | The request |
| `GET /v1/requests/{request_id}` | | The request |
| `POST /v1/requests/{request_id}/decision` | `{"by", "decision": "approved", "number": "PA77", "valid_from", "valid_to", "reason": "Letter of June 3"}`. `decision` can also be `denied` or `never_arrived` | The request |
| `GET /healthz` | | `{"ok": true, "test": true}` |

```json
{"series_id": "ser-94ee7ba8776f9240", "agency_id": "BAY", "patient_id": "PAT-EKU5TPV4G42N", "patient_name": "Pat Sample", "payer_id": "ADV", "payer_name": "Live Oak Advantage",
 "level": "BLS", "trip_ids": ["TRP-KNDMBKR34ZZL", "TRP-O6DZJ6IHX6GW"], "from_date": "2026-06-17", "to_date": "2026-06-17", "round_trip": true, "loaded_miles_tenths": 119,
 "places": [{"place_id": "HOME", "name": "Oak Meadow Nursing"}, {"place_id": "DIAL", "name": "Sample Dialysis"}], "reason": "Cannot sit upright, needs a stretcher", "missing": ["the birth date"]}
```

A request's `status` is `asking` (on its way), `not_sent` (coverage refused it, see `why`), or coverage's own word: `approved`, `denied`, `not_needed`, `pending`, `needs_person`, `unsure`, `never_arrived`. `in_dispatch` says that dispatch has the number.

## Tests

`go test ./...` uses the real `dispatch` with its database and the real `coverage`, with a made-up plan behind it. It loses answers, kills and restarts the desk at the worst moments, and has eight people press the button at once: the plan is asked once, and dispatch has one number. It needs PostgreSQL 16 or newer.

## Limits

- **The number reaches the claim for the first ride only.** `coverage` shows an approval for the one trip it was asked about. For the other rides it is in `dispatch`, and `app` does not read it there (`together/FOUND.md` 18).
- **Dispatch does not say** a patient's birth date, sex or address, nor what a certification on file says. They are typed in here once.
- **Diagnosis codes** are checked for their shape, not against the official list. The `coding` part can do that.
- Which facts each plan wants was not checked with any plan.
- `access` does not list this part yet. `ops` starts it by the file `ops.json` here, and hands it the keys of `dispatch` and `coverage` (`LM_DISPATCH_KEY`, `LM_COVERAGE_KEY`).
