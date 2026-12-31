# Facility billing

Some ambulance trips are owed by a hospital, a nursing home or a hospice, not by insurance or the patient. This part finds those trips, says why with the law beside it, bills the facility, and follows the money until it is paid. **Made-up data only. Nothing is mailed or charged.**

This is software, not legal advice. Have a health care billing lawyer review the rules and your contracts before any real use.

## Run it

Needs Go 1.26 or newer and PostgreSQL 16 or newer.

    export DATABASE_URL=postgres://owner:password@localhost/facilities
    go build ./cmd/facilities
    ./facilities migrate         # build or update the tables; the login needs CREATEROLE
    ./facilities demo            # two made-up agencies, half a year of trips up to today
    ./facilities serve -demo     # http://127.0.0.1:8130, pick a made-up person

Run `./facilities` alone to see every command. It answers only on this computer and works as the limited database role `facilities_app`.

| Setting | What it does |
| --- | --- |
| `DATABASE_URL` | The database |
| `ADDR` or `-addr` | Where it answers; `127.0.0.1:8130` unless set |
| `LM_FACILITIES_KEY` | Lets the `agencies` part start an agency here with `PUT /v1/agencies/ID`, or correct its name, address, phone number and time zone, and the `costs` part send what a trip costs with `PUT /v1/agencies/ID/cost` and read which trips a facility pays with `GET /v1/agencies/ID/rides?from=2026-11-01&to=2026-11-30`. At least 24 letters; without it that address stays shut |
| `LM_ACCESS_KEYS` | The public key file of the `access` sign-in. With it, only requests that carry a pass from there get in |
| `-demo` | Lets you pick a made-up person. It does nothing when `LM_ACCESS_KEYS` is set |
| `LM_TRIAL` | When set, `serve` shows pages and drafts nothing |

Without `LM_ACCESS_KEYS` or `-demo`, the pages stay shut and only the JSON interface works.

## Test it

    TEST_DATABASE_URL=postgres://owner:password@localhost/facilities_test go test -race ./...
    ./facilities serve -demo & node test/pages.js http://127.0.0.1:8130
    DATABASE_URL=postgres://owner:password@localhost/empty_test ./facilities prove -dir /tmp/proof

1. **Tests** wipe that database, so its name must end in "test". Without `TEST_DATABASE_URL` the database tests are skipped, or fail when `CI` is set.
2. **Pages** opens every page as three people at desktop and phone width. Needs Node with Playwright.
3. **Proof** plays a made-up year against the real program over HTTP: messages twice, late and out of order, people answering and paying through the real pages, and the program killed at random. The world keeps its own answers and its own sums, and shares no rule with the program. At the end every trip, line and cent is compared.

### Results on December 30, 2026

- **Largest proof:** 12 agencies, 12 months, 14,400 trips of 19 kinds. 9,813 were owed by a facility. 32,156 messages, of which 7,238 were repeats or old, and 5,498 answers by people. The program was killed 74 times. All 864 invoices, 1,208 disputes, 696 payments, 108 returned checks and every cent of interest matched.
- **Twelve smaller years** with different made-up worlds gave no fault either.
- **The rules alone:** 50 cases written by hand, and 48,384 combinations of facts that must never name the wrong facility or bill the patient.
- **Can the checks fail?** Thirteen rules were broken on purpose, one at a time. All thirteen were caught. The first try missed two, because the made-up world always told things in the same order. It now shuffles them.
- **Pages:** 332 page views with no error, nothing wider than the screen, and a label on every field.

Not tried: real trips, real contracts, a real sign-in (the tests sign passes the way `access` does), and `app` sending trips here.

## Who owes

A missing fact is never guessed. The trip waits, and the page asks a person one question.

