# Series

For patients who ride by ambulance again and again, such as to dialysis three times a week. Medicare wants to approve such rides ahead (its program is called RSNAT). This part

- notices when rides have become repeating under Medicare's rule,
- says for every ride whether it may be billed, and with which number,
- counts rides against the approval, because one approval holds 80 one-way rides at most,
- prepares the next request, with what is still missing,
- and lists what must be renewed, and by when.

People work with it on a screen: what to do, by date, and a page for each patient. Rides come from `dispatch`.

A dialysis patient takes about 26 one-way rides a month. One late signature or one forgotten request stops the pay for all of them, and a missing signature cannot be made up later.

It sends nothing: a person sends the request. All data is made up. `compliance` and `claims` check each claim as before.

## Run it

```
go run ./cmd/series check -in testdata/cases.json
go run ./cmd/series serve -data ./data      # then open http://127.0.0.1:8990
go test ./...
```

`serve` listens on 127.0.0.1:8990 (`-addr` changes it), only on this computer. `DATA_DIR` can name the folder instead of `-data`. IDs are text, dates are `YYYY-MM-DD`. A field this page does not name is an error.

## The screen

- **`/`**: everything to do, late things first, and every patient with repeating rides: claims on hold, rides without a physician's statement, and what is left of the approval.
- **`/patients/{agency_id}/{patient_id}`**: the rides one by one, the approvals, and forms for what came or went: a request was sent, Medicare's letter, a physician's statement, a medical record, facts about the patient. Below is who wrote down what.
- **`/patients/{agency_id}/{patient_id}/request`**: the next request as a page to print, with Medicare's fax number and the papers to attach.
- **`/agencies/{agency_id}`**: the agency's facts for the request.

## Rides from dispatch: `POST /v1/dispatch`

Send the answer of dispatch's `GET /billing?from=...&to=...` as it is. Ask for planned days too, 90 ahead for example. Only planned Medicare trips at the levels `BLS` and `ALS` are taken. The same list can be sent again and again; only what is new or changed is written down. A trip that got another patient, payer or level, or was cancelled, stops counting. A trip that is simply missing from a later list stays as it was.

```json
{"trips": 84, "new_rides": 84, "changed_rides": 0, "unchanged_rides": 0, "not_medicare_or_not_planned": 0, "new_patients": 2}
```

Of a new patient, dispatch gives the name and member number. The birth date and the physician's details are typed in once.

## May this trip be billed? `GET /v1/rides/{agency_id}/{trip_id}`

One entry of `rides`, as below. 404 means the trip is not a planned Medicare trip we know. `GET /v1/cases?agency_id=BAY` gives everything on file in the form of the answer below.

## Write things down by program: `POST /v1/entries`

```json
{"entries": [{"by": "Dana Whitlow", "kind": "record", "agency_id": "BAY", "patient_id": "P1",
  "data": {"document_id": "DOC-7", "date": "2026-12-10", "what": "Nursing assessment", "from_clinician": true}}]}
```

`kind` is `agency`, `patient`, `ride`, `certification`, `record` or `request`, and `data` is that object as described below. An entry with an ID that is already there takes its place. All entries of one call are saved, or none. The answer is `{"saved": 1}`.

Everything is in `entries.jsonl`, on disk before anybody is told it is saved (`at` is the time). A last line cut short by a crash is dropped, since nobody was told it was saved. Any other damage stops the start.

## Ask without saving: `POST /v1/series`

Up to 2000 patients at once. `as_of` may be left out; then it is today in Texas. **Send every ride of the course of treatment, planned ones too**, or the counts are wrong. A longer example is in [testdata/cases.json](testdata/cases.json).

