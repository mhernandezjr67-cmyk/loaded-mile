# Core

The heart of the billing system. It holds every agency's trips, moves them from stage to stage day and night, and asks a person only when a rule cannot decide. People work in the browser; other folders talk to it in JSON.

**Made-up data only.** There is no live mode. Core refuses to talk to any clearinghouse or payer that is not on this machine. Have a billing compliance person or a health care lawyer review the rules before any real use.

## Run it

Needs Go 1.26 or newer and PostgreSQL 16 or newer.

    export DATABASE_URL=postgres://owner:password@localhost/core
    go build ./cmd/core
    ./core migrate      # build or update the database; needs an owner login with CREATEROLE
    ./core demo         # two made-up agencies, 200 trips, four logins (printed once)
    ./core pretend &    # pretend payers, clearinghouse and patient billing
    ./core serve        # browser pages, JSON interface and worker

Open `http://127.0.0.1:8090`. Run `./core` alone to see every command and setting. To add workers, run `./core work` as many times as you like, on any machine that reaches the database.

To use the real `patients` folder in place of the pretend one, set `PATIENTS_URL` to its address and `PATIENT_KEYS` to `AGENCY_ID=KEY`.

## Test it

    TEST_DATABASE_URL=postgres://owner:password@localhost/core_test go test -race ./...
    CORE_DB=... PATIENTS_DB=... node test/walkthrough.js
    ACCESS_DB=... CORE_DB=... PATIENTS_DB=... node test/gate.js

    go build -o core ./cmd/core
    DATABASE_URL=... go run ./crashtest -core ./core -trips 10000 \
        -crash-db "pg_ctl -D DATA stop -m immediate; pg_ctl -D DATA -w start"

- The first runs every stage, every way a send can go wrong, and this README's own examples. Without `TEST_DATABASE_URL` the database tests are skipped.
- The second clicks through the pages for each role, then passes a trip to the real `patients` folder and back. It needs Node with Playwright, `psql`, and two empty databases.
- The third puts the real `access` in front of both, and signs in as a biller, an auditor and an owner.
- The last is the crash test. The database must be empty.

### Crash test result, 2026-12-30

10,000 trips for four agencies with three worker programs, run twice. The second run freezes workers far more often (`-freezers 20`).

| | Normal | Many freezes |
| --- | ---: | ---: |
| Real time / business days covered | 5m25s / 74 | 6m39s / 90 |
| Workers killed with `kill -9` | 237 | 285 |
| Workers frozen past their time limit, then woken | 21 | 502 |
| Database crashes | 16 | 18 |
| Clearinghouse outages | 9 | 10 |
| Replies lost on purpose | 1,582 | 1,476 |
| Trips picked up after a worker died holding them | 383 | 1,444 |
| Sends with no clear answer that had arrived, and were not sent again | 494 | 616 |
| Sends that never arrived, and were sent again | 867 | 1,106 |
| **Claims expected / accepted** | **8,826 / 8,826** | **8,826 / 8,826** |
| **Billed twice** | **0** | **0** |
| Trips finished with no person / sent to a person | 8,868 / 1,132 | 8,868 / 1,132 |

In both, every trip ended where it should, for the reason it should.

Run again the same evening after the coding rules below were added, with `-freezers 20`: 513 freezes, 285 kills, 19 database crashes, 11 outages, 8,805 claims expected and accepted, 0 billed twice, 8,821 trips finished with no person and 1,179 sent to one. The totals differ because the made-up trips now include level 2 care, a nearer hospital, crew signatures and good and bad certifications.

Run twice more on 2026-12-31. After the speed work below, which changed how the worker picks its next trip: 556 freezes, 320 kills, 19 database crashes, 8,805 claims expected and accepted, 0 billed twice. Then with 144 patients who send in another insurance card while a claim is still out, some of whom take it back: 497 freezes, 284 kills, 18 database crashes, 8,916 claims expected and accepted, 0 billed twice, and every one of the 144 handled. Then with 206 claims that Medicare passes on to a supplement by itself: 519 freezes, 296 kills, 18 database crashes, 8,929 claims expected and accepted, 0 billed twice, and none of the 206 sent again.

This test found three real faults, all fixed, each now with its own small test:

