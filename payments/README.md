# Payments

Reads 835 payment files, posts them to ambulance claims, balances each one to the bank deposit to the penny, and works out what happens next for every dollar. **Made-up data only.**

It sends nothing. It prepares documents and proposals. A named person approves every appeal, refund and write-off.

## Run it

    go run ./payments/cmd/payments run -in input.json -out output.json -files folder-of-835s -state state.json
    go run ./payments/cmd/payments sample -out payments/testdata    # remake the sample data
    go test ./payments/...

From Go: `payments.Decode(reader)`, then `payments.Run(input)`. The same input always gives the same output. It reads no clock and no network.

**Between runs**, pass the last output's `state` back in (or use `-state`). Send only new `payment_files` and `decisions`. Send every claim, trip, deposit and patient payment each time. To retry held lines after fixing a claim, send the same payment file again: only what did not post before will post.

## Shared rules

- IDs are text: `agency_id`, `trip_id`, `claim_id`. The 835 claim number (CLP01) is our `claim_id`, or one of the numbers in the coverage's `claim_numbers`.
- Money is whole cents, in fields ending `_cents`. Miles and units are tenths, in fields ending `_tenths`: 12.3 miles is 123. Percentages are basis points, ending `_bps`: 20% is 2000.
- Dates are `YYYY-MM-DD`.
- An unknown input field is an error, so a misspelled protection cannot get a patient billed. Lists in the output are `[]` when empty, never `null`.

## Input

| Field | What it is |
|---|---|
| `as_of` | The run date. Deadlines and ages count from it |
| `policy` | Optional. `underpayment_tolerance_cents` for each line (1), `deposit_wait_days` (5), and `dispute_wait_days` (60): how long the next payer's claim waits while a short payment is disputed. When you give a policy, a field you leave out is 0 |
| `agencies`, `payers`, `patients`, `trips`, `claims`, `deposits`, `patient_payments`, `payment_files`, `approvers`, `decisions` | Lists, below |
| `state` | The last output's `state`. Leave out on the first run |

**agencies**: `agency_id`, `name`, `payee_ids` (NPI and other numbers payers use), `charges_cents` (price by code, used to reprice a corrected level).

**payers**: `payer_id`, `name`, `kind` (`medicare`, `medicare_advantage`, `medicaid`, `commercial`, `auto`, `supplement`, `workers_comp`), `remit_ids` (numbers in the 835 that name this payer), `pay_days` (usual days to pay), `appeal_days`, `filing_days`, `correction_days`, `takeback_dispute_days`, `accepts_replacement` (takes frequency code 7), `contracts`.

**Shared rides.** With `patients_on_board` of 2 or more, a fee schedule price is lowered for each patient and the miles are divided. Medicare pays 75 percent of the base for two and 60 percent for more (42 CFR 414.610(c)(6)), Texas Medicaid 80 percent. A contract may say otherwise in `shared_ride`: `two_base_bps`, `more_base_bps`. For other payers without it, or when a line has the modifier `GM` and nobody says how many were on board, nothing is called an underpayment.

