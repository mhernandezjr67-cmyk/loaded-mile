# World

A made-up year of ambulance billing. It plays everyone outside our software: six agencies with their crews and patients, the hospitals, Medicare, Texas Medicaid, private plans, the clearinghouse and the bank. It gives our software charts, answers the claims it sends, and keeps a hidden answer key of what each trip should have paid.

- **[SCORECARD.md](SCORECARD.md)** has the latest full run: 100,000 trips.
- **[BUGS.md](BUGS.md)** lists what was found in the other folders. Nothing there was changed.

All people, places, plans and numbers are made up. Nothing here connects to anything outside this computer.

## Run it

Needs Go 1.26 or newer. Some parts also need PostgreSQL 14 or newer, or `tesseract` and poppler (`pdftotext`, `pdftoppm`). A part whose tools are missing is marked `not_run` with the reason. The full year needs about 8 GB of memory. Do not run two at once.

    cd world/feed
    go run . -out out                      # the whole year against every part, about 25 minutes
    go run . -out out -trips 5000 -parts claims_and_payments,charting   # a quick look
    go run . -explain HBR-26-002414        # everything that happened to one trip

    cd world
    go run ./cmd/world make -out year -key answer-key.jsonl              # only the year (about 1.3 GB)
    go run ./cmd/world answer -agency HBR -in outbox -out inbox          # answer your own claim files
    go test ./... && cd feed && go test .

| `feed` setting | Default | Meaning |
| --- | --- | --- |
| `-seed` | `1` | The same seed and number of trips always give the same year |
| `-trips` | `100000` | At least 100 |
| `-parts` | all | `claims_and_payments`, `learning`, `charting`, `coding`, `rulebook`, `patients`, `dispatch`, `mailroom`, `core`, `workspace`, `compliance`, `coverage`, `approvals`, `recheck`, `checkup`, `gateway`, `series`, `facilities`, `accidents`, `owed`, `migrate`, `joined`, `storms`, `ops` |
| `-from` | `2026-01-01` | The first day of the year of trips. A year that begins on `2026-07-01` crosses New Year: Medicare's prices and yearly deductible for 2027 apply from January 1, and about one in ten people with a plan has another one from that day, some still with the old card in the wallet. Made for `claims_and_payments`, `owed`, `rulebook`, `learning`, `coverage` and `joined`; other parts look at the calendar year 2026 |
| `-joined-from` | `2026-03-02` | The first day of trips the joined program gets. With `-from 2026-07-01 -joined-from 2026-12-21` it works through New Year |
| `-joined`, `-joined-days` | `CDR,LNC`, `30` | The agencies the joined program works for, and how many days of trips it gets. 30 days of these two is about 1,600 trips and 5 minutes |
| `-out` | `out` | Where results go |
| `-until` | `2027-06-30` | Last day played, so late answers can still arrive |
| `-every`, `-pay-every` | `7`, `2` | Days between rounds in the billing office, and rounds between runs of payments |
| `-work`, `-keep` | `/dev/shm`, off | Scratch folder, and whether to leave it behind |
| `-repo` | found | The loaded-mile folder |
| `-page` | | Makes one scorecard of several `scorecard.json` files, with commas between, in the folder `-out`. The full year and the joined program need more than 8 GB of memory together, so each runs by itself |
| `-explain` | | One trip number |

## How a year goes

1. **The year is made.** Each trip has a true story: who, where, how far, what care, who insures the patient. The answer key is worked out from that.
2. **The record is spoiled.** About one trip in four gets a planted flaw, such as a missing signature, a mistyped member number or an odometer that disagrees with the chart. The software sees only the spoiled record.
3. **Each part gets its own kind of input** (see the table below).
4. **Claims go out and answers come back.** The world reads the real 837P files with its own reader, not ours, and answers with 999, 277CA and 835 files and bank deposits.
5. **A made-up office does what the software asks.** It answers questions, approves appeals, calls payers and files by hand what the software cannot send. Every time is counted. It never makes a mistake, so what is left is the software's.
6. **Paper is read, not assumed.** When a payer takes a claim only on paper, `claims` prints the CMS-1500. The payer knows only what stands in its boxes and the notice stapled to it.
7. **The result is held against the key.**

