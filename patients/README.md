# Patient billing

Takes a patient balance as JSON, works out who may be billed and how much, sends statements on a schedule, and gives patients a phone website in English and Spanish. **Made-up data only. Payments, email, texts and mail are always in test mode; there is no live mode to turn on.**

This is software, not legal advice. Have a health care billing lawyer review the rules before any real use.

## Run it

Needs Go 1.26 or newer and PostgreSQL 16 or newer.

    export DATABASE_URL=postgres://owner:password@localhost/patients
    go build ./cmd/patientbilling
    ./patientbilling migrate     # build or update the database; needs an owner login with CREATEROLE
    ./patientbilling demo        # two made-up agencies, six trips, two staff logins (printed once)
    ./patientbilling serve       # website, staff pages, JSON interface and worker

Patients use `http://localhost:8080`. Staff use `http://localhost:8080/staff`. Run `./patientbilling` alone to see every command and setting. The program does its work as the limited database role `patients_app`, which `migrate` creates.

### One sign-in for everything

Set `LM_ACCESS_KEYS` to the path of `data/keys/public.txt` from the [`access`](../access/README.md) folder. The staff sign-in is then off, and the staff pages believe only the signed pass that the gate puts on each request. Patients still open their own bills with the code from their letter. It may be set before `access` has started for the first time; until the file is there, nothing opens. A changed key is picked up while running.

| Permission at the gate | Here |
| --- | --- |
| `bills.look` | Read everything, change nothing |
| `bills.look`, `bills.work` | `biller` |
| Those and `log.look` (a billing company owner) | `approver` |

A person from the gate shows up in the log as `acc_` and their user ID, with their name. They have no password here. The JSON interface keeps its keys. Without `LM_ACCESS_KEYS` nothing changes.

## Test it

    TEST_DATABASE_URL=postgres://owner:password@localhost/patients_test go test -race ./...
    DATABASE_URL=postgres://owner:password@localhost/empty_db node test/walkthrough.js

    go build ./cmd/patientbilling
    DATABASE_URL=postgres://owner:password@localhost/other_empty_db go run ./crashtest -patients 3000 \
        -crash-db "pg_ctl -D DATA stop -m immediate; pg_ctl -D DATA -w start"

The first runs the rules, every pause and this README's own examples on a real database. The second clicks through the whole site at phone size and needs Node with Playwright. Without `TEST_DATABASE_URL` the database tests are skipped.

### Crash test result, 2026-12-30

3,000 made-up patients on the real website for 290 business days, in 5 minutes. Fifteen kinds of patient: some pay, some pay by plan or stop paying one, some never answer, some add insurance, ask for help, dispute the bill, go bankrupt or die.

| | |
| --- | ---: |
| Programs killed with `kill -9` | 217 |
| Programs frozen for days of business, then woken | 62 |
| Database crashes | 18 |
| Answers lost on the way to a patient or another program | 3,716 |
| Bills and reminders sent | 9,933 |
| Taken in payments, and found in the books | $1,896,762.59 |
| **Paid twice / billed during a pause / forgotten** | **0 / 0 / 0** |

An audit that uses none of the program's own code checks every bill from the tables. When the program is broken on purpose, so that a double tap pays twice or statements come too soon, it fails. One person asking and approving cannot even be tried: the database refuses it. The first run found a real fault, now fixed: a bill was forgotten for good when an approver said no to collections.

### Speed with 100,000 bills, 2026-12-30

One agency with 100,900 bills and 440,000 letters, on a small two-processor machine:

| | Before | Now |
| --- | ---: | ---: |
| The patient's bill page | 96 ms | 0.6 ms |
| The staff page for one trip | 93 ms | 0.9 ms |
| A busy day: 9,042 statements and 7,512 notices, 34,587 messages in all | 143 s | 31 s |
| Looking again, every minute, with nothing left to do | 13 s | 0.3 s |

Exactly the same messages went out before and after. Measured again on 2026-12-31, with one envelope for a person's bills and a square code on every letter: 14,558 statements, 32,630 messages in all, in 43 s. To measure again, on the database a crash test left behind: `DATABASE_URL=... go run ./speedtest -copies 750`, then with `-from` and a day when bills are due.

## How a bill moves

