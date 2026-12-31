# Supplement: Texas money for free care by public ambulance services

Texas pays public ambulance services back for part of the free care they give to uninsured patients. The program is called ASSPP, or UC Ambulance. An agency has to file a cost report every year to be paid.

This part makes that report from the year's trips and the agency's costs. It checks each number, says what is missing, and checks what the state sends back before anyone signs. **It files nothing, certifies nothing and writes nothing off.** People do that.

**Made-up data only.** It refuses input that does not say `"made_up_data": true`. This is software, not legal or accounting advice. Have someone who knows the program read a report before it is filed.

Only services run by a government with its own employees can file. A private company under contract cannot, and the report says so.

## Run it

Needs Go 1.26 or newer and nothing else. Only `pull` needs PostgreSQL. From this folder:

    go run ./cmd/supplement sample  -out book.json              # a made-up city, with mistakes planted
    go run ./cmd/supplement report  -in book.json -out out      # report.md, report.json, charity_detail.csv
    go run ./cmd/supplement compare -in book.json -state settlement.json -out out
    go run ./cmd/supplement dates   -year 2026
    go test ./...

Go code can call `Read`, `ReadFile`, `Make`, `WriteDetail`, `ReadSettlement`, `Compare` and `Deadlines`. A year of 100,000 trips takes about a second. Output files are readable only by the user who made them.

## How the amount is worked out

1. Add up the allowable costs: staff, supplies, services and depreciation. Take off grants and other federal money.
2. Multiply by the share of ambulance time spent on direct medical care.
3. Divide by everything billed in the year. This is the cost to charge ratio.
4. Multiply the charges for free care by that ratio, and take off what was paid for those trips. It never goes below zero.
5. Multiply by the federal share (FMAP), and by what the pool can pay once the state says.

The numbers stay exact until the last step, then round to the cent.

**A trip's free care counts in the year it was written off,** even when the trip was earlier. Everything billed counts by the date of the trip. That is what the state's instructions say.

## What it checks

`left_out` cannot count until the record changes. `needs_person` does not count until a named person answers with a reason. `needs_paper` counts, but the report is not ready. `note` changes nothing you have to act on.

| Check | Level | Meaning |
|---|---|---|
| `not_written_off` | left_out | Approved, but never written off |
| `not_uninsured` | left_out | The trip is billed to insurance |
| `coverage_not_checked` | left_out | Nobody searched for insurance |
| `insurance_found` | left_out | The search found insurance |
| `coverage_unclear` | left_out | The search gave no clear answer |
| `insurer_paid` | left_out | An insurer paid something |
| `no_policy` | left_out | No charity care policy is named |
| `policy_not_in_force` | left_out | The policy was not in force on the trip date |
| `not_approved` | left_out | No person approved it. Software cannot |
| `bad_debt` | left_out | The same charge is in bad debt |
| `more_than_charge` | left_out | More free care than was charged |
| `before_eligible` | left_out | The trip was before the state's approval |
| `reported_before` | left_out | An earlier report has the trip |
| `coverage_checked_early` | needs_person | The search was before the trip |
| `approved_after_write_off` | needs_person | Could be bad debt with a new name |
| `looks_double` | needs_person | Same patient, day and run number |
| `no_application` | needs_paper | The patient's application is not on file |
| `part_bad_debt` | note | The rest of the trip is bad debt |
| `no_charge` | note | A trip without a charge makes the claim too high |
| `share_missing` | left_out | Nothing says how much belongs to the ambulance service |
| `share_without_proof` | needs_person | A part is counted without time sheets or a basis |
| `not_patient_care` | needs_person | Hazmat, fire inspection, arson, rescue tools and the like |
| `also_a_firefighter` | needs_person | Fire service staff counted in full |
| `role_unknown` | needs_person | A role the report does not list |
| `payroll_tax_high` | note | Over 7.65% of wages. Only 7.65% is counted |
| `federal_money` | note | Paid with federal money, so it is taken off |
| `land` | left_out | Land has no depreciation |
| `too_small` | left_out | Under $5,000: enter it as a cost |
| `no_life` | left_out | No useful life is given |
| `life_too_short` | note | The least allowed life is used instead |
| `salvage_too_low` | note | A building keeps at least 10% of its cost |
| `doubtful_asset` | needs_person | Fences, parking lots, sod and sidewalks |
| `shared_radio` | needs_person | A radio system counted in full |
| `not_a_care_cost` | left_out | Bad debt, fines and penalties |
| `no_document` | needs_paper | No support is attached |

An answer never lets in what is `left_out`. A person has to correct the record.

**Free care nobody asked about.** It also lists trips by uninsured patients that nobody looked at for charity care, and what they could add. It never calls them charity care: each patient has to apply and meet the policy.

## Checking what the state sends back

