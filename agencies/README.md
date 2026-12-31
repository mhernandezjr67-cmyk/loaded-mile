# Agencies

A new ambulance agency has to be known in more than a dozen parts of Loaded Mile, each in its own way. This part has one form. It checks what was typed, has a second person approve it, writes it into the parts, lists what only people can do, and says when billing may start. After that it looks once a day whether all parts still say the same. **Made-up data only.**

## Run it

Needs Go 1.26 or newer and PostgreSQL 16 or newer.

    export DATABASE_URL=postgres://owner:password@localhost/agencies
    go build -o agencies-bin ./cmd/agencies
    ./agencies-bin migrate       # build or update the tables; the login needs CREATEROLE
    ./agencies-bin demo          # three made-up agencies: one bills, one is half ready, one waits for approval
    ./agencies-bin serve -demo   # http://127.0.0.1:8180, pick a made-up person
    ./agencies-bin parts         # which other parts were found

| Setting | What it does |
| --- | --- |
| `DATABASE_URL`, `ADDR` | The database, and where it answers; `127.0.0.1:8180` unless set. Only this computer can reach it |
| `APP_SETUP`, `COVERAGE_SETUP`, `GATEWAY_SETUP`, `PACKETS_SETUP`, `COLLECTIONS_SETUP`, `DRUGS_SETUP` | The setup file of each of these parts. Without it, or while the file is missing, the part counts as not set up here |
| `CLIENTS_URL`, `FACILITIES_URL`, `ACCIDENTS_URL`, `COSTS_URL` with `LM_CLIENTS_KEY`, `LM_FACILITIES_KEY`, `LM_ACCIDENTS_KEY`, `LM_COSTS_KEY` | Parts that take an agency at `PUT /v1/agencies/ID`, and their keys |
| `LM_AGENCIES_KEY` | Lets other programs in at `/v1/`. At least 24 letters |
| `LM_ACCESS_KEYS` | The public key file of the `access` sign-in. With it, only requests that carry a pass from there get in |
| `LM_TRIAL` | When set, nothing is written into other parts |

[ops.json](ops.json) sets all of this when `ops` starts everything together.

## Who may do what

| In `access` | Here |
| --- | --- |
| `bills.look` | Read the agency |
| `bills.look` and `people.manage` at one agency | Also write a new version for that agency, and tick steps |
| Both, for every agency | Also add agencies, approve what somebody else wrote, and start billing |

## What is checked

Mistakes keep a profile from being approved. The rest is shown, and a person decides.

- **NPI**: its last digit is worked out from the others, so a typing error shows. No two agencies share one. **Tax ID, ZIP code, phone, email**: their form, and whether a Texas address has a Texas ZIP code.
- **Billing address**: no PO box. That goes under the address for payments.
- **Time zone**: El Paso and Hudspeth counties follow Denver, the rest of Texas Chicago. It decides on which day a trip happened.
- **Prices**: the four that every agency needs, dollars typed as cents, and a smaller service that costs more than a bigger one.
- **Insurers**: one year for Medicare and 95 days for Texas Medicaid, no two with the same payer ID, a contract that pays only one way, and a contract that would pay more than the agency charges.
- **Crew and places**: double numbers, and certificates that have ended.

## How it writes into other parts

| Part | How | What stays that part's own |
| --- | --- | --- |
| `app` | Its `setup.json`. `reports`, `rounds`, `privacy`, `approvals` and `supplement` read the agency from there too | The people who may decide |
| `coverage`, `gateway`, `packets`, `collections`, `drugs` | Their `setup.json` | Bank accounts, collection agencies, safes and drugs, days and limits |
| `clients`, `facilities`, `accidents`, `costs`, `orders` | `PUT /v1/agencies/ID` | The first month to close, the day it was billed through, contracts |

- **Only named fields change.** Everything else in a file stays as it was: other agencies, fields this program does not know, their order, and numbers digit for digit. [parts/spec.go](parts/spec.go) is the whole list.
- **A file is replaced in one step**, after a copy of the old one was put beside it (`setup.json.before-...`, the last 20). If somebody saved the file in the meantime, theirs is read first and nothing is lost.
- **Those parts read their file only when they start.** The page says so. Restart them after a change.
- **A difference is shown, not written over.** When a part says something else than the approved profile, a person either changes the profile or presses "Write ours again".
- **An insurer, a crew member or a place taken off the list** stays in the other parts' files. Old trips may still need it. Take it out there by hand.