```json
{"as_of": "2026-12-30", "cases": [{
  "agency": {"agency_id": "BAY", "name": "Bayline Made-up Ambulance", "npi": "1000000004", "address": "1 Sample Road, Houston, TX 77001",
    "contact_name": "Dana Whitlow", "contact_phone": "555-0100", "garaged_state": "TX", "institution_based": false, "under_fraud_review": false},
  "patient": {"patient_id": "P1", "last_name": "Pickering", "first_name": "Dale", "birth_date": "1944-07-15", "medicare_number": "0EG4TE5MK71",
    "railroad_medicare": false, "medicare_advantage": false, "chronic": true},
  "rides": [{"trip_id": "T007", "service_date": "2026-12-21", "pickup_time": "05:30", "from": "HOME-9", "to": "DIAL-2", "hcpcs": "A0428",
    "scheduled": true, "status": "done", "other_supplier": false}],
  "certifications": [{"document_id": "PCS-1", "signed_date": "2026-12-11", "signer_name": "Dr. Ina Sample", "signer_role": "attending_physician",
    "credentials": "MD", "signer_npi": "1000000012", "signer_address": "2 Clinic Street, Houston, TX 77002"}],
  "records": [{"document_id": "DOC-7", "date": "2026-12-10", "what": "Dialysis unit's nursing assessment", "from_clinician": true}],
  "requests": [{"request_id": "R1", "hcpcs": "A0428", "start_date": "2026-12-21", "rides_requested": 36, "sent_date": "2026-12-16",
    "decision": "affirmed", "decided_date": "2026-12-22", "unique_tracking_number": "UTN00000000001",
    "approved_from": "2026-12-21", "approved_to": "2027-02-18", "rides_approved": 36, "reason": ""}]
}]}
```

| Field | Meaning |
|---|---|
| `rides` | One way each. A round trip is two. `from` and `to` are any fixed name for the place |
| `status` | `done`, `planned` or `cancelled` |
| `scheduled` | Booked ahead. Others do not count |
| `other_supplier` | Another ambulance company drove. It counts toward the first three round trips |
| `signer_role` | As in `claims`. Only `attending_physician` counts here |
| `from_clinician` | The paper is from the patient's doctor, nurse or facility, not from the ambulance |
| `garaged_state` | Where the ambulance is kept. It decides which Medicare office gets the request |
| `under_fraud_review` | By a Unified Program Integrity Contractor. Medicare then takes no requests |
| `chronic` | The records say it will not get better |
| `decision` | Empty while waiting, then `affirmed`, `non_affirmed` (a no), `rejected` (sent back unread) or `cancelled` |
| `approved_from`, `approved_to`, `rides_approved` | From the letter. It may be less than what was asked |

## Answer

```json
{"as_of": "2026-12-30", "results": [{
  "agency_id": "BAY", "patient_id": "P1", "as_of": "2026-12-30", "repeating": true, "repeating_since": "2026-12-14",
  "why": "Three round trips within ten days, from 2026-12-14.",
  "rides": [{"trip_id": "T007", "service_date": "2026-12-21", "billing": "approved", "unique_tracking_number": "UTN00000000001",
    "repetitive_one_way_trips_before": 6, "certification": "PCS-1", "say": "This number goes on the claim, for the ride and not for the miles."}],
  "approvals": [{"unique_tracking_number": "UTN00000000001", "approved_from": "2026-12-21", "approved_to": "2027-02-18",
    "rides_approved": 36, "rides_used": 8, "rides_planned": 28, "rides_left": 0}],
  "work": [{"what": "certification", "about": "T051", "due_date": "2027-01-27", "late": false, "say": "Get the attending physician's statement, signed before the ride of 2027-02-10."}],
  "new_request": {"kind": "initial", "hcpcs": "A0428", "start_date": "2027-02-19", "end_date": "2027-04-19", "one_way_rides": 52,
    "route": ["HOME-9 to DIAL-2", "DIAL-2 to HOME-9"], "send_to": {"name": "Novitas Solutions (JH)", "phone": "855-340-5975", "fax": "833-200-9268", "address": "PO Box 3702, Mechanicsburg, PA 17055"},
    "physician": "Dr. Ina Sample", "physician_npi": "1000000012", "physician_address": "2 Clinic Street, Houston, TX 77002",
    "attach": ["PCS-2", "DOC-7"], "missing": [], "notes": [], "ready": true}
}],
 "not_judged": [{"agency_id": "BAY", "patient_id": "P2", "error": "ride T1: status must be done, planned or cancelled"}],
 "work": []}
```

The outer `work` holds all patients' work in one list, by date, with `agency_id` and `patient_id`. `new_request` also carries `agency` and `patient` as sent, and `prior_tracking_number` when it follows a no.

