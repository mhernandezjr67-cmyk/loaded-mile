# Rulebook

Ambulance billing rules and rates for Medicare and Texas Medicaid (fee-for-service), in Go. Other parts of Loaded Mile ask it questions. It answers with the rules in force on the trip date and names the official source for each one.

It never guesses. If no confirmed rule covers the date, it refuses. If the record is missing a fact, it says which one. **Act without a person only when `automatic` is `true`.**

**Made-up patient data only.** Nothing here needs a patient's name. Send only the facts listed below.

## Use it

From Go:

```go
store, err := rulebook.Open("state", nil) // folder for contracts, drafts and approvals
book, err := store.Book()
answer := book.Ask(rulebook.Request{Question: "claim", Payer: rulebook.Medicare, TripDate: "2026-03-10", Trip: facts})
out, err := store.Call("ask", jsonBytes) // the same thing with JSON in and out
```

From anything else, with JSON on standard input and output:

    go build ./cmd/rulebook
    ./rulebook -data state ask < question.json

If something goes wrong, the output is `{"error": "..."}` and the exit code is 1. An unknown field name is an error, so a typing mistake cannot be ignored.

The `state` folder holds agency contracts and approvals. Keep it private and backed up. Git ignores it.

## Shared formats

- `agency_id`, `trip_id` and `claim_id` are text.
- Money is whole cents, as a number: `54877` is $548.77.
- Prices round half a cent up. Each claim line's fee is rounded to the cent first, and percentage cuts, such as the 23 percent for dialysis, are taken from that whole-cent fee and rounded again. This follows the regulation's "the fee schedule amount … is reduced" and agrees with `payments`.
- Dates are `YYYY-MM-DD`.
- Miles are text or a number with up to three decimals: `"12.34"`. They come back as text.
- Percentages in contracts are hundredths of a percent: `12500` is 125 percent.
- Yes/no facts have three states: `true`, `false`, or left out, which means nobody recorded it.

## Ask a question: `ask`

```json ask
{
  "question": "claim",
  "payer": "medicare",
  "agency_id": "agency-1",
  "trip_id": "trip-1",
  "claim_id": "claim-1",
  "trip_date": "2026-03-10",
  "trip": {
    "vehicle": "ground",
    "emergency_response": true,
    "als_assessment": true,
    "als_intervention": true,
    "iv_medication_doses": 1,
    "als2_procedures": [],
    "specialty_care": false,
    "origin": "S",
    "destination": "H",
    "nearest_appropriate": true,
    "hospital_inpatient": false,
    "loaded_miles": "12.34",
    "patients_on_board": 1,
    "institution_based": false,
    "cms_data_penalty": false,
    "pickup_zip": "77002",
    "signature": {"signer": "patient"},
    "charges_cents": {"A0427": 120000, "A0425": 30000}
  }
}
```

Output, with the lists of rules and parts shortened:

```json
{
  "question": "claim",
  "payer": "medicare",
  "agency_id": "agency-1",
  "trip_id": "trip-1",
  "claim_id": "claim-1",
  "trip_date": "2026-03-10",
  "book_version": "8905781a9808",
  "status": "answered",
  "automatic": true,
  "result": {"hcpcs": "A0427", "miles": "12.4", "modifiers": ["SH"], "file_by": "2027-03-10", "allowed_cents": 66446},
  "why": [],
  "missing": [],
  "rules": [
    {
      "version": "medicare.rates.add_ons@2026-01-31",
      "title": "Temporary add-on payments",
      "status": "verified",
      "start_date": "2026-01-31",
      "end_date": "2027-12-31",
      "end_basis": "official",
      "source": "Public Law 119-75, section 6203",
      "url": "https://www.govinfo.gov/content/pkg/PLAW-119publ75/html/PLAW-119publ75.htm"
    }
  ],
  "parts": {"level": {}, "mileage": {}, "price": {}}
}
```

| `status` | Meaning |
|---|---|
| `answered` | Every rule used is confirmed and every fact was there. `automatic` is `true`. |
| `needs_person` | A fact is missing (see `missing`), or someone must judge (see `why`). |
| `refused` | No confirmed rule, rate or contract covers this. |

`book_version` changes whenever a rule or rate changes. Store it with the claim to show which rulebook was used. `contract` appears when an agency's own contract was used.

`ask_many` takes `{"requests": [...]}` and returns `{"answers": [...]}` in the same order.

### Questions and results

