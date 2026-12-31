# Coverage

Asks payers three things: who covered a patient on the day of a trip, [what became of a claim](#what-became-of-a-claim), and [will they approve planned rides](#approval-of-planned-rides).

For coverage it writes the X12 270 question, reads the 271 answer, follows one payer's answer to the next payer, and says "nobody" only when every payer really answered.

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

`payer_name` and `member_id` are what the card says, and may be empty. "Self pay", "none", "unknown" and the like count as empty. More cards go in `other_cards`, a list of `payer_name` and `member_id`, with `last_name` and `first_name` when that card has another name than the patient's above. **Send every card.** Medicare does not say whether the patient has a Medicare supplement, so the second card is the only way to find one. `/v1/checks` always answers `200` with the whole result, finished or not.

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
| `insured` | Whose policy it is, when not the patient's: `last_name`, `first_name`, `member_id`, `birth_date`, `sex`, `patient_relationship_code`, `address` (`street`, `city`, `state`, `zip`). The same names as `subscriber` in `claims`. **For `app` (world/BUGS.md 40):** its `Cover` does not read this yet |
| `corrected` | Facts the payer spells differently from the chart |
| `asked` | Each payer: `result` (`covered`, `not_covered`, `not_found`, `unsettled`), `why`, `because` (why it was asked), `tries`, `traces` |
| `problems` | `problem_id`, `code`, `payer_id`, `why`, `try_again` |
| `death_date`, `hospice` | Said by a payer. A hospice patient's trip may be the hospice's to pay |
| `hospice_unknown` | `true` when a Medicare Advantage plan covers the patient, and Medicare could not be asked because its number is not known. The check is finished, since the plan pays in Medicare's place. But only Medicare tells of a hospice, and then some trips are Medicare's to pay after all |
| `insurance_not_asked` | `true` when nobody was found, no card was named, and the chart does not say that the patient pays alone. This program can only ask the payers it can guess, so an insurance nobody mentioned may exist. **Ask the patient or the hospital before the patient gets a bill.** An empty name and "unknown" count as not asked; "self pay", "none" and "uninsured" as asked |

When a payer finds the patient by member number, a birth date that differs like a typing mistake is taken as one: only the day, the month or the year is off, or day and month are swapped, by less than 14 years. Anything else is `different_person`, because a father and son can share a name. The other payers are asked with that too, including those that already said they do not know the patient.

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
| `insurance_not_asked` | Only with `ask_patient_first` in the setup: nobody has asked the patient yet. A ruling ("She says she has none") or a card settles it |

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

## Approval of planned rides

`POST /v1/authorizations` asks a payer to approve rides (278). Emergencies are refused: they are never asked about first.

```json
{"request_id": "A1", "agency_id": "BAY", "trip_id": "T9", "payer_id": "COM", "last_name": "Stockard", "first_name": "Nell", "birth_date": "1950-05-05", "sex": "F", "member_id": "MH5510",
 "code": "A0428", "from": "2027-01-04", "to": "2027-02-26", "rides": 48, "round_trip": true, "repetitive": true, "loaded_miles_tenths": 123, "diagnoses": ["N18.6", "Z99.2"],
 "reason": "Cannot sit up because of a sacral wound", "moved_by_stretcher": true, "bed_confined": true, "physically_restrained": false,
 "origin": {"letter": "R", "name": "Home", "street": "1 Example Street", "city": "Houston", "state": "TX", "zip": "77001"},
 "destination": {"letter": "J", "name": "Example Dialysis", "street": "2 Example Way", "city": "Houston", "state": "TX", "zip": "77002"},
 "certification": {"document_id": "D1", "signer_name": "A. Example", "signed_on": "2026-12-20", "certifies_necessity": true}}
```

Each way counts as one of `rides`. `reason` is the chart's own words. Leave out a yes/no fact nobody wrote down.

```json
{"request_id": "A1", "status": "approved", "why": "Meridian Health Plan approved it", "number": "AU7KQ2MX", "payer_file": "", "valid_from": "2027-01-04", "valid_to": "2027-02-26",
 "codes": ["A1"], "decided_by": "Meridian Health Plan", "asked_on": "2026-12-30", "trace": "LM5K64JXWWKTZ70W6V"}
```

| `status` | |
| --- | --- |
| `approved` | In full, with a number. Put `number` on the claim |
| `denied`, `not_needed` | The payer said so |
| `pending` | The payer is looking. `payer_file` is its own number. Its letter comes later |
| `needs_person` | Approved in part, changed, refused as written, or not clear |
| `unsure` | No usable answer came, and the payer may have the request |
| `never_arrived` | A person asked, and the payer has nothing. A new request may go |

- **Nothing goes out without a signed physician certification** that says an ambulance was needed. For repeating rides it must be signed no more than 60 days before the first one. The condition codes sent are only those the records hold.
- **Never two requests.** The request is saved before it is sent. The same `request_id` always gives the same answer. Another one for the same rides is refused, also for one half of a round trip. Two single rides on one day between other addresses are two rides. After `unsure` nothing is sent until a person has asked the payer.
- **An approval must cover all of it:** every ride, both ways, every day, the same level. Anything less goes to a person.

`POST /v1/authorizations/decisions` takes what a person read in a letter or heard on the phone. `decision` is `approved`, `denied` or `never_arrived`. Only an approval needs the number and dates:

```json
{"request_id": "A1", "decision": "approved", "number": "PA77", "valid_from": "2027-01-04", "valid_to": "2027-02-26", "person": "D. Biller", "date": "2026-12-30", "reason": "Letter of December 30"}
```

### Where does it stand?

`GET /v1/authorizations/waiting?agency_id=BAY` lists every request nobody has decided, the earliest rides first. Without `agency_id` it lists all agencies.

```json
{"waiting": [{"agency_id": "BAY", "trip_id": "T9", "payer_id": "COM", "from": "2027-01-04", "to": "2027-02-26", "can_ask": true, "result": {"request_id": "A1", "status": "pending", "...": "as above"}}]}
```

`can_ask` means the payer takes the 278 inquiry (005010X215). Then `POST /v1/authorizations/again` asks it. This opens nothing at the payer, so it is safe also after a lost answer.

```json
{"request_id": "A1"}
```

The answer is the result above, as it stands now, with three more fields: `looked_at` (when we asked), `looked_trace` (the name of the saved question and answer) and `looked` (what came of it, in words).

- **Only a case that is surely this request changes anything.** The payer's own file number settles it. Without one, it must be the only case for the same person, the same days of the rides and the same ride code (the plan may approve them for longer), and carry no number of another request of ours. Anything else leaves the status alone, and `looked` says why.
- **An approval is held to the same rules** as one that came at once: a number, every day and every ride.
- **"Nothing on file" does not free the rides for a new request.** The payer's system may be behind. A person calls and enters `never_arrived`.
- Within an hour of the last question the answer on file comes back, and nothing is sent.
- `409` when the request is decided already, `422` when the payer does not take this question.

Errors: `422` (cannot be sent as it is), `409` (does not fit what is on file), `503` (it never left; send the same again).

Once decided, the approval or denial shows in the coverage answer for that `trip_id`, as `authorization` with `number`, `decision`, `valid_from`, `valid_to` and `requested_by`, which is where `app` looks. It shows for that one trip only. For the later rides of a series, the caller puts the number on each trip.

## In: the setup file

`testdata/setup.json` is a whole one.

| Field | Meaning |
| --- | --- |
| `test` | Marks every question as a test |
| `sender_id` | Your number at the clearinghouse or payer |
| `sender_name` | Your company's name, for questions about claims |
| `ask_patient_first` | `true`: with no card and nobody found, `/eligibility` answers `422`, so a person asks before the patient gets a bill. Off when left out, and then only `insurance_not_asked` says it. **Best on** for any office that bills patients |
| `agencies` | `agency_id`, `name`, `npi` |
| `payers` | `payer_id`, `name`, `other_names`, `kind`, `office_ally_payer_id`, and the rows below |
| `eligibility_payer_id`, `receiver_id` | How the question names the payer, and where it goes |
| `ask` | `always`, `from_65`, or `when_named` (by a card or by another payer) |
| `searches` | Sets of facts the payer accepts, best first: `member_id`, `last_name`, `first_name`, `birth_date` |
| `send_sex` | Off for Medicare, which refuses the question otherwise |
| `past_days`, `future_days` | How far the payer answers |
| `service_types` | What to ask about. `30` is the whole plan, `45` hospice |
| `contract_numbers` | A Medicare Advantage plan's, such as `H1234` |
| `authorization_requests` | How the payer takes requests to approve rides: `auth_payer_id`, `receiver_id`, `date_code` (`AAH`, or `472` when the payer wants that). `inquiry` is `28` (search) or `51` (one numbered case) when it also says where a request stands; left out, a person calls. Without `authorization_requests`: use its form |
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
- **The 278 inquiry** follows the public guides of [UnitedHealthcare](https://www.uhcprovider.com/content/dam/provider/docs/public/resources/edi/EDI-278i-Companion-Guide-Non-HIPPA-005010X215.pdf) and [Cigna](https://www.cigna.com/static/www-cigna-com/docs/5010-278I-companion-guide.pdf). They differ: Cigna takes only a search (`28`), UnitedHealthcare also a question about one number (`51`), and it names the payer with `PR` where this program writes `X3`. X12's own book is not public and was not read. Try it with each payer's test system first.
- **The 278** is laid out like X12's published example for planned ambulance rides, with ICD-10 codes added. Medicare's public guide confirmed the meaning of the decisions. What each plan wants was not checked.
- Medicare's rules here (number required, no sex or middle name, dates, bill options) come from its [270/271 guide, version 14.0](https://www.cms.gov/files/document/hets2025-4-hets-270-271-companion-guide-v14-0.pdf), November 2025.

## Not done

- **Medicare before 65.** Someone with Medicare for a disability who shows only a private card looks finished without it. Medicare cannot be searched by name, and nothing in the plan's answer gives it away. The crew has to ask.
- **Papers with a 278.** The request says the certification is on file and does not send it. A payer that wants the paper answers `pending`, and a person sends it.
- **Nobody asks about pending requests by the clock yet.** `rounds` could: once a day, each one in `waiting` with `can_ask`.
- **Medicare's program for repeating rides** wants a 278 of its own kind with papers, sent through its own gateway. The sample setup leaves Medicare out.
- `group_plan` and `texas_regulated_plan` are left out. Payers do not say them in a 271.
- **Who may ask.** It answers this computer only. Alone, any program on it. Once `LM_ACCESS_KEYS` is set (people sign in through `access`) or `LM_COVERAGE_KEY` is, only a program that sends `LM_COVERAGE_KEY` (24 letters or more) as the password, such as `http://app:KEY@127.0.0.1:8970`. Everybody else gets `401` with `no_key`. `GET /healthz` stays open. There are no pages for people here.