What only people can do is on the agency's page, from the signed contract to ten trial trips. For `intake` it makes the finished file. `state`, `access`, `enroll`, `quality`, `charting` and `dispatch` take an agency only from a person.

## JSON

`Authorization: Bearer KEY`, with `LM_AGENCIES_KEY`. Money is in whole cents, dates are `YYYY-MM-DD`, percents are in hundredths (`700` is 7 percent). An unknown field is refused.

| Call | What it does |
| --- | --- |
| `GET /v1/agencies` | All agencies: `agency_id`, `name`, `version` (0 before the first approval), `started_on` |
| `GET /v1/agencies/ID` | The approved `profile`, its `version`, `started_on`, and what is `missing` before billing can start. 404 before the first approval |
| `POST /v1/check` | Checks a profile and stores nothing |
| `POST /v1/drafts` | `{"profile": {...}, "base_version": 0, "why": "..."}`. Keeps a draft. A person has to approve it. `base_version` is the newest version you know, 0 for a new agency; 409 when there is a newer one |
| `GET /v1/events?limit=100` | `agency_approved` with the whole profile, and `agency_started` with the first day to bill, until somebody takes them |
| `POST /v1/events/EVENT_ID/ack` | Takes one off the list. Twice is harmless |

A profile, as `POST /v1/check` takes it:

<!-- profile -->
```json
{
 "agency_id": "BAY",
 "name": "Bayline EMS (made up)",
 "npi": "1234567893",
 "tax_id": "00-0000001",
 "time_zone": "America/Chicago",
 "phone": "555-010-0142",
 "address": {
  "street": "11 Dock Street",
  "city": "Tyler",
  "state": "TX",
  "zip": "75701-0001"
 },
 "mail_to": {
  "street": "",
  "city": "",
  "state": "",
  "zip": ""
 },
 "contact": {
  "name": "Pat Example",
  "email": "pat@agency.example.com",
  "phone": "555-010-0143"
 },
 "state_license": "TX-000001",
 "medicare_number": "MADEUP001",
 "first_day": "2027-01-01",
 "accepts_assignment": true,
 "als_procedures": [
  "IV, insertion",
  "ECG, 12 lead",
  "Cardiac monitoring"
 ],
 "bls_procedures": [
  "Splinting, general",
  "Oxygen via mask",
  "Bandage"
 ],
 "als_calls": [
  "2301021",
  "2301013"
 ],
 "prices_cents": {
  "A0425": 2200,
  "A0427": 165000,
  "A0428": 87500,
  "A0429": 115000
 },
 "payers": [
  {
   "payer_id": "MCD",
   "name": "Texas Medicaid",
   "kind": "texas_medicaid",
   "office_ally_payer_id": "T0002",
   "remit_ids": [
    "R0002"
   ],
   "filing_days": 95,
   "appeal_days": 120,
   "pay_days": 30,
   "correction_days": 120,
   "takeback_dispute_days": 40,
   "accepts_replacement": true
  },
  {
   "payer_id": "GPH",
   "name": "Gulf Prairie Health",
   "kind": "commercial",
   "office_ally_payer_id": "T0004",
   "remit_ids": [
    "R0004"
   ],
   "claim_filing_code": "CI",
   "filing_days": 180,
   "appeal_days": 180,
   "pay_days": 30,
   "correction_days": 180,
   "takeback_dispute_days": 40,
   "accepts_replacement": true,
   "in_network": true,
   "authorization_for_non_emergency": true,
   "pcs_for_non_emergency": false,
   "contract_id": "GPH-2026",
   "percent_bps": 6000,
   "fax": "555-010-0111",
   "mail": [
    "Appeals",
    "PO Box 1",
    "Dallas, TX 75201"
   ]
  }
 ],
 "form_assigns_benefits": true,
 "form_releases_information": true,
 "form_has_lien_paragraph": false,
 "bills_no_transport": false,
 "reason_for_rides_home": "near_family",
 "keeps_controlled_drugs": false,
 "crew": [
  {
   "user_id": "BAY-101",
   "name": "Jude Okafor",
   "level": "paramedic",
   "birth_date": "1980-01-15",
   "certificate_number": "P-001",
   "certificate_from": "2024-01-01",
   "certificate_to": "2029-12-31"
  }
 ],
 "places": [
  {
   "place_id": "PLC-BAY-1",
   "kind": "hospital",
   "name": "St. Brendan Medical Center",
   "address": {
    "street": "4100 Heron Bay Lane",
    "city": "Tyler",
    "state": "TX",
    "zip": "75701"
   }
  }
 ],
 "our_fee": {
  "percent_bps": 700,
  "per_trip_cents": 0,
  "minimum_cents": 0
 }
}
```