| Rule | A facility owes when | Not when | Source |
| --- | --- | --- | --- |
| `inpatient` | Medicare patient, taken somewhere and back during a hospital stay: the hospital | The ride in to be admitted, the ride out at discharge, a move to another hospital that admits the patient | [42 CFR 411.15(m)](https://www.law.cornell.edu/cfr/text/42/411.15), [Benefit Policy Manual 10, 10.3.3](https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/bp102c10.pdf) |
| `part_a` | Medicare Part A pays for the nursing home stay and the patient needed an ambulance: the nursing home. In a move to a second nursing home before the next midnight, the first one | Admission to the nursing home, dialysis, a hospital admission, emergency care, hospital services Medicare leaves out (MRI, CT, heart catheter, radiation, operating room), leaving for good | [42 CFR 411.15(p)](https://www.law.cornell.edu/cfr/text/42/411.15), [Claims Manual 6, 20.1.2 to 20.3.1](https://www.cms.gov/Regulations-and-guidance/Guidance/Manuals/Downloads/clm104c06.pdf) |
| `hospice` | In hospice care, and the trip was for the terminal illness: the hospice | The ride home on the first day of hospice, or a trip for something else | [Benefit Policy Manual 9, 40.1.9](https://www.cms.gov/Regulations-and-guidance/Guidance/Manuals/Downloads/bp102c09.pdf) |
| `no_authorization` | Texas Medicaid refused a planned trip because nobody got authorization: whoever asked for the ride, once it has a copy of the refused bill | Emergencies | [Human Resources Code 32.024(t)(4)](https://texas.public.law/statutes/tex._human_resources_code_section_32.024) |
| `texas_ordinary_ride` | A Texas Medicaid nursing home resident, not severely disabled, whose nursing home ordered the ride | Dialysis, emergencies, severely disabled residents | [26 TAC 554.2320](https://regulations.justia.com/states/texas/title-26/part-1/chapter-554/subchapter-x/section-554-2320) |
| `agreement` | A facility signed on or before the trip date to pay, and no insurance covers it | While the insurance has not answered (`agreement_waits`) | The contract |

**A person decides**, and writes down how they know, when the law leaves it to a contract or a fact is missing: `inpatient_other_plan`, `part_a_plan`, `inpatient_edge`, `hospice_first_day`, `hospice_related`, `part_a_purpose`, `part_a_back`, `part_a_necessary`, `part_a_not_necessary`, `no_authorization_who`, `texas_ride`, `agreement_unclear`, `payer_says_bundled`. The rest is `ordinary`, `inpatient_arrival`, `part_a_excluded` or `released`: the insurance pays.

Before a trip can be billed:

1. **A paper must show it**, such as a coverage check or the facility's face sheet. For `no_authorization` it is the refused bill, and the invoice names it as enclosed.
2. **Insurance money must be paid back first.** If Medicare paid by mistake, the trip waits until the feed says `paid_cents` is 0.
3. **It needs a price:** the facility's contract, or else the agency's price list. For `no_authorization` without a contract it is the amount of the refused bill.

## Prices below cost

A low price to a facility that can also send you Medicare trips may look like paying for those trips. The government calls it swapping ([OIG opinions 99-02](https://oig.hhs.gov/compliance/advisory-opinions/99-02) and [10-26](https://www.oig.hhs.gov/documents/advisory-opinions/613/AO-10-26.pdf)). So the price list also holds what a trip costs the agency, and a contract below it is refused until someone writes down which lawyer looked at it. The cost on the price list is somebody's word. When the `costs` part runs, it works the cost out from the agency's books and sends it here. A contract is then checked against the higher of the two, and the page shows where the books say more. A level counts from 10 trips on. Without that part, the program cannot check that your cost is right.

    PUT /v1/agencies/BAY/cost
    {"agency_id": "BAY", "cost_cents": {"A0428": 23150}, "cost_mile_cents": 480, "rides": {"A0428": 412}, "months": ["2026-10", "2026-11"]}

## Bills and money

- **Drafts** are made at 6:00 a.m. on the day after a month (or week) ends. A person sends each one. Then it has a number without gaps, and its amounts are final.
- **Time to pay** comes from the contract. For a public hospital Texas law sets it: 30 days after it gets the invoice, or 45 if its board meets once a month or less ([Government Code 2251](https://tcss.legis.texas.gov/resources/gv/pdf/gv.2251.pdf)). We count five days for the mail until someone enters the real day.
- **Interest** is simple, by the day, on undisputed lines. The contract sets the rate, up to 10% a year. For a public hospital it is the prime rate and one percent, once someone enters the prime rate for that Texas fiscal year. A person puts it on the next invoice.
- **Payments** are matched alone only when they equal one invoice, or everything open, exactly. The rest waits for a person. A returned check opens its lines again, and interest counts as if it never came.
- **Disputes** stop reminders and interest for that line. If the bill stands, interest counts from the first day. If the facility never owed it, the line is credited, the insurance part is told, and its last day to file is shown.
- **Reminders** go out 7, 30 and 60 days late. At 90 days a person decides what is next.
- **Two people:** whoever writes a contract, a price list or a credit cannot approve it. The database checks this too.

With the shared sign-in, `bills.look` opens the pages and `bills.work` changes things. Approving takes `bills.work` and `people.manage`, because there is no permission of its own for it yet.

## JSON interface

Send `Authorization: Bearer <key>` from `./facilities add-key AGENCY_ID LABEL`. A key opens one agency. Money is in whole cents, miles in tenths, dates `YYYY-MM-DD`. The tests send these examples to the real program.

| Call | What it does |
| --- | --- |
| `POST /v1/feed` | Facilities and trips that are new or changed |
| `POST /v1/decide` | Who owes for a trip with these facts? Stores nothing |
| `GET /v1/events?limit=100` | What other parts should know, oldest first |
| `POST /v1/events/{event_id}/ack` | Take one off the list; twice is harmless |
| `GET /healthz` | 200 when the database answers |

A refusal has a `code` and a `message`. 400 means fix it, 401 and 403 mean the wrong key, 409 means it clashes with something stored, and 503 means send it again.

### `POST /v1/feed`

Send any trip. Those a facility does not owe for stay with the insurance. Only the fields below exist, and an unknown one is refused. A field may be left out when it is not known.

<!-- feed -->
```json
{
  "message_id": "msg-1",
  "agency_id": "BAY",
  "facilities": [{
    "facility_id": "N1", "version": 1, "name": "Oak Meadow Nursing", "kind": "nursing_home", "public_entity": false, "monthly_board": false,
    "address": "100 Example Rd, Sampleville, TX", "email": "ap@oak.example", "contact": "Accounts payable"
  }],
  "trips": [{
    "trip_id": "BAY-1", "version": 1, "patient": "Sample, Pat", "level": "A0428", "miles_tenths": 105,
    "facts": {
      "service_date": "2026-03-05", "emergency": false, "payer_kind": "medicare", "purpose": "doctor_visit", "return_leg": false,
      "from": { "kind": "nursing_home", "facility_id": "N1" }, "to": { "kind": "doctor_office", "facility_id": "" },
      "stays": [{ "kind": "snf_part_a", "facility_id": "N1", "from": "2026-03-01", "to": "" }],
      "medically_necessary": true, "requested_by": "N1",
      "payer": { "status": "not_billed", "paid_cents": 0, "denial": "", "bill_cents": 0 },
      "documents": [{ "document_id": "271-88", "kind": "eligibility" }]
    }
  }]
}
```

It answers with where the trips stand:

<!-- taken -->
```json
{"facilities": 1, "trips": 1, "states": {"price": 1}}
```

- **`version`**: an older version never replaces a newer one. Send the whole trip each time.
- **Facility `kind`**: `hospital`, `nursing_home`, `hospice`, `other`. `public_entity` is for a county, hospital district or state facility.
- **`level`**: `A0428`, `A0429`, `A0426`, `A0427`, `A0433`, `A0434`.
- **`payer_kind`**: `medicare`, `medicare_advantage`, `medicaid`, `medicare_and_medicaid`, `commercial`, `other`, `none`.
- **`purpose`**: `admission`, `transfer`, `going_home`, `dialysis`, `emergency_care`, `excluded_hospital_service`, `hospital_outpatient`, `doctor_visit`, `outside_site`, `test_during_stay`, `other`. For the ride back, give the same purpose and `return_leg: true`.
- **Place `kind`**: `hospital`, `nursing_home`, `hospice`, `dialysis_center`, `doctor_office`, `outside_site`, `home`, `scene`, `other`.
- **Stay `kind`**: `hospital_inpatient`, `snf_part_a` (Medicare Part A is paying), `nursing_home` (lives there), `hospice` (`related`: was the trip for the terminal illness).
- **Yes or no**: `back_by_midnight` (in a nursing home again before the next midnight), `medically_necessary`, `severely_disabled` (Texas Medicaid's sense).
- **`agreement`**: `facility_id`, `signed_by`, `signed_on`.
- **`payer.status`**: `not_billed`, `sent`, `paid`, `denied`. **`payer.denial`**: `no_authorization`, `bundled`, `other`. `bill_cents` is the amount of the refused bill.
- **Document `kind`**: `stay_record`, `eligibility`, `payer_denial`, `denied_bill`, `agreement`, `other`.
- **States** in the answer: `insurer`, `question`, `proof`, `price`, `pay_back`, `ready`, `billed`, `changed`.

What people answer on a page is laid over the feed and outlives newer versions. A person's decision counts only where the rules leave it open.

A refusal looks like this:

<!-- problem -->
```json
{"code": "bad_facts", "message": "trips[0].facts: purpose \"doctor\" is not known."}
```

### `POST /v1/decide`

<!-- facts -->
```json
{
  "service_date": "2026-03-05", "payer_kind": "medicaid", "purpose": "doctor_visit", "requested_by": "N1",
  "from": { "kind": "nursing_home", "facility_id": "N1" }, "to": { "kind": "doctor_office" },
  "payer": { "status": "denied", "denial": "no_authorization", "bill_cents": 71234 }
}
```

<!-- verdict -->
```json
{
  "who": "facility",
  "facility_id": "N1",
  "rule": "no_authorization",
  "say": "Texas Medicaid refused the claim because nobody got authorization. By law, whoever asked for the ride owes for it, once it has a copy of the refused bill.",
  "laws": [{"cite": "Texas Human Resources Code 32.024(t)(4)", "link": "https://texas.public.law/statutes/tex._human_resources_code_section_32.024"}],
  "questions": [],
  "proof": ["denied_bill"],
  "send_copy": "denied_bill",
  "pay_back": false,
  "full_charge": true,
  "bill_patient": false
}
```

`who` is `facility`, `insurer` or `person`. With `person`, `questions` says what to find out. `proof` lists papers of which one must be on file. `pay_back` means the insurance paid by mistake.

### `GET /v1/events`

<!-- events -->
```json
{
  "events": [
    {
      "event_id": "evt_ab12",
      "type": "facility.owes",
      "at": "2026-03-10T15:00:00Z",
      "body": {
        "why": "Medicare Part A was paying for the nursing home stay, and that payment includes this ride. The nursing home pays.",
        "laws": [
          {"cite": "42 CFR 411.15(p)", "link": "https://www.law.cornell.edu/cfr/text/42/411.15"},
          {
            "cite": "Medicare Claims Processing Manual, chapter 6, sections 20.1.2 to 20.3.1",
            "link": "https://www.cms.gov/Regulations-and-guidance/Guidance/Manuals/Downloads/clm104c06.pdf"
          }
        ],
        "rule": "part_a",
        "trip_id": "BAY-1",
        "facility_id": "N1",
        "pay_back_cents": 0,
        "do_not_bill_patient": true
      }
    }
  ]
}
```

| `type` | When, and what is in `body` |
| --- | --- |
| `facility.owes` | As above. Stop any claim or patient bill for the trip. `pay_back_cents` is what the insurance must get back |
| `trip.back_to_insurance` | A facility does not owe after all: `trip_id`, `why`, `bill_by` (last day to file; one year for Medicare, 95 days for Texas Medicaid) |
| `invoice.issued` | The whole `invoice`, the `facility`, `remit_to`, and `enclose`: papers to send along |
| `reminder` | `facility`, `number`, `stage` (1 to 3), `due_on`, `open_cents`, `interest_so_far_cents`, `disputed_cents`, `remit_to`, `phone` |
| `dispute.closed` | `charge_id`, `trip_id`, `facility_id`, `outcome` (`stands`), `note` |
| `credit.issued` | `number`, `charge_id`, `trip_id`, `facility_id`, `amount_cents`, `why`, `patient`, `service_date` |

## Limits

- **Texas and federal rules only.** Another state's Medicaid would need its own.
- **Medicare Advantage and commercial plans** always go to a person when the patient was in a facility.
- **The program cannot see a stay nobody reports.** It depends on coverage checks or face sheets reaching the feed.
- **Texas Medicaid's 95 days** are counted without moving a weekend or holiday to the next business day, so the date shown is never too late.
- **Facilities cannot sign in.** Staff write down what they say.
- **Late charges on private accounts** beyond 10% a year may be legal in some contracts. This program does not allow them.

## What other folders would need to change

Nothing here changes them.

- **`payments`**: for a planned Texas Medicaid trip refused for a missing authorization, it proposes a write-off when none is on file. By law the facility that asked for the ride may owe it. `POST /v1/decide` answers that. The same goes for its action `bill_facility`, which nothing carried out until now.
- **`app`**: send trips to `POST /v1/feed` when a chart, coverage check or denial shows a facility stay, and act on `facility.owes` and `trip.back_to_insurance`.
- **`access`**: add this part to `gate/parts.json` with `opens: bills.look`, and give approving its own permission.
- **`gateway`**: mail or fax `invoice.issued` with its enclosures, `reminder` and `credit.issued`.
- **`patients`**: never bill a trip named in `facility.owes`.
- **`compliance`**: a trip with `pay_back_cents` starts the clock for returning an overpayment.
