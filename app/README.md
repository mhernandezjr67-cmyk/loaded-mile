# The joined program

One ambulance billing program made from the parts in this repository. A trip starts as a booking or a chart and goes, with nobody pressing a button, through coding, checks, claim filing, replies, payment posting, denials, second payers and patient billing, to closed. People get only the questions a rule cannot answer.

**Made-up data only, and there is no live mode.** Every outside address must be on this computer or the program refuses to start. Before real use, a certified coder, a billing compliance person and a health care lawyer must review the rules of every part, and [What is not real yet](#what-is-not-real-yet) must be worked off.

## Start everything

Needs Go 1.26 or later and PostgreSQL 16 or later installed. Run this in the `app` folder:

    go run . up

That starts a private database, a made-up outside world, and the program, and opens these pages:

| Page | Address |
| --- | --- |
| Where every agency stands | http://127.0.0.1:8200 |
| The site where patients see and pay bills | http://127.0.0.1:8201 |
| Charting | http://127.0.0.1:8202 |
| Dispatch | http://127.0.0.1:8203 |
| The biller's work screen | http://127.0.0.1:8204 |

The clock runs fast: 300 trips go by in about ten minutes. Made-up people answer the questions. To answer them yourself, add `-by-hand`. `Ctrl+C` stops everything.

| Command | What it does |
| --- | --- |
| `up [-trips 300] [-day 2s] [-by-hand] [-dir FOLDER]` | Everything above |
| `serve [-addr 127.0.0.1:8200] [-data data]` | Only the program, on the real clock, with the database in `DATABASE_URL`. It uses five ports in a row. The first start writes made-up agencies to `data/setup.json` |
| `migrate [-data data]` | Builds or updates the tables |
| `prove -dir FOLDER [-trips 10000] [-seed 1]` | The proof below. `-chaos`, `-kill-every` and `-drop-every` set how rough it is |
| `audit -dir FOLDER` | Checks the books of an earlier proof again |

`DATABASE_URL` needs an owner login with `CREATEROLE`. With `serve` alone nothing outside is connected, so claims wait in line and nothing is lost. The `ops` folder already knows how to run this part, back it up and restart it.

Settings: `LM_WORKSPACE_WEB` and `LM_CHART_WEB` name the web folders of those two parts when the program runs outside this repository. The charting tablet page also needs `charting/build.sh` once.

## The proof

Run on 2026-12-30 from a clean copy of commit `fa0e867`, on a machine with 2 processors and 7 GB of memory:

    go build -o app . && ./app prove -dir /tmp/proof -trips 10000 -seed 1 -kill-every 30s -drop-every 3m

| | Season 1 | Season 2 |
| --- | --- | --- |
| Trips, all closed | 10,000 | 10,000 |
| Made-up days, real minutes | 282 days in 27 minutes | 297 days in 27 minutes |
| Times the program died | 134, of those 53 killed from outside | 133, of those 54 killed from outside |
| Times the database was stopped dead | 7 | 8 |
| Checks passed | 20 of 20 | 20 of 20 |

Every dollar charged, season by season:

| | Season 1 | Season 2 |
| --- | ---: | ---: |
| **Charged** | **$15,424,099.00** | **$15,321,027.20** |
| Paid by payers | $4,983,341.93 | $4,939,007.25 |
| Given back to payers | −$36,299.39 | −$27,391.93 |
| Paid by patients, after refunds | $1,913,058.22 | $1,848,554.16 |
| Taken off under contracts and Medicare's rates | $7,807,477.64 | $7,856,149.52 |
| Written off, approved by a person | $480,072.90 | $474,490.77 |
| Sent to collections, approved by a person | $276,447.70 | $230,217.43 |
| Still owed | $0.00 | $0.00 |

The lines add up to the charge, for the whole season and for each trip. The bank's list agrees to the cent, including the interest that payers added ($309.14 and $250.30).

**People** answered 4,216 and 4,042 questions, and 6,868 and 6,935 of the 10,000 trips closed with nobody asked anything. Most questions are ones the law or a payer leaves to a person: appeals, write-offs, collections, papers, and corrected claims.

**Earlier runs failed, and that is why the proof exists.** Money balanced each time, but the audit and the made-up patients caught these, all fixed before the runs above:

- A crash at one moment lost the second look at a patient's coverage, and a Medicaid patient got a bill.
- When Medicare said "not covered", patients were billed before their Medicaid was asked.
- After a name was corrected, the second insurance could be skipped.
- A late receipt for an old claim could hide the state of the corrected one.
- A claim could leave before compliance's last check had been written down.
- People were asked about a leftover balance while the bank's amount was still being put right.

The numbers show that the program does its bookkeeping. They say nothing about how often real payers deny or real patients pay, because the made-up ones follow rates chosen for the test.

### How it is done

`prove` starts the program as a separate process. Around it runs an outside world that shares no code with the program's books and writes down for itself what it did: ambulance crews with tablets, a dispatch desk, six payers, a clearinghouse, a bank, patients who open mail and pay or do not, and two office workers at each agency. Payers read the claim files byte by byte and decide by rules of their own. Then the program is killed, over and over:

- by itself, at the worst moments: between doing something and writing down that it was done
- from outside with `kill -9`, at random
- by stopping the database dead, with no chance to tidy up

At the end the audit reads the tables with plain SQL and compares them, trip by trip, with the outside world's records.

## How it fits together

```
 dispatch ──bookings──┐                                     ┌── eligibility (stand-in)
 charting ──charts────┤                                     ├── clearinghouse: claims/pretend, over SFTP
 mailroom ──papers────┤                                     ├── bank list (stand-in)
                      ▼                                     ├── letters by mail (stand-in)
        ┌──────────────────────── app ──────────────────────┤
        │ translates, files, posts, keeps the books         │
        └─▲───────▲────────▲────────▲────────▲────────▲─────┘
          │       │        │        │        │        │
        core   claims   rulebook compliance payments patients ── patient's mail and card (test)
       (stages) (coding, (second  (last gate, (posting, (bills,
                 X12)    opinion)  own log)    denials)   pay site)
                                                    learning (a brief each morning)
                                                    workspace (the biller's screen)
```

`core` decides what happens next to a trip. It never talks to the outside. It asks "the house", an address inside this program, to look up coverage, to send a claim and to give the payer's answer. The app answers those from the other parts.

| Step | Who does it | What the app adds |
| --- | --- | --- |
| Booking | `dispatch`, HTTP | A completed ride opens a trip, and one without a chart after 3 days becomes a question. The claim number goes back to dispatch |
| Chart | `charting`, HTTP, NEMSIS codes | The chart becomes a claims trip |
| Papers | `mailroom`, JSON files in a folder | Signatures and physician certifications join the trip they name |
| Coverage | stand-in | Asked once at the start, and again when a payer says no |
| Coding | `claims` engine, then `rulebook` | Two independent opinions. If they disagree, the claim goes to a person |
| Stages | `core` | The app hands it the trip and answers its requests |
| Last gate | `compliance` | Every claim is checked against its chart, crew and the exclusion list before it leaves, and logged there |
| Filing | `claims` X12 and flow | Claims of a day share a file. The file is saved before the first byte leaves |
| Replies | `claims` X12 readers | TA1, 999, 277CA and text reports. A proven correction, such as a new member number, is sent again |
| Payments | `payments` | 835 files are posted line by line and matched with the bank. Interest is booked apart |
| Denials | `payments` drafts, `core` asks, a person sends | An appeal takes one click by a named person |
| Second payer | `core` orders it, `claims` writes it | If the first payer passed the claim on, no second copy is sent. If the first payer answers after a manager had closed the trip, the app makes this claim itself |
| Patient | `patients` | The balance must match our books before a bill goes. A later change by a payer sends a new balance: a lower bill, or a refund |
| Closed | app | Only when nothing is owed, sent or asked |

## What keeps it safe

**A crash at any point.** Each step is one database transaction that saves the trip, its history, the money and the messages it causes. Messages go out from a saved list after that. If the program dies between sending and noting it, the message goes again and the receiver knows it by its ID.

**Never bill twice.**

1. The database allows one open claim for each trip and payer.
2. A claim file has a number and is saved whole before it leaves. After an unclear upload, or three days without any reply, the program sends the same file with the same number, which the clearinghouse refuses if it had the first. After five tries a person is asked. The pretend one does this. **Confirm that a real one does.** If not, set `RepeatsRefused` to false and a person is asked instead.
3. A second claim to a payer needs an answer to the first, and compliance has a person confirm it.

**Two rides in one day, Texas Medicaid.** It wants every ride of a patient's day on one claim, and denies a second claim for the same day. Dialysis there and back is the usual case.

- A claim waits up to 10 days while another ride of that day is still being charted or prepared. Then they leave as one claim.
- A ride that turns up later waits until the first claim is decided. Then the whole day goes again as a replacement. Compliance has a person confirm it.
- `core`, `compliance`, `payments` and the books still see one claim for each trip. The payer's answer is split by line before anything reads it. An answer that cannot be split without guessing goes to a person whole.
- Letters about such a claim name the number the payer has seen and the ride they are about.
- When the payer's setup says `accepts_replacement: false`, the whole day goes again on paper: `mail_claim` prints one form with every ride, a 7 and the payer's own number in box 22. It needs `paper_address`.
- When a person gives up a replacement, the claim it should have replaced stands, with its money. The late ride is given up with it. Sent alone, it would wipe out what the payer paid for the first ride.

**Never bill the wrong person.** Core cannot bill a patient while an insurance we know of has not been asked, while our newest search still shows active coverage, or when the payer's code says the patient does not owe it (group CO). A person gets it instead.

**Never post twice.** A payment line is known by payer, trace number and line. Every entry in the books names the one event behind it, and the database refuses a second. Entries cannot be changed, and each set must add up to zero.

**Agencies apart.** The database shows a connection only the rows of the agency it named, the owner's login included. A reply that names two agencies, or none, is shown to neither.

**Every step saved.** `GET /v1/agencies/{agency_id}/trips/{trip_id}` lists a trip's whole history with who did what. The database refuses to change it.

**One worker.** A second copy of the program waits and takes over when the first one dies.

## What people are asked

`core`, `patients` and the app's own books each keep questions. `GET /v1/agencies/{agency_id}/work` shows them as one list, and the work screen shows the ones about a trip.

The work screen has no sign-in, because the `workspace` part has none. So answers given there count only when they need no approver. Money, giving up a claim and compliance questions take a person's own key.

`claim_rejected` comes from `core`, and takes `fix` too: the claims rules often want a fact `core` has no field for. If the correction changes the code, miles, price or payers, `core` starts the trip over. If not, the same claim goes again at once. A `fix` that leaves something out is answered with what is still missing.

`coverage_refused` means the coverage check could not finish. The question's `problems` list says why (`problem_id`, `code`, `payer_id`, `why`). Three answers:

- `new_card`, with what the card says in `fields`: `payer_name` and `member_id`, and `last_name`, `first_name` or `birth_date` when the chart has them wrong. A name given with a second insurance counts for that card only, because one payer may have the patient under an old name. Add `"another": "yes"` for a second card beside the one on the chart. Medicare names a supplement only when it passes a paid claim on to it.
- `no_such_insurance`, with `problem_id` when there is more than one, and how you know in `words`. The program hands it to `coverage` as a ruling (`POST /v1/rulings`) and asks again.
- `done` leaves it. Before the claim is made it is asked again the next day. Later the program goes on with the insurance it knew.

`insurance_unknown` comes before a first bill to a patient, when no insurance is known and the crew did not write that the patient pays alone. Answer `new_card` with the card from the hospital's face sheet or the patient, or `done` when there is none. It is asked once.

**A Medicare supplement nobody named.** When Medicare is asked who covers a patient, it never mentions a supplement. It does so only when it pays: its payment file says to whom it passed the claim on (`CLP02` 19 to 21, `NM1*TT`). The patient then gets no bill yet. When that insurer answers under our claim number, its answer brings the member number, the insurance goes on the trip, and `core` hears of it the way it hears of a card that a patient sends in. No second claim goes out and nobody is asked. When nothing has come after 45 days, `second_insurance` asks for the card: `new_card` with `payer_name` and `member_id`, or `done` when there is no such insurance.

`plan_term` asks what a plan wants, such as an approval for planned rides, or a mark on a shared ride. It is asked **once for the plan**: every other trip that needs the answer waits for it and asks nobody. Answer `plan_says` with `value` in `fields` (the question says which values fit) and where it stands in `words`. `from` and `to` limit it to rides of those days. The answer counts from then on for every ride of the plan, and `claims`, `core` and `compliance` see the source with it. What the setup says goes first. The table `plan_terms` keeps every answer. When only such a term stops the claim to a later payer, `core` asks about the refused claim too. Nobody sees that question: the claim goes again by itself, in the name of the person who answered for the plan.

`service_lacked` comes before a planned move from one hospital to another on Texas Medicaid or one of its health plans. The state counts such a move as an emergency when the first hospital lacked the care (1 TAC 353.4(c)(2)(C)), and a health plan may not ask for an approval then. Answer `lacked` with the missing care in `lacked`, such as `heart surgery` (24 letters at most, because a claim has no more room), and in `words` who said so. The question shows the crew's reason for the move, but never takes it for an answer. `had_it` means that an approval is needed, and `core` goes on asking for it.

`medicaid_added` comes when the state's days to file are over and Texas Medicaid is the only insurance. If the state gave the patient Medicaid after the trip, the 95 days start on that day (1 TAC 354.1003), up to a year after the trip. Answer `added_on` with the day in `added_on`, and in `words` where you saw it. TexMedConnect shows it. An answer that does not save the claim is refused with the last day it had. `core`'s own question `too_late_to_file` takes `added_on` too. When `coverage` sends `eligibility_added_date` with an insurance, nobody is asked.

`mail_claim` is a claim that the payer takes only on paper, such as one that Medicare did not pass on to Texas Medicaid. `GET /v1/agencies/{agency_id}/claims/{claim_id}/paper` gives the filled form (`pdf_base64`) and `by_hand`, what a person must still sign, write or attach. Answer `mailed` when it is in the mail. Then the program waits for the payer as usual. `give_up` works as for any claim. The setup needs `paper_address` on the payer (`name`, `street`, `city`, `state`, `zip`), and on the agency `paper_claims` (`phone`, `signature_on_file`, and `name_on_form` when its name is longer than the box).

`missing_facts` asks for the full diagnosis code when the chart has only a heading of the code book, such as `S79.91` for a hip injury, which no payer takes. Most short codes are made full without a question, by the book's own rule or by the one side the crew named. `app/parts/exact.go` holds the list, made from the `coding` part. It also asks for one of Texas Medicaid's emergency codes (`emergency_condition_code`) when neither a diagnosis nor a symptom on the chart is one.

A patient who died in the crew's care is billed too. A chart with an outcome of "dead at the scene" after the crew had reached the patient, and no ride, goes out as `died_before_loading`: the basic rate for Medicare, with the modifier the claims rules give. Texas Medicaid wants the day and time of death on it, so `missing_facts` asks for `patient.death_time`. A patient who died on the way or at the hospital door is an ordinary ride. A call where the crew found nobody, or did nothing, is not billed.

`all_taken_back` also covers money a payer kept back from a later check because of this trip, without a reversal. Extra money it had paid by mistake and kept back is simply settled, and no refund is asked for.

`balance_left` is money still on the books when everyone is done. When a payer has its money back twice, by our refund and by keeping it from a later payment, the question says so, with the days. That is asked at once, not when the patient is done. Answer `ask_it_back` with the letter in `words`, or `refund_never_left` (by someone who may refund) when the check was stopped or never cashed.

`death` is a patient who died. Family is never billed. Answer `bill_estate` with `name`, `street`, `city`, `state` and `zip` of whoever handles the estate, or `write_off`, which is always the whole balance. `bankruptcy` takes `write_off`, or `case_dismissed` when the court closed the case without a discharge. `bad_address` is a letter that came back: answer `new_address` with the same address fields. It counts for all of the person's bills.

`deposit_without_payment` is money at the bank that no payment file explains. When it is a stack of checks that went in together, answer `these_checks` with their numbers in `checks`, separated by commas. They must have their payment files and add up to the deposit, or nothing changes. Then every check has its own part of the deposit. With a slip from `paperpay` this happens without a question.

`payment_held` is money a payer sent without saying clearly whose it is. The question gives what the file does say, and up to five trips that fit. Answer `belongs_to` with `{"trip_id"}` in `fields` once the payer has told you. The file goes through `payments` again: what had posted stays, and the lines must fit that trip's claim, or the answer is refused and nothing moves. The payer's own number is remembered, so its later answers find the trip by themselves. A payer that lost our number but gives its own from before, or the right member, day and charge, is matched without a question.

`separate_trips` (or `separate` in `core`) is one person's word that two trips of a day were different trips. It counts in `claims` and `compliance` too, so nobody is asked twice.

`Authorization: Bearer <key>` is needed for everything under `/v1/agencies`. A key belongs to one person at one agency; `setup.json` holds only its SHA-256. Money is whole cents, dates are `YYYY-MM-DD`, and `agency_id`, `trip_id` and `claim_id` are text.

| Call | Answer |
| --- | --- |
| `GET /healthz` | `{"ok": true, "mode": "test", "clock": "..."}` |
| `GET /v1/agencies/{agency_id}/totals` | Trips by stage and outcome, and the books |
| `GET /v1/agencies/{agency_id}/work?limit=200` | `{"work": [{"work_id", "from", "trip_id", "code", "why", "amount_cents", "actions", "since"}]}` |
| `POST /v1/agencies/{agency_id}/work/{work_id}` | Send `{"action", "words", "fields", "fix"}`. `fix` is laid over the claims trip, such as `{"mileage": {"charted_miles": 12.4}}` |
| `GET /v1/agencies/{agency_id}/trips/{trip_id}` | Stage, books and history of one trip |
| `GET /v1/agencies/{agency_id}/compliance` | `{"as_of", "due", "overpayments", "samples"}`: everything compliance has open, with deadlines. The fields are in `compliance/README.md` |

**A silent payer is asked by the program first.** When `core` says that a payer has not answered, the app asks it what became of the claim (276/277, the `coverage` part's `POST /v1/claim-status`), at most 40 claims a round. While the payer says it is working on the claim, nobody is asked anything until the day to look again. Otherwise the question to a person starts with what the payer said, such as that it paid, does not have the claim, or waits for records. Nothing is posted and no claim is sent again because of such an answer. Without a coverage part that can ask, a person gets the question at once, as before. The payer's `payer_id` must be the same in both setups.

**Compliance's own questions** come once a day and never hold up a claim or a trip. The person who answers signs in compliance's log under their own name.

| Code | Asked | Answers |
| --- | --- | --- |
| `compliance_sample` | On the 1st of each month, for up to 30 random claims finished the month before | `claim_is_right`, or `claim_is_wrong` with `fields`: `error` (`level`, `necessity`, `mileage`, `signature`, `certification`, `duplicate`, `patient`, `route`, `other`), `overpaid_cents`, `underpaid_cents`. Not by the person who let the claim go |
| `compliance_refund` | When a reader finds that money was paid by mistake. It shows the last day to return it, 60 days on | `return_it`, by someone who may refund. The money leaves the books and the payer gets a letter |
| `compliance_pattern` | On the 15th, when last month looks unlike the agency's own past | `explained`, with `words` |
| `compliance_exclusion` | When a crew member's name is on the exclusion list | `different_person` or `same_person`, with `words` on how the online search showed it |
| `compliance_excluded`, `compliance_screening` | A reminder, again after 7 days | `done` |

A refund that `payments` proposes opens an overpayment at compliance the same day. Approving it closes that with the person's name. Rejecting it takes a reason, which compliance keeps. When the payer takes the money back itself, `refund_gone` asks a person to confirm that nothing is left to return.

When other parts want a key from programs, the app sends the one in `LM_COVERAGE_KEY`, `LM_DISPATCH_KEY` or `LM_PAPERPAY_KEY` to that part.

`GET /v1/idle` and `GET /v1/test/letters` are for the tests. With the shared sign-in on (`LM_ACCESS_KEYS` set) they are not there.

Errors are `{"code", "message"}` with 400, 401, 403, 404, 409, or 503 for "try again, nothing was changed".

### The setup

`data/setup.json` holds the agencies. What each payer pays goes in one of these, so that a payment that is too small shows:

| Field of a payer | Contract |
| --- | --- |
| `percent_bps` | A share of the charge. 6000 is 60% |
| `rates_cents` | A price for each code, and for each mile under `A0425` |
| `medicare_share_bps` | A share of Medicare's own price for the trip, worked out by the rulebook with its rural miles. 10000 is the same price, 12500 a quarter more |

A health plan that runs Texas Medicaid or CHIP for the state is an `other_medicaid` payer with `texas_medicaid_plan` set to true. The state sets its terms, and `claims` knows them: 95 days to file, no approval for an emergency, the plan's approval for a planned ride, and the mark `ET`. For a patient who also has Medicare, Texas Medicaid itself pays the share.

An approval that `dispatch` keeps for a series of rides (`auth_number`, `auth_from`, `auth_to` in its billing list) goes on the claim when the coverage check shows none. `dispatch` learns which plans want one from `authorization_for_non_emergency`, and warns its people when a planned ride has none.

`shared_ride` says whether the plan wants the mark `GM` on a ride with several patients: `gm` or `none`. Left out, a person is asked once for the plan.

Medicare and Texas Medicaid need none. `filing_days`, `authorization_for_non_emergency` and `pcs_for_non_emergency` go to `claims` and `core` alike when the payer has a `contract_id`.

## Swapping a part

Each stand-in sits behind a Go interface in `parts/`. Write another type with the same methods and set it in `join/app.go`.

| Interface | Now | Needed for real use |
| --- | --- | --- |
| `Eligibility` | A made-up service over HTTP (`POST /eligibility`) | A 270/271 connection |
| `Bank` | A made-up list (`GET /bank/deposits`) | The bank's file or connection |
| `Post` | A made-up mail service (`POST /letters`): appeals, refunds, questions, paper requests | A mail or fax service |
| `Mail` | The mailroom's `clear` folder. In the proof the made-up world writes the files, in the mailroom's own format | The mailroom part writing to that folder. Under `outside` in the settings file, `paperpay` is the address of the `paperpay` part. The program asks it once an hour for payment files that somebody typed in from notices on paper, reads them like any other, and takes its deposit slips. `mail_trips_file` names the file where the program writes the mailroom's `trips.json`, once an hour, so that papers can be tied to trips. The mailroom reads it again whenever it changes. `coverage` there is the address of the `coverage` part when it is not the one that answers `/eligibility` |
| `Bookings`, `Charts` | `dispatch` and `charting`, run inside this program | Give their addresses instead |
| `Guard` | `compliance` | `BasicGuard` is there for when it is off |
| `Rules` | `rulebook` | |
| Clearinghouse | `claims/oa` SFTP, to the pretend one of the `claims` part | Office Ally credentials, and its answers to the questions in `claims/README.md` |

## Where the parts disagree

Nothing outside `app` was changed. The app translates all of these.

| What | One side | Other side | What the app does |
| --- | --- | --- | --- |
| `claim_id` | `claims` makes one for each trip and payer, always the same | `core` makes a new random one for every claim; `payments`, `patients` and our books use one for the whole trip | Payers see core's. Numbers are swapped in the 837, every reply and the 835 |
| Length of `claim_id` | `core` allows 64 letters | Text status reports cut at 14 | All are 14 or shorter |
| Payer kinds | `claims`, `core`, `compliance`: `texas_medicaid`, `medicare_supplement` | `payments`, `patients`, `dispatch`, `learning` and `workspace` each have their own words | Tables in `parts/` and `join/` |
| Payer numbers | `claims`: Office Ally's payer ID | 835 files: the payer's own remit ID. `core` has only a name when a patient types one in | The setup lists all of them |
| Miles and units | `claims`: thousandths. `payments`: tenths. `core`, `workspace`: text | `charting`: decimal numbers | Exact conversion, never through rounding twice |
| Places | `claims`, `core`: words. `rulebook`, `payments`: letters | `charting`: NEMSIS codes. `dispatch`: its own words | Tables. "Nursing home" in a chart does not say skilled or custodial, so the agency's own list of places decides |
| Dates and times | Most: `YYYY-MM-DD` and `HH:MM` | `charting`: full times with a zone. X12: `YYYYMMDD` | Turned into the agency's local day |
| Weight | `charting`: kilograms | `claims`, `dispatch`: pounds | Converted |
| Names | `dispatch`: one field | Others: first and last | The chart's name wins |
| Emergency | `core`: `immediate_response` | `charting`: two codes, type of service and response | Both must say so |
| Who signed the certification | `charting`: "Physician" | `claims`: `attending_physician` | Taken as the attending physician, whom the chart names. For any other signer, whether the physician could sign and whether the signer knew the patient come from the chart. If the crew left them blank, a person says it |
| Who signed for the patient | `charting`: 27 kinds of people, and a reason on the patient's own line | `claims`: four kinds of people, and a reason | Every relative counts as someone who sees to the patient's care (42 CFR 424.36(b)(3)). A friend, an officer or a nurse goes to a person. Only reasons that mean the patient was *not able* to sign are taken: a refusal or a broken tablet is not one |
| A crew member signed | `charting`: a line, with "could anyone else have signed?" | `claims`: a statement, the hospital's proof and the time of arrival (42 CFR 424.36(b)(6)) | Put together from the chart. The hospital's signature for the handover is taken as the signed trip report |
| Why an ambulance | `charting`: could the patient sit, stand, walk | `claims`: a reason in words | Written from those findings. For a planned ride, notes on an exam are never taken as the reason: if the findings show none, a person must give it |
| Critical care | `charting`: highest level of care | `claims`: who gave it, what, and whether a paramedic could have | Between hospitals or nursing facilities a person is asked. Before, it was billed as ordinary ALS |
| Ride home | `charting`: "closest facility" | The claim form has five reasons and none is "home" | The agency's coder picks one word once, `reason_for_rides_home` in the setup |
| Whose policy | `coverage`: `insured` | `claims`: `subscriber` | A child on a parent's plan is billed under the parent, and the payer's answer is held against the parent's name |
| Late changes | `charting`: amendments by path. Office: `fix` | `compliance`: labelled changes by claim field | Each change is handed over with who, when and why. A correction made in the office is answered for by the person who made it |
| A claim made again | `core`: a new number for each try | `compliance`: two numbers for one trip are two claims | The earlier number is given up, and compliance refuses it from then on |
| `qmb_only` | `core`: is in the QMB group | `claims`: has only QMB and no full Medicaid | Kept apart |
| Level of service | `core` has a short coder of its own | `claims` has the full rules | The care section is shaped so both reach the same code. If not, a person decides. ALS 2 and specialty care always do |
| Authorization | `core` asks for every planned trip | Some payers need none | The house answers `NOT-NEEDED` |
| Corrected claims | `core` and `payments` send a replacement, frequency 7 | `claims` writes and checks only first claims | The app adds the mark and the payer's number to the finished file |
| Same question again | `compliance` has a person confirm every corrected claim | `claims` corrects some by itself, such as a new member number | `compliance` wins. The question shows what our records say |
| Payer's answer | `payments`: by line and reason code | `core`: one total and one reason for each claim | Added up. The bank must have the money first |
| "The patient owes all" (PR-27, PR-31) | `payments` lists it as the patient's share | `core` needs a denial to look for other coverage | Told to core as a denial |
| "Not covered" with another insurance left | `core` stops and offers to bill the patient | The other insurance must be asked first | Told to core as "nothing paid, all of it is left", so it asks the next one. If that one refuses too, the patient's bill says so |
| Second payer | `core` always bills it | The first payer may already have passed the claim on | Core is told yes, and nothing more is sent |
| Late change by a payer | `payments` works it out at any time | `core` is finished after the bill | The app sends `patients` the new balance itself |
| The first payer changes its answer after the second paid | `payments` wants the second payer billed again | `core` is finished with both | The app sends the second payer a replacement claim. If it takes none, a person is asked to call it (`payer_out_of_date`). The patient's bill waits for the outcome |
| Money taken back whole | `payments` may call it a contract reduction when a second payer has paid | `core` is done with the trip | The app sees it in the postings and asks a person: appeal it or accept it |
| `status` of a bill | `patients`: `collections` | `core` does not know the word and would ask forever | Told as `closed` |
| Events | `patients` hands each one out once | Both `core` and the books need them | The app takes them and keeps a copy for core |
| Write-offs and refunds | Asked in `core`, `payments` and `patients` | Each has its own list and its own people | One list, one set of people. `payments` insists on a named approver, whom core's message leaves out, so the name comes from core's log |
| Silent payer | `core` stops looking once it asks a person | The answer may still come | The app gives core the late answer |
| Mail | `mailroom`: files with random names, no order | Others: events in order | The database remembers each file |
| Papers | `mailroom` reads a signer's name but not who they are, and has no kind for a patient's signature form | `claims` needs the signer's role, and a signature that allows billing | A person who has read the page says it, under their own name |
| Chart date of a trip | `charting` and `dispatch` name trips themselves | | A ride booked in dispatch must be charted under dispatch's `trip_id` |
| Tables | `dispatch`: no schema name. `charting`: SQLite | Others: PostgreSQL with a schema | A schema of its own, and a file in the data folder. The `ops` backup covers both |
| Address | `charting`, `dispatch` and `core` all want port 8090 | | The app gives each its own |
| Errors | `dispatch`: nested under `error`. `core`: `error` | Others: `code` | Read either way |

## Faults in the parts

`world/BUGS.md` lists faults found in the other folders. They were not fixed here. What they mean for this program:

- **32 to 47 were faults of this program,** found when the `world` folder played part of its year through it. They are fixed. The proof's own season now has their causes in it: relatives and crews who sign, a child on a parent's plan, payment files with line breaks or other separators, rural pickups, and a plan that pays by Medicare's price.
- **Worked around:** numbers of claims and takebacks by a second payer (1, 4), a full takeback that nobody hears of (3), lost claim files (17), corrected claims nobody could send (21), and the missing step from chart to claim (31).
- **Caught, and sent to a person:** where `core` picks a lower level or more miles than the `claims` rules allow (7, 8). The two must agree or the claim waits.
- **Fixed since in `payments`, and used here:** a planned trip denied for a missing authorization the payer never asks for (5), and rural miles (14). `payments` now gets the official price of each line to the cent. Before, one price per mile was worked out by dividing, and a payer that had paid right could be told it was a few cents short.

## Years of finished trips

On 2026-12-31 a made-up season ran beside 49,600 finished trips of the same agency, about three years of 45 trips a day, with a million steps and 600,000 book entries. In a month of new trips no question to the database took longer than 8 thousandths of a second. Before, two had read every trip there ever was: the mailroom's trip list, 9 seconds each hour, and the search for claims a silent payer must be asked about, 1.4 seconds each round. The list now keeps one line for each trip (`mail_lines`) and reads only trips saved since. Reading the whole list, once an hour, takes 0.2 seconds, and the total of the books 0.1 seconds.

## What is not real yet

- **No live connection exists,** and none can be switched on by a setting.
- Coverage checks, the bank, outgoing mail and cards are made-up stand-ins.
- Charting never asks a crew whether a dose was the full protocol dose, because the question would hint at a higher level. When they did not write it, a level that depends on it goes to a person.
- Audit letters and packets of `compliance` are not connected. Its log here has what they need. Its patient bill check is not used; `patients` applies the same laws itself.
- When a reader finds that a payer paid by mistake, only that payer's money goes back. The patient's part of the same mistake is left for a person to work out.
- Money a payer keeps back is booked to its trip when the payer names the claim. A lump without a claim number is booked and shown, but belongs to no trip.
- Nobody asks a plan to approve a planned ride. `coverage` can ask, but it needs the birth date, the diagnosis and the signed certification, and none of them is in the booking.
- The proof does not use the `world` folder's year. It needed crews, desks and patients that work through each part's own address, so it has a smaller world of its own. Playing the `world` year through this program would be a good second check.
- One bad fact cannot be undone: a closed trip reopens when a payer sends more, never because someone edits an old chart.

## Tests

    TEST_DATABASE_URL=postgres://owner:password@localhost/app_test go test ./...

The database name must end in `test`: its tables are dropped first. The test takes about two minutes. It runs a small season through the real program, kills it, and checks every dollar the same way as the proof.

## The folders

| Folder | What is in it |
| --- | --- |
| `join` | The engine: stages, house, filing, money, patients, questions, books (`schema.sql`) |
| `parts` | Every other part behind an interface, and the translations |
| `bridge` | Two tiny modules that let `core` and `patients` run in this process, because their code is internal to them |
| `world` | The made-up outside |
| `prove` | The crash driver and the audit |