1. A balance arrives. The rules decide: `bill`, `hold`, `do_not_bill` or `review`.
2. A statement goes out that day, or with the person's [next envelope](#many-trips-one-envelope), then every 30 days, four in all. It goes by mail, plus email and text if the patient agreed. A reminder goes by email and text a week before each due date.
3. After the fourth is past due, and at least 120 days after the first, the worker asks a person whether to send the bill to collections. It never does so alone. If the approver says no, the statements start over a month later, and it asks again after that round. To stop for good, write the bill off.
4. The patient can pay, add insurance, start a plan, ask for help, dispute it, or tell us about a bankruptcy or a death at any point.

**Pauses.** While any of these is open, no bill, reminder or plan notice goes out, waiting ones are pulled back, no payment is taken, and nothing goes to collections. The database itself refuses to store a bill for a paused trip. If the bill was already in collections, a recall goes out.

| `reason` | Starts when | Ends when |
| --- | --- | --- |
| `payer_pending` | A payer has not answered | A balance arrives with the answer |
| `insurance_added` | The patient adds insurance; the claim goes back for filing | A balance arrives with the matching `refile_event_id` and an answer, or staff find the insurance is no good and tell the patient |
| `dispute` | The patient says something is wrong | Staff answer, or a write-off is approved |
| `help_request` | The patient asks for financial help | Staff answer, or a write-off is approved |
| `bankruptcy` | Anyone reports it. Covers all of the person's trips at the agency | Staff record a dismissal, or a write-off is approved |
| `death` | Anyone reports it. Covers all of the person's trips at the agency | Staff name the estate's representative, or a write-off is approved |
| `needs_review` | The law or the facts need a person, or there is no way to reach the patient | Staff decide the amount, or enter an address |
| `bad_address` | A letter came back. Covers the person's bills to the same address | Staff, the patient or a new balance give another address |
| `card_photo` | The patient sends a photo of an insurance card | Staff enter the insurance (then `insurance_added` takes over), or tell the patient why not |

When the last pause ends, statements start over from the first one.

Every letter has a square code to scan. It opens the website on the patient's phone, in their language, with the code of the bill filled in. They still enter the date of birth.

**A person decides** every write-off, refund and collections request. It must be an `approver`, and never the one who asked. The database checks both, and refuses a write-off or refund entry that has no matching approval.

## In the office

Staff work at `/staff`. The list shows what waits, by kind. When a patient phones, staff can:

- **Find** the patient by name, phone number, trip, claim, or the code on the bill.
- **Enter what the patient says:** insurance, a payment plan, a request for help, a dispute, or how to reach them. It does the same as on the website, and the log shows who typed it. Payments stay on the website, so nobody reads a card number over the phone.
- **Mail the bill again,** once a day at most. A copy changes no dates and does not count as a statement.
- **Change the address,** for all of that person's bills here. It stands until the sender has a new address too. On the website a patient changes it for the bills they see there.
- **Record a letter that came back.** It holds the person's bills to that address, because time should not run against someone who saw no bill.
- **Write a note.** Notes are part of the audit log, so nobody can change them, and the patient does not see them.

## Many trips, one envelope

Someone on dialysis rides three times a week. Each ride keeps a bill of its own, with its own pauses and its own last statement, but they reach the person together:

- **Statements for one person that go out on one day share an envelope.** Its first page lists every bill inside and adds them up. Somebody with 78 rides in half a year gets 7 envelopes, not 78 first letters and all that follow.
- **A new bill waits for the person's next envelope,** 30 days at most (the days between statements), and only once. It does not wait when the trip is more than 240 days old, or when somebody billed the patient before.
- **One email or text says it for all of them.** The others are marked `merged`.
- **Insurance and requests for help count for all of them,** if the person leaves the box ticked. Insurance is left out for trips from before it started, and a typing mistake is corrected for all at once. A bill that is on hold for something else is left alone.
- **The office answers once.** Staff ask to forgive the same share of each bill, and an approver decides on all of them with one button. Each bill still gets its own approval by a second person, with its own amount, and its own line in the log.
- **On the website the person sees all these bills,** opens any of them without signing in again, and can pay all at once. Then the whole total is taken or nothing. Bills on hold are left out. If the total has changed since the page was opened, nothing is taken.

Bills belong together when the name, the date of birth, the mailing address, and the parent or estate are all the same. A name and birth date alone are not enough. When someone has died, the website shows no other bills.

## Photos from a phone

A patient can send a photo of the insurance card instead of typing what it says, or proof of income after asking for help. Up to four at once and twelve for one bill, 15 MB each, JPEG or PNG.