- **A trip billed twice.** An earlier 10,000-trip run passed and the next one billed one trip twice. A worker had frozen in the instant between saving "sending" and sending, and its time limit had not started yet. With that fix undone, the many-freezes run bills a trip twice again and fails.
- **A trip billed twice, again.** After several clean runs of 10,000 trips, one more run billed one trip twice. A claim left in three pieces, the last only an end mark. A worker froze after the second piece. The clearinghouse had the whole claim and took it. The worker woke too late to send the end mark, wrote down "nothing was sent", and the claim went out again. Now a send that stops after any part has left counts as unknown, and core asks before it does anything else. A claim also leaves in one piece.
- **A payer blamed for our outage.** Days when a payer could not be reached counted toward the 14-day wait for an authorization, so trips went to a person too early.

After the second fix it ran four more times with twice the freezes (`-freezers 40`, about 1,000 to 1,200 freezes a run). No claim was billed twice in any of them. The last run was marked as failed: one claim was lost five times in a row, which the test does on purpose to about one message in ten. core then asks a person, as it should, and the test did not know what that person would do. Now it presses "try again" and still demands the right ending. With `-broken .3`, where nearly a third of all calls fail, that happened to 7 of 1,500 trips, and all 7 ended right.

One clean run is not proof. Run it with `-freezers 20` after any change to the worker.

### Speed with a million trips, 2026-12-30

Ten agencies with 1,060,000 trips, on a small two-processor machine. One agency has 112,000 of them.

| | Time |
| --- | ---: |
| Work page / waiting list / the next one | 127 ms / 63 ms / 20 ms |
| Find by trip number, claim number or last name | under 1 ms |
| Find by a common first name | 22 ms |
| Trip page / audit log, for everyone or one person | 1 ms / under 1 ms |
| Taking 800 new trips, 8 at a time | 0.9 s |
| All 800 worked through and their claims sent, 4 at a time | about 7 s |
| 300 new trips at one agency, next to 1,000 quiet agencies | 1.9 s (was 48 s) |
| The worker's next trip, with 60,000 stuck behind a service that is down | 0.6 ms (was 109 ms) |

To measure again, on the database a crash test left behind: `DATABASE_URL=... go run ./speedtest -copies 15 -others 9`.

## The stages

