# Owed

Works out what Texas law makes a private health plan pay for a ground ambulance trip, and by when. Compares that with what the plan did, and drafts a demand for the rest.

- **No contract with the plan:** it owes the rate the city, county or district of the pickup gave the state, or, if there is none, 325 percent of Medicare. Never more than the charge.
- **Contract with the plan:** it owes the contract price, and an HMO or insurer that pays late owes a penalty on top.

`payments` finds short payments against a contract. Without a contract there was nothing to compare with, and a plan could pay half of what the law says without anyone noticing.

It sends nothing. A person approves each demand. All patients, claims and plans are made up. The published rates are the state's real ones. This is software, not legal advice; have a health care lawyer read it before use.

## Run it

```
go run ./cmd/owed check -rates testdata/rates.json -in testdata/cases.json
go run ./cmd/owed books -input payments-input.json -output payments-output.json -plans plans.json
go run ./cmd/owed serve
go run ./cmd/owed update
go test ./...
```

`serve` listens on 127.0.0.1:8985 (`-addr` changes it), only on this computer, and keeps nothing unless it gets a folder: with `-data` or `DATA_DIR` it has [a desk for the letters](#the-desk). Without `-rates` or `OWED_RATES` it uses the state's own list, built in. With `LM_TEST=1` it uses the made-up one in `testdata`.

IDs are text, money is whole cents (`_cents`), dates are `YYYY-MM-DD`. A field this page does not name is an error.

## Ask: `POST /v1/owed`

Up to 5000 cases at once. `as_of` may be left out; then it is today in Texas.

```json
{"as_of": "2026-12-30", "cases": [
  {"agency_id": "BAY", "trip_id": "T1", "claim_id": "LM00001", "payer_id": "GMH", "payer_name": "Gulf Made-up Health",
   "plan_kind": "texas_ppo", "network": "out", "emergency": true, "service_date": "2026-09-01", "pickup_zip": "77001", "pickup_state": "TX",
   "npi": "1000000004", "sent_as": "electronic", "received_date": "2026-09-10", "paid_date": "2026-10-05",
   "lines": [
     {"line_id": "1", "hcpcs": "A0427", "units": "1", "billed_cents": 190000, "allowed_cents": 72000, "paid_cents": 57600, "patient_cents": 14400},
     {"line_id": "2", "hcpcs": "A0425", "units": "10.5", "billed_cents": 31500, "allowed_cents": 10000, "paid_cents": 8000, "patient_cents": 2000}]}
]}
```

| Field | Meaning |
|---|---|
| `plan_kind` | `texas_hmo`, `texas_ppo` (any insurer regulated by Texas), `texas_opted_in` (an employer's own plan that joined the Texas rules), `texas_state_employees`, `texas_retired_teachers`, `texas_active_teachers`, `self_funded`, `other_state` or `unknown` |
| `network` | `in` (there is a contract), `out` or `unknown` |
| `emergency` | `true`, `false`, or left out when nobody recorded it |
| `pickup_zip`, `pickup_state` | Where the patient was picked up |
| `npi` | The ambulance provider's number. Helps when one ZIP code belongs to two places |
| `resident` | Whether the patient lives in the place of pickup. Some places have another price for people who do |
| `pickup_place` | Which place it was, spelled as in the list, when a person has settled that |
| `sent_as` | `electronic` (the plan has 30 days) or `paper` (45) |
| `received_date` | The day the plan got the complete claim, from its own confirmation |
| `paid_date`, `denied` | Its first answer. Leave both out if there is none |
| `balance_paid_date` | The day it paid all of the rest, if it did |
| `payments` | Better than `balance_paid_date`, when the days are known: `date` and `cents` of all money that had not been paid before, one entry for each day, the first on `paid_date`. Money the plan took back and paid again counts on its first day only. The amounts on the lines are then those that stand now |
| `refused_date` | The day it first said no to this claim, when it paid later |
| `units` | Text, up to three decimals |
| `medicare_cents` | What Medicare would allow for the whole line. Needed only where no rate is published. `rulebook` answers it (`price`) |
| `local_cents` | The published price of the whole line, when a person looked it up. It counts before our list |
| `contracted_cents` | The contract price of the whole line. Needed for `in` |
| `allowed_cents`, `paid_cents`, `patient_cents` | From the plan's first answer: what it accepts, what it paid, and what it puts on the patient |

## Answer

```json
{"as_of": "2026-12-30", "results": [
  {"agency_id": "BAY", "trip_id": "T1", "claim_id": "LM00001", "payer_id": "GMH", "as_of": "2026-12-30",
   "result": "owed", "basis": "Texas Insurance Code 1301.166",
   "lawful_cents": 174420, "allowed_cents": 82000, "short_cents": 92420,
   "lines": [{"line_id": "1", "hcpcs": "A0427", "lawful_cents": 153000, "short_cents": 81000, "from": "published_rate: City of Harbor Point"}],
   "pay_by": "2026-10-10", "days_late": 0, "why": [], "ask": [],
   "demand_draft": "DRAFT - not to be sent without a person's approval ...", "needs_approval": true}
], "not_judged": [{"agency_id": "BAY", "claim_id": "LM00009", "error": "pickup_zip must be five digits"}],
 "totals": [{"agency_id": "BAY", "payer_id": "GMH", "claims": 1, "short_cents": 92420, "penalty_cents": 0}]}
```

| `result` | Meaning |
|---|---|
| `owed` | The plan owes money: `short_cents`, a `penalty`, or both. A draft is ready |
| `nothing_owed` | It paid what it had to, in time |
| `waiting` | It still has time, or nobody knows when it got the claim |
| `denied` | It says the trip is not covered. That is for an appeal, not this |
| `person` | A fact is missing. See `ask` |
| `law_does_not_apply` | See `why` |

`short_cents` is on the whole claim, before the plan splits it with the patient. **Do not bill the patient for it.** The patient's share only changes when the plan sends a corrected explanation. On a line, `short_cents` only shows where the difference is, because a plan may put the money on another line. `from` is `published_rate: ` and the place, `looked_up`, `325_percent_of_medicare`, `contract` or `charge`.

Each question in `ask` has a `code` and, in `say`, the question in words:

| `code` | What a person must find out |
|---|---|
| `plan_kind` | Who regulates the plan |
| `network` | Whether there is a contract |
| `emergency` | Whether a trip that is not a clear emergency counts. For a lawyer |
| `medicare_cents`, `contracted_cents` | A price |
| `published_rate` | The trip is newer than our list of rates |
| `code_not_published` | The place published rates, but not for this code |
| `two_places`, `pickup_place` | The ZIP code belongs to two places with different prices, or the place named is not one of them |
| `resident` | The place has another price for people who live there |
| `law_expired` | The law ends on September 1, 2027. Was it extended? |

### Penalty

Only for `texas_hmo` and `texas_ppo` under contract.

```json
{"penalty": {"cents": 60000, "state_interest_cents": 0, "still_growing": false, "notice_by": "2027-06-01",
  "parts": [{"what": "paid_late", "late_by_days": 60, "base_cents": 60000, "percent": 100, "part_cents": 60000}]}}
```

The base is the charge minus the contract price. Up to 45 days late the penalty is 50 percent of it, at most $100,000. After that it is 100 percent, at most $200,000. When only a part came late, only that part of the base counts, and never the patient's share.

- `what`: `paid_late`, `short` (missing from a payment) or `not_paid`.
- `state_interest_cents`: from the 91st day, 18 percent a year. By law this goes to the state, not to the agency, so it is not in `cents`.
- `notice_by`: when the plan paid part of it in time, tell it about the rest within 270 days. After that it can still pay without a penalty.

## When a plan wants money back: `POST /v1/takebacks`

A Texas HMO or insurer may take back an overpayment only when its written notice, with reasons, arrives by the **180th day** after the money did. Then the agency has **45 days** to appeal or to arrange repayment, and during an appeal the plan has to wait. After the 180 days the money is no longer owed. Out of a later payment, plans take it all the same, and it is easy to miss.

```json
{"as_of": "2026-12-30", "takebacks": [
  {"agency_id": "BAY", "claim_id": "LM00021", "payer_id": "GMH", "payer_name": "Gulf Made-up Health", "plan_kind": "texas_ppo",
   "money_came_date": "2026-03-02", "cents": 65600, "taken_date": "2026-12-01", "no_notice": true, "because": "wrong_price"}]}
```

| Field | Meaning |
|---|---|
| `money_came_date` | The day the agency got the payment that is said to be too much |
| `cents` | How much the plan wants, or took |
| `taken_date` | The day it kept the money back from another payment. Left out while it only asks |
| `notice_date`, `no_notice` | The day its letter arrived, or `true` when a person looked and there is none. With neither, a person is asked |
| `notice_gives_reasons` | `false` when the letter does not name the claim, the amount, the reasons and the right to appeal. Such a letter does not count |
| `because` | `paid_twice`, `another_plan_first`, `not_covered`, `wrong_price` or `other` |
| `other_plan_paid` | For `another_plan_first`: whether that plan has paid |
| `appealed_date`, `appeal_decided_date`, `appeal_won` | The agency's appeal |
| `repayment_arranged_date` | The day a repayment was agreed |
| `after_audit`, `fraud_alleged` | The plan calls it the end of an audit, or speaks of fraud. Other rules hold then |

```json
{"as_of": "2026-12-30", "results": [
  {"agency_id": "BAY", "claim_id": "LM00021", "payer_id": "GMH", "as_of": "2026-12-30", "result": "taken_wrongly", "basis": "Texas Insurance Code 1301.132 and 28 TAC 21.2818",
   "cents": 65600, "back_cents": 65600, "notice_by": "2026-08-29",
   "why": ["The plan took the money on 2026-12-01, and no letter about it came first.", "Its last day for a letter was 2026-08-29, so it has no right to this money any more."],
   "ask": [], "letter_draft": "DRAFT - not to be sent without a person's approval ...", "needs_approval": true}], "not_judged": []}
```

| `result` | Meaning |
|---|---|
| `taken_wrongly` | It had no right to the money. `back_cents` is what to ask back, and a letter is drafted |
| `taken_too_early` | It took the money before it could. While that is still so, `back_cents` asks for it. Later a demand would gain nothing |
| `not_owed` | It asked too late or without reasons. A letter saying so is drafted. Send it all the same: silence can look like consent |
| `answer_due` | It asked in time. `answer_by` is the last day to appeal or to arrange repayment |
| `appeal_open` | It has to wait for the decision |
| `plan_may_take` | From `take_from` on it may keep the money back from its next payments |
| `lawful` | It took the money as the law allows |
| `person` | A fact is missing. `ask` has the codes `plan_kind`, `notice`, `other_plan` and `fraud` |
| `law_does_not_apply` | An employer's own plan, a plan for state employees or teachers, or another state's. The contract decides |

Money the agency knows it was paid twice is a question of its own: the law may bar the plan, and a lawyer should still say whether to keep it. `why` says so. Medicare and Medicaid take money back under other rules (`compliance` and `audits` know them).

## The desk

A drafted letter brings no money until somebody reads it, sends it and asks after it. With a folder (`-data`), `serve` keeps every claim a plan owes on and every takeback, and shows at `/` what to do next, the nearest last day first.

1. **It fills itself.** What other programs ask at `POST /v1/owed` and `POST /v1/takebacks` lands here when a plan owes money or wants some. The same list can come every day; only news is written down. A letter that came by mail is entered by hand.
2. **A person reads the draft and approves it.** From then on the letter stays as it was approved, with the date and that person's name under it. When the plan pays some of it before it goes, the letter has to be approved again, so it never asks for too much.
3. **A person sends it and enters how.** Nothing is sent from here. Printing the page gives the letter alone.
4. **After 30 days without an answer** it is back on the list. The law names no day for the answer; 30 is the time a plan has for a claim.
5. **When the books show the money,** the desk says so, and a person closes it. When a plan takes money after its request was closed, it opens again.

| `status` | Meaning |
|---|---|
| `decide` | Read the draft and approve it, or close it |
| `find_out` | A fact is missing, such as whether a letter came |
| `appeal` | A plan asked in time. `due_date` is the last day to appeal or to arrange repayment |
| `send` | Approved, not sent |
| `wait` | With the plan |
| `answer_overdue` | No answer, or an answer without the money |
| `settled` | Nothing is left to ask for. Close it |
| `closed` | Done |

`GET /v1/work` lists what waits for a person, without `wait` and `closed`:

```json
{"work": [{"item_id": "t-629f9e65b44e04c0", "agency_id": "BAY", "claim_id": "LM00022", "payer_id": "GMH", "payer_name": "Gulf Made-up Health", "about": "takeback", "status": "appeal",
  "to_do": "Decide: appeal in writing, or arrange how to pay it back. Then enter the day here.", "due_date": "2027-01-24", "cents": 12050}]}
```

`about` is `money_owed` or `takeback`. The file `entries.jsonl` holds one line for each thing that happened, with who and when: `at`, `by`, `item_id`, and a `case`, a `takeback` or a `step` (`kind`, `date`, `cents`, `letter`, `note`). Steps are `approved`, `sent`, `answered`, `closed` and `reopened`. No line is ever changed.

**Who gets in.** Alone on one computer, everybody, and a typed name is written down, not checked. With `LM_ACCESS_KEYS` set, people need a pass from `access` ([gate.json](gate.json) is the door there): `bills.look` to read and `bills.work` to change, each for their own agencies. Programs send `LM_OWED_KEY` as the password. Without it the two questions are still answered, but nothing is kept.

## Straight from the payments part: `books`

`owed books` reads what `payments` was given and what it answered, and judges every trip that went to a private plan first. It asks `rulebook` for the Medicare price where no local rate is published. The only thing it needs besides is who regulates each plan, which neither part knows ([testdata/plans.json](testdata/plans.json)):

```json
{"plans": [{"payer_id": "COM", "plan_kind": "texas_ppo", "network": "out", "agencies": {"BAY": "in"}}]}
```

`takebacks` in the answer lists the money these plans took back and have not paid again. The books do not know whether a letter came first, so each one asks a person, with the last day the letter had to come.

`agencies` is for agencies whose `network` differs. A plan that is not listed comes back as a question. The answer is the one above, plus `left_out`: how many claims were no question for this part, and why.

How the books are read:

- An answer the plan took back does not count, and neither does the taking back.
- **Every dollar counts on the first day it came.** A plan that paid in time, took the money back by mistake and paid again was not late. When a short payment was made good later, only the missing part was late. When it paid the same twice by mistake, the second time is left out.
- **A new claim starts the clock again.** When the plan said no, or the claim went to another plan, and then it confirmed a claim once more, its days count from that one.
- The plan allowed what it paid plus the patient's deductible, coinsurance and copayment (PR 1, 2 and 3). When it tells the agency to bill the patient the rest of the charge (PR 45), that is not counted as allowed. The law forbids it.
- `received_date` is the plan's own `filing_acceptance` paper. The day the claim was sent proves nothing, so without that paper lateness is not counted, and a claim with no answer stays `waiting`.
- A line the plan refused, on a claim it paid, is left to the denial work.
- For a contract, the price comes from the claim's own `allowed_cents`, a percent of the charge, or a plain price list. A contract with prices by area becomes a question.
- All claims are taken as sent by computer (30 days).

## The published rates

`data/rates.json` is the [state's list](https://tdi.texas.gov/health/esbindex.html): 320 cities, counties and districts and 5,176 prices, downloaded on 2026-12-30. The state publishes new lists early in the year.

`go run ./cmd/owed update` downloads the state's three lists again, prints every change and everything left out, and then replaces the file. It replaces nothing when a column is missing, a line is damaged, or more than 1 in 20 places or prices are gone (`-accept-losses` allows that). Read the changes, run the tests, and commit the file.

```json
{"source": "where it comes from", "complete_through": "2026-12-31", "places": [
  {"name": "City of Harbor Point", "lists": [
    {"applies_from": "2026-01-01", "zips": ["77001"], "npis": ["1000000004"], "cents": {"A0427": 153000, "A0425": 2040}, "nonresident_cents": {"A0427": 180000}}]}
]}
```

- `cents` is for one unit: one trip, or one mile. `nonresident_cents` is there only where the price is another one.
- The newest list that `applies_from` on or before the trip counts, with its own ZIP codes. The lists for 2025 apply from September 1, 2025, when the state first took new ones.
- `complete_through` is the last trip date the list is known to cover. After it, a ZIP code we do not know goes to a person instead of to 325 percent of Medicare.

What the real list looks like:

- **383 of 1,233 ZIP codes belong to more than one place.** The ambulance provider's number (`npi`) often tells which one is meant. Otherwise a person is asked.
- Some places charge the people who live there nothing. Then the plan owes nothing. A price of nothing for everybody is left out, and the code goes to a person.
- 79 lines have something that is not a billing code, such as "O2" or "A0427W". They are left out, and `update` names them.
- Most places also published prices for planned trips (`A0426`, `A0428`).

## Problems

| Status | Meaning |
|---|---|
| 403 | The caller is a web page, or used a name other than this computer's |
| 400, 415 | Not the JSON described here |
| 401, 404 | No pass, or nothing there for you |
| 409 | Somebody else changed the letter meanwhile |
| 422 | No cases, or more than 5000, or a step that cannot come now |
| 503 | It could not be written to disk. Nothing was kept; send it again |

A case with mistakes comes back in `not_judged` with all of them named. The others are answered. `GET /healthz` says the program is up and how far the rates reach.

## Where the rules come from

Checked in December 2026.

| Rule | Source |
|---|---|
| Published rate, or the lower of the charge and 325% of Medicare; 30 and 45 days; nothing more from the patient | S.B. 2476 (2023): Texas Insurance Code 1271.159, 1275.054, 1301.166, 1551.231, 1575.174, 1579.112 |
| Extended to September 1, 2027; plans no longer raise the rate themselves | S.B. 916 (2025), bill analysis |
| Never above the charge; rate of the year of the trip, or else the newest | 28 TAC 21.5071, as adopted by the Department of Insurance |
| 2025 lists count from September 1, 2025; older ones go on until there is a new one | The Department's 2026 adoption order, and the notes on its data page |
| Two places may share a ZIP code, and nothing says which counts | The Department's 2023 adoption order |
| Penalties, limits, 270 days | Texas Insurance Code 1301.137. 843.342 is the same for HMOs |
| Takebacks: 180 and 45 days, reasons, appeal; no limit after fraud; the other plan first | Texas Insurance Code 1301.132 and 843.350, 28 TAC 21.2818, read on December 31, 2026. A bill of 2025 to change this (H.B. 4549) was never voted on |
| Deadlines but no penalties outside the network | Attorney General opinion KP-0250, and the text of 1301.166 |

## My choices

- **A plan that refused in time and paid later is not asked for a penalty.** The refusal counts as its answer. If it was wrong, the penalty may run from the first day. That is a question for a health care lawyer, so `why` says it, with the amount it would be.
- A trip that is not an emergency goes to a person. The rate rule says "covered service", but S.B. 2476 began with "emergency services", and the state's rule does not settle it. That most places published prices for planned trips speaks for counting them.
- Between September 2024 and August 2025 a plan also had to raise the published rate at the start of a plan year. That small extra is mentioned, not counted.
- The penalty leaves out the patient's share. The state wrote in 2005 that penalties follow what the plan owes.
- A plan that never paid gets a penalty on the full contract price, with a note that it will be lower once the patient's share is known.

## Not verified

- Whether the 180 days protect an agency without a contract too. The law speaks of any "physician or health care provider", and the Texas Medical Association tells its members so. `takebacks` counts them as protected.
- The rules for audits (28 TAC 21.2809) were not read in full. `takebacks` says which three dates to ask for.
- S.B. 916 was read in the bill analysis, not in the enrolled text.
- That Texas insurance cards say TDI or DOI.
- "Current Medicare rate": this uses Medicare's rate on the trip date, with the add-ons.
- The interest in 1301.137 is split between provider and state by type of provider. Here it all goes to the state.

## Not done

- Nobody runs `owed books` by itself yet. `app` could do it after each run of `payments`.
- A plan that pays second.
- Federal rules for employers' own plans. The federal law on surprise bills leaves out ground ambulances.