`compare` works out the result again from the state's own lines. In 2025 federal auditors reported that a state clerk had dropped a digit, turning about $41 million of charges into $4 million. The state's second review and the agency's signer both missed it, and one agency got $1.18 million that belonged to others. A test here repeats that slip with the same numbers.

It names lines that changed, what each one does to the result, totals that do not add up, and numbers that look like a lost, added or swapped digit or a moved decimal point.

## How well it was tested

Everything here is made up, so these numbers say nothing about real reports.

- **Mistakes:** in 12 made-up cities of 3,000 trips, every planted mistake was caught, and nothing was said about a clean item. The cities plant 16 kinds of charity mistakes and 14 kinds of cost mistakes. They were planted by the same author who wrote the checks, so real records will hold kinds nobody thought of.
- **Money:** free care, payments and total billed match a hidden answer key to the cent in all 12. One full result and four depreciation cases are worked out by hand in the tests.
- **The detail sheet** adds up to the report to the cent.

## With the joined program

`pull` fills the trips from the books that `app` and `patients` keep. It only reads, and all of it from one moment.

    cd pull
    DATABASE_URL=postgres://… go run . -agency BAY -year 2026 -setup /path/to/app/data/setup.json -agency-file agency.json -out ../book.json

`agency.json` holds what those books cannot know: whether the agency is eligible, its policies, staff, property, costs and the direct care share. `pull/agency.example.json` shows the form, which is the input below without trips.

- **Free care** is a write-off a named person approved after the patient asked for financial help. Other write-offs do not count, and collections count as bad debt.
- **Help for insured patients is brought over and then left out,** because it is not uninsured care.
- **The day of a write-off** is the day in the agency's own time zone.
- **A trip without a charge yet is not in it.** It says how many there are.
- **A kind of money it does not know stops it** and is named.
- The books do not tell Medicaid managed care from fee for service, and do not say which policy was used. All Medicaid goes on one line, and the policy in force on the trip day is taken.

Checked on 1,456 billed trips of three agencies that went through the real joined program: billed, received and forgiven amounts matched separate SQL to the cent. The program had to be started with a one-word fix that `app` still needed that night (`together/FOUND.md` 13).

Its tests need PostgreSQL: `TEST_DATABASE_URL=postgres://owner@localhost/supplement_test go test ./...` in `pull`. They drop the schemas `app` and `patients` there, so the name must end in `test`.

## Input

One JSON object. `examples/input.json` is a small one: 60 trips against a whole city's costs, so its report rightly refuses the ratio. Money is whole cents. Dates are `YYYY-MM-DD`. Shares and rates are in hundredths of a percent, so 10000 is all of it. A share that is not known is `null`, never a guess.

