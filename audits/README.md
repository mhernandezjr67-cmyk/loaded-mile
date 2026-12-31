# Audits

When a payer looks at an agency's claims, this part keeps the case: every letter, the day each answer is due, what the reviewer said about each claim, the money demanded, what stops it from being taken, and all five Medicare appeals. It works a projected demand out again and says when the arithmetic does not hold. It also runs the agency's own reviews, with a random draw anybody can repeat and the 60 days for giving money back.

It sends nothing and decides nothing. All data in this folder is made up.

**Not here:** the first appeal of one denied claim (`core`, `payments`, `gateway`), the papers behind a letter (`packets`), guessing which claims will be denied (`learning`), exclusion lists (`compliance`).

## Run it

```sh
export AUDITS_DB=postgres://user@127.0.0.1:5432/audits    # DATABASE_URL works too
go build -o audits .
./audits demo       # six made-up cases, in an empty database
./audits serve      # http://127.0.0.1:8340
```

The tables are made at the start, in a schema named `audits`. Alone, it only answers the computer it runs on. With `LM_ACCESS_KEYS` set, it takes the signed pass from `access`: `bills.look` to read, `bills.work` to write, each for the agencies on the pass. Other programs then get in with the key in `LM_AUDITS_KEY`, 24 letters or more, sent as the password.

## What it works out

| Question | How |
|---|---|
| When are the records due? | From the letter's own day, or from the reviewer's usual days: 45 for a MAC, SMRC, RAC or CERT, 30 for a UPIC. Records sent for some of the claims leave the day open for the rest |
| How is Targeted Probe and Educate going? | Share of claims and of money found wrong in each round, and when the next round may start |
| What is owed today? | The demand, less what decisions took off, plus simple interest for each full 30 days, less payments, which go to interest first |
| May they take the money today? | From day 41 after the demand. A first appeal that arrives by day 30 stops it before it starts. After the first decision, a second appeal must arrive before the 60th day. After the second decision nothing stops it |
| Until when can we appeal? | The five Medicare levels, with the 5 days the mail is given, a safer day to aim for, and the smallest amount for a judge and for court |
| Does the projection hold? | The middle estimate, the lower limit, how the reviewer must have got the amount, and what is wrong with it |
| Which claims are worth fighting for? | What the demand would fall by if each claim, or every claim denied for one reason, were won |
| When must our own money go back? | 60 days from knowing, standing still during a prompt look (at most to day 180) and during a disclosure to the government |

Each day comes with its rule and a link to where it was read. The whole table is [rules/rules.json](rules/rules.json), last checked on 2026-12-31. The appeal days and smallest amounts are held against `rulebook` by a test.

### What it says about a projected demand

| Code | Meaning |
|---|---|
| `arithmetic_holds` | The findings give the amount by the method in Medicare's manual |
| `middle_estimate` | The demand is the middle estimate and not the lower limit |
| `other_method`, `other_method_lower` | It comes from another usual way of working, which gives more, or less |
| `underpaid_left_out` | It only comes out when claims that were paid too little are counted as zero |
| `can_not_repeat` | No usual way gives the amount |
| `above_all_paid` | More is demanded than was paid for all the claims |
| `above_own_limit` | More is demanded than the reviewer's own lower limit |
| `sum_differs`, `unpaid_in_sample`, `no_part`, `no_finding` | The sample does not add up, holds claims that were paid nothing, or is not complete |
| `not_drawn`, `drawn_not_reviewed`, `drawn_twice`, `row_outside` | The random numbers and the claims reviewed do not match |
| `ask_for_papers` | The reviewer has not given what is needed to repeat the sample |

"Usual ways" are the mean for each claim and the share of the dollars paid, with one-sided limits of 80, 90, 95 and 97.5 percent, Student's t or the normal curve, with and without the correction for a limited number. A reviewer who used something else gets `can_not_repeat`, which is a reason to ask and not proof of a mistake.

## What goes in and what comes out

Money is whole cents. Dates are `YYYY-MM-DD`. `agency_id`, `trip_id` and `claim_id` are text. Unknown fields are refused. A refusal is `{"code":"…","error":"…"}` with 400, 403, 404 or 409.

