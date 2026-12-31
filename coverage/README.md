# Coverage

Asks payers two things: who covered a patient on the day of a trip, and [what became of a claim](#what-became-of-a-claim).

For coverage it writes the X12 270 question, reads the 271 answer, follows one payer's answer to the next payer, and says "nobody" only when every payer really answered.

TAKEN here, in this folder only: prior authorization (278), over the same payer connection. Claim status is done.

**Made-up data only.** It has never spoken to a real payer. Read [Not verified](#not-verified) first.

## Try it

Needs Go 1.26 or later. No other software.

    export COVERAGE_PRETEND_PASSWORD=demo
    go run ./cmd/coverage pretend &
    go run ./cmd/coverage check -setup testdata/setup.json -in testdata/question.json
    go run ./cmd/coverage serve -setup testdata/setup.json -data data
    go test ./...

With `coverage serve -addr ADDRESS` alone, and `DATA_DIR` and `LM_TEST=1` set, it serves with the pretend payers built in. That is how `ops` starts it. Outside test mode, `COVERAGE_SETUP` must name your setup file. `DATA_DIR` is the private folder.

Made-up Medicare numbers start with 0, which no real one does, and count as Medicare numbers only when `test` is on. The people the pretend payers know are in `pretend/people.go`.

## The one rule

An unfinished search never looks like "no insurance", because the next step after "no insurance" is a bill to the patient. `POST /eligibility` answers `200` only when the search is finished.

| Status | Meaning | `app` does |
| --- | --- | --- |
| `200` | Finished. An empty `covers` means nobody covered the patient | Goes on |
| `422` | A person is needed. `message` says why | Asks a person |
| `503` | A payer did not answer | Tries again |
| `400` | The question itself is wrong | Asks a person |

## Connect it to `app`

`POST /eligibility` takes the app's `CoverageQuestion` and gives its `Coverage`, so `parts.Outside` can call it as it is. Tried by hand with the app's own client; a test here checks that the field names still match. `parts.Outside` uses one address for coverage, the bank and letters, so put `gateway` in front: it passes `/eligibility` on to here.

Shared rules: IDs are text (`agency_id`, `trip_id`). Dates are `YYYY-MM-DD`. There is no money here. An unknown field is an error.

## In: `POST /eligibility` and `POST /v1/checks`

```json
{"agency_id": "BAY", "trip_id": "T1", "last_name": "Ravenel", "first_name": "Otis", "birth_date": "1939-11-20", "sex": "M",
 "service_date": "2026-12-20", "payer_name": "Medicare", "member_id": "0EG4TE5MK73"}
```

`payer_name` and `member_id` are what the card says, and may be empty. `/v1/checks` always answers `200` with the whole result, finished or not.

## Out

```json
{
  "checked_on": "2026-12-30", "complete": true,
  "covers": [{"office_ally_payer_id": "T0003", "member_id": "GA7781", "last_name": "RAVENEL", "first_name": "OTIS", "birth_date": "1939-11-20", "sex": "M",
    "medicare_basis": "age", "payer_id": "ADV", "kind": "medicare_advantage", "corrected": [], "notes": []}],
  "asked": [{"payer_id": "MCR", "result": "covered", "why": "in force on the trip date", "because": "the card names it", "tries": 1, "traces": ["LM5K64JXWWKTZ70W6V"]}],
  "problems": []
}
```

| Field | Meaning |
| --- | --- |
| `complete` | `true` when `problems` is empty |
| `covers` | Policies in force that day, spelled the payer's way. Not in billing order: `claims` decides that |
| `qmb` | The patient is a Qualified Medicare Beneficiary and cannot be billed Medicare's share |
| `qmb_only` | Medicaid pays only Medicare's share |
| `snf_part_a_stay` | `true` when a nursing home has billed Part A for that day. Left out otherwise, because the bill may not be in yet |
| `insured` | Whose policy it is (`last_name`, `first_name`, `member_id`), when not the patient's |
| `corrected` | Facts the payer spells differently from the chart |
| `asked` | Each payer: `result` (`covered`, `not_covered`, `not_found`, `unsettled`), `why`, `because` (why it was asked), `tries`, `traces` |
| `problems` | `problem_id`, `code`, `payer_id`, `why`, `try_again` |
| `death_date`, `hospice` | Said by a payer. A hospice patient's trip may be the hospice's to pay |

Errors from `/eligibility` are `{"code", "message", "result"}`, with the same `result` as above.

| Problem `code` | |
| --- | --- |
| `number_needed`, `facts_missing`, `details_wrong`, `card_not_found` | Something from the card or chart is missing or wrong |
| `unknown_payer`, `not_set_up` | The payer is not in the setup, or the setup does not work |
| `payers_disagree`, `unclear`, `different_person`, `number_missing` | The answers do not settle it |
| `injury_insurance` | Medicare lists an insurer that pays first for one injury. Was this trip for it? |
| `railroad_medicare` | Billed to its own contractor, not the usual one |
| `split_plan` | Medicare and a plan each pay part |
| `too_old`, `too_early` | The payer does not answer for that date |
| `refused`, `question_refused` | The payer refused to answer |
| `no_answer` | Nothing usable came back, twice |

## In: `POST /v1/rulings`

A person settles one problem, such as "he never had Medicare". It counts for that patient and that trip date only, and only for a problem an earlier check showed.

```json
{"agency_id": "BAY", "problem_id": "prb-0123456789abcdef", "person": "D. Biller", "date": "2026-12-30", "reason": "Family says he never signed up for Medicare"}
```

Answer: `{"saved": true}`, or `422` with the reason. `GET /healthz` answers `{"ok": true, "test": true}`.

## What became of a claim

`POST /v1/claim-status` asks the payer (276/277), so nobody has to phone about a silent one. It never sends a claim again. When a payer "does not have it", a second copy could be a duplicate, so a person decides.

```json
{"agency_id": "BAY", "trip_id": "T1", "claim_id": "LM00001", "payer_id": "COM", "payer_claim_number": "", "last_name": "Stockard", "first_name": "Nell", "birth_date": "1950-05-05", "sex": "F", "member_id": "MH5510",
 "service_date": "2026-10-20", "service_end": "", "charge_cents": 129960, "sent_on": "2026-11-20", "accepted_on": "2026-11-21", "file_by": "2027-04-18"}
```

`claim_id` is the number exactly as the payer got it. `accepted_on` is the day its front door took the claim (277CA). `payer_claim_number`, `service_end`, `accepted_on` and `file_by` may be empty. `charge_cents` is whole cents.

```json
{"asked_on": "2026-12-30", "status": "paid", "why": "Meridian Health Plan says it paid $644.60 on 2026-12-12", "next": "find_payment", "look_again_on": "", "slow": false,
 "payer_claim_number": "ICN1", "paid_cents": 64460, "decided_on": "2026-12-10", "paid_on": "2026-12-12", "check_number": "EFT77", "codes": ["F1:65"], "copies": 1, "notes": [], "traces": ["LM5K64JXWWKTZ70W6V"]}
```

| `next` | Do this |
| --- | --- |
| `wait` | Ask again on `look_again_on` |
| `find_payment` | Look for `check_number` in the payment files and at the bank |
| `get_remittance` | Decided without money. The payment file holds the reasons |
| `person` | Somebody has to act. `why` says on what, and `act_by` is the last day to file when that matters |

| `status` | |
| --- | --- |
| `too_early` | Sent less than `wait_days` ago, so it was not asked |
| `received`, `pending` | The payer has it. `slow` is `true`, and a person is asked, after `slow_days` |
| `paid`, `denied`, `finished` | Decided. `paid` with `wait` means the money is not out yet |
| `needs_records`, `needs_patient` | The payer waits for papers, or for the patient |
| `returned` | Sent back undecided. It does not count as filed |
| `forwarded` | Passed on to another payer |
| `not_found` | The payer says it does not have it |
| `no_answer` | Nothing usable came back. Ask again tomorrow |
| `cannot_ask`, `unclear` | Call them |

- **"Not found" is checked twice.** A payer may say it and then show the claim it found another way. That counts only when it shows our number, or no number and the same date and amount.
- **Copies.** When a payer holds several copies, a paid one wins over a denied one. Two paid ones go to a person.
- **Two statuses at once** give the one that needs something from us. Decided and undecided together go to a person.
- `paid_cents` is `null` when the payer did not say. The money is real only when the bank has it, so nothing here posts a payment.

## In: the setup file

`testdata/setup.json` is a whole one.

| Field | Meaning |
| --- | --- |
| `test` | Marks every question as a test |
| `sender_id` | Your number at the clearinghouse or payer |
| `sender_name` | Your company's name, for questions about claims |
| `agencies` | `agency_id`, `name`, `npi` |
| `payers` | `payer_id`, `name`, `other_names`, `kind`, `office_ally_payer_id`, and the rows below |
| `eligibility_payer_id`, `receiver_id` | How the question names the payer, and where it goes |
| `ask` | `always`, `from_65`, or `when_named` (by a card or by another payer) |
| `searches` | Sets of facts the payer accepts, best first: `member_id`, `last_name`, `first_name`, `birth_date` |
| `send_sex` | Off for Medicare, which refuses the question otherwise |
| `past_days`, `future_days` | How far the payer answers |
| `service_types` | What to ask about. `30` is the whole plan, `45` hospice |
| `contract_numbers` | A Medicare Advantage plan's, such as `H1234` |
| `claim_status` | How the payer takes questions about claims. Left out: it cannot be asked |
| `status_payer_id`, `receiver_id` | How that question names the payer, and where it goes |
| `wait_days`, `again_days`, `slow_days`, `past_days` | When to ask first, when to ask again, when a claim has waited too long (0 for never), how far back the payer answers |
| `separators` | `element`, `component`, `segment`, `repeat`, when a payer wants its own |
| `connector` | `url`, `username`, `password_env` (the *name* of the variable), `timeout_seconds`, `allow_live`. Without `allow_live` only this computer can be reached |

## How it decides

- **Whom to ask:** the payer on the card, Medicare from 65 or when the number looks like Medicare's, Medicaid for everyone, and any payer another answer names.
- **Medicare Advantage** takes Medicare's place, unless Medicare says it still pays the claims itself (bill options A and 1).
- **Medicare** counts only with Part B, which is what pays for ambulance trips. Part B for transplant drugs alone does not count.
- **Medicaid run by a managed care plan** is billed to the plan, when the plan is in the setup.
- **A mistyped number** is not "no coverage". It looks again by name when the payer allows, and otherwise asks a person.
- **A different first name** is never waved through, even with the right number and birth date. It could be a twin.
- **Active and inactive on one day** goes to a person. Medicare sends both when someone was in custody.
- **Damaged answers** are refused whole. A missing line could be the one that says the patient is covered.

`-data` keeps every question, answer and ruling. It holds patient details: put it on an encrypted disk that few people can open.

## Not verified

- **No real payer or clearinghouse.** The message form follows the CAQH CORE rule, from general knowledge of it. Office Ally's own requirements were not read.
- **X12's guide for the 270 and 271 is sold and was not read.** The reader follows Medicare's published guide and sample answer. The open-source checker used for `claims` has no map for these files.
- **Texas Medicaid's guide was not read here.** Its separators, dates and managed care plans follow notes left by the chat that built `gateway`, which read it. How it shows QMB, and that ambulance claims go to the plan, must be checked with TMHP.
- **The 276 and 277** follow Medicare's and CGS's public guides, X12's public code list and its answers to questions. X12's own guide was not read. Some payers want other facts first.
- Medicare's rules here (number required, no sex or middle name, dates, bill options) come from its [270/271 guide, version 14.0](https://www.cms.gov/files/document/hets2025-4-hets-270-271-companion-guide-v14-0.pdf), November 2025.

## Not done

- **Prior authorizations** are not in a 271. They need a 278, so the app's `authorization` stays empty.
- `group_plan` and `texas_regulated_plan` are left out. Payers do not say them in a 271.
- There is no sign-in. It answers programs on this computer only, until the `access` part sits in front.