| `question` | Result fields |
|---|---|
| `claim` | Runs all the others except `appeal_deadline` and `rule`. `hcpcs`, `miles`, `modifiers`, `file_by`, `allowed_cents`, and each full answer in `parts`. |
| `level` | `billable`, `hcpcs` |
| `mileage` | `hcpcs`, `units`, `covered_miles`, `miles_not_covered` |
| `modifiers` | `modifiers`, in order |
| `destination` | `covered` |
| `pcs` | `required`, `met`, `may_file_without_it_from` |
| `signature` | `met`, `patient_signature_required` (Texas) |
| `prior_auth` | `needed` (`yes`, `no` or `voluntary`), `met`, `decision_due` |
| `filing_deadline` | `due`, `counted_from`, `in_time` (when `submit_date` is given), `may_be_later` |
| `appeal_deadline` | `due`, `counted_from`, `in_time`, `minimum_cents`, `enough_in_dispute` |
| `price` | `lines`, `fee_schedule_cents`, `allowed_cents`, `area`, `locality` |
| `rule` | `title`, `statement` and `params` of the rule named in `rule_id` on the trip date |

`allowed_cents` is before the patient's deductible and coinsurance, and before any across-the-board federal cut (sequestration).

`payer` is `medicare`, `texas_medicaid`, or an agency's own `payer_id` from its contracts. Texas Medicaid managed care plans and Medicare Advantage plans set their own terms, so enter them as contracts.

### Trip facts

Send what the record has. The answer lists anything else it needs.

| Field | Meaning |
|---|---|
| `vehicle` | `ground`, `fixed_wing` or `rotary_wing` |
| `hcpcs` | The code already on the claim. `claim` compares it with the record. |
| `emergency_response` | Medicare: an immediate response to a 911 or similar call |
| `emergency_condition` | Texas: the client had an emergency medical condition |
| `als_assessment`, `als_intervention` | Medicare counts an assessment only on an emergency call |
| `iv_medication_doses` | Separate standard IV doses. Plain fluids and split doses do not count. |
| `als2_procedures` | Any of `manual_defibrillation_cardioversion`, `endotracheal_intubation`, `central_venous_line`, `cardiac_pacing`, `chest_decompression`, `surgical_airway`, `intraosseous_line`, `prehospital_blood_transfusion`. Send `[]` for none. |
| `specialty_care` | Care beyond a paramedic's scope |
| `patient_died` | `before_dispatch`, `after_dispatch_before_loading` or `after_loading` |
| `origin`, `destination` | One letter: `D` diagnostic site, `E` custodial facility, `G` hospital dialysis, `H` hospital, `I` transfer point, `J` dialysis center, `N` nursing facility, `P` doctor's office, `R` home, `S` scene, `X` stop at a doctor's office. Texas destinations also: `C` mental health center, `F` health center, `O` doctor's office, `U` urgent care, `W` treated at the scene. |
| `nearest_appropriate`, `miles_to_nearest` | Whether it went to the nearest suitable facility, and how far that was if not |
| `loaded_miles` | Miles with the patient on board |
| `home_is_patients` | The `R` or `E` address is where the patient lives |
| `esrd`, `service_not_available_at_snf`, `snf_part_a_stay`, `hospital_inpatient` | Used to decide who pays and whether the trip is covered |
| `patients_on_board`, `all_patients_texas_medicaid` | Count, and whether all of them have Texas Medicaid |
| `pickup_zip` | Five digits. The last four of a ZIP+4 are ignored. |
| `charges_cents` | The charge for each whole claim line, by code |
| `supplies` | Texas: units by code, for example `{"A0422": 1}` |
| `cms_data_penalty` | CMS told the agency it is paid 10 percent less this year for not reporting cost data |
| `institution_based`, `under_arrangement` | Hospital or other institution runs the ambulance |
| `repetitive`, `round_trip_number` | Three round trips in 10 days, or one a week for three weeks |
| `facility_resident`, `under_physician_care` | For the physician certification statement |
| `pcs` | `signer_role`, `signed_date` |
| `pcs_attempts_documented` | Proof of the attempts is on file |
| `signature` | `signer` (`patient`, `legal_guardian`, `benefit_payee`, `care_arranger`, `other_care_agency`, `ambulance_crew`, `patient_refused`, `none`), `patient_cannot_sign`, `crew_statement`, `nobody_else_could_sign`, `trip_details_kept`, `facility_proof`, `provider_signed` |
| `authorization` | `number`, `decision` (`approved` for Texas and contracts; `affirmed` or `not_affirmed` for Medicare), `kind` (`one_time`, `recurring`, `exception`), `requested_date`, `signer_role`, `signed_date`, `valid_from`, `valid_to` |
| `qmb_only`, `out_of_state_trip`, `out_of_state_provider`, `provider_near_texas_border`, `paper_claim` | Texas |
| `submit_date` | The day the claim or appeal goes out |
| `appeal_level` | Medicare: `redetermination`, `reconsideration`, `alj_hearing`, `council`, `court`. Texas: `appeal`, `second_appeal`. |
| `notice_date`, `received_date`, `amount_in_dispute_cents` | For appeals |
| `medicare_decision_date`, `other_payer_decision_date`, `eligibility_added_date` | Texas: these start a different filing clock |