| Field | What it holds |
|---|---|
| `made_up_data`, `as_of` | Must be `true`; the day the report is made |
| `agency` | `agency_id`, `name`, `run_by_a_government`, `uses_government_employees`, `eligible_from` (empty until the state approves) |
| `period` | `from`, `to`. Ends September 30. A new agency starts on its first eligible day |
| `charity_policies[]` | `policy_id`, `in_force_from`, `in_force_to`, `document` |
| `trips[]` | `trip_id`, `run_number`, `patient_ref` (never a name), `date_of_service`, `payer_group`, `primary_insurance`, `secondary_insurance`, `bad_debt_cents`, `bad_debt_on`, and the four below |
| `trips[].lines[]` | `procedure_code`, `description`, `charge_cents` |
| `trips[].payments[]` | `paid_on`, `cents` (a refund is negative), `from`: `patient` or `insurer` |
| `trips[].coverage_check` | `checked_on`, `result`: `none`, `active` or `unclear`. `null` when nobody looked |
| `trips[].charity` | `policy_id`, `approved_on`, `approved_by`, `charity_cents`, `written_off_on`, `document`. `null` when there is none |
| `staff[]` | `staff_id` (never a name), `title`, `cost_center`, `role`, `hours_tenths`, `ambulance_share_bps`, `share_from`, `wages_cents`, `benefits_cents`, `retirement_cents`, `employer_payroll_tax_cents`, `paid_by_federal_funds_cents`, `document` |
| `assets[]` | `asset_id`, `what`, `kind`, `used_for`, `cost_cents`, `salvage_cents`, `bought_with_federal_funds_cents`, `life_years`, `in_service`, `removed`, `ambulance_share_bps`, `share_from`, `indirect`, `document` |
| `costs[]` | `cost_id`, `what`, `kind`, `cost_center`, `cents`, `ambulance_share_bps`, `share_from`, `indirect`, `document` |
| `reductions[]` | `reduction_id`, `what`, `cents`, `document`. Do not repeat money already in `paid_by_federal_funds_cents` |
| `direct_medical` | `method` (`cad` or `time_study`), `direct_medical_minutes`, `total_ambulance_minutes`, `what_was_counted`, `entered_by`, `document` |
| `indirect` | `method` (`actual`, `approved_rate`, `de_minimis`), `rate_bps`, `document` |
| `rates` | `fmap_bps`, `fmap_source`, `pool_share_bps` (`null` until the state says) |
| `preparer`, `certifier` | `name`, `training_for_report_years`, `works_for_the_agency` |
| `trips_reported_in_earlier_years[]` | Trip IDs |
| `answers[]` | `about` (the item's ID), `check`, `accept`, `why`, `by`, `on`. The last answer to the same question counts |

`payer_group` is `medicaid_ffs`, `medicaid_mco`, `medicare`, `other_third_party`, `self_pay`, `county_city_indigent` or `other`. Put every trip of the year in, whoever paid. Leaving trips out makes the claim too high.

`role` is `paramedic` or `emt` for direct care, or `call_taker`, `training`, `quality`, `safety`, `billing`, `cpr`, `medical_director`, `director` or `public_information`. Asset `kind` is `building`, `automobile`, `light_truck`, `ambulance`, `equipment` or `land`. Cost `kind` is `medical_supplies`, `non_medical_supplies`, `medical_equipment`, `non_medical_equipment`, `support_services` or `other`.

## Output

- **`report.json`:** `agency_id`, `name`, `period`, `made_on`, `status` (`not_eligible`, `not_ready`, `ready_for_review`), `status_words`, `note`, `charges`, `costs`, `results` (each a list of `key`, `label`, `cents`), `cost_to_charge_ratio`, `direct_medical_percent`, `charity_trips`, `still_missing` (`what`, `do`, `source`), `findings`, `worth_a_charity_check`, `deadlines` (`date`, `what`, `source`) and `ask_the_state`.
- **A finding** has `about`, `check`, `level`, `amount_cents`, `effect_cents`, `what`, `do`, `source` and, once someone answered, `answer`. `effect_cents` is a rough guide to what it changes before the federal share, so the biggest can come first.
- **`report.md`:** the same as a page to read.
- **`charity_detail.csv`:** one row for each charge, with the columns the state's instructions list. It holds patient reference numbers and dates, so treat it as private.
- **`comparison.json`:** `same`, `words`, `differences` (`key`, `label`, `ours_cents`, `theirs_cents`, `changes_net_cost_by_cents`, `looks_like_a_typing_slip`), `arithmetic_that_does_not_add_up`, `lines_the_state_did_not_send`, `net_cost_ours_cents` and `net_cost_from_their_lines_cents`.

The settlement given to `compare` is `{"made_up_data": true, "lines": {"medicare": 178223000}}`, with the keys of `charges`, `costs` and `results`. Someone has to type it in or copy it from the state's screen.

## Sources

Read on 2026-12-30. The keys are the ones in `source`. Check them again before relying on them.

| Key | Source | Used for |
|---|---|---|
| `rule` | [1 Tex. Admin. Code 355.8210](https://www.law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-355-8210) | Who may file, what charity care is, the calculation, due date, training |
| `instructions` | [HHSC cost report instructions, fiscal year 2024](https://pfd.hhs.texas.gov/sites/default/files/documents/acute-care/2024/2024-ambulance-cr-ins.pdf) | Lines of the report, detail sheet, depreciation, roles |
| `training` | [HHSC training slides, 2023](https://pfd.hhs.texas.gov/sites/rad/files/documents/acute-care/2023/ffy2023-ambulance-trn-pres.pdf) | Least useful lives, time sheets, flat rate, policy dates |
| `program` | [HHSC ambulance services page](https://pfd.hhs.texas.gov/node/41) | The new filing system and who must be trained |
| `audit` | [HHS OIG audit A-06-23-01003](https://oig.hhs.gov/reports/all/2025/texas-ambulance-services-supplemental-payment-program-did-not-comply-with-federal-and-state-reimbursement-requirements/) | Costs auditors took out, and the $37 million slip |
| `ours` | none | Our own caution |

## Not confirmed: ask the state

- **Which minutes are direct medical care.** The public instructions name dispatch records or a time study but give no formula. A person enters the minutes and says what was counted.
- **Partly free trips.** This reports only the free part and takes off every payment for the trip. It claims less than reporting the full charge would.
- **The due date.** The rule says March 31. The instructions say 180 days after September 30, which is a day or two earlier. Both are shown. State holidays are not checked.
- **The 2025 instructions and the approved federal protocol** could not be opened when this was built. The state has also moved to a new filing system. Compare this with both before the first real report.
- **What the flat indirect rate is applied to.** This uses direct staff, supplies and services, and leaves out equipment and depreciation.

## Choices

- Doubtful costs stay out until a person answers. The state may allow some of them.
- Fire service staff are never counted in full without an answer.
- The federal share has no default. A wrong one would make every estimate wrong.
- Extra payments based on commercial rates (step 5B of the state's form) are not covered.
- Every number in the detail sheet comes from the input. Nothing is looked up outside.
