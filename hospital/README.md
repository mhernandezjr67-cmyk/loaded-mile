# Hospital

Hospitals already know who the patient is, how they are insured, whether they were admitted and when they left. Billers lose days asking for it. This part listens to the hospital's own system, ties each patient of ours to the right trip, and hands on what billing needs.

- Reads **HL7 version 2** messages, which hospital systems send all day: on a socket (MLLP), over the web, or from a nightly file.
- **Asks** hospitals that answer questions instead, over **FHIR**.
- Ties a visit to a trip by itself only when name, birth date and time all fit. Otherwise a person decides on one screen.
- **Keeps only our patients.** A hospital's line carries everybody it treats. What fits none of our trips stays sealed for four days and is then destroyed.

**Made-up data only.** It has never spoken to a real hospital. This is software, not legal advice.

Paper face sheets stay in `mailroom`. Asking insurers stays in `coverage`.

## May a hospital send this?

Yes, for payment. [45 CFR 164.506(c)(3)](https://www.ecfr.gov/current/title-45/subtitle-A/subchapter-C/part-164/subpart-E/section-164.506) lets a hospital give patient information to another provider for that provider's payment, without the patient's signature. The government's [own guidance](https://www.hhs.gov/guidance/document/guidance-uses-and-disclosures-treatment-payment-and-health-care-operations) uses an ambulance service as the example. It is allowed, not required, so each hospital has to agree.

A hospital that can send only our patients should do so. Many can only send everybody, and the four days are for them. Records of a federally assisted drug or alcohol program have stricter rules (42 CFR Part 2). Do not connect such a program without a lawyer.

## Start it

```
export HOSPITAL_DB=postgres://user@127.0.0.1:5432/hospital
go build -o hospital . && ./hospital demo && ./hospital serve
```

The screen is at http://127.0.0.1:8360, and hospitals send to 127.0.0.1:2575. `./hospital load FILE...` takes in files.

| Setting | Meaning |
| --- | --- |
| `HOSPITAL_DB` or `DATABASE_URL` | PostgreSQL |
| `DATA_DIR` | Where two keys are kept; `./data` if empty. **Back up `hospital.key`.** Without it the sealed messages are lost. What was learned about trips is not |
| `HOSPITAL_KEY` | The sealing key itself, 64 hex digits, instead of the file |
| `ADDR`, `HL7_ADDR` | The two addresses. `HL7_ADDR=off` closes the socket, `next` takes the port after `ADDR` |
| `HL7_CERT`, `HL7_CERT_KEY`, `HL7_CLIENTS` | Certificate and key for the socket, and the certificates hospitals must show. Without them the socket answers only this computer, so a tunnel to the hospital has to end here |
| `LM_ACCESS_KEYS` | The sign-in's keys. Without them only this computer may ask | Other programs then get in with the key in `LM_HOSPITAL_KEY`, 24 letters or more, sent as the password.

## Set up a hospital

`PUT /v1/hospitals/{hospital_id}`, or the page "Hospitals". `hospital_id` is what the trips call it. A change counts for messages that come from then on.

```json hospital
{"version": 0, "hospital": {
  "name": "St. Brendan Medical Center",
  "senders": ["EPIC|STB"],
  "time_zone": "America/Chicago",
  "visit_number_in": "PV1-19",
  "member_id_in": "",
  "observation_codes": ["OBV"],
  "plans": {"MCRB": {"kind": "medicare", "payer_name": "Medicare Part B"}},
  "quiet_hours": 12,
  "outcome_agreed": false,
  "fhir": {"url": "https://fhir.example.org/r4", "client_id": "loaded-mile", "scope": ""}
}}
```

| Field | Meaning |
| --- | --- |
| `version` | The version you changed, 0 for a new hospital |
| `senders` | What stands in MSH-4, or `MSH-3\|MSH-4`. Anybody else is turned away |
| `visit_number_in` | `PV1-19` (usual) or `PID-18` |
| `member_id_in` | `IN1-49`, `IN1-36` or `IN1-2`. Empty: IN1-49, or else IN1-36 |
| `observation_codes` | How this hospital writes "observation", which is not an admission |
| `plans` | What its insurance codes mean. Without this the kind is guessed from the name |
| `quiet_hours` | After how long a silence the page warns. 0 is 12 |
| `outcome_agreed` | There is an agreement to share how patients did, for quality work. Without it diagnoses are not read |
| `fhir` | Where to ask, if the hospital answers questions. It gets our public key from `/.well-known/jwks.json` |

**Kinds of insurance**: `medicare`, `medicare_advantage`, `medicare_supplement`, `texas_medicaid`, `other_medicaid`, `commercial`, `auto_no_fault`, `liability`, `workers_comp`, `va`, `none` (pays alone), `unknown`.

"Look at a sample message" shows how a test message is built with every letter and digit hidden, and what was found in it.

## In: trips

`POST /v1/trips`, at most 1,000 at a time. Send every trip to or from a hospital, as soon as the patient's name is known.

```json trips
{"trips": [{
  "agency_id": "BAY", "trip_id": "BAY-26-01046", "version": 1, "hospital_id": "STB",
  "way": "to", "service_date": "2026-12-20", "at": "2026-12-20T14:20:00-06:00",
  "patient": {"last_name": "Ravenel", "first_name": "Minerva", "birth_date": "1943-06-19", "sex": "F", "phone": "713-555-0142",
    "address": {"street": "12 Oak St", "city": "Houston", "state": "TX", "zip": "77002"}, "member_ids": ["1EG4-TE5-MK73"]},
  "patient_number": "", "visit_number": ""
}]}
```

- **`way`**: `to` or `from` the hospital. **`at`**: when the crew arrived with the patient, or left with them.
- **`version`** grows with each change. An older one is ignored.
- **`patient_number`, `visit_number`**: the hospital's own numbers, if the crew wrote them down from the wristband.
- **`cancelled`: true** takes a trip back.

The answer gives each trip's `state`: `waiting`, `asking` (a person has to look), `tied`, `cancelled`, or `old`.

## Out: news

`GET /v1/news?after=0&limit=1000` gives what was learned, oldest first. Keep the last `seq` and ask from there. `GET /v1/agencies/{agency_id}/news` is the same for one agency. Every item is the whole truth about that trip and replaces the one before.

```json news
{"seq": 4, "answer": {
  "agency_id": "BAY", "trip_id": "BAY-26-01046", "version": 2, "at": "2026-12-21T18:00:00Z",
  "hospital_id": "STB", "hospital_name": "St. Brendan Medical Center", "tied": true, "tied_by": "rules",
  "agrees": ["last name", "first name", "birth date", "sex"], "differs": [],
  "visit_number": "V100", "patient_number": "550001",
  "patient": {"last_name": "Ravenel", "first_name": "Minerva", "middle_name": "J", "suffix": "", "birth_date": "1943-06-19", "sex": "F",
    "phone": "713-555-0142", "address": {"street": "12 Oak St", "city": "Houston", "state": "TX", "zip": "77002"}, "died_at": ""},
  "status": "left", "arrived_at": "2026-12-20T14:28:00-06:00", "left_at": "2026-12-22T10:45:00-06:00", "left_to": "nursing home",
  "stays": [{"kind": "emergency", "from": "2026-12-20T14:28:00-06:00", "to": "2026-12-20T19:00:00-06:00"},
            {"kind": "inpatient", "from": "2026-12-20T19:00:00-06:00", "to": "2026-12-22T10:45:00-06:00"}],
  "insurance_known": true,
  "insurance": [{"plan_code": "MCRB", "payer_name": "Medicare Part B", "kind": "medicare", "member_id": "1EG4TE5MK73", "group_number": "", "relation_to_holder": "self"}],
  "guarantor": null, "accident": null,
  "for_coverage": {"agency_id": "BAY", "trip_id": "BAY-26-01046", "last_name": "Ravenel", "first_name": "Minerva", "birth_date": "1943-06-19", "sex": "F",
    "service_date": "2026-12-20", "payer_name": "Medicare Part B", "member_id": "1EG4TE5MK73", "other_cards": []},
  "for_facilities": [{"kind": "hospital_inpatient", "facility_id": "STB", "from": "2026-12-20", "to": "2026-12-22"}]
}}
```

- **`tied: false`**: the visit no longer fits. Forget what was said before.
- **`insurance_known: false`** means the hospital has not filled it in **yet**. It never means "no insurance". `insurance` in order of payment, as the hospital sees it.
- **`status`**: `expected`, `here`, `left`. **`kind`** of a stay: `emergency`, `observation`, `inpatient`, `outpatient`, `expected`.
- **`died_at`**: a day, a time, or `yes`. **`accident.kind`**: `auto`, `work`, `other`.
- **`guarantor`** is given for patients under 18 only.
- **`patient.private: true`**: the patient asked the hospital for privacy.
- **`for_coverage`** is the body for `coverage`'s `POST /eligibility`. **`for_facilities`** goes into the `stays` of `facilities`.
- **`diagnoses`** come only with an agreement, and are for quality work. A claim is coded from what the crew saw.

## In: messages

- **Socket:** each message is answered after it is safely stored, so a hospital that hears nothing sends it again. `AA` taken in, `AE` a fault in the message, `AR` a sender nobody set up.
- **Web:** `POST /v1/messages` with one message and `Content-Type: application/hl7-v2`. The answer is HL7 too.

Used are ADT messages about arriving, changing, leaving, merging and taking back, and BAR and DFT messages for their insurance. Others are answered `AA` and not read. They may come late, twice or in any order: the result is the same.

**Kept of a message:** name, birth date, sex, address, phone, death, the hospital's numbers; kind and times of the visit; insurance; who pays for a child; accidents. **Never read:** Social Security numbers, race, religion, relatives, allergies, results, notes.

## Other addresses

| Address | |
| --- | --- |
| `GET /v1/hospitals` | Each hospital's line, its numbers for the week, and problems such as silence |
| `GET /v1/agencies/{agency_id}/trips?state=&find=&limit=` | `state`: `waiting`, `asking`, `tied`, or `silent` (a week without a word) |
| `GET /v1/agencies/{agency_id}/trips/{trip_id}` | One trip, with the visits to choose from |
| `POST /v1/agencies/{agency_id}/trips/{trip_id}/decide` | `{"key": "...", "yes": true}` for one visit. An empty key takes decisions back |
| `POST /v1/shape` | A sample message with its content hidden |
| `GET /healthz` | Is it alive |

An error is `{"code": "...", "error": "..."}`. Agency pages need `trips.look`, decisions and trips `trips.work`. News for all, hospitals and messages need them for every agency.

## When is it sure?

Time has to fit first: registered from 3 hours before to 12 hours after we arrived, or during a stay that was going on. Leaving: the stay was still on, or ended less than 12 hours before.

| What fits | Result |
| --- | --- |
| First and last name, birth date | Tied |
| Name a letter off, same birth date, and the same phone, address or insurance number, within 90 minutes | Tied |
| Name, birth date one digit off or missing, same insurance number | Tied |
| The hospital's own number from the crew, and a name that is at least close | Tied |
| Less than that, or the other sex, or two visits that fit equally | A person decides |
| The hospital had no name either ("Trauma, Zulu"), and neither did the crew | A person decides, by the hour |

Short forms (Bob, Robert), double last names, accents and Jr. count as the same name. "Doe, John" and "Baby Boy" prove nothing. A tie that was sure stays, unless the hospital or the crew changes what it says.

## Tests and results

`HOSPITAL_TEST_DB=postgres://... go test -p 1 ./...` empties that database. `TOWN=400 SEED=3 go test ./store -run Town -v` plays two weeks of made-up hospitals.

Two made-up weeks, 3 hospitals, about 3,600 patients, 21,700 messages, 400 trips of ours (seed 3):

| What is odd | Trips | Tied right | Tied wrong | A person asked, right one shown |
|---|---|---|---|---|
| Nothing | 249 | 249 | 0 | 0 |
| Picked up when leaving | 21 | 21 | 0 | 0 |
| "Trauma, Zulu" at first, or registered twice | 30 | 30 | 0 | 0 |
| Name misspelled by the crew | 18 | 18 | 0 | 0 |
| Birth date wrong or missing | 25 | 11 | 0 | 14 of 14 |
| A twin, a namesake, or back the same evening | 31 | 31 | 0 | 0 |
| The crew never knew the name | 13 | 0 | 0 | 13 of 13 |
| The hospital never sent it | 13 | none to find | 0 | none |
| **All** | **400** | **360** | **0** | **27 of 27** |

First insurance and its number were right on all 360, and so was "admitted or not". The rules alone, on 40 more towns with 12,000 trips: 10,944 tied right, 0 wrong, 703 for a person, none lost. At most 7,000 strangers' messages lay sealed at once; all were gone after four days. A message takes about 10 ms.

**These numbers flatter it.** The same person wrote the hospitals and the program, so the slips are ones the program was built to expect. A real desk makes others. Watch the first weeks of a real line closely.

Also tested: messages in 500 random orders give one result; the program killed 12 times during 280 messages, each kept exactly once; six senders at once while a reader misses no news; a FHIR server that checks the signature, forgets the token, is busy, or sends us to another server.

## Good to know

- Messages about our own patients are kept 180 days after the last one, then destroyed. What was learned stays with the trip.
- For a trip a person has to decide, the possible visits are kept 30 days.
- Questions over FHIR go out when a trip comes and every 12 hours, for 10 days after the ride.
- The hospital's insurance is what its desk wrote. `coverage` still has to check it.
- Not built: a direct line to a health information exchange (such as Carequality), documents inside messages, FHIR versions other than R4.

## For the other parts

- **Whoever has the trips** (`app` or `core`): send them to `POST /v1/trips`, and read `/v1/news`.
- **`access`**: a place for `hospital` in its list. It takes the shared sign-in already.
- **`ops`**: [ops.json](ops.json) asks for two ports in a row, the second for hospitals. `DATA_DIR` has to be backed up with the database.
- **`mailroom`**: when a trip is `silent`, a paper face sheet is the next thing to ask for.