Signer roles: `attending_physician` (Medicare), `physician` (Texas), `physician_assistant`, `nurse_practitioner`, `clinical_nurse_specialist`, `registered_nurse`, `licensed_practical_nurse`, `social_worker`, `case_manager`, `discharge_planner`.

Facility proof: `facility_statement`, `signed_trip_report`, `registration_sheet`, `medical_record`, `facility_log`, `other_facility_record`.

## Look up rules: `rules`, `sources`, `check`

```json rules
{"payer": "texas_medicaid", "topic": "deadline", "on": "2026-10-05"}
```

Every filter is optional. The output is `{"book_version": "...", "rules": [...]}`. One rule:

```json
{
  "rule_id": "texas_medicaid.deadline.filing",
  "payer": "texas_medicaid",
  "topic": "deadline",
  "title": "Filing deadline",
  "statement": "TMHP must have the claim within 95 days of the trip...",
  "start_date": "2024-01-01",
  "start_basis": "checked_from",
  "end_date": "2027-03-31",
  "end_basis": "review_by",
  "date_basis": "trip_date",
  "status": "verified",
  "checked_on": "2026-12-30",
  "sources": [{"source_id": "tmppm-claims", "section": "6.1.4", "quote": "received by TMHP within 95 days of each DOS", "extract": "..."}],
  "params": {"days": 95, "federal_days": 365}
}
```

- `start_basis`: `official` if the source sets the date. `checked_from` if the rule is older than 2024-01-01, where this rulebook begins.
- `end_basis`: `official` if the source sets the date. `review_by` if the source sets no end. After a `review_by` date the rule is not used until a person confirms it again.
- `date_basis`: what picks the version. It is `trip_date` except where the source itself uses another date: appeal minimums go by the filing date, holidays by the deadline, and Medicare's review time by the request date.
- An unverified rule also has `why_unverified`. An approved change also has `approved_by`, `approved_at` and `draft_id`.
- A rule version is written `rule_id@start_date`.

`sources` takes `{}` and returns `{"sources": [{"source_id", "title", "publisher", "kind", "url", ...}]}`.

`check` takes `{}`, runs every worked example, and returns `{"ok", "book_version", "rules", "verified", "unverified", "tests", "problems", "review_soon"}`.

## Changes in the law: `watch`, `affected`, `approve`

Nothing changes until a person approves it.

1. **Watch.** `watch` takes `{}` or `{"sources": ["tmppm-ambulance"]}`. It reads the official pages and returns `{"results": [{"source_id", "status", "address", "detail", "draft_id"}]}`. `status` is `unchanged`, `changed` or `problem`. A change becomes a draft. Run it daily; it takes about a minute. This module does not schedule itself.
2. **Read the draft.** `drafts` takes `{"status": "pending"}` and returns `{"drafts": [...]}`. `draft` takes `{"draft_id"}`. A draft shows `new_text`, `removed_text`, `proposals` (each with `replaces`, the new `rule`, its `changes` and what it still `needs`), and `rules_to_read_again`: rules that cite the source and may be touched by the new text.
3. **Finish it.** The watcher reads a new number only where the rule has a pattern for it, and new CMS rate files, ZIP Code files, Texas fees and Texas holiday lists. Everything else is left in `needs`. `edit_draft` takes `{"draft_id", "person", "rules": [full rules], "tests": [worked examples]}`.
4. **See the claims.** `affected` takes `{"draft_id", "claims": [requests as in ask]}`. It is required before approval, and again after any edit.
5. **Decide.** `approve` and `reject` take `{"draft_id", "person", "note"}`. Rejecting needs a note.

Approval is refused if the claims were not checked, if anything is still in `needs`, if a changed rule has no worked example that passes, if it would break an unrelated example, or if the name is not a person's. **This module cannot tell who is really calling. The program around it must sign people in and pass the real name.**