The answer:

<!-- answer -->
```json
{
 "can_be_approved": true,
 "findings": [
  {
   "field": "npi",
   "level": "look",
   "text": "This number may belong to a real provider. A made-up agency gets one that starts with 9."
  },
  {
   "field": "prices_cents",
   "level": "look",
   "text": "There is no price for A0426, advanced life support, planned. Such a trip would wait for a person."
  },
  {
   "field": "prices_cents",
   "level": "look",
   "text": "There is no price for A0433, advanced life support, level 2. Such a trip would wait for a person."
  },
  {
   "field": "prices_cents",
   "level": "look",
   "text": "There is no price for A0434, specialty care transport. Such a trip would wait for a person."
  },
  {
   "field": "payers",
   "level": "look",
   "text": "Medicare is not on the list."
  }
 ]
}
```

`payers[].kind`: `medicare`, `medicare_advantage`, `medicare_supplement`, `texas_medicaid`, `other_medicaid`, `commercial`, `auto_no_fault`, `liability`, `workers_comp`, `va`, `tricare`. `crew[].level`: `emr`, `emt`, `aemt`, `paramedic`, `nurse`, `driver`. `places[].kind`: `hospital`, `skilled_nursing`, `custodial_facility`, `dialysis_center`, `hospital_dialysis`, `physician_office`, `diagnostic_site`, `residence`. `reason_for_rides_home`: `nearest_facility`, `preferred_physician`, `near_family`, `specialized_care`, `rehabilitation`. A contract has one of `percent_bps` (of the price), `medicare_share_bps` (of Medicare's price) or `rates_cents` (a price for each code).

## Test it

    TEST_DATABASE_URL=postgres://owner:password@localhost/agencies_test go test -race ./...
    REAL_PARTS_ADMIN_URL=postgres://superuser@localhost/postgres go test ./real -v
    ./agencies-bin serve -demo & node test/pages.js http://127.0.0.1:8180

The first wipes that database, so its name must end in "test". The second needs a login that may create databases.

### Results on December 31, 2026

- **With the real parts:** `app`, `gateway`, `packets`, `collections`, `drugs`, `clients`, `facilities`, `accidents`, `costs` and `orders` were built from this repository and started. Each wrote its own setup, got a new agency from here, and started again with it. `coverage` answers for the new agency and refuses one it was not given. `intake` and `state` took what the page says a person should do. Nothing else in any file had changed.
- **Killed while writing:** 25 agencies with three versions each, five files and one web part that fails every fifth time, and the program killed 13 times in the middle. No file was ever broken, not for a moment, and every part ended with the newest version.
- **Checks:** 40 single mistakes, each found by name. 300 agencies without a mistake raise nothing.
- **Pages:** 24 page views without an error, nothing wider than the screen, and a label on every field. 3,080 forms with broken text, huge numbers and impossible dates gave no server error and kept the page working.
- **The file editor:** 414,000 random files kept their data exactly.

## Choices I made

- The short name (`BAY`) can never change, because every trip and claim carries it.
- A profile with mistakes may be saved, so nobody loses work. It cannot be approved.
- NPIs that start with 1 or 2 and tax IDs that do not start with 00 are shown as "look twice", because this system is for made-up agencies only.
- Billing cannot start while a step is open or a part has no answer. A part that is not set up here does not hold it up.

## Limits

- Agencies owned by a hospital (`institution_based`) are not covered. Their claims need facts this form does not ask for.
- It does not look up the NPI list, the exclusion list or Office Ally. A person does, and says so.
- It cannot restart other parts.
- The steps were written from what the other parts need and from common billing practice. A real billing office may have more.
- `ops up --once` started it together with every other part, backed it up and restored it. It has not run that way for longer than one round.

## What other parts should know

- **`access`:** [gate.json](gate.json) is ready to be copied into `access/gate/parts.json`. A test here compares it with the addresses in the code.
- **`ops`:** `go run . test` run from a `git worktree` commits "the code under test" onto the branch that is checked out there. In a worktree `.git` is a file that points to the real repository, and the copy keeps it, so `git init` in the copy finds the real one. `remember` in `ops/test.go` should delete `.git` in the copy first. A normal clone is not affected.
- **Parts that read `setup.json` only at start:** reading it again when it changes would save a restart for every new agency.