### What goes wrong out there

| | |
| --- | --- |
| Clearinghouse | Loses claim files. Refuses claims with a bad member number, claims whose diagnosis is only a heading in the code book (crews pick from NEMSIS's short list), and some by mistake |
| Payers | Answer late, lose claims, deny by mistake, pay short, pay a lower level, pay twice, take money back wrongly |
| Payment files | Lost, cut off, sent twice, or late |
| Bank | Deposits that come days after the file. Three payers mail paper checks. Someone takes the stack to the bank on Fridays, and the bank shows one deposit |
| Agencies | Charts finished late, some after the filing deadline. The same call entered twice |
| Patients | Some do not pay. Some die during the year. Some lose or change coverage |
| Patients who can not pay | One in four of those who would never have paid (more of those the state insures later) asks for help, 2 to 25 days after the first letter, and says how many live at home and what they earn. Every agency forgives all of the bill up to 200 percent of the 2026 poverty guideline and half of it up to 300 |
| Medicaid that comes later | About one in seven people without insurance whom an ambulance takes to a hospital applies for Texas Medicaid. The state says yes 20 to 210 days after the trip, and the yes counts from the first of that month. Who applies in 2027 and more than two months after the month of the ride gets nothing for it: a new federal law took away the third month (Public Law 119-21, section 71112). Until then nobody can know: the patient gets the bill, and one in eleven pays it. Then the patient tells the office. Nothing may be billed to them any more, what they paid goes back, a planned ride needs an approval asked for afterwards, and the claim has 95 days from the day the state added them (1 TAC 354.1003), at most a year from the trip |
| Shared rides | Some people hurt in the same crash ride in the same ambulance. Medicare then pays 75% of the base rate and half the miles for each, Texas Medicaid 80% and half the miles. The other payers here pay their usual price |
| Texas Medicaid | Denies an emergency that names none of its emergency condition codes, or has no `ET`. After Medicare it pays the patient's whole share of an ambulance ride, with no limit at its own fee. Eight in ten people who have only Medicaid are in a health plan, which gets the claim and keeps the state's rules and fees. Asked about such a person, the state names the plan |

Everything is drawn from the seed and the name of the thing it happens to, so the order in which files are sent changes nothing.

### What each part was given

| Part | Input | Held against the key |
| --- | --- | --- |
| `claims`, `payments` | Trips, with the crew's short diagnosis codes made full by `coding`; then replies, payment files, deposits and people's answers, for 18 months. Silent claims are asked about through `coverage` first (276 out, 277 back), and a person calls only when it says so | Money, mistakes, deadlines, people |
| `learning` | The finished year: trips, claims, denials, payments | Lost money found; denials predicted |
| `charting` | Every chart, entry by entry | Planted gaps asked about; facts kept |
| `coding` | Every ride's finished chart, folded by `charting` | Main diagnosis, level, miles and places against the truth, and questions on charts with nothing wrong |
| `rulebook` | Every Medicare and Texas Medicaid trip | Level, price, filing deadline |
| `patients` | 10,000 balances through its own interface | Who was billed, and how much |
| `dispatch` | Two weeks of one agency's calls, minute by minute | Calls, miles and missing papers on its billing list |
| `mailroom` | 150 papers, half as PDF and half as fax pictures | Kind, trip, facts, reply dates |
| `core` | 1,000 trips of one month, played over 100 days with nobody at the desk | Claims right, sent once, and why it stopped |
| `workspace` | The whole year as one book | Items, searches, changes, questions |
| `compliance` | Three months of one agency's claims, one in six made false on purpose, and a crew member on the exclusion list | False claims held; true ones let through |
| `coverage` | Up to 4,000 patients as the crew copied their cards. The world's payers read its 270 questions and answer with 271 files; about 3 in 100 answers are lost, cut off or someone else's | Who covers each patient, and how often a person was needed |
| `approvals` (the part `coverage`) | 1,500 requests to private plans to approve planned rides, one for a dialysis patient's whole series. The world's plans read its 278 requests and answer yes, no, wait, only in part, only for some days, or call us, and say later where a request stands. About 3 in 100 answers are lost, cut off or somebody else's | Every yes, number and day against the plan's own file, and that no plan is asked twice |
| `gateway` | A year of files from six banks, one for each agency: BAI2 (two kinds), OFX (old and XML) and CSV (two kinds). Paper checks, card payouts, payroll and taxes are mixed in. Files come late, twice, cut off or with a digit changed, and the plug is pulled while some are read | Each payment's day, amount and number, payments taken back, and questions to people |
| `series` | Every dialysis patient whose first payer is Medicare: the year's rides, the doctor's statements and Medicare's approvals, asked on December 31 and again as of July 1 | Which rides may be billed and with which number, rides counted before, and reminders of a statement that runs out |
| `facilities` | Up to 20,000 rides with where they went, what for, and hospital and nursing home stays | Whether it finds the rides a nursing home owes for, and never names a facility that does not owe |
| `migrate` | Each agency's year as its former billing program exports it: seven CSV reports with headings, words and habits of the world's own, some people typed in twice, twins and namesakes, and the program's own totals. One person answers for every column, another only what is asked | Every patient, trip, claim and cent after the move, who was joined with whom, the bills and trips handed to the other parts, and facts lost without a word |
| `accidents` | Three months of one agency's trips, each on its day: first what the chart says, three days later the facts, then what each payer did | Who had to be held, who pays first and next, and that nobody protected is billed |
| `owed` | What `payments` knew about every trip of a private plan, in October and at the end, with the plans' own receipts | Missing money found, and penalties against a count of our own: each part of the money, from the day it first came |
| `joined` | The charts of two agencies for 30 days, sent from the crews' tablets to the whole program in `app`; then replies, payment files, deposits, mail, patients' card payments and people's answers until every trip is closed | Money, mistakes, deadlines, questions, and whether its books match the payers |
| `storms` | The same as `joined`, on bad days. The program is killed in the middle of its work about once in five looks, sometimes together with its database. The clearinghouse or the payers' website is dead for a day or up to four, and some connections break after a few bytes | The same money, the same books and no second claim, as if nothing had happened |
| `ledger`, `reports` (inside `joined`) | The joined program's database while it runs. Each month is closed on the third of the next, and reports are printed on the 20th and asked for again at the end | The bank's own deposits, the patients' card payments, what each payer paid, and whether a past day's report still says the same |
| `paperpay` (inside `joined`) | Car insurers and employers' insurers pay by check, with a notice on paper that comes one to five days later. A clerk types it, the way a person reads it, and `app` fetches the payment file from there | Whether the payment file made of it does the same in the books as the payer's own file would have |
| `patients` and `app` (inside `joined`) | 5 in 100 patients who owe something say on the website that the bill is wrong, 2 go bankrupt, 2 or 3 die. The office answers each: the bill is right, the court closed the case, the estate pays, or it is written off | No bill may go out while a dispute is open, to somebody in bankruptcy, or to somebody who died, also not for a ride whose bill is ready only later. An estate or a patient whose case was closed pays what the patient would have paid |
| `handback` (inside `joined`) | The program's books at the end | The package an agency would get. Every claim file the clearinghouse received and every reply and payment file it sent has to be in it, byte for byte. Every trip has the right patient and day, and what insurers and the patient really paid. The bank's total is right, and nothing of another agency and no code that opens a bill is in it |
| `supplement` (inside `joined`) | The program's books at the end, read by the part's own `pull` | The free care and the payments in the report to the state, against what the office really forgave to people without insurance. Free care ends when the state insures the patient later |
| `checkup` | The year of an office where nobody reads the answers: claims sent late, wrong numbers never corrected, no appeals, half of the second insurers forgotten. Its claim files in the layout of a former program and all payment files, some of them cut off | What the report says was missed, and every ride it names, against what insurers really still owe |
| `recheck` | A thousand patients with rides booked for the next ten days: many insured as the booking says, the others with another plan, another number, no plan, a plan nobody wrote down, a job plan that pays first, or dead. The real `coverage` part asks this world's payers | Which bookings it names, with which reason and number, and whether a finding goes away once the booking is put right. It uses the computer's own date |
| `ops` | This repository | Whether everything starts, is backed up, restored and scanned |

Not scored: the demo program at the top of the repository, which takes no input, and the folders begun on the evening of 2026-12-30 or later that are not in the table above (`access`, `approvals`, `audits`, `clients`, `crew`, `packets`, `stress` and others).

### How the joined program is played

`feed` builds `app` and starts it with a setup, a database and a clock of its own. Everything `app` talks to is this world, on this computer:

| It asks | The world answers |
| --- | --- |
| `POST /eligibility` | `{"checked_on": "2026-03-02", "covers": [{"office_ally_payer_id": "WMCTX", "member_id": "…", "last_name": "…"}]}`, in the shape `app` reads |
| `GET /bank/deposits?agency_id=CDR&after=7` | `[{"seq": 8, "deposit_id": "CDR-DEP-000004", "agency_id": "CDR", "date": "2026-03-28", "amount_cents": 154268, "trace": "PCGV26032500127"}]`. When asked about a deposit without a trace, the bank sends it again with one |
| `POST /letters` | `{"received": true}`. An appeal is decided weeks later, a request for a paper brings the paper, a question brings a lost file |
| Clearinghouse | An SFTP server with the same 999, 277CA and 835 files as above |
| Mailroom | `clear/*.json` in its mail folder |

The office here is one biller and one approver who know the true story and answer every question the way the question allows. When it does not allow the true answer, they try what is offered, then give up. That is what `what_was_said_when_a_trip_was_given_up` counts.

## Shared rules

`agency_id`, `trip_id` and `claim_id` are text. Money is whole cents. Dates are `YYYY-MM-DD`. Miles in our own files are whole tenths, so `78` is 7.8 miles.

## In

### Claim files

`world answer -in` takes a folder of 837P files, as the `claims` part writes them. Each is sent on the day in its header (ISA09). The seed and trips must be the ones the claims were made from. A claim is matched by payer, member, date, code, miles and route, not by our trip number.

Nothing else is read. Everything else comes from the seed.

## Out: the year (`world make`)

### `trips.jsonl`

One line for each trip, in the shape the `claims` part reads as one of its `trips`. The fields are in the [claims README](../claims/README.md). This is the spoiled record.

```json
{
  "agency_id": "HBR", "trip_id": "HBR-26-000003", "date_of_service": "2026-01-01", "vehicle": "ground", "outcome": "transported",
  "pickup_time": "02:57", "dropoff_time": "03:05",
  "patient": {"first_name": "Inez", "last_name": "Garrity", "birth_date": "1932-11-06", "sex": "F", "medicare_basis": "age"},
  "call": {"immediate_response": true, "emergency_line": true, "repetitive": false, "scheduled": false},
  "care": {"procedures": [{"name": "iv_access", "done_by": "Luther Holloman"}], "medications": [{"name": "ondansetron", "route": "iv_push", "administrations": 1}]},
  "origin": {"kind": "scene", "name": "Roadside", "address": {"street": "1362 Fossil St", "city": "Webster", "state": "TX", "zip": "775986915"}},
  "destination": {"kind": "hospital", "name": "Bayou Vista General Sample", "address": {"street": "7203 Quail Ave", "city": "Houston", "state": "TX", "zip": "770028566"}},
  "mileage": {"charted_miles": 4.1, "odometer_at_pickup": 113124.6, "odometer_at_destination": 113128.7},
  "necessity": {"why_other_transport_unsafe": "Constant vomiting and severe pain, unable to sit upright"},
  "signature": {"kind": "patient", "signer_name": "Inez Garrity", "signed_date": "2026-01-01", "authorizes_billing": true},
  "payers": [{"kind": "medicare_advantage", "name": "Mesquite Advantage Sample Plan", "office_ally_payer_id": "WMSQA", "member_id": "0M002639808", "active_on_date_of_service": true}]
}
```

### `agencies.jsonl`

One line for each agency, as the `claims` part reads it.

```json
{"agency_id": "HBR", "name": "Harborline Sample EMS", "npi": "9986335187", "tax_id": "00-1993465", "taxonomy": "341600000X",
 "address": {"street": "410 Sample Wharf Rd", "city": "Houston", "state": "TX", "zip": "770020001"},
 "institution_based": false, "accepts_assignment": true, "als_procedures": ["iv_access"], "bls_procedures": ["oxygen"],
 "prices_cents": {"A0425": 1800, "A0429": 90000}}
```

### `charting-agencies.json` and `charts.jsonl`

The agencies file and the entries the `charting` part reads. One line for each entry, in the order the crew made them.

```json
{"event_id": "4e85047c-1202-5a2b-bacb-2f8eb2419e9b", "agency_id": "HBR", "trip_id": "HBR-26-000001", "device_id": "HBR-M03-tablet", "user_id": "HBR-139",
 "kind": "edit", "made_at": "2026-01-01T01:24:00-06:00", "changes": [{"path": "trip/unit", "value": "HBR-M03"}]}
```

### The answer key

Only written when asked for, with `-key`, or by `feed` as `answer-key.jsonl`. **Never give it to the software being scored.**

```json
{
  "agency_id": "HBR", "trip_id": "HBR-26-000097", "date_of_service": "2026-01-02", "kind": "discharge",
  "payable": true,
  "first_payer_id": "MEDICARE",
  "lines": [
    {"hcpcs": "A0428", "modifiers": ["HR"], "units_tenths": 10, "charge_cents": 56500},
    {"hcpcs": "A0425", "modifiers": ["HR"], "units_tenths": 78, "charge_cents": 14040}
  ],
  "payers_should_pay": [{"payer_id": "MEDICARE", "cents": 28350}],
  "patient_owes_cents": 7232, "patient_would_pay_cents": 7232, "patient_may_not_be_billed": false,
  "file_by": "2027-01-02",
  "planted_flaws": ["late_chart", "no_pcs"], "person_needed": true,
  "total_due_cents": 35582
}
```

| Field | Meaning |
| --- | --- |
| `kind` | `emergency`, `transfer`, `discharge`, `dialysis`, `refusal` or `cancelled` |
| `payable` | Whether anyone owes anything. If not, `why_not_payable` says why |
| `patient_owes_cents` | What the patient may lawfully be billed |
| `patient_would_pay_cents` | What this patient would really pay of it |
| `person_needed` | No software could have settled this alone |
| `total_due_cents` | What the payers owe plus what the patient would pay |

`planted_flaws` can be `no_signature`, `no_pcs`, `wrong_pcs_signer`, `pcs_lapsed`, `no_authorization`, `member_id_typo`, `name_typo`, `birth_date_typo`, `two_details_wrong`, `unchecked_typo`, `coverage_unknown`, `job_unknown`, `old_coverage`, `miles_disagree`, `no_miles`, `no_reason`, `not_needed`, `no_pickup_zip`, `dispatch_unknown`, `crew_level_missing`, `stay_unknown`, `facility_owes`, `nearer_hospital`, `entered_twice`, `draft_code`, `draft_miles`, `draft_order` and `late_chart`.

## Out: the answers (`world answer`)

Reply files (999 and 277CA) and payment files (835), under the names Office Ally gives them, as the `claims` and `payments` parts read them. Files the world lost are not there. That is on purpose.

`deposits.jsonl` is the bank, one line for each deposit:

```json
{"deposit_id": "HBR-DEP-000001", "agency_id": "HBR", "payer_id": "MEDICARE", "date": "2026-01-29", "trace": "MCTX26012900017", "amount_cents": 1250432}
```

## Out: the scorecard (`feed`)

| File | |
| --- | --- |
| `scorecard.md` | For people |
| `scorecard.json` | The same and more, below |
| `answer-key.jsonl` | The hidden answers |
| `timings.json` | Seconds for each part, `{"charting": 95.2}` |
| `samples/` | A few of the files that went back and forth |

```json
{
  "seed": 1, "trips": 100000, "agencies": 6, "year": 2026, "until": "2027-06-30", "commit": "4e7d521",
  "world_sha256": "…", "files_sha256": "…", "result_sha256": "…",
  "files": {"837": 4183, "835": 4177, "replies": 19853},
  "parts": {
    "claims_and_payments": {
      "status": "scored",
      "score": {
        "total": {"trips": 100000, "payable_trips": 91290, "payers_should_have_paid_cents": 3923245183, "payers_paid_cents": 3916007247,
                  "still_missing_cents": 8405661, "paid_that_was_not_owed_cents": 832892, "patients_would_have_paid_cents": 592791546,
                  "patients_paid_cents": 591623821, "collected_in_hundredths_of_a_percent": 9981, "trips_with_money_missing": 263,
                  "average_days_from_trip_to_first_claim": 6},
        "why_money_is_missing": [{"why": "Paid too little and not won back", "trips": 26, "cents": 130346, "example_trip_id": "HBR-26-025717"}],
        "mistakes": [{"what": "billed a trip nobody owes for", "count": 55, "example_trip_ids": ["GLD-26-007360"]}],
        "deadlines": {"payable_claims_that_missed_the_filing_deadline": 11, "cents": 640281, "each": ["…"]},
        "people": {"times_a_person_was_needed": 50981, "trips_that_needed_a_person": 37122, "times_per_100_trips": 50.9,
                   "by_reason": [{"what": "approved appeal", "count": 4028}]},
        "what_payers_answered_about_silent_claims": [{"what": "pending, so wait", "count": 460, "example": "HBR-26-000023"}],
        "books": {"claims_where_the_books_match_the_payers": 91017, "claims_where_they_do_not": 327, "difference_cents": 4811169}
      }
    },
    "coverage": {
      "status": "scored",
      "score": {
        "patients_checked": 4000, "questions_sent_to_payers": 9768, "right_in_the_end": 3998, "right_without_a_person": 2950,
        "said_nobody_when_a_payer_it_could_ask_covers": 0, "missed_one_of_several_payers": 2, "named_a_payer_that_does_not_cover": 0,
        "gave_a_wrong_member_number": 0, "never_finished": 0, "patients_covered_only_in_ways_no_payer_can_show": 34,
        "patients_who_needed_a_person": 1048, "of_those_the_card_was_right": 857,
        "why_a_person_was_needed": [{"what": "number needed, MEDICARE", "count": 843, "example": "HBR-26-000007"}],
        "cards_copied_wrong": 268, "wrong_cards_put_right_without_a_person": 75,
        "patients_who_may_not_be_billed": 596, "of_those_not_marked": 0, "children_on_a_parents_plan": 93, "of_those_without_the_policy_holder": 0,
        "answers_that_went_wrong_on_the_way": {"cut off": 97}, "what_the_payers_did": {"refused with 72": 295}, "examples": {"missed a payer": "GLD-26-001032: TXMEDICAID"}
      }
    },
    "joined": {
      "status": "scored",
      "score": {
        "agency_ids": ["CDR", "LNC"], "from": "2026-03-02", "days_of_trips": 30, "days_played": 369, "trips": 1588, "trips_closed": 1588, "trips_still_open": 0,
        "payers_should_have_paid_cents": 67602115, "payers_paid_cents": 60943500, "payers_still_owe_cents": 6730687, "payers_paid_that_was_not_owed_cents": 72072,
        "patients_would_have_paid_cents": 12116734, "patients_paid_cents": 11432888, "collected_in_hundredths_of_a_percent": 9069,
        "trips_with_money_missing": 138,
        "why_money_is_missing": [{"why": "first payer: never; the program closed it as not billed", "trips": 104, "cents": 6028334, "example_trip_id": "LNC-26-001046"}],
        "mistakes": [{"what": "billed a trip nobody owes for", "count": 1, "example": "LNC-26-001131"}],
        "payable_claims_that_missed_the_filing_deadline": 47,
        "questions_people_answered": 2019, "trips_with_a_question": 869, "questions_per_100_trips": 127.1,
        "questions_by_kind": [{"what": "core claim rejected", "count": 540, "example": "CDR-26-002200"}],
        "what_was_said_when_a_trip_was_given_up": [{"what": "core: The claims rules hold it: …", "count": 49, "example": "CDR-26-002200"}],
        "questions_a_careful_person_could_not_answer": [{"what": "core too late to file: …", "count": 3, "example": "CDR-26-003018"}],
        "trips_where_the_books_match_the_payers": 1170, "trips_where_they_do_not": 0, "difference_cents": 0,
        "patients_who_told_of_medicaid_added_later": 9,
        "payments_on_paper": {"notices_that_came_by_mail": 84, "trips_on_them": 97, "money_on_them_cents": 7120000, "payment_files_made_of_them": 84, "answers_to_a_claim_that_was_answered_before": 3, "answers_taken_back": 1, "notices_it_would_not_take": []},
        "disputes_bankruptcies_and_deaths": {"bills_disputed": 21, "patients_who_went_bankrupt": 9, "of_those_whose_case_was_dismissed": 4, "patients_who_died": 6, "of_those_whose_estate_pays": 3, "bills_written_off_for_that": 9, "bills_that_went_on_afterwards": 28, "other_bills_of_the_same_people": 3},
        "all_data_given_back": {"packages": 2, "files_in_them": 9000, "facts_compared": 12000, "facts_right": 12000, "wrong": []},
        "help_with_bills": {"patients_who_asked_for_help": 31, "trips_with_free_care": 25, "free_care_cents": 2480000, "free_care_ended_because_the_state_insured_them_later": 2, "reports_to_the_state": 2, "numbers_compared": 4, "numbers_right": 4, "wrong": [], "what_the_report_asks_about": [{"what": "needs_person: approved_after_write_off", "count": 1, "example": "CDR-26-002202"}]},
        "ledger": {"months_closed": 20, "refused": [], "events_that_came_after_their_month_was_closed": 0, "deposits_in_the_bank_cents": 13494994, "deposits_in_the_journals_cents": 13494994,
                   "card_payments_cents": 1687667, "card_payments_in_the_journals_cents": 1687667, "months_that_differ_from_the_bank": [], "journals_that_do_not_balance": 0,
                   "books_where_accrual_and_cash_disagree": 0, "files_that_name_a_patient": 0},
        "reports": {"numbers_compared": 40, "numbers_right": 40, "wrong": [], "numbers_of_a_past_day_asked_again_later": 9000, "of_those_changed": [], "its_own_check_failed": []},
        "files": {"claim files sent": 420}, "what_the_payers_did": {"payment_files": 288}, "what_went_wrong_on_purpose": {"times_the_program_was_killed": 210, "times_the_database_fell_over": 44, "days_without_the_clearinghouse": 31, "days_without_the_payers_website": 17, "connections_cut_in_the_middle": 130, "connections_turned_away": 900},
        "examples": {"billed a trip nobody owes for": "LNC-26-001131: …"}
      }
    },
    "migrate": {
      "status": "scored",
      "score": {
        "columns": {"all": 62, "right": 43, "asked": 5, "asked_by_the_kind_of_fact_that_is_missing": 3, "left_out_without_a_word": ["Calls.csv Result (trip.status)"],
                    "given_a_wrong_meaning": [], "sheets": 7, "sheets_understood": 7, "social_security_column_kept_out": true},
        "words_a_person_had_to_explain": 15,
        "records": {"claims": 4557, "patients": 1718, "payments": 13766, "trips": 4994}, "records_right": {"claims": 4557, "patients": 1712, "payments": 13766, "trips": 4994},
        "wrong": [{"what": "patients: last name", "count": 6, "example": "HBR 21299: …"}],
        "owed_in_the_old_program_cents": 67662719, "owed_in_the_new_books_cents": 67662719,
        "second_records_of_one_person": 61, "of_those_joined": 21, "of_those_asked_about": 40, "different_people_joined": 0, "different_people_asked_about": 0,
        "stopped_for": [], "could_not_go_live": [], "asked_only_after_everything_was_approved": [],
        "files_with_a_social_security_number": 0,
        "patient_balances_handed_over": 803, "patient_balances_there_are": 803, "balances_of_patients_who_may_not_be_billed": 0,
        "unbilled_trips_there_are": 119, "unbilled_trips_handed_over": 119, "billed_trips_handed_over_to_be_billed_again": 0,
        "lost_when_a_person_only_answers_what_is_asked": [{"what": "payments with no date", "count": 3373, "example": "[Receipts_Adj.csv:5]; …"}]
      }
    },
    "approvals": {
      "status": "scored",
      "score": {"requests": 1500, "rides_asked_for": 3111, "approved": 1131, "denied": 160, "plan_wants_no_approval": 208, "decided_without_a_person": 1352, "read_from_a_letter_or_heard_on_the_phone": 147, "still_open": 1,
                "the_plan_showed_the_request_and_it_was_not_recognized": 35, "wrong": [{"what": "never decided", "count": 1, "example": "HBR-26-008854"}], "why_a_person_was_needed": [], "rides_a_plan_was_asked_about_twice": 0,
                "answers_that_went_wrong_on_the_way": {"cut off": 21}, "what_the_plans_did": {"first said A1": 834}}
    },
    "accidents": {
      "status": "scored",
      "score": {"trips": 3594, "trips_of_people_who_were_hurt": 695, "of_those_held_until_the_facts_are_known": 695, "accidents_it_let_through": 0, "trips_held_and_nobody_was_hurt": 0,
                "accidents_with_the_right_payers_in_the_right_order": 695, "accidents_settled_in_the_end": 695, "patients_to_be_billed_who_may_not_be": 0, "wrong": []}
    },
    "owed": {
      "status": "scored",
      "score": {
        "trips_judged": 5424, "trips_a_plan_paid_too_little_for": 12, "of_those_found": 12, "said_a_plan_owes_and_it_does_not": 0, "missing_cents": 133645,
        "trips_paid_late": 1956, "of_those_the_right_penalty": 1809, "penalties_it_leaves_to_a_lawyer_with_the_right_sum": 147, "penalty_and_the_plan_paid_in_time": 0,
        "penalties_by_our_count_cents": 20464808, "penalties_it_counts_cents": 18439782, "trips_whose_payment_file_went_astray": 51, "trips_with_no_receipt_from_the_plan": 60,
        "left_to_a_person": 0, "left_to_a_person_for": [], "mistakes": []
      }
    },
    "mailroom": {"status": "not_run", "why": "tesseract is not installed; see README.md"}
  }
}
```

- `status` is `scored` or `not_run`. A part that could not run is never given a score.
- Every count says in its name what it counts. `examples` give a trip or file to look at.
- `by_agency` and `by_payer` split `total` the same way.
- **`result_sha256` is the check that two runs are the same.** It leaves out `core`, which only runs against a real clock, `recheck`, `joined`, `storms` and `ops`, which start real programs, and the times and commit.

## How far to trust it

- **The collected share is a best case.** The office in it is perfect and files by hand whatever the software cannot send. Read it together with the number of times a person was needed.
- **The joined program's share is the more honest one.** Its office may only do what the program lets people do. Nothing is filed by hand.
- **How often payers err is our guess.** The rates are in [payers.go](payers.go). Comparing two versions of the software is sound. The dollar figures are not a forecast.
- **Fees.** Medicare uses the 2026 national figures for five Texas areas. Texas Medicaid uses the published fees and the change on 2026-09-01. Private plans are made up.
- **A wrong belief about a rule would be in the key too.** The key and the software were both written from the same public rules. Have a billing specialist check a sample of the key.
- **The office works once a week**, to keep a year short. A real one works daily, so a few near-deadline claims are missed here that would not be there.

Not played: three or more patients in one ambulance, air ambulances, trips outside Texas, Medicare hospital-based agencies, refunds asked for by letter, and audits.

## Where things are

| | |
| --- | --- |
| `people.go`, `payers.go`, `rates.go`, `trips.go` | The made-up world |
| `key.go` | What each trip should pay |
| `given.go`, `chart.go` | What the software is shown |
| `member.go` | The payers' member files: 270 in, 271 out |
| `approve.go` | Plans approving planned rides: 278 in and out |
| `status.go` | What became of a claim: 276 in, 277 out |
| `old.go` | An agency's former billing program and its reports |
| `x12.go`, `house.go` | Reading claim files, and the clearinghouse, payers and bank |
| `cmd/world` | `make` and `answer` |
| `feed/` | The made-up office and the scores. A module of its own, because it uses the other folders. The rest of `world` uses none of them |