| Address | What it does |
|---|---|
| `POST /v1/agencies/{agency_id}/cases` | Begins a case. The same case sent twice is made once |
| `GET /v1/agencies/{agency_id}/cases/{case_id}` | The case, everything that happened, and `view`: where it stands today |
| `POST …/cases/{case_id}/events` | Something happened. With `key`, sending it twice adds it once |
| `POST …/cases/{case_id}/claims` | More claims, such as those of the next round: `{"claims":[…]}` |
| `POST …/cases/{case_id}/strike` | Takes back an event that was typed in wrongly: `{"seq":4,"why":"…"}`. It stays readable |
| `POST /v1/agencies/{agency_id}/draw` | Draws claims by chance and begins the agency's own review |
| `GET /v1/cases?agency_id=&state=open` | A line for each case, the most urgent first. `state=all` adds the closed ones |
| `GET /v1/due?until=&agency_id=` | Every open day up to `until` (14 days from now without it), and duties that were missed |
| `GET /v1/agencies/{agency_id}/claims/{claim_id}` | The reviews a claim is in. `hold` is true while it should not be corrected or billed again |
| `POST /v1/look` | Works a case out for any day and keeps nothing: `{"today":"…","case":{…}}` |
| `GET /v1/rules` | The rules, the kinds of event, and the papers a reviewer has to give |
| `GET /healthz` | `{"ok":true}` when the database answers |

A new case:

```json case
{"case_id": "RAC-20931", "name": "Repeat rides, spring 2026", "kind": "outside", "reviewer": "rac", "payer": "medicare", "ref": "RAC-4-20931",
 "claims": [{"claim_id": "CLM-1001", "trip_id": "BAY-26-00012", "service_date": "2026-05-02", "received_on": "2026-05-28", "paid_cents": 41280},
            {"claim_id": "CLM-1002", "trip_id": "BAY-26-00031", "service_date": "2026-05-04", "received_on": "2026-05-28", "paid_cents": 38815}]}
```

| Field | Values |
|---|---|
| `kind` | `outside` for a payer's review, `own` for the agency's |
| `reviewer` | `mac`, `smrc`, `rac`, `upic`, `cert`, `tx_oig_audit`, `tx_oig_review`, `plan`; empty for `own` |
| `payer` | `medicare`, `texas_medicaid`, `plan` |
| `prepay` | True when the claims were looked at before anything was paid |
| `tpe` | True for Targeted Probe and Educate; each claim then has its `round` |
| `no_stop` | True for a demand that an appeal does not hold back, such as most of those about another insurer |
| `claims[].stratum` | The part of the list a claim was drawn from, when the parts were sampled separately |

Something that happened:

```json event
{"key": "mailroom-d-7adaf2fa6480-1", "type": "demanded", "on": "2026-12-12", "received_on": "2026-12-16", "cents": 31762693, "rate_pct": 11.875,
 "sample": {"strata": [{"name": "", "units": 1840, "paid_cents": 80214400}], "sample_over_cents": 1035740, "point_cents": 31762693, "lower_cents": 25067505, "given": ["method", "findings"]}}
```

| `type` | Also gives |
|---|---|
| `requested` | `on` is the letter's date; `due_on` if the letter names a day; `claim_ids` or `round` when not all claims are meant |
| `extended` | `due_on` |
| `sent` | `how`, with the tracking number; `claim_ids` when not all went |
| `results` | `findings`: `claim_id`, `outcome` (`allowed`, `reduced`, `denied`, `no_records`), `over_cents` (below zero when too little was paid), `reason` |
| `educated`, `referred` | `round` |
| `demanded` | `cents` without interest; `rate_pct` if named; `sample` when projected |
| `rebutted`, `plan_asked`, `plan_approved`, `plan_refused` | |
| `appealed` | `on` is the day it **arrived there**; `level`: `redetermination`, `reconsideration`, `alj_hearing`, `council`, `court`, or `first` and `second` for Texas and plans |
| `decided` | `level`; `outcome`: `upheld`, `partly`, `reversed`, `dismissed`, `withdrawn`, `remanded`, `escalated`; `cents` for the new amount; `revised_on` for the letter that gives it; `findings` the decision changed |
| `paid`, `recouped`, `given_back` | `cents` |
| `found`, `look_started`, `look_ended`, `disclosed`, `disclosure_ended`, `returned` | For the agency's own review. `disclosure_ended` has `outcome`: `settled`, `withdrawn` or `removed`. `returned` has `cents` |
| `note`, `closed` | `note` |