- **Every picture is drawn again before it is kept.** It is turned upright, made no longer than 2,200 pixels a side, and saved as a new JPEG. Nothing else in the file stays: not the place and time that phones save, and nothing hidden in it.
- A photo of a card holds the bill until a person has read it. They enter the insurance and the claim goes back for filing. If it cannot be read, they tell the patient, and billing starts over.
- Only staff of the agency can open one. The log says who looked, once a day for each photo.
- `POST /bill/photo` is the only address that takes files. Everything else still takes plain text up to 1 MB.

## Settings

An approver opens **Settings** to change the name, phone, address and time zone that letters use, how patients are billed, who may work here, and the keys of other programs. The page lists the last 50 changes, before and after.

| How patients are billed | At first | Allowed |
| --- | ---: | --- |
| Days between statements | 30 | 14 to 90 |
| How many statements | 4 | 3 to 12 |
| Days before collections may be asked for | 120 | 120 to 365 |
| Smallest payment a month on a plan | $25.00 | $1.00 to $500.00 |
| Longest payment plan, in months | 24 | 2 to 60 |

- **Bills already on their way keep their promises.** A due date already printed stays. A plan already agreed stays. A bill that has had its last statement gets no more of them when the number goes up. When the number goes down, the next statement is the last one and says so. Nobody is put up for collections without that notice.
- **People set their own password**, with a link from an approver that works once, for three days. A new link, for a lost phone or password, ends the old password once it is used. For somebody who also works elsewhere it takes an approver of all those agencies.
- **Nobody can change their own access**, so an agency always keeps an approver.
- **Behind the shared sign-in**, people are added there and that section is gone. A company owner can also add an agency at `/new-agency`.

The gate in `access` refuses addresses it does not know. These are the new ones:

```json
{"on": "GET /staff/{agency}/settings", "act": "look", "need": "log.look", "say": "Opened the settings for patient bills"},
{"on": "POST /staff/{agency}/settings/{what}", "act": "change", "need": "log.look", "say": "Changed the settings for patient bills"},
{"on": "GET /staff/{agency}/trip/{trip}/photo/{id}", "act": "look", "need": "bills.look", "say": "Opened a patient's photo"},
{"on": "GET /new-agency", "act": "look", "need": "log.look", "say": "Opened the form for a new agency"},
{"on": "POST /new-agency", "act": "change", "need": "log.look", "say": "Added an agency to patient billing"}
```

`GET /join` and `POST /join` stay closed there: they do not exist behind the gate. `/bill/photo` is for patients, like the rest of `/bill`.

## Who can be billed

When a fact is missing, the rules take the reading that protects the patient, or ask a person. Each answer lists the laws it used.