`affected` returns:

```json
{
  "draft_id": "draft-1a2b3c4d5e6f",
  "checked_at": "2026-12-30T20:00:00Z",
  "book_version": "8905781a9808",
  "claims_checked": 250,
  "use_a_changed_rule_with_the_same_result": 12,
  "affected": [
    {
      "agency_id": "agency-1", "trip_id": "trip-1", "claim_id": "claim-1", "payer": "medicare", "trip_date": "2026-03-10",
      "changed_rules": ["medicare.rates.fee_schedule"],
      "before": {"status": "answered", "result": {"allowed_cents": 66446}, "why": []},
      "after": {"status": "answered", "result": {"allowed_cents": 67786}, "why": []},
      "different_parts": ["price"],
      "difference_cents": 1340
    }
  ],
  "rely_on_rules_to_read_again": []
}
```

A worked example, used in `tests`:

```json
{"name": "New appeal time", "rules": ["medicare.deadline.redetermination@2027-01-01"], "ask": {"question": "appeal_deadline", "payer": "medicare", "trip_date": "2027-03-01", "trip": {"appeal_level": "redetermination", "notice_date": "2027-05-01"}}, "expect": {"due": "2027-11-02"}}
```

`propose` starts a draft by hand: `{"person", "reason", "rules", "tables", "tests"}`. It then goes through the same steps.

When a rule's `review_by` date is 45 days away, `watch` drafts a review for a person to confirm. Every decision is written to `state/log.jsonl`.

## An agency's own payers: `contract_add` and the rest

```json contract_add
{
  "agency_id": "agency-1",
  "payer_id": "blue-plan",
  "payer_name": "Made-up Blue Plan",
  "start_date": "2026-01-01",
  "end_date": "2026-12-31",
  "document": "Signed agreement, page 4",
  "entered_by": "Dana Test",
  "follows_rules_of": "medicare",
  "filing_days": 180,
  "appeal_days": 60,
  "prior_auth_codes": ["A0426", "A0428"],
  "rates": {
    "method": "fees",
    "fees_cents": {"A0427": 90000, "A0425": 1500},
    "never_above_charge": true
  }
}
```

It returns the same entry with a `contract_id` and `"status": "unverified"`. It answers nothing until someone compares it with the signed document and runs `contract_confirm`.

- `rates.method`: `fees`, `percent_of_medicare`, `percent_of_texas_medicaid` or `percent_of_charge`. The percent methods use `hundredths_percent`.
- `follows_rules_of`: whose rules settle levels, miles, modifiers and signatures. Leave it out and those questions are refused.
- `prior_auth_codes`: `[]` means none. Leaving it out means nobody has said.

| Action | Input | Output |
|---|---|---|
| `contract_confirm` | `contract_id`, `agency_id`, `person` | the contract |
| `contract_end` | the same, and `end_date` | the contract |
| `contract_remove` | `contract_id`, `agency_id`, `person`. Unconfirmed entries only. | `{"removed": "contract-..."}` |
| `contracts` | `agency_id` | `{"contracts": [...]}` |

An agency is only ever answered from its own contracts. Two contracts with one payer cannot overlap.

## What is not confirmed

These are recorded as unverified, and anything that needs them is refused:

- **Texas Medicaid, parts of a mile.** The handbook says to report the actual miles but not how to write or round part of one. Whole miles work.
- **Texas Medicaid transport fees before 2026-02-10.** HHSC called these fees current on that day. No official page was found that shows when they began.
- **Paramedic intercept (A0432).** It is not clear that any Texas volunteer service meets the federal test.

These are not in the rulebook at all. It refuses or asks for a person:

- trips before 2024-01-01
- Medicare pickups outside Texas ZIP Codes
- nursing facility consolidated billing during a Part A stay
- Texas emergency diagnosis codes
- medical necessity, which is always a person's call
- deductibles, coinsurance and sequestration

## Test and rebuild

    go test ./...
    RULEBOOK_LIVE=1 go test -run TestLive -v .   # reads the real official sites
    go run ./cmd/build-data                      # rebuilds data/ from the official sites

`data/rules_*.json` holds the rules, `data/tests_*.json` the worked examples, `data/tables` the CMS rates and ZIP Codes for Texas, and `data/seen.json` fingerprints of each source as last read. `build-data` stops if any rule's words are no longer in its source.

The one outside package is `github.com/ledongthuc/pdf` (BSD license), which reads the PDF manuals.