**contracts**: `contract_id`, `agency_id` (empty for all), `from`, `to`, `method`, `rates_cents` (by code; A0425 is per mile), `percent_bps`, `coinsurance_bps`, `sequestration_bps`, `dialysis_cut_bps`. Methods: `fee_schedule`, `percent_of_charge`, `patient_share` (a supplement that pays the first payer's coinsurance and copay). Two more fields are optional:

- `areas`: prices that depend on the pickup ZIP code. Each has `zips` (five digits), `rates_cents` (codes it does not list keep the contract's price), and `first_miles_tenths` with `first_mile_cents` for the higher price of the first miles. Medicare pays more for the first 17 miles from a rural ZIP code, so 170 there.
- `authorization_for_non_emergency`: `true` when the plan wants an authorization before a planned trip, `false` when it does not. Leave it out when nobody has checked.

**patients**: `patient_id`, `last_name`, `first_name`, `birth_date`, `guarantor_name`, `deceased`, `coverage_checked_on` (last look for Medicaid, QMB and other coverage), `protections` (`kind`, `from`, `to`; kinds `qmb`, `medicaid`, `workers_comp`, `bankruptcy`, `hardship`, `accident_claim`, `in_custody`, `membership`). Keep a protection on file after it ends: a closed bankruptcy still stops bills for older trips.

**trips**: `trip_id`, `agency_id`, `patient_id`, `service_date`, `round_trip_id` (the same on both legs), `origin_type` and `destination_type` (one modifier letter each), `pickup_zip`, `loaded_miles_tenths`, `emergency`, `patients_on_board` (2 or more when patients shared the ride), `documents`.

**documents**: `document_id`, `kind`, `date`, `payer_id`, `member_id`, `reference`, `from`, `to`, `level_code` (the level a run report supports), `primary` (eligibility: this payer was first), `no_coverage_found`, `signed`, `supports` and `contradicts` (denial causes), `facts` (the record's own words; appeals quote only these). Kinds: `run_report`, `dispatch_record`, `physician_certification`, `signature`, `prior_authorization`, `authorization_not_needed` (what shows that this payer wanted none for this trip, such as a call reference or the plan's own page), `filing_acceptance`, `eligibility`, `abn`.

**claims**: `claim_id`, `agency_id`, `patient_id`, `coverages` (in billing order: `payer_id`, `member_id`, `authorization`, `submitted_on`, `claim_numbers`, `allowed_cents`; empty means self-pay), `pickup_zip`, `lines` (`line_id`, `trip_id`, `code`, `modifiers`, `units_tenths`, `unit_charge_cents`, `charge_cents`), `frequency_code`, `original_payer_claim_number`. List in `claim_numbers` every number this payer was given for the claim that is not the `claim_id`. A second payer's claim usually has one of its own. `allowed_cents` is optional: the exact price of each line, by `line_id`, when a rulebook has priced the claim. It is used instead of the rates of a `fee_schedule` contract.

**deposits**: `deposit_id`, `agency_id`, `date`, `amount_cents`, `trace`, `payer_id`. When one deposit holds several payments, such as a stack of checks, leave `trace` out and list them all in `traces`. A bank that puts a deposit right, or takes one back, does it with a line of its own: give it its own `deposit_id` and the same `trace`, below zero when money left. The lines are added up when only one payer used that number. When `traces` names a check whose payment file never came, the difference is explained with that number, and the check is listed in `missing_payments` as `deposit_without_file`, so somebody can ask the payer for the file.

**patient_payments**: `patient_payment_id`, `claim_id`, `date`, `amount_cents`.

**payment_files**: `file_name`, `content` (the raw 835).

**approvers**: the people who may decide. `person`, `may` (any of `appeal`, `refund`, `write_off`). A decision by anyone else is refused.

**placements**: a person's word on whose money an answer is, when the payer lost our claim number. `agency_id`, `payer_id`, `trace`, and the held item's `claim_ref` and `payer_claim_number`; then `claim_id` (ours), `person` (one of the `approvers`), `date`, `note`. Send it together with the same payment file. The lines must still fit the claim, so a wrong pick stays held. Once posted, the payer's number is remembered and the placement is not needed again.

**decisions**: `approval_id`, `decision` (`approve` or `reject`), `person` (exactly as in `approvers`), `date`, `amount_cents` (must repeat the amount shown), `note`.

```json
{
  "as_of": "2026-12-30",
  "agencies": [{"agency_id": "BAY", "name": "Bayline EMS (sample)", "payee_ids": ["1999999901"]}],
  "payers": [{"payer_id": "COM", "name": "Meridian Health Plan", "kind": "commercial", "remit_ids": ["1900000004"],
    "pay_days": 45, "appeal_days": 180, "filing_days": 180, "correction_days": 180, "takeback_dispute_days": 30, "accepts_replacement": true,
    "contracts": [{"contract_id": "K-COM-2026", "from": "2026-01-01", "method": "percent_of_charge", "percent_bps": 6200, "coinsurance_bps": 2000}]}],
  "patients": [{"patient_id": "P0001", "last_name": "ALDERMAN", "first_name": "ADA", "birth_date": "1970-01-01", "coverage_checked_on": "2026-12-30"}],
  "trips": [{"trip_id": "T00001", "agency_id": "BAY", "patient_id": "P0001", "service_date": "2026-10-20", "origin_type": "R", "destination_type": "H",
    "pickup_zip": "77034", "loaded_miles_tenths": 68, "emergency": true, "documents": []}],
  "claims": [{"claim_id": "LM00001", "agency_id": "BAY", "patient_id": "P0001", "pickup_zip": "77034",
    "coverages": [{"payer_id": "COM", "member_id": "COM001001A", "submitted_on": "2026-10-22"}],
    "lines": [{"line_id": "1", "trip_id": "T00001", "code": "A0427", "modifiers": ["RH"], "units_tenths": 10, "unit_charge_cents": 165000, "charge_cents": 165000}]}],
  "deposits": [{"deposit_id": "DEP0001", "agency_id": "BAY", "date": "2026-11-21", "amount_cents": 81840, "trace": "TR000001"}],
  "patient_payments": [], "payment_files": [{"file_name": "a.835", "content": "ISA*00*..."}],
  "approvers": [{"person": "D. Biller", "may": ["appeal", "refund", "write_off"]}], "decisions": []
}
```

## Output

**files**: one result for each file sent. `file_name`, `status`, `payment_ids`, `new_postings`, `already_posted`, `held`, `problems`. Status: `posted`, `partly_posted` (some lines held, or the file is damaged), `held`, `nothing_new`, `rejected`.

**payments**: every payment so far. `payment_id`, `file_name`, `agency_id`, `payer_id`, `trace`, `date`, `payment_cents`, `claim_paid_cents`, `posted_cents`, `held_cents`, `provider_adjustment_cents`, `file_off_by_cents`, `provider_adjustments` (`code`, `reference`, `amount_cents` as sent, `meaning`, `claim_id`), `held` (`code`, `claim_ref` as the payer wrote it, `line`, `amount_cents`, `why`, `claim_id`, and what the file says about it: `payer_claim_number`, `patient_name`, `service_date`), `problems`, `answers`, `deposit_id`, `more_deposit_ids` (further bank lines with the same trace), `deposit_cents`, `bank_off_by_cents`, `matched_by` (`trace` or `amount_and_date`), `status` (`balanced`, `balanced_with_held_money`, `out_of_balance`, `waiting_for_deposit`, `no_money_expected`). This always holds:

    deposit_cents = posted_cents + held_cents - provider_adjustment_cents + file_off_by_cents + bank_off_by_cents

**claims**: `claim_id`, `agency_id`, `charge_cents`, `payer_paid_cents`, `contractual_cents`, `patient_paid_cents`, `written_off_cents`, `open_payer_cents`, `open_denied_cents`, `open_patient_cents`, `payer_credit_cents`, `patient_credit_cents`, `withheld_cents` (what payers kept back from other payments because of this claim, when they sent no reversal; it is outside the sum below, apart from extra money it returned), `next` (`wait_for_payer`, `work_denial`, `bill_next_payer`, `bill_patient`, `wait_for_deposit`, `refund_review`, `person_review`, `done`). This always holds:

    charge + payer_credit + patient_credit =
      payer_paid + contractual + patient_paid + written_off + open_payer + open_denied + open_patient

**trips**: the same money for each trip, with round trips split. `trip_id`, `agency_id`, `round_trip_id`, `claim_ids`, `charge_cents`, `payer_paid_cents`, `contractual_cents`, `patient_share_cents`, `denied_cents`, `no_answer_cents`.

**denials**: `denial_id`, `agency_id`, `claim_id`, `trip_ids`, `line_ids`, `payer_id`, `cause`, `codes`, `remarks`, `payer_to_bill_first` (the insurance this payer names as the one that comes before it, `NM1*PR` under the claim; `why` says so too), `amount_cents`, `date`, `action`, `why`, `respond_by`. Actions: `correct_claim`, `appeal`, `gather_records`, `bill_facility`, `write_off_review`, `person_review`. Causes: `missing_information`, `records_requested`, `eligibility`, `other_payer_first`, `wrong_payer`, `authorization`, `medical_necessity`, `timely_filing`, `duplicate`, `bundled`, `coding`, `level_of_service`, `closest_facility`, `not_covered`, `benefit_limit`, `balance_billing`, `unrecognized`.

**corrected_claims**: `corrected_claim_id`, `denial_id`, `agency_id`, `claim_id`, `payer_id`, `submission` (`new_claim` or `replacement`), `changes` (`field`, `line_id`, `from`, `to`, `trip_id`, `document_id`; an empty document means the trip record), `claim` (the whole corrected claim), `send_by`, `prepared_on`, `status`. After sending one, update the claim in the input.

**appeals**: `appeal_id`, `approval_id`, `agency_id`, `claim_id`, `payer_id`, `subject` (the denial or underpayment), `cause`, `amount_cents`, `evidence` (`document_id`, `trip_id`, `kind`, `date`, `facts`), `missing_evidence`, `letter` (only when the evidence is complete), `send_by`, `status` (`needs_evidence`, `waiting_for_approval`, `approved_to_send`).

**underpayments**: `underpayment_id`, `agency_id`, `claim_id`, `trip_ids`, `payer_id`, `contract_id`, `kinds` (`below_contract`, `lower_level_paid`, `sequestration_too_high`, `patient_share_too_high`, `patient_share_not_covered`), `expected_paid_cents`, `paid_cents`, `short_cents`, `status` (`open`, `appeal_approved`, `accepted`).

**takebacks**: `takeback_id`, `agency_id`, `claim_id`, `payer_id`, `trace`, `date`, `kind` (`reversed`, `duplicate_recovered`, `withheld_without_reversal`), `amount_cents`, `respond_by`, `why`. Extra money a payer kept back from a later payment, with the claim's number beside it, counts as returned: the claim's credit goes down and no refund is proposed for it. Anything kept back beyond that is `withheld_without_reversal`.

**credits**: `agency_id`, `claim_id`, `owner` (a `payer_id` or `patient`), `amount_cents`, `why`, `status` (`refund_proposed`, `waiting_on_payer`, `waiting_for_deposit`).

**missing_payments**: `kind` (`no_answer`, `line_not_answered`, `deposit_without_file`, `file_without_deposit`), `agency_id`, `claim_id`, `trip_id`, `payer_id`, `reference`, `amount_cents`, `days_old`, `why`.

**next_payer_claims**: `next_payer_claim_id`, `agency_id`, `claim_id`, `payer_id`, `member_id`, `order`, `charge_cents`, `remaining_cents`, `submission` (`new_claim`, or `replacement` when this payer already answered and an earlier payer changed its answer since), `original_payer_claim_number`, `prior_payers` (`payer_id`, `paid_cents`, `date`, `lines` with `line_id`, `paid_cents`, `adjustments`), `send_by`, `prepared_on`, `status`. After sending one, set that coverage's `submitted_on`, and add its number to `claim_numbers` if it went out under a new one.

**patient_statements**: `statement_id`, `agency_id`, `claim_id`, `patient_id`, `bill_to`, `amount_cents`, `lines` (`trip_id`, `line_id`, `amount_cents`, `reason`), `patient_paid_cents`, `prepared_on`, `status`.

**patient_not_billed**: `agency_id`, `claim_id`, `patient_id`, `amount_cents`, `rule`, `final` (true: the patient does not owe it; false: wait, or a person decides), `why`.

**approvals**: `approval_id`, `type` (`appeal`, `refund`, `write_off`), `agency_id`, `claim_id`, `amount_cents`, `party`, `subject`, `why`, `status`, `person`, `decided_on`.

**exceptions**: what a person should look at. `code`, `agency_id`, `file_name`, `trace`, `claim_id`, `claim_ref`, `amount_cents`, `why`.

**totals**: `deposit_cents`, `payment_cents`, `posted_cents`, `held_cents`, `provider_adjustment_cents`, `file_off_by_cents`, `patient_statement_cents`.

**state**: `version`, `postings`, `payments`, `rejected_files`, `shown_approvals`, `actions`, `prepared`. Store it and pass it back unchanged. Postings are only ever added. Each has `posting_id`, `answer_id`, `reverses_answer_id`, `agency_id`, `trip_id`, `claim_id`, `line_id`, `payer_id`, `payer_claim_number`, `claim_ref` (the number the payer answered under, when it is not the `claim_id`), `trace`, `file_name`, `date`, `claim_status`, `paid_code`, `charge_cents`, `paid_cents`, `adjustments` (`group`, `reason`, `amount_cents`), `remarks`, `payer_to_bill_first`, `split`.

## How it decides

**Posting.** A line posts when it can be read, its own numbers add up, and it matches one of our lines for the right agency, payer, patient, date and charge. Anything else is held with a reason, and its neighbours still post. A payment with no readable amount, trace, payer or agency is rejected whole.

**Finding the claim.** By `claim_id`. Then by a number in `claim_numbers`, a number this payer answered under before, or the payer's own number for a claim it has already answered; the name or the member number must agree too. Last, by member number, name, trip date and full charge together. When that fits several claims, the route tells the way there from the way back. If it still fits more than one, a person decides.

**Round trips.** When a payer merges both legs, each leg gets its share by charge, and the odd cent goes to the larger remainder. The legs always add back to the payer's number.

**Reversals.** In one file, what a payer takes back is worked before what it pays instead. When a file corrects a claim twice (takes A back, pays B, takes B back, pays C), B is taken back after it was paid, and only C stands.

**Resent files.** One payment never pays a line twice. A better copy fills in what a damaged one missed. If two copies disagree, the first posting stands and a person is told.

**Several payers.** When an earlier payer takes its answer back or changes it after a later payer has paid, the later payer's money still counts, but its word on who owes the rest does not. The later payer is billed again as a `replacement` with the new numbers, unless the earlier one passed them on itself. No refund to it is proposed until it has had its `pay_days` to answer. If it takes no replacement claims, a person is told (`later_payer_out_of_date`).

**Denials** stay with the payer that made them until a person settles them or a later payer deals with the same money. They are never counted as a contract reduction. For a missing authorization, the engine looks for the authorization, then for proof that none was needed. Only when the contract says one was needed does it propose a write-off. When nothing says, a person finds out first. An appeal that a person approved is not given up because the last day to send one has passed: it gets `dispute_wait_days` for an answer, and longer while money of that payer lies in the bank without its payment file.

**A patient is billed only when** every payer has answered, no denial or held money is open, the money is confirmed at the bank, coverage was checked on or after the trip date, and a rule says the patient owes the amount:

- deductible, coinsurance or copay on an allowed service;
- a service Medicare never covers, billed with GY;
- a non-emergency trip where the patient signed a notice (ABN) beforehand;
- no coverage existed, and a search on or after the trip date shows it.

Never billed: Medicaid patients, Qualified Medicare Beneficiaries (Medicare share, wherever Medicare stands in line), work injuries, members of an ambulance membership plan, and any amount denied for late filing, missing authorization, coding or paperwork, whatever the payer says about the patient. For a Texas pick-up ZIP, nobody is billed when the first bill, to the plan or the patient, went out after the first day of the 11th month after the trip (Texas Civil Practice and Remedies Code 146.002 and 146.003).

Stopped until a person decides: bankruptcy or hardship at any time since the trip, an open accident claim, custody on the trip date, death, a minor with no responsible adult on file, and a Qualified Medicare Beneficiary whose claim does not list Medicare. Patients are never billed the gap between the charge and a plan's allowed amount.

**Approvals** need a person on the `approvers` list, the exact amount, and a proposal an earlier run showed. If the claim changes, the old approval no longer counts.

## Limits

- The deadlines, rates and contracts in `testdata` are samples. Load each payer's real ones. Have a billing compliance person or a lawyer review the patient rules before real use.
- It writes corrected and second-payer claims as JSON, not as 837 files.
- An ABN is taken as valid when it is signed and dated on or before a non-emergency trip. Nothing checks its wording.
- A rejected file stays on the exception list until a good file arrives under the same name.
- 835 version 005010X221 only.