| Case | Result | Source |
| --- | --- | --- |
| Medicaid, alone or behind another payer | Never billed. A trip Medicaid does not cover, with a signed form, goes to a person | [42 CFR 447.15](https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-C/part-447/subpart-A/section-447.15); [1 TAC 354.1131](https://regulations.justia.com/states/texas/title-1/part-15/chapter-354/subchapter-a/division-11/section-354-1131) |
| Qualified Medicare Beneficiary | Never billed | [Social Security Act 1902(n)(3)(B), from CMS](https://www.cms.gov/files/document/mln7936176-prohibition-billing-qualified-medicare-beneficiaries.pdf) |
| Medicare paid | Unmet deductible and coinsurance only | [42 CFR 414.610(b)](https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-B/part-414/subpart-H/section-414.610) |
| Medicare Advantage paid | Cost share only | [42 CFR 422.214](https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-B/part-422/subpart-E/section-422.214) * |
| Medicare says not medically necessary | Not billed without a signed notice; with one, a person checks it | [42 CFR 411.404](https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-B/part-411/subpart-K/section-411.404) *; [CMS manual, chapter 30](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c30.pdf) |
| Work injury | Not billed unless finally ruled not covered | [Texas Labor Code 413.042](https://statutes.capitol.texas.gov/Docs/LA/htm/LA.413.htm); [Texas Department of Insurance](https://tdi.texas.gov/wc/hcprovider/hcpfaq.html) |
| VA paid for emergency care | Never billed. A VA denial goes to a person | [38 CFR 17.1008](https://www.ecfr.gov/current/title-38/chapter-I/part-17/subject-group-ECFR8aa781583c86421/section-17.1008) |
| Air ambulance, out of network | Cost share only | [45 CFR 149.440](https://www.ecfr.gov/current/title-45/subtitle-A/subchapter-B/part-149/subpart-E/section-149.440) |
| Ground ambulance, out of network, plan regulated by Texas or not known | Copay, coinsurance and deductible only, for trips from 2024-01-01 until 2027-09-01. Trips outside those dates go to a person | [S.B. 2476](https://capitol.texas.gov/tlodocs/88R/billtext/html/SB02476F.htm), extended by [S.B. 916](https://capitol.texas.gov/tlodocs/89R/billtext/html/SB00916F.HTM); [Texas Department of Insurance](https://tdi.texas.gov/bulletins/2025/b-0011-25.html) |
| Ground ambulance, out of network, plan known not to be regulated by the state | The share the plan gives the patient. No cap applies | The federal No Surprises Act rule above covers air ambulances |
| Out of network in another state | A person decides | Only Texas rules are built in |
| First bill later than the first day of the 11th month after a Texas trip | A person decides | [Civil Practice and Remedies Code 146.002, 146.003](https://statutes.capitol.texas.gov/Docs/CP/htm/CP.146.htm) |
| Patient under 18 | The named parent or guardian, never the child | [Texas Family Code 151.001](https://statutes.capitol.texas.gov/Docs/FA/htm/FA.151.htm) |
| Patient has died | The estate only, by mail to its representative. Family is never billed | [CFPB](https://www.consumerfinance.gov/ask-cfpb/am-i-responsible-for-debts-of-a-deceased-relative-en-1467/); [FTC](https://consumer.ftc.gov/articles/debts-and-deceased-relatives) |
| Bankruptcy | All billing stops | [11 U.S.C. 362, from the court](https://www.wawb.uscourts.gov/node/722); [11 U.S.C. 524](https://uscode.house.gov/us/usc/t11/s524/) |

Other rules the program follows:

- Financial help is decided person by person and never as a routine: [OIG Advisory Opinion 12-16](https://www.oig.hhs.gov/documents/advisory-opinions/652/AO-12-16.pdf). The suggested discount uses the [2026 federal poverty guidelines](https://aspe.hhs.gov/topics/poverty-economic-mobility/poverty-guidelines); update `povertyFirstCents` in `internal/rules/rules.go` each January.
- While no insurance is on file, the letter and the website ask about it before they ask for money.
- Disputes stop billing: [Texas Finance Code 392.202](https://statutes.capitol.texas.gov/docs/FI/htm/FI.392.htm). That law is for outside debt collectors; we hold our own bills to it.
- Money collected in error goes back quickly: [42 CFR 489.41](https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-G/part-489/subpart-D/section-489.41). That rule is for Medicare providers with an agreement; we use it for everyone.
- Texts stop on request and go out only from 9 a.m. to 8 p.m. local time: [FCC rule, 47 CFR 64.1200](https://www.federalregister.gov/documents/2026/10/26/2026-21821/enhancing-the-ability-of-consumers-to-control-the-robocalls).
- A written plan of more than four payments can call for loan-style disclosures, even with no interest: [12 CFR 1026.2(a)(17)](https://www.ecfr.gov/current/title-12/chapter-X/part-1026) *. The plan page shows the total, interest and fees, but a lawyer should decide whether that is enough.

\* Written from general knowledge; these pages were not opened while building this. For the Texas statutes, the state's site gave only its front page, so those rows rest on search excerpts, the bills and agency pages. Check them all against the current text.

## JSON

IDs are text of 1 to 64 letters, digits, `-` or `_`. Money is whole cents. Dates are `YYYY-MM-DD`. Every call needs `Authorization: Bearer <key>`; a key belongs to one agency (`./patientbilling add-key AGENCY_ID LABEL`). An unknown field is an error, so a misspelled protection cannot get someone billed.

Errors look like this, with status 400 (fix it), 401 (bad key), 403 (not yours), 404 (not found), 409 (does not fit what is on file) or 500 (send it again):

<!-- example: error -->
```json
{"error": "bad_date", "message": "date_of_service must be a date written YYYY-MM-DD."}
```

### In: `POST /v1/balances`

Send a balance when a trip has one, and again whenever anything about it changes. Send the whole thing each time. The same `message_id` with the same body gives the same answer and changes nothing, so it is safe to retry.

<!-- example: balance -->
```json
{
  "message_id": "bal-000123",
  "agency_id": "pecan-ems",
  "trip_id": "PC-2001",
  "claim_id": "CL-2001",
  "as_of": "2026-12-30",
  "date_of_service": "2026-11-20",
  "service_state": "TX",
  "transport": "ground",
  "emergency": true,
  "first_billed_on": "",
  "refile_event_id": "",
  "patient": {
    "first_name": "Rosa",
    "last_name": "Ejemplo",
    "date_of_birth": "1968-03-14",
    "language": "es",
    "email": "rosa@example.com",
    "email_consent": true,
    "phone": "555-010-0110",
    "text_consent": true,
    "address": {"line1": "10 Example Street", "line2": "", "city": "Pecan", "state": "TX", "zip": "75000"},
    "deceased_on": "",
    "bankruptcy_filed_on": ""
  },
  "guardian_name": "",
  "coverage": {
    "type": "commercial",
    "payer_name": "Example Health Plan",
    "claim_status": "paid",
    "denial_reason": "",
    "in_network": false,
    "state_regulated": true,
    "qmb": false,
    "also_medicaid": false,
    "notice_signed": false,
    "comp_final_denial": false
  },
  "amounts": {
    "charge_cents": 164250,
    "insurance_paid_cents": 98550,
    "adjustment_cents": 0,
    "deductible_cents": 0,
    "coinsurance_cents": 32850,
    "copay_cents": 0,
    "patient_responsibility_cents": 65700
  },
  "lines": [
    {"code": "A0427", "description": "Advanced life support, emergency", "description_es": "Soporte vital avanzado, emergencia", "quantity": "1", "charge_cents": 142650},
    {"code": "A0425", "description": "Miles with the patient on board", "description_es": "Millas con el paciente a bordo", "quantity": "9.6", "charge_cents": 21600}
  ]
}
```

| Field | Meaning |
| --- | --- |
| `as_of` | The day this balance was true. Older than what is on file is refused |
| `service_state` | Two letters: where the trip took place |
| `transport` | `ground` or `air` |
| `emergency` | Kept for the record; no rule depends on it yet |
| `first_billed_on` | When the patient was first billed elsewhere, if ever |
| `refile_event_id` | The `event_id` of the `claim.refile_requested` this balance answers |
| `language` | `en` or `es`. Once on file, only the patient changes it |
| `email_consent`, `text_consent` | The patient agreed. A later "stop" from the patient always wins |
| `deceased_on`, `bankruptcy_filed_on` | Leave empty if not so |
| `guardian_name` | The parent or legal guardian to bill, when the patient was under 18 |
| `coverage.type` | `none`, `medicare`, `medicare_advantage`, `medicaid`, `commercial`, `workers_comp`, `va`, `other` |
| `claim_status` | `none`, `pending`, `paid`, `denied`. Coverage with `none` is held |
| `denial_reason` | With `denied`: `not_covered`, `not_medically_necessary`, `provider_error`, `coverage_inactive`, `other` |
| `in_network`, `state_regulated` | `true`, `false`, or leave out if not known |
| `qmb` | Qualified Medicare Beneficiary on the trip date |
| `also_medicaid` | Has Medicaid behind the main payer |
| `notice_signed` | Medicare's advance notice, or Medicaid's acknowledgment form |
| `comp_final_denial` | The work injury was finally ruled not covered |
| `deductible_cents`, `coinsurance_cents`, `copay_cents` | The patient's cost share from the payer's answer |
| `patient_responsibility_cents` | Everything left to the patient. The rules may lower it |
| `lines` | What the patient sees. Must add up to `charge_cents`. `quantity` is text, because miles have tenths |

### Out: the answer

Also what `GET /v1/trips/{trip_id}` and `POST /v1/notices` return.

<!-- example: answer -->
```json
{
  "agency_id": "pecan-ems",
  "trip_id": "PC-2001",
  "claim_id": "CL-2001",
  "action": "bill",
  "status": "open",
  "billable_cents": 32850,
  "balance_cents": 32850,
  "paid_cents": 0,
  "bill_to": "patient",
  "paused": [],
  "statements_sent": 0,
  "next_statement_on": "2026-12-30",
  "laws": [
    {
      "key": "tx_ground",
      "cite": "Texas Insurance Code 1271.159, 1275.054, 1301.166, 1551.231, 1575.174, 1579.112 (S.B. 2476, S.B. 916)",
      "url": "https://capitol.texas.gov/tlodocs/88R/billtext/html/SB02476F.htm",
      "says": "For state-regulated plans, an out-of-network ground ambulance may bill only copay, coinsurance and deductible. Covers trips from 2024-01-01 until 2027-09-01."
    }
  ],
  "notes": ["Lowered to the patient's cost share. The rest may not be billed."]
}
```

`action` is `bill`, `hold`, `do_not_bill` or `review`. `status` is `open`, `paid`, `closed`, `not_billable` or `collections`. `billable_cents` is what the rules allow; `balance_cents` is what is owed now, and is below zero when the patient is due a refund. `bill_to` is `patient`, `guardian` or `estate`. `next_statement_on` is `null` when none is planned.

### In: `POST /v1/notices`

News from another system. `type` is `bankruptcy`, `death` or `bad_address` (a letter came back). `date` is the filing date, the date of death, or the day the letter came back.

<!-- example: notice -->
```json
{"trip_id": "PC-2001", "type": "bankruptcy", "date": "2026-12-15", "detail": "Case 26-00001, made up"}
```

### In: `POST /v1/texts/inbound`

A text a patient sent back. STOP, PARAR and similar words end texts for that phone number at the agency.

<!-- example: text -->
```json
{"phone": "555-010-0110", "body": "PARAR"}
```

<!-- example: text answer -->
```json
{"texts_stopped": true}
```

### Out: `GET /v1/events?limit=100`

What other parts of the system need to act on, oldest first, until each is acknowledged with `POST /v1/events/{event_id}/ack` (no body). Handle an event, then acknowledge it. If you stop in between you will see it again, so skip any `event_id` you already handled.

<!-- example: events -->
```json
{
  "events": [
    {
      "event_id": "evt_7KQ2MXB4N8RTY3HWCDEF",
      "type": "claim.refile_requested",
      "agency_id": "pecan-ems",
      "trip_id": "PC-2001",
      "claim_id": "CL-2001",
      "date": "2026-12-30",
      "date_of_service": "2026-11-20",
      "request_id": "req_9PLK5VJ2S6GZA7UQNMBH",
      "replaces_event_id": "",
      "insurance": {
        "kind": "medicaid",
        "payer_name": "Texas Medicaid",
        "member_id": "TEST-12345",
        "group_number": "",
        "holder_name": "",
        "holder_date_of_birth": "",
        "relationship": "self",
        "started_on": ""
      }
    }
  ]
}
```

<!-- example: ack -->
```json
{"acked": true, "event_id": "evt_7KQ2MXB4N8RTY3HWCDEF"}
```

Every event has the first six fields. The rest depends on `type`:

| `type` | Extra fields | What to do |
| --- | --- | --- |
| `claim.refile_requested` | `insurance`, `request_id`, `date_of_service`, `replaces_event_id` | File the claim with this insurance, then send a new balance with this `event_id` as `refile_event_id`. If `replaces_event_id` is filled in, drop that earlier request |
| `claim.refile_cancelled` | `refile_event_id` | Staff found the insurance is no good. Stop |
| `billing.paused` | `reason` | For your records |
| `billing.resumed` | | For your records |
| `payment.posted` | `amount_cents`, `test` | Record the payment |
| `plan.started` | `plan_id`, `months`, `total_cents` | For your records |
| `write_off.posted` | `amount_cents` | Record it |
| `refund.posted` | `amount_cents`, `test` | Record it |
| `collections.placed` | `amount_cents`, `test` | An approver said yes. Nothing is sent to an agency |
| `collections.recall` | `reason` | Take the bill back from collections |

`insurance.kind` uses the coverage types above, except `none`. `relationship` is `self`, `spouse`, `child` or `other`: the patient's tie to the person who holds the insurance.

### Health: `GET /v1/health`

Needs no key.

<!-- example: health -->
```json
{"mode": "test", "ok": true}
```

## Where things are

- `internal/rules`: who can be billed, with sources. No database, no web.
- `internal/bill`: balances, pauses, money, worker, letters, sign-in. `schema.sql` is the database.
- `internal/web`: the website, staff pages and JSON interface.
- `internal/i18n`: every word a patient sees, in `en.json` and `es.json`.

Agency settings (days between statements, how many, smallest and longest plan) are columns on the `agencies` table.

## Not here yet

- Real payments, email, texts, mail or a collection agency.
- Photos in HEIC, or papers as PDF. An iPhone turns its photos into JPEG by itself when it sends them here.
- A rule for how long photos are kept. They stay until someone decides that.
- Rules for states other than Texas.
- A Spanish speaker's review of the Spanish, and a lawyer's review of the rules.