| `billing` | Meaning |
|---|---|
| `free` | One of the first six one-way rides. No approval needed |
| `approved` | Bill it with `unique_tracking_number` |
| `wait` | Hold the claim. A yes can still reach back to this ride. `say` tells what is missing |
| `no_certification` | Done without a physician's statement that covers it. It cannot be made up; compliance has to look |
| `not_repeating` | From before the rides began to repeat. The usual rules count |
| `no_number` | Medicare leaves this agency out of the program. Bill without a number |

`repetitive_one_way_trips_before` is the field `claims` and `compliance` ask for.

| `what` | Due |
|---|---|
| `certification` | 14 days before the first planned ride that no physician's statement covers |
| `send_request` | 10 days before the first ride without approval: 7 for Medicare, 3 for sending |
| `chase_decision` | The 8th day after sending |
| `cancel_approval` | Today, when no more rides are planned and the approval still has some. It blocks the next ambulance company |

`kind` is `initial`, also after a request was sent back unread, or `resubmission` after a no.

## Who gets in

Alone on one computer, everybody does, and the name a person types is written down, not checked. With `LM_ACCESS_KEYS` set (the key file of `access`), only two get in:

- **People**, with a pass from the sign-in. They see the agencies where they have `bills.look` or `bills.work`, and change things only with `bills.work`. Their name comes from the pass.
- **Programs**, with the key in `LM_SERIES_KEY` (24 letters or more) as the password in the address: `http://rounds:KEY@127.0.0.1:8990`. Only they reach `/v1/...`.

`GET /healthz` and `GET /style.css` are open to everybody.

## Problems

| Status | Meaning |
|---|---|
| 401 | No pass and no key, where there is a sign-in |
| 403 | No right at that agency, or a person at a `/v1/` address. Also: the caller is a web page, or used a name other than this computer's |
| 400, 415 | Not the JSON described here |
| 404 | No such patient or trip |
| 422 | No cases, or more than 2000, or an entry with a mistake; `error` says which |
| 503 | It could not be written to disk. Nothing was saved |

A case with mistakes comes back in `not_judged` with all of them named. `GET /healthz` says the program is up.

## Where the rules come from

Read in December 2026.

| Rule | Source |
|---|---|
| Repeating: three round trips in ten days, or one a week for three weeks. A0426 and A0428 only | [CMS operational guide](https://www.cms.gov/research-statistics-data-and-systems/monitoring-programs/medicare-ffs-compliance-programs/prior-authorization-initiatives/downloads/ambulancepriorauth_operationalguide_123115.pdf), chapters 2 and 4 |
| The first three round trips are free, also when another company drove them; a yes can reach back | Chapter 6.1 |
| 80 one-way rides and 60 days in one request; up to 240 and 180 for a chronic condition after two approvals | Chapter 5 |
| What a request must hold, and the offices | Chapters 6 and 6.3 |
| Decision within 7 days, no hurry-up requests | Chapter 6.4 |
| Statement of the attending physician, before the ride and no more than 60 days old | 42 CFR 410.40(e)(2), chapter 8 |
| Again after a no, or after a rejection; no overlapping dates; one company at a time | Chapters 7, 9 and 10 |
| The number goes on the ride, not on the miles | Chapter 12.3 |
| Another request when the level changes | [CMS questions and answers](https://www.cms.gov/research-statistics-data-and-systems/monitoring-programs/medicare-ffs-compliance-programs/prior-authorization-initiatives/downloads/ambulancepriorauthorization_externalfaq_121517.pdf), 38 |

## My choices

- The six free rides are used first, even when an approval covers them. That saves rides in the approval.
- When two approvals cover a ride, the one that runs out first is used.
- Planned rides reserve their place in the approval, so a shortage shows before it happens.
- After more than 30 days without a ride, the answer asks a person whether it is still the same course of treatment. Medicare does not say when the free rides start again, so they do not.
- An approval that is used up before its end: Medicare says to ask for more, and also sends back overlapping dates. The draft says to call first.

## Not done

- Medicare Advantage and Medicaid approvals. `coverage` can ask those by computer.
- Sending. Fax and mail are in `gateway`, and `packets` makes the papers. Medicare's computer way (esMD) needs a registered sender.
- Nobody fetches the rides by itself yet: `app` or `ops` could send dispatch's list here every hour, and ask about a trip before billing it.
- When Medicare pays second, asking is optional. This part asks all the same.