`view` has `stage`, `next_due`, `due`, `claims`, `money`, `taking`, `appeal`, `rounds`, `check`, `own` and `remarks`. In `due`, `kind` is `must` for a duty, `may` for a right and `watch` for what the other side may do; `state` is `open`, `done`, `missed` or `passed`. In `taking`, `state` is `nothing`, `not_yet`, `stopped`, `may` or `plan`. A remark with `weight` `act` asks for something; `know` does not.

An own review, with a draw:

```json draw
{"case_id": "OWN-7", "name": "Mileage on repeat rides", "payer": "medicare", "seed": "2027-01-04 BAY mileage",
 "parts": [{"name": "", "take": 1, "claims": [{"claim_id": "CLM-2001", "paid_cents": 41280, "received_on": "2026-05-28"}, {"claim_id": "CLM-2002", "paid_cents": 40010, "received_on": "2026-05-28"}]}]}
```

To repeat a draw: put the claims in order by number, give each the first 8 bytes of the SHA-256 of `seed|claim_id`, and take the lowest.

## How well it was tested

- **A second working-out.** [tools/crosscheck.py](tools/crosscheck.py) writes the days, the interest and the statistics again in Python, with scipy and nothing shared. On 10,000 made-up cases, about 80,000 answers were compared and none differed. The two were written by the same author from the same sources, so a rule that was misread would be wrong in both.
- **The lower limit keeps its promise.** On 4,000 samples of 60 claims, where 4 in 10 were paid in full and should not have been, it lay below the true amount 90.5 percent of the time. It should be 90.
- **Student's t** agrees with scipy to 8 digits at 45 points.
- **Dates by hand** for each path in `cases/look_test.go`.
- **The door:** broken JSON, zero bytes, other people's agencies, the same event sent twice, and 40 at once.
- **Speed:** with 2,000 open cases of 40 claims and a projection each, the list takes about 1.3 seconds and one agency's list under 0.1.

Run the tests with `AUDITS_TEST_DB` naming an empty database.

## What to know before relying on it

- **It is not legal advice.** A demand of any size belongs with a health care lawyer, and a projected one with a statistician too. This part gets them the facts early.
- **Whether a reviewer was allowed to project at all is not judged.** The manual asks for a sustained or high rate of mistakes and gives no number, and the law does not let that choice be appealed.
- **Day 1 is the date on the letter**, which is the careful way to count. CMS's own leaflet counts the first appeal's 120 days from the letter; the regulation gives 5 more for the mail. The last day shown is the regulation's, and `aim` is the leaflet's.
- **After a pause, the 60 days go on with what is left of them.** CMS has also said that a prompt look stops the clock from the first day, which would give more time. The earlier day is shown.
- **Interest rates change each quarter.** The table ends on 2027-01-19. After that the last rate is used and a remark says so, until the letter's own rate is typed in.
- **Health plans** have only what their letters say. The days are in each contract, and none are filled in.
- **Transmittal 14091** (2026-12-22) changes nearby sections of Medicare's sampling manual from 2027-01-27. The rules used here were read in that version.
- **Other states' Medicaid** programs are not covered, only Texas.

## What other parts could do with it

- **`access`**: the gate needs `audits` in its list of parts, with `bills.look` and `bills.work`.
- **`mailroom`**: a records request from a Medicare reviewer could be sent here as `requested`, with the paper's `doc_id` as the `key`.
- **`app` and `workspace`**: `GET /v1/due` is made for a list of today's work.
- **`gateway`, `payments` and `core`**: ask `GET …/claims/{claim_id}` before correcting or billing a claim again, and hold it while `hold` is true.
- **`payments`**: money a remittance takes back for a case belongs here as `recouped`.
- **`packets`**: the claims of a `requested` event are what the packet has to hold.