| Stage | What happens by itself | When a person is asked |
| --- | --- | --- |
| `received` | Trips with nobody transported are finished | `possible_duplicate`, `check_outcome` (the patient died, and the payer's rule is not known) |
| `qa` | Checks the facts a claim needs. Asks for a signature or physician certification that is missing or will not hold up, says why, then waits up to 7 days | `missing_facts`, `miles_disagree`, `missing_paper` |
| `authorization` | Asks the payer when a planned trip needs approval; waits up to 14 days | `authorization_denied`, `authorization_slow` |
| `insurance_review` | Puts payers in order, checks each was active, searches for coverage nobody mentioned | `payer_order` (no rule settles it, or a fact is missing) |
| `coding` | Level, miles, places and price | `check_level`, `miles_disagree` (a nearer hospital), `no_price`, `missing_facts` |
| `filing` | Makes the claim and freezes it | `too_late_to_file`, `already_billed` |
| `transmission` | Sends it, once | `claim_rejected` |
| `awaiting_payment` | Checks for an answer, even after asking a person about a silent payer; bills the next payer if there is one, unless the first [passed the claim on](#in-post-v1answers) | `payer_silent` after 45 days, `forwarded_silent` after 30 (the first payer passed the claim on and the next never answered), `answer_unclear`, `unexpected_answer`, `chart_changed` |
| `appeal` | If coverage had ended, looks for other coverage | `denied` |
| `invoicing` | Passes the balance to patient billing and waits for the end. If the patient adds insurance, files again | |
| `finished` | | |

`service_refused` and `kept_failing` can come up at any stage that talks to an outside service. A trip with no coverage skips from `coding` to `invoicing`.

### Coding rules

These follow the [`claims`](../claims/README.md) folder, which names the official source for each. When a fact that would change the answer is missing, a person is asked. The code is in `internal/flow/coder.go`.

- **ALS level 2 (A0433):** one of the listed procedures, such as intubation or a manual shock, done by a paramedic or advanced EMT on this crew. Or three full IV doses given by one. If the chart shows the procedure but not who did it, or a dose but not that it was full, a person chooses.
- **ALS level 1:** a procedure on the agency's ALS list, or an ALS assessment that the reported problem called for. "IV access" and `iv_access` are the same name.
- **The agency's lists:** `set-skills AGENCY_ID als NAME...` and `set-skills AGENCY_ID bls NAME...`. Each State decides which skills are reserved for ALS staff, so `add-agency` puts in only two examples. **Fill in both lists.** While the `bls` list is empty, a procedure on neither list counts as basic, which can bill too little. Once it is filled in, such a procedure goes to a person.
- **Miles:** when the crew's miles and the odometer differ by even a tenth, a person is asked. Parts of a tenth go up. Medicare takes whole miles from 100 up, and the next payer's claim then shows the same miles.
- **Miles past a nearer place:** Medicare pays only as far as the nearest place able to give the care. If `nearest_appropriate` is `false` or missing, a person enters the miles that count. Texas Medicaid pays the same way, so a person is asked when it is `false`, unless an earlier payer has already answered for all the miles.
- **Texas Medicaid in a health plan** (`other_medicaid` with `texas_medicaid_plan`): a planned trip needs the plan's approval. An emergency does not, and the State counts a move to another hospital as one when the first hospital lacked the care (`service_first_hospital_lacked`): [1 TAC 353.4(c)(2)(C)](https://law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-353-4). The filing days are those of Texas Medicaid.
- **Physician certification,** for planned Medicare and Medicare Advantage trips: who signed, who they work for, and when are all checked. A repeating trip needs the attending physician's own signature from the 60 days before. Whether every Advantage plan wants the same is not confirmed; we use the stricter reading.
- **Signature:** a crew member may sign for a patient who cannot, when the file also shows why, that nobody else could, and the hospital's proof. Nobody has to sign for a patient who has died.

- **When the patient died.** Before the ambulance was called: Medicare and Texas Medicaid pay nothing, and the trip ends. After the call but before loading: Medicare pays the basic level with no miles, and the claim shows QL ([Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf), 30.2.1 and 30.2.4). After loading: like any other trip. For other payers a person decides. Patient billing is told of the death even when the chart leaves the date empty.

**Who pays first.** Work and car insurance, then a job plan and Medicare, then a Medicare supplement, then Medicaid. Between a job plan and Medicare:

| Why the patient has Medicare (`medicare_basis`) | The job plan pays first when | Source |
| --- | --- | --- |
| `age` | It comes from a job the patient or a spouse still has, at an employer with 20 or more people | [42 CFR 411.172](https://www.ecfr.gov/current/title-42/section-411.172) |
| `disability` | The same, with 100 or more | [42 CFR 411.206](https://www.ecfr.gov/current/title-42/section-411.206) |
| `esrd` | The trip is in the first 30 months from `esrd_medicare_start` | [42 CFR 411.162](https://www.ecfr.gov/current/title-42/section-411.162) |

Otherwise Medicare pays first. When the chart leaves out a fact this needs, or a small employer shares its plan with others, a person is asked and told which fact is missing. Two job plans always go to a person. Medicare Advantage follows the same rules as Medicare ([42 CFR 422.108](https://www.ecfr.gov/current/title-42/section-422.108)).

**One cover is billed once.** A patient has Medicare once and Texas Medicaid once, but a chart can list two Medicare numbers, or Medicare next to an Advantage plan, or the state next to the health plan that runs Medicaid for it. core tries the Advantage or Texas plan first, bills the first one that was active that day, and leaves the other out. If the payer says that this coverage had ended, core goes on to the other. The chart has no field for hospice: when a patient in hospice has an Advantage plan, Medicare itself may be the one to bill, and a person has to know that.

**Every payer is billed the same charge for the same ride.** The next payer compares its claim with the last one's answer. Medicare counts whole miles from 100 miles up; the charge stays what the first payer was billed, also when the agency's prices have changed since.

**Filing deadlines.** A late claim goes to a person, who can close it or file it anyway and say why. Trips that wait for a person and run out of time within 30 days are at the top of the list, soonest first.

| Payer | Last day | Source |
| --- | --- | --- |
| Any plan with a `contract` that names a limit | That many days after the trip, or after the first payer's answer | The contract |
| Medicare, Medicare Advantage | 1 calendar year after the trip | [42 CFR 424.44](https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-B/part-424/subpart-C/section-424.44) (Original Medicare; we use the same for Advantage) |
| Texas Medicaid, also in a health plan | 95 days after the trip, the first payer's answer, or the day Medicaid was added (then at most 365 days after the trip) | [1 TAC 354.1003](https://law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-354-1003) |
| Commercial plans | 95 days, with or without a contract | [Texas Department of Insurance](https://tdi.texas.gov/hprovider/ppsb418faq.html) |
| Workers' compensation | 95 days after the trip | Labor Code 408.027, quoted in a [Texas Department of Insurance decision](https://www.tdi.texas.gov/medcases/medfee25/m4251441.pdf) |
| Everyone else | 95 days, so a person looks in time | Our choice |

Medicare takes appeals for [120 days after its notice arrives](https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-B/part-405/subpart-I/subject-group-ECFR3ec6343ada14c59/section-405.942). We count from the answer date, which is a little stricter. Core also refuses to send Medicare a replacement claim after an answer; that rule is from general knowledge and should be checked with the Medicare contractor.

## How it never bills twice

1. **One claim.** The database allows one original claim per trip per payer, and one replacement per claim. A claim cannot be changed after it is made.
2. **Written down first.** Before anything is sent, a row saying "sending" is saved. While that row is open or accepted, the database refuses another.
3. **Ask, never guess.** If the answer is lost or the worker dies, the next worker asks the clearinghouse whether that send arrived. It sends again only when the clearinghouse says no **and** says it has finished everything received up to well past our time limit.
4. **No late sends.** Each send has a time limit, and the clock starts before "sending" is saved. A worker that freezes and wakes up checks the clock at the moment it writes to the line, and does not send if its time is over. If a part had already left, that is an unclear send, and rule 3 applies.
5. **One ride, one trip.** A second trip for the same patient, day and pickup goes to a person.

What this rests on: the clearinghouse must be able to say whether a send arrived and how far it has caught up. The pretend one can. **Before connecting a real one, confirm that it can too.** If it cannot, an unclear send must go to a person. Also ask it to refuse a second claim with the same claim number: a worker that froze between looking at the clock and writing to the line, a few millionths of a second, could still send late, and only the receiver can close that gap.

## How it recovers

`migrate` can run while the program works: it gives way to live work and tries again.

Each step is one database transaction, so a worker that dies leaves the trip exactly where it was. While a worker waits for an outside service it holds a two-minute lease; if it dies, the lease runs out and another worker takes the trip. Failures are tried again after 30 seconds, then longer each time up to an hour, and go to a person after 8 in a row. When a service is down for everyone, trips wait and nobody is bothered; the work page says what is down. If the clearinghouse can be reached but loses the same claim five times, a person is asked; "try again" gives it five more tries.

## People

Everyone signs in with a password and a six-digit code from an authenticator app. Five wrong tries lock the login for 15 minutes. A person has one role at each agency:

| Role | Can do |
| --- | --- |
| `viewer` | Look |
| `reviewer` | Fix charts: received, QA and coding |
| `biller` | All waiting work |
| `manager` | The same, plus close a trip without billing it, and read the audit log |

Agencies are kept apart by the database itself: a query for one agency cannot see another's rows, even if the program has a mistake.

### One sign-in for everything

Set `LM_ACCESS_KEYS` to the path of `data/keys/public.txt` from the [`access`](../access/README.md) folder. Core's own sign-in is then off, and the pages believe only the signed pass that the gate puts on each request. It may be set before `access` has started for the first time; until the file is there, nothing opens. A changed key is picked up while running.

| Permission at the gate | Here |
| --- | --- |
| `trips.look` | `viewer` |
| `trips.look`, `trips.work` | `biller` |
| Those and `log.look` (a billing company owner) | `manager` |
| `log.look` | May also read the audit log |

A person from the gate shows up in the log as `acc_` and their user ID, with their name. They have no password here. The JSON interface keeps its keys. Without `LM_ACCESS_KEYS` nothing changes.

**The audit log** records every move, decision, sign-in and send. The program can only add to it, and the database refuses changes and deletions from the owner's login too. Someone with full control of the database could still remove that lock, so for real use also copy the log somewhere they do not control.

### The working day

- **Waiting** lists what needs a person, with the reasons and how many of each. Choose a reason to work through one kind.
- **Next** comes up after every answer: the same stage first, and never what somebody else took.
- **Notes** hold what a payer or a crew said. They are part of the audit log, so nobody can change them later. The list shows how the newest one starts.
- **Another day:** a person can put a trip aside for up to 90 days. It leaves the list, stays in their name and comes back by itself. Core refuses a day after the last one that still helps.
- **Many at once:** when one cause stopped many trips, such as a price that was missing, choose the reason and start up to 1,000 of them again. Trips that somebody else took or that were put aside stay as they are, and each one is in the log under the person's name.

## JSON

IDs are text of 1 to 64 letters, digits, `-` or `_`. Money is whole cents. Dates are `YYYY-MM-DD`. Every call needs `Authorization: Bearer <key>`; a key belongs to one agency (`./core add-key AGENCY_ID LABEL`). Sending the same `message_id` with the same body again gives the same answer and changes nothing, so it is always safe to retry.

Errors come with status 400 (fix it), 401 (bad key), 403 (not yours), 404 (not found), 409 (does not fit what is on file) or 500 (send it again):

<!-- example: error -->
```json
{"error": "bad_date", "message": "date_of_service must be a date written YYYY-MM-DD."}
```

### In: `POST /v1/trips`

A new trip, or a newer chart for one we have. `trip` is the same shape as one of the `trips` the `claims` folder reads. Core keeps all of it and uses the fields below. Missing facts are allowed: QA finds them.

If a newer chart arrives before a claim is out, the trip starts over with the new facts. After that, a person decides.

<!-- example: trip -->
```json
{
  "message_id": "chart-2001-1",
  "trip": {
    "agency_id": "pecan-ems",
    "trip_id": "PC-2001",
    "date_of_service": "2026-12-28",
    "pickup_time": "09:05", "dropoff_time": "09:40",
    "vehicle": "ground",
    "outcome": "transported",
    "patient": {
      "first_name": "Rosa", "last_name": "Ejemplo", "birth_date": "1950-02-03", "death_date": "",
      "address": {"street": "10 Example Street", "city": "Pecan", "state": "TX", "zip": "75000"},
      "language": "es", "email": "rosa@example.com", "email_consent": true, "phone": "555-010-0110", "text_consent": true,
      "guardian_name": "", "under_physician_care": true, "medicare_basis": "age", "esrd_medicare_start": ""
    },
    "call": {"immediate_response": true, "repetitive": false, "als_assessment_needed_by_call": false},
    "crew": [{"name": "J. Example", "level": "paramedic"}, {"name": "B. Example", "level": "emt"}],
    "care": {
      "als_assessment_by": "",
      "procedures": [{"name": "Splinting", "done_by": "B. Example"}],
      "medications": [{"name": "Example drug", "route": "oral", "administrations": 1, "full_protocol_dose": true, "done_by": "J. Example"}],
      "specialty_care": null
    },
    "origin": {"kind": "residence", "name": "Residence", "address": {"street": "10 Example Street", "city": "Pecan", "state": "TX", "zip": "75000"}},
    "destination": {"kind": "hospital", "name": "Example Medical Center", "address": {"street": "1 Example Way", "city": "Pecan", "state": "TX", "zip": "75000"}},
    "nearest_appropriate": true, "service_first_hospital_lacked": "",
    "mileage": {"odometer_at_pickup": 48210.2, "odometer_at_destination": 48219.6, "charted_miles": 9.4},
    "necessity": {"why_other_transport_unsafe": "hip pain after a fall, unable to stand"},
    "pcs": {"signer_name": "A. Example", "signer_role": "registered_nurse", "signer_employer": "treating_facility", "signer_knows_patient": true,
      "attending_physician_could_not_sign": true, "signed_date": "2026-12-28", "signed_time": "10:30", "certifies_necessity": true},
    "signature": {"kind": "patient", "signed_date": "2026-12-28", "authorizes_billing": true, "why_patient_could_not_sign": "",
      "crew_member": "", "crew_statement_date": "", "nobody_else_could_sign": null, "receiving_facility": "", "received_date": "", "received_time": "",
      "facility_proof": "", "facility_proof_date": ""},
    "authorizations": [{"kind": "medicare", "number": "AUTH1", "decision": "approved", "valid_from": "2026-12-01", "valid_to": "2026-12-31"}],
    "payers": [{"kind": "medicare", "name": "Medicare Part B", "office_ally_payer_id": "TEST", "member_id": "TEST-PAID-1", "group_number": "",
      "active_on_date_of_service": true, "qmb_only": false, "texas_medicaid_plan": false, "texas_regulated_plan": false, "in_network": true, "eligibility_added_date": "",
      "contract": {"source": "", "term_sources": {}, "filing_limit_days": null, "appeal_limit_days": null, "authorization_for_non_emergency": null, "pcs_for_non_emergency": null},
      "group_plan": {"from_current_employment": null, "employer_size": null, "multi_employer": null}}],
    "payer_order_proof": ""
  }
}
```

| Field | Meaning |
| --- | --- |
| `outcome` | `transported`, `no_transport`, or how the patient died: `died_before_dispatch`, `died_before_loading`, `died_after_loading` |
| `vehicle` | Anything with "air" or "wing" in it is an air ambulance |
| `immediate_response` | An emergency response. Leave it out if not charted |
| `repetitive` | A repeating scheduled trip, such as dialysis |
| `als_assessment_needed_by_call` | Did the problem reported by the caller need an ALS crew to assess it? |
| `crew`, `done_by` | `level` is `emt`, `aemt` or `paramedic`. `done_by` is a name from `crew` |
| `route` | `iv_push`, `iv_infusion`, or anything else for a drug not given by IV. If left out, it may count as an IV dose, so a person can be asked |
| `nearest_appropriate` | Was this the nearest place able to give the care? |
| `signer_role` | `attending_physician`, `physician_assistant`, `nurse_practitioner`, `clinical_nurse_specialist`, `registered_nurse`, `licensed_practical_nurse`, `social_worker`, `case_manager` or `discharge_planner`. Anyone else may not sign |
| `signer_employer` | `attending_physician`, `treating_facility` or `ambulance_company` |
| `kind` of signature | `patient`, `representative` or `crew`. The fields after `authorizes_billing` are for `crew`. `facility_proof` is `facility_statement`, `signed_trip_report`, `admission_sheet`, `medical_record`, `facility_log` or `other_internal_record` |
| `kind` of authorization | The payer's kind, or the `claims` names: `medicare_rsnat`, `texas_medicaid`, `plan` |
| `kind` of place | `residence`, `scene`, `hospital`, `skilled_nursing`, `custodial_facility`, `dialysis_center`, `hospital_dialysis`, `physician_office`, `diagnostic_site`, `transfer_point`, `physician_stop` |
| `charted_miles` | With the patient on board. If empty, the odometer is used |
| `kind` of payer | `medicare`, `medicare_advantage`, `medicare_supplement`, `texas_medicaid`, `other_medicaid`, `commercial`, `auto_no_fault`, `liability`, `workers_comp`, `va` |
| `contract` | What the agency's contract with the plan says, and in `source` where that is written. Without a `source` it is not used, except for a single term that `term_sources` gives a source for. What it says comes before what [Settings](#settings) has on file for the plan. It never overrules Medicare or Texas Medicaid. `appeal_limit_days` counts from the plan's answer. `authorization_for_non_emergency` and `pcs_for_non_emergency` decide whether planned trips need those |
| `medicare_basis`, `esrd_medicare_start` | Why the patient has Medicare: `age`, `disability` or `esrd` (kidney failure), and the first month of Medicare for kidney failure |
| `group_plan` | On a job plan: `from_current_employment`, `employer_size` and `multi_employer`. These decide [who pays first](#coding-rules) |
| `eligibility_added_date` | The day Medicaid was given, when that was after the trip |
| `payer_order_proof` | If filled in, `payers` is already in billing order |
| `language`, `email`, `phone`, consents, `guardian_name` | Passed to patient billing |

### Out: where a trip stands

The answer to `POST /v1/trips` and `POST /v1/answers`, and what `GET /v1/trips/{trip_id}` returns.

<!-- example: status -->
```json
{
  "agency_id": "pecan-ems",
  "trip_id": "PC-2001",
  "stage": "awaiting_payment",
  "status": "needs_person",
  "outcome": "",
  "waiting_for": {"reason": "payer_silent", "detail": "Medicare Part B has not answered since 2026-12-30. Call them.", "since": "2027-02-13", "act_by": ""},
  "claims": [
    {"claim_id": "LM7KQ2MXB4N8RT", "payer": "Medicare Part B", "status": "sent", "charge_cents": 135680, "paid_cents": 0, "sent_on": "2026-12-30"}
  ]
}
```

`status` is `moving`, `needs_person` or `finished`. `waiting_for` is `null` unless a person is needed; its reasons are in the stages table, and `act_by` is the last day it still helps: the last day to file, or to appeal to Medicare. It is empty when nothing runs out, or when we do not know. A claim is `ready`, `sent`, `rejected` (never reached the payer), `paid`, `denied`, `appealed` or `replaced`. `outcome` is empty until the trip is finished:

| `outcome` | |
| --- | --- |
| `paid_by_insurance` | Nothing was left for the patient |
| `paid_by_patient` | |
| `patient_owes_nothing` | Patient billing found the law does not let the patient be billed |
| `written_off` | By patient billing |
| `in_collections` | An approver in patient billing sent the bill to collections |
| `nobody_transported` | |
| `duplicate` | A person said so |
| `closed_by_manager` | Closed without billing |

### In: `POST /v1/answers`

A payer's decision that someone else read, such as the `payments` folder. For a paid claim the five amounts must add up to the charge. An answer nobody was waiting for changes nothing and goes to a person, who sees the old and the new one side by side. They can keep the first, or go on from the new one: a denial can be appealed, the next payer is billed, and patient billing gets the new balance. When the next payer was already billed on the first answer, core does not untangle that; the person has to call both.

<!-- example: answer -->
```json
{
  "message_id": "era-77-1",
  "agency_id": "pecan-ems",
  "claim_id": "LM7KQ2MXB4N8RT",
  "answered_on": "2026-12-30",
  "result": "paid",
  "paid_cents": 80000,
  "adjustment_cents": 35680,
  "deductible_cents": 0,
  "coinsurance_cents": 20000,
  "copay_cents": 0,
  "denial_reason": "",
  "denial_text": "",
  "forwarded": false,
  "answered_by": ""
}
```

**Claims that a payer passes on.** Medicare sends most claims on to the Medicare supplement or Medicaid by itself. Billing that payer as well would be a duplicate, so set `forwarded` to `true` when the first payer says so: claim status 19, 20 or 21 in its payment file, or remark MA18 or N89. Core then records a claim that it does not send, tells you its number in a `claim.forwarded` event, and waits for the next payer. That payer only knows the first claim's number, so send its answer with that `claim_id` and with `answered_by` set to its kind, such as `medicare_supplement`. After 30 days without an answer a person is asked. Medicare wants at least 15 work days ([MLN Matters SE0504](https://www.cms.gov/outreach-and-education/medicare-learning-network-mln/mlnmattersarticles/downloads/se0504.pdf), [SE0909](https://www.hhs.gov/guidance/sites/default/files/hhs-guidance-documents/se0909.pdf)). What status 19 means: [X12](https://x12.org/resources/requests-for-interpretation/rfi-2025-835837payer-crossover-process).

`result` is `paid` or `denied`. With `denied`, `denial_reason` is `not_covered`, `not_medically_necessary`, `provider_error`, `coverage_inactive` or `other`.

### Out: `GET /v1/events?limit=100`

What other folders need to act on, oldest first, until each is acknowledged with `POST /v1/events/{event_id}/ack` (no body). Handle an event, then acknowledge it. If you stop in between you will see it again, so skip any `event_id` you already handled.

<!-- example: events -->
```json
{
  "events": [
    {"event_id": "evt_7KQ2MXB4N8RTY3HWCDEF", "type": "claim.answered", "agency_id": "pecan-ems", "trip_id": "PC-2001", "date": "2026-12-30",
     "claim_id": "LM7KQ2MXB4N8RT", "result": "paid", "paid_cents": 80000, "denial_reason": ""}
  ]
}
```

<!-- example: ack -->
```json
{"acked": true, "event_id": "evt_7KQ2MXB4N8RTY3HWCDEF"}
```

Every event has the first five fields. The rest depends on `type`:

| `type` | Extra fields | What to do |
| --- | --- | --- |
| `document.needed` | `document` (`signature` or `physician_certification`), `why` (such as "there is none" or "it was signed 61 days before the trip, and the limit is 60"), `patient`, `date_of_service` | Find the paper, then send the chart again with it |
| `claim.forwarded` | `claim_id` (ours, never sent), `forwarded_from`, `payer`, `payer_kind`, `date` | Expect the next payer's answer under the number in `forwarded_from` |
| `claim.answered` | `claim_id`, `result`, `paid_cents`, `denial_reason` | For your records |
| `trip.finished` | `outcome`, `by` (the name of the person who ended it, or empty) | For your records |

### Out: to patient billing

Core sends `POST /v1/balances` in the shape the [patients README](../patients/README.md) describes, reads its `/v1/trips/{trip_id}` and `/v1/events`, and acts on `claim.refile_requested` and `claim.refile_cancelled`. Every event is acknowledged as soon as it is saved. Insurance that arrives while a payer has the claim, or while a person is on the trip, waits in core: the trip page shows it, and it is billed when the trip is free. If the patient cancels or replaces it before then, it is never billed. The balance is saved before the first try, so a retry is always the same message.

### Out: to the clearinghouse and payers

The pretend ones answer at `HOUSE_URL`. A real connection has to do the same work. The exact fields are in `internal/flow/partners.go`.

| Call | Asks |
| --- | --- |
| `POST /eligibility` | Was this patient covered that day? With no payer: is there any coverage? |
| `POST /authorizations` | Approve this trip. The same `request_id` never opens two requests |
| `POST /sends` | Here is a claim or an appeal |
| `GET /sends/{agency_id}/{send_id}` | Did this arrive? How far have you caught up? |
| `GET /answers/{agency_id}/{claim_id}?on=DATE&by=KIND` | Has the payer decided? With `by`, the question is about the payer of that kind that the claim was passed on to, and the answer must repeat it in `answered_by` |

### Health: `GET /v1/health`

Needs no key.

<!-- example: health -->
```json
{"mode": "test", "ok": true}
```

**One fix for all trips of a patient.** Somebody on dialysis has 13 trips a month. When their member number is wrong, all of them wait for the same thing. Correcting the insurance, trying again, passing the bill to the patient and closing can count for all the patient's trips that wait at the same stage, for the same reason, with the same insurance. Trips that somebody else has taken are left alone. Each trip gets its own decision in the log. Facts, miles, papers and appeals belong to one trip and stay one by one.

## Settings

A manager opens **Settings** to change the agency's name, NPI, time zone, prices and both lists of procedures, to let people in, and to make or end the keys of other programs. The audit log shows each change, before and after.

- **Contracts with plans are kept once.** The manager writes down what a contract says: days to file and to appeal, whether planned trips need authorization or a physician's certification, and where that is written. It counts for every chart that names the plan, by one of its names or by its Office Ally number, also for trips already on file. The last days of trips that wait for a person are worked out again. After a change, press "Try again" on trips that were too late to file.
- **A price can be missing.** Then a trip that needs it waits for a person. Claims already made keep their price.
- **Two managers at once.** If somebody saved after you opened the page, yours is not saved, and you see what is there now.
- **People set their own password.** The manager gets a link to hand over, because core sends no email. It works once, for three days, and the person needs an authenticator app, which scans a square code on that page. Nobody else sees the password. A new link, for a lost phone or password, ends the old password once it is used.
- **A manager cannot reach into other agencies.** A new link for somebody who also works elsewhere needs a manager of all those agencies. Nobody can change their own access, so an agency always keeps a manager.
- **Behind the shared sign-in**, people are added there and that section is gone. A company owner, who may work and read the log at every agency, can also add an agency at `/new-agency`. It starts without prices.

The gate in `access` refuses addresses it does not know. These are the new ones:

```json
{"on": "GET /a/{agency}/settings", "act": "look", "need": "log.look", "say": "Opened the billing settings"},
{"on": "POST /a/{agency}/settings/{what}", "act": "change", "need": "log.look", "say": "Changed the billing settings"},
{"on": "GET /new-agency", "act": "look", "need": "log.look", "say": "Opened the form for a new agency"},
{"on": "POST /new-agency", "act": "change", "need": "log.look", "say": "Added an agency to the billing engine"}
```

`GET /join` and `POST /join` stay closed there: they do not exist behind the gate. core itself also checks that the person may work.

## Where things are

- `internal/flow`: stages, worker, people's decisions, sign-in. `schema.sql` is the database.
- `internal/web`: pages and JSON interface.
- `internal/pretend`: pretend payers, clearinghouse, patient billing, and made-up trips. The words in a made-up member number decide what its payer does; see the top of `house.go`.
- `crashtest`: the crash test.
- `speedtest`: how fast the pages and queues are with a lot of trips on file.

## Not here yet

- **The full coding rules.** Core has a plain coder: level, miles, places, price. The `claims` folder has the full rules and writes real claim files. Joining the two is the next step.
- **The `mailroom`, `payments` and `charting` folders** can talk to core through the JSON above, but nothing has been wired up or tested yet.
- A real clearinghouse.
- A page for a company owner to add an agency without the shared sign-in. Use `add-agency`.
- After a new agency is added, patient billing needs its key: put it in `PATIENT_KEYS` and start core again.
- Appeal deadlines of plans whose contract is not on file. The task says to look at the payer's letter.
