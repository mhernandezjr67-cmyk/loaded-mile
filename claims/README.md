# Ambulance claims engine

It takes ambulance trips as JSON, checks each one, fixes what the records prove, and holds the rest with a plain reason and its source. Trips that pass become 837P claims, or 837I claims for an ambulance that a hospital owns. It can send them by SFTP, read the replies, and correct and resend the refusals it can prove.

**Made-up data only.** Every person, agency and number in this folder is invented. Nothing here connects to a live system: the connector refuses any computer but its own unless `allow_live` is set.

**This is not ready for real claims.** Read [Not verified](#not-verified) first. The claim files pass pyx12, an open-source checker, but they have not been through a certified X12 validator or a real Office Ally test.

## Try it

Needs Go 1.26 or later. Run these in the `claims` folder.

    go run ./cmd/claims demo                      # the whole loop, on this computer
    go run ./cmd/claims sample > batch.json       # the made-up trips
    go run ./cmd/claims check -in batch.json      # check them
    go test ./...                                 # every rule and every failure

In the demo, six trips go in. Four are sent. One is held because an EMT signed the certification. One has nothing to bill. The payer refuses two of the four: one last name is corrected from the payer's own answer and resent, and one birth date goes to a person because nothing proves which is right.

## Ask people what holds up claims

    go run ./cmd/claims sample > batch.json
    go run ./cmd/claims desk -in batch.json -answers work/answers.jsonl

Open http://127.0.0.1:8795. The screen lists what a billing office can settle, with the answers that free the most trips on top. It shows what an answer would do before it is saved, and an answer can be taken back. Then add `-answers work/answers.jsonl` to `check`, `send` and the others, and the answers count. See [The questions screen](#the-questions-screen).

## Commands

Every command but `explain` prints JSON. Errors go to standard error, and the exit code is 1.

| Command | What it does | Input | Output |
|---|---|---|---|
| `check -in batch.json` | Checks trips | [Batch](#batch) | [Report](#report) |
| `missing -in batch.json -settings s.json -office office.json` | Lists what is still missing before real claims can go: in the agency's record, in each payer's terms, in the connection and for paper. It sends flawless made-up rides through the same rules, on this computer only. `-settings` and `-office` may be left out | Batch, Settings, [Office](#office) | [Missing](#missing) |
| `explain -in batch.json -trip ID` | Says in plain text what is billed, to whom, what stops the trip, what was put right and where each rule comes from. Without `-trip` it tells of every trip | Batch | Text |
| `write -in batch.json -out DIR -settings s.json` | Writes a preview 837P. It always carries the test mark | Batch, [Settings](#settings) | [File made](#file-made) |
| `send -in batch.json -settings s.json` | Checks, then sends what is ready | Batch, Settings | [Send result](#send-result) |
| `poll -in batch.json -settings s.json` | Reads replies, corrects, resends | Batch, Settings | [Poll result](#poll-result) |
| `release -in batch.json -settings s.json -claim ID` | Sends a stopped claim again after a person fixed it. Add `-not-received` when Office Ally says the file never came | Batch, Settings | Send result |
| `release -in batch.json -settings s.json -file NAME -not-received` | Sends every claim of a file again after Office Ally said the file never came. It refuses if any reply shows that it did arrive, or if the file is less than a day old | Batch, Settings | [File sent again](#file-sent-again) |
| `release -in batch.json -settings s.json -claim ID -alike` | Sends this refused claim again, and with it every other claim of the agency that the payer refused with the same codes, such as after an enrollment was renewed. Release one alone first to see that the cause is gone | Batch, Settings | [File sent again](#file-sent-again) |
| `correct -in batch.json -settings s.json -corrected c.json -approved-by NAME` | Sends claims that `payments` corrected after a denial | Batch, Settings, [Corrected claims](#corrected-claims) | [Correct result](#correct-result) |
| `reopen -in batch.json -settings s.json -corrected c.json -approved-by NAME -out DIR` | Writes a request to Medicare to [reopen a claim](#a-mistake-on-a-claim-medicare-has-decided) for each correction. `-office` adds the phone number, `-again` writes one a second time. It sends nothing | Batch, Settings, [Corrected claims](#corrected-claims) | [Requests](#requests-to-reopen) |
| `add-trips -in batch.json -settings s.json -claim ID -payer-number NO -approved-by NAME` | Sends a Texas Medicaid claim again with the trips of that day that were found later. `-send-by` gives the payer's last day | Batch, Settings | [Correct result](#correct-result) |
| `proof -settings s.json -claim ID` | Shows [when a claim was filed](#when-a-payer-says-it-came-too-late), for a payer that says it came too late. `-out DIR` also writes it to a text file | Settings | [Proof](#when-a-payer-says-it-came-too-late) |
| `print -in batch.json -settings s.json -office office.json -claim ID,ID -out DIR` | Fills in the paper form for these claims. `-align` prints a test sheet instead. See [Claims on paper](#claims-on-paper) | Batch, Settings, [Office](#office) | [Printed](#printed) |
| `mailed -settings s.json -file DIR/ID.json -approved-by NAME` | Writes down that a printed claim was mailed, so it is not sent again | Settings, a printed claim | [Summary](#poll-result) |
| `desk -in batch.json -answers answers.jsonl` | Opens the questions screen until stopped. `-addr` changes the address, which must be on this computer. Batch file changes are picked up by themselves | Batch, [Answer file](#answer-file) | A web page and its [addresses](#its-addresses) |
| `connect -settings s.json` | Checks the connection step by step. It sends, reads and deletes nothing. Without a `host_key` it shows the server's key and leaves before any password is sent | Settings | `ok`, `steps` (`step`, `ok`, `detail`), `server_key`, `key_fingerprint` |
| `status -settings s.json` | Lists where every claim stands | Settings | [Summary](#poll-result) |
| `read -file REPLY` | Turns one reply file into JSON | A 999, 277CA, TA1 or text report | [Reply](#reply) |
| `pretend -dir DIR` | Runs the pretend clearinghouse until stopped. Its password comes from `CLAIMS_PRETEND_PASSWORD` | none | Connector settings |
| `demo`, `sample`, `rules` | The demo, the sample batch, and the lists of sources and unverified items | none | JSON |

Use `-in -` to read the batch from standard input. `check`, `explain`, `write`, `send`, `poll`, `release`, `correct`, `add-trips` and `print` take `-answers answers.jsonl`, also while the screen is open.

## Shared rules

- IDs are text: `agency_id`, `trip_id` and `claim_id`.
- Money is whole cents, and its field names end in `_cents`.
- Dates are `YYYY-MM-DD`. Clock times are `HH:MM`, 24-hour, local.
- Miles and units are plain numbers with up to three decimals. They are never floating point inside.
- A yes/no field may be left out. **Left out means nobody recorded it**, which is not the same as `false`, and it often holds the trip.
- A field name the engine does not know is an error, so a typing mistake cannot hide a record.
- `claim_id` is made from the agency, the trip and the payer. The same trip and payer always give the same one.

## Input

### Batch

| Field | Type | Meaning |
|---|---|---|
| `as_of` | date | Today. Deadlines are counted from it |
| `test_data` | yes/no | `true` for made-up data. Test claims cannot go in a production file |
| `agencies` | list | [Agencies](#agency) |
| `trips` | list | [Trips](#trip) |
| `history` | list | [Prior claims](#prior-claims), used for duplicates and repeating trips. `send` and `poll` add their own |

A trip that passes looks like this:

```json
{
  "agency_id": "BAY",
  "trip_id": "2001",
  "date_of_service": "2026-12-21",
  "pickup_time": "09:05",
  "dropoff_time": "09:41",
  "vehicle": "ground",
  "outcome": "transported",
  "patient": {
    "last_name": "Pickering",
    "first_name": "Dale",
    "birth_date": "1944-07-15",
    "sex": "M",
    "address": {
      "street": "2716 Juniper Pass",
      "city": "Houston",
      "state": "TX",
      "zip": "77089"
    },
    "medicare_basis": "age"
  },
  "patients_on_board": 1,
  "call": {
    "emergency_line": true,
    "immediate_response": true
  },
  "crew": [
    {
      "name": "J. Okafor",
      "level": "paramedic"
    },
    {
      "name": "T. Lindqvist",
      "level": "emt"
    }
  ],
  "care": {
    "procedures": [
      {
        "name": "IV access",
        "done_by": "J. Okafor"
      },
      {
        "name": "Cardiac monitor",
        "done_by": "J. Okafor"
      }
    ],
    "medications": []
  },
  "origin": {
    "kind": "residence",
    "name": "Residence",
    "address": {
      "street": "2716 Juniper Pass",
      "city": "Houston",
      "state": "TX",
      "zip": "77089"
    },
    "is_patients_home": true
  },
  "destination": {
    "kind": "hospital",
    "name": "St. Brendan Medical Center",
    "address": {
      "street": "4100 Heron Bay Ln",
      "city": "Houston",
      "state": "TX",
      "zip": "77030"
    }
  },
  "nearest_appropriate": true,
  "mileage": {
    "odometer_at_pickup": 48210.2,
    "odometer_at_destination": 48219.6,
    "charted_miles": 9.4
  },
  "necessity": {
    "why_other_transport_unsafe": "hip pain after a fall, unable to stand",
    "moved_by_stretcher": true
  },
  "diagnoses": [
    "M25.551"
  ],
  "signature": {
    "kind": "patient",
    "signed_date": "2026-12-21",
    "authorizes_billing": true,
    "assigns_benefits": true,
    "releases_information": true
  },
  "payers": [
    {
      "kind": "medicare",
      "name": "Medicare Part B",
      "office_ally_payer_id": "T0001",
      "member_id": "0F62-HN3-DA80",
      "active_on_date_of_service": true
    }
  ],
  "draft": {
    "hcpcs": "A0429",
    "modifiers": [
      "SH"
    ],
    "mileage_units": 10
  }
}
```

A batch may also say `"join_texas_days": true`. Every trip a Texas Medicaid patient took on one day with one agency then goes on one claim, as its handbook asks. **Turn it on only when whatever reads the claims expects several trips on one**: see `trips` under [Claim](#claim). Without it those trips are held, as before. It works the same when another payer went first: give the batch every trip of the day, also those that payer has not answered yet, and the answered ones wait for them.

### Agency

| Field | Type | Meaning |
|---|---|---|
| `agency_id`, `name`, `npi`, `tax_id`, `taxonomy` | text | Who is billing. `taxonomy` is optional |
| `address` | address | A street address, not a PO box, with a nine-digit ZIP |
| `institution_based` | yes/no | Does a hospital, nursing facility or similar own the ambulance? If yes, see [Ambulances a hospital owns](#ambulances-a-hospital-owns) |
| `institution` | object | Only then: `name`, `npi`, `tax_id`, `taxonomy`, `address` as the institution bills. `bill_type` (`13`, `22`, `23`, `83` or `85`), `arrangement` (`own` or `arranged`), and the codes its billing office uses for these trips: `visit_type_emergency`, `visit_type_planned`, `point_of_origin`, `patient_status`. `only_ambulance_within_35_miles` (true or false) for a critical access hospital: Medicare then pays 101% of its cost |
| `accepts_assignment` | yes/no | Needed only for plans other than Medicare and Medicaid |
| `als_procedures`, `bls_procedures` | list of text | Which procedures your State reserves for ALS staff, and which it does not |
| `prices_cents` | map | Your price for each code, in cents. A0425 is per mile. A ride under $50 or a mile under $1 is held, because it was typed in dollars. `missing` lists prices below what Medicare pays in Texas: it pays the lower of the two |
| `map_tolerance_percent` | whole number | Optional. Your own limit for charted miles against the map |
| `als_agreements` | list of text | Other agencies whose paramedics ride along under a written agreement. Their care then counts toward the level |
| `bills_everyone_for_care_without_transport` | yes/no | The agency bills every patient it treats and does not transport. TRICARE pays only such agencies |
| `texas_medicaid_enrolled_on` | date | For a new agency: the day Texas Medicaid finished its enrollment. The 95 days for earlier trips run from it |
| `bills_everyone_for_waiting` | yes/no | The agency charges every patient for long waits. Texas Medicaid pays for waiting only to such agencies |

### Trip

| Field | Type | Meaning |
|---|---|---|
| `agency_id`, `trip_id` | text | Together they name the trip |
| `date_of_service` | date | The day of the trip |
| `pickup_time`, `dropoff_time` | time | Used for the 48-hour certification limit |
| `vehicle` | text | Only `ground` is billed |
| `outcome` | text | `transported`, `died_before_dispatch`, `died_before_loading`, `died_after_loading` or `no_transport` |
| `no_transport_reason` | text | Only with `no_transport`: `refused_after_care` or `stable_after_care`. Anything else, such as a cancelled call, is not billed |
| `patients_on_board` | whole number | Everyone carried at the same time |
| `other_patients` | list | For Texas Medicaid when more than one was on board: `name` and `medicaid_number`, or `not_a_medicaid_client`. They go in the claim note. When they need more than the 40 characters Texas Medicaid reads, [print the claim](#claims-on-paper) |
| `nearest_appropriate` | yes/no | Was this the nearest facility able to give the care, or one whose usual area covers the pickup point? For a trip home, answer for the facility the patient left |
| `handed_to_air_ambulance` | yes/no | When the trip ended at a `transfer_point`: did an air ambulance take over there? Then the trip is billed to that point |
| `nearest_facility` | object | Only when `nearest_appropriate` is `false`: the nearer place, as a person found it. `name`, `loaded_miles` (from the pickup to it), `basis` (what that rests on), `answered_by`, `answered_on`. Medicare and Texas Medicaid emergencies are then billed only those miles |
| `transport_reason` | text | `nearest_facility`, `preferred_physician`, `near_family`, `specialized_care` or `rehabilitation` |
| `service_first_hospital_lacked` | text | For a Texas Medicaid non-emergency hospital transfer. At most 24 characters, because Texas Medicaid reads only 40 of a claim note |
| `diagnoses` | list of text | ICD-10 codes, with or without the dot. The first is the main one |
| `symptoms` | list of text | ICD-10 codes of what the crew found, beside the diagnoses. The first one on Texas Medicaid's emergency list goes on its claim when no diagnosis is on it |
| `emergency_condition_code` | text | One of [Texas Medicaid's emergency codes](#texas-medicaids-emergency-codes), when none of the diagnoses is one. It goes on the claim as a further diagnosis |
| `treatment_in_place` | object | Care [given at the scene](#texas-medicaid-treated-at-the-scene-or-taken-elsewhere) under a clinician, in place of a ride: `supervised_by` (a name), `supervisor_role` (`physician`, `physician_assistant` or `nurse_practitioner`), `by_telehealth` (yes/no) |
| `repetitive_one_way_trips_before` | whole number | Earlier one-way trips in this repeating series |
| `payer_order_proof` | text | How a person confirmed the payer order when no rule settles it |
| `patient`, `call`, `crew`, `care` |  | [Below](#patient-call-crew-and-care) |
| `origin`, `destination`, `mileage`, `necessity`, `snf_stay`, `inpatient_stay`, `accident` |  | [Below](#places-miles-and-need) |
| `pcs`, `pcs_attempts`, `signature`, `authorizations` |  | [Below](#papers) |
| `payers` | list | [Below](#payers) |
| `extras` | object | What may be [billed beside the ride and the miles](#supplies-oxygen-and-other-extra-lines): `disposable_supplies_used` and `oxygen_given` (yes/no), `extra_attendant_reason`, `waiting_minutes` and `waiting_reason`. May be left out |
| `patient_paid_cents` | whole number | What the patient has already paid for this trip and not got back. It goes on the claim (and in box 29 on paper). Medicaid's payment is the whole payment, so there the engine says to give it back |
| `answers` | list | [Below](#answers) |
| `draft` |  | [Below](#draft) |

### Patient, call, crew and care

| Field | Type | Meaning |
|---|---|---|
| `last_name`, `first_name`, `middle_name` | text | As on the insurance card |
| `birth_date`, `death_date` | date | `death_date` only if it applies |
| `death_time` | time | Only needed when a Texas Medicaid patient died before loading. It goes in the claim note |
| `sex` | text | `M`, `F` or `U` |
| `address` | address | `street`, `city`, `state` (two letters), `zip` |
| `weight_lb` | whole number | Optional. A weight that cannot be right is left off the claim, with a note |
| `esrd` | yes/no | End-stage kidney disease |
| `facility_resident`, `under_physician_care` | yes/no | Used by the certification rule |
| `medicare_basis` | text | `age`, `disability` or `esrd` |
| `esrd_medicare_start` | date | First month of Medicare for kidney failure |
| `emergency_line`, `immediate_response` | yes/no | Call: a 911 call or its equal, and answered at once |
| `als_assessment_needed_by_call` | yes/no | Call: the reported problem needed an ALS crew to assess it |
| `scheduled`, `repetitive` | yes/no | Call: booked ahead, and part of a repeating series |
| `name`, `level` | text | Crew: `level` is `emt`, `aemt`, `paramedic` or `other` |
| `from_agency` | text | Crew: only for somebody from another agency who rode along. Without that agency in `als_agreements`, what they did does not count |
| `als_assessment_by` | text | Care: the crew member who did it |
| `procedures` | list | Care: `name` and `done_by`. ALS level 2 names are `manual_defibrillation_cardioversion`, `endotracheal_intubation`, `central_venous_line`, `cardiac_pacing`, `chest_decompression`, `surgical_airway`, `intraosseous_line`, `prehospital_blood_transfusion` |
| `medications` | list | Care: `name`, `route` (`iv_push`, `iv_infusion`, `oral` and so on), `administrations`, `full_protocol_dose`, `done_by` |
| `specialty_care` | object | Care: `beyond_paramedic_scope`, `provider`, `care` |

### Places, miles and need

| Field | Type | Meaning |
|---|---|---|
| `kind` | text | `diagnostic_site`, `custodial_facility`, `hospital_dialysis`, `hospital`, `critical_access_hospital`, `rural_emergency_hospital`, `freestanding_emergency_center` (one that belongs to no hospital), `transfer_point`, `dialysis_center`, `skilled_nursing`, `physician_office`, `residence`, `scene`, `physician_stop`, and for [Texas Medicaid emergencies](#texas-medicaid-treated-at-the-scene-or-taken-elsewhere) `urgent_care`, `community_mental_health` or `federally_qualified_health_center` |
| `name`, `address` |  | For a scene, `street` may be a description |
| `is_patients_home` | yes/no | For a residence or custodial facility |
| `npi` | text | The hospital's NPI, on the drop-off place. Texas Medicaid asks for it. It goes on the claim with the hospital's nine-digit ZIP code |
| `military_hospital` | yes/no | On the destination. TRICARE pays for a trip past a nearer civilian hospital only to one of these |
| `odometer_at_pickup`, `odometer_at_destination`, `charted_miles`, `mapped_miles` | number | Loaded miles. Two readings beat the chart, and a disagreement holds the trip |
| `miles_to_pickup` | number | From where the ambulance started to the pickup. Only used when a Texas Medicaid patient died before loading |
| `cannot_get_up_without_help`, `cannot_walk`, `cannot_sit_in_chair` | yes/no | All three together mean bed-confined |
| `why_other_transport_unsafe` | text | The charted reason |
| `moved_by_stretcher`, `unconscious_or_in_shock`, `physically_restrained`, `visible_bleeding` | yes/no | Become condition codes on the claim |
| `part_a_covered` | yes/no | Nursing facility stay: was Medicare Part A paying? |
| `billing_exclusion` | text | Why Part B may still be billed: `admission_day`, `discharge_home` or `excluded_hospital_service` |
| `admitted`, `discharged` | date | Hospital inpatient stay around the trip |
| `kind`, `date`, `state` |  | Accident: `auto`, `work` or `other`. `state` is needed for `auto` |

### Papers

| Field | Type | Meaning |
|---|---|---|
| `attending_physician` | object | `last_name`, `first_name`, `npi`. Only needed for a planned trip on a hospital's claim |
| `signer_name` | text | Certification or signature |
| `signer_role` | text | `attending_physician`, `physician_assistant`, `nurse_practitioner`, `clinical_nurse_specialist`, `registered_nurse`, `licensed_practical_nurse`, `social_worker`, `case_manager` or `discharge_planner` |
| `signer_employer` | text | `attending_physician`, `treating_facility` or `ambulance_company` |
| `signer_knows_patient`, `attending_physician_could_not_sign`, `certifies_necessity` | yes/no | Certification |
| `signed_date`, `signed_time`, `obtained_date` | date, time | When it was signed, and when you got it |
| `date`, `to`, `proof` |  | Certification attempts. `proof` is `signed_return_receipt` or `delivery_service_receipt` |
| `kind` | text | Signature: `patient`, `representative` or `crew`. Authorization: `medicare_rsnat`, `texas_medicaid`, `va` or `plan` (also for TRICARE) |
| `relationship` | text | Representative: `legal_guardian`, `benefits_payee`, `arranges_care` or `care_agency` |
| `authorizes_billing`, `assigns_benefits`, `releases_information` | yes/no | What the signed form agrees to |
| `covers_later_trips` | yes/no | The form the patient signed says that it holds for later trips, until it is taken back. Only then does a signature from before the trip count |
| `why_patient_could_not_sign` | text | Needed when anyone else signed |
| `crew_member`, `crew_statement_date`, `nobody_else_could_sign` |  | Crew signature |
| `receiving_facility`, `received_date`, `received_time` |  | Crew signature: name and place, day and time of arrival |
| `facility_proof`, `facility_proof_date` |  | `facility_statement`, `signed_trip_report`, `admission_sheet`, `medical_record`, `facility_log` or `other_internal_record`, and when you got it |
| `number`, `decision`, `valid_from`, `valid_to`, `requested_by` |  | Authorization. `decision` must be `approved`. `requested_by` is `physician`, `facility` or `ambulance_company`. `covers_extra_attendant` is `true` when the approval names one |

### Payers

| Field | Type | Meaning |
|---|---|---|
| `kind` | text | `medicare`, `medicare_advantage`, `medicare_supplement`, `texas_medicaid`, `other_medicaid`, `commercial`, `auto_no_fault`, `liability`, `workers_comp`, `va` or `tricare` |
| `name`, `office_ally_payer_id`, `member_id`, `group_number` | text | The payer ID comes from Office Ally's payer list |
| `active_on_date_of_service` | yes/no | From an eligibility check |
| `claim_filing_code` | text | Needed for Medicare Advantage and other plans without a known code |
| `subscriber` | object | Only when someone else holds the policy: `patient_relationship_code`, `last_name`, `first_name`, `birth_date`, `sex`, `address` |
| `eligibility` | object | The payer's own answer: `checked_date`, `member_id`, `last_name`, `first_name`, `birth_date`, `sex`. This is what proves a correction |
| `group_plan` | object | Job plans: `from_current_employment`, `employer_size`, `multi_employer` |
| `payer_phone`, `payer_address` | text, object | The insurer's own. Texas Medicaid wants them on its claim when this insurer was billed first |
| `covers_this_injury` | yes/no | Auto, liability and workers' compensation |
| `billed_on` | date | When this payer was billed, as long as it has not answered. [Texas Medicaid takes the claim after 110 days](#insurers-that-keep-silent), and [Medicare after 120, when it is an accident's insurer](#medicare-after-other-insurers) |
| `phone_denial` | object | The payer said no by phone: `on` (the day), `spoke_with` and `reason` (at most 25 and 30 characters go on the claim) |
| `claim_number` | text | The insurer's own number for this accident. Not the claim's `claim_id` |
| `employer` | object | On `workers_comp`: `name` and `address`. The insurance belongs to the employer |
| `qmb_only` | yes/no | Texas Medicaid pays only Medicare cost sharing |
| `star_plus` | yes/no | The Texas Medicaid patient is in STAR+PLUS, so its own authorization is asked for even after Medicare paid |
| `no_contract` | yes/no | On `medicare_advantage`: the agency has no contract with the plan. The plan then owes what Medicare would pay, on Medicare's terms: 365 days to file, no authorization for an emergency, and Medicare's certification for a planned trip. Whether it wants to approve planned trips is still asked once |
| `texas_medicaid_plan` | yes/no | On `other_medicaid`: a health plan runs this patient's [Texas Medicaid or CHIP](#texas-medicaid-run-by-a-health-plan) |
| `eligibility_added_date` | date | The day Texas Medicaid added the patient, if later than the trip |
| `texas_regulated_plan` | yes/no | Texas law gives 95 days to file. On `workers_comp` it means Texas workers' compensation, and [the state's terms](#work-accidents-and-car-crashes) apply |
| `contract` | object | The plan's own terms: `source` (where you read them), `filing_limit_days`, `authorization_for_non_emergency`, `pcs_for_non_emergency`, `pcs_days_for_repeating_trips` (how long one certification lasts), `pays_without_transport`. Enter `pays_without_transport` once, and calls without a transport stop going to a person: with `false` they close, with `true` they are [billed](#care-without-a-transport). `letters_without_transport` is `none` or `pickup_twice`. `shared_ride` is `gm` when the payer wants GM on a ride with several patients, or `none`. It is asked once for each payer. `medicare_denial_first` is `true` when the plan pays for a call without a transport only after Medicare has refused it. `separate_lines` lists the codes the plan pays [beside the ride and the miles](#supplies-oxygen-and-other-extra-lines), such as `["A0398", "A0422"]`. `claim_form` is `professional` or `institutional`, for ambulances a hospital owns. `term_sources` names where single terms were read, by field name, when `source` does not cover them. A term with no source at all is ignored |
| `adjudication` | object | This payer already answered: `date`, and `lines` with `hcpcs`, `paid_cents` and `adjustments` (`group`, `reason`, `amount_cents`). `line_dates` gives a date for each line when they were answered on different days |

### Answers

What a person found out, so the same question does not come back. An answer counts only with a name, a day that is not in the future, and what it rests on.

| Field | Type | Meaning |
|---|---|---|
| `question` | text | `separate_trips`: these really were different trips. `signer_is_not_crew`: the signer of the certification only shares a name with a crew member. `copy_of`: this trip is a second entry of the one trip named, so it is not billed. `liability_claim_withdrawn`: the agency gave up its claim and lien against the liability insurer, to bill Medicare. `medicare_denial_is_final`: Medicare's denial stands, because a judge has decided the appeal, or because it was for no Part B or for the destination. `bill_for_denial` and `no_medicare_claim`: Medicare never covers this trip, and [what to do](#trips-medicare-never-covers) |
| `trip_ids` | list of text | For `separate_trips`: the other trips |
| `basis` | text | What the answer rests on, such as two run reports |
| `answered_by`, `answered_on` | text, date | Who, and when |

```json
{ "question": "separate_trips", "trip_ids": ["1001"], "basis": "two run reports, 09:00 and 17:20", "answered_by": "R. Quill", "answered_on": "2026-12-10" }
```

No answer sends one claim twice, splits a Texas Medicaid day, or lets the ambulance company sign a certification.

### Draft

Optional. What a person or another program had already coded. The engine compares it with the records and reports each change.

| Field | Type | Meaning |
|---|---|---|
| `hcpcs` | text | Service code |
| `modifiers` | list of text |  |
| `mileage_units` | number |  |
| `payer_order` | list of text | Payer names, first to last |

### Prior claims

| Field | Type | Meaning |
|---|---|---|
| `claim_id`, `agency_id`, `trip_id`, `member_id`, `npi`, `date_of_service`, `hcpcs` |  | The earlier claim |
| `route_modifier` | text | Such as `RH` |
| `total_cents` | whole number |  |
| `status` | text | `rejected` means it never entered the payer's system, so it is not a duplicate. Any other word counts |

### Corrected claims

One corrected claim, a list of them, or the whole output of `payments`. These fields are read, and the others are ignored:

```json
{
  "corrected_claim_id": "cor-1", "agency_id": "BAY", "claim_id": "LMB4SCIPNX43H5",
  "submission": "replacement",
  "changes": [{ "field": "member_id", "from": "0RP51720486", "to": "0RP99999999" }],
  "claim": { "original_payer_claim_number": "ICN 7" },
  "send_by": "2027-04-01"
}
```

| Field | Type | Meaning |
|---|---|---|
| `corrected_claim_id` | text | Each one is sent once, ever |
| `submission` | text | `replacement` (frequency 7, needs the payer's own number) or `new_claim` (frequency 1). Medicare takes no replacements |
| `changes` | list | `field` is `member_id`, `authorization`, `pickup_zip`, `modifiers`, `miles_tenths`, `level_code` or `first_payer`. With `first_payer` the trip goes to another payer on a claim of its own, and the old claim stays as it was decided. `trip_id` says which trip a change is about. It is needed when the claim carries several, except for `member_id` |
| `coverages` | list | In `claim`, only read with `first_payer`: the new first payer's `payer_id` and `member_id`. The member number has to match today's trip record |
| `send_by` | date | The payer's last day. It takes the place of the filing deadline |
| `appeal_rights` | yes/no | For Medicare: `true` when it decided the claim, `false` when it could not process it (remark MA130). `payments` does not say it yet |
| `decided_on` | date | The day of the payer's answer |

**The trip record must be put right first.** The batch has to show each corrected value already, so every rule checks the claim that really goes. If anything else on the claim changed too, it does not go.

### Settings

```json
{
  "state_file": "work/state.json",
  "sender": { "submitter_id": "PRETENDBILL", "submitter_name": "Pretend Billing", "contact_name": "Pat Example", "contact_phone": "5555550100" },
  "connector": {
    "host": "127.0.0.1", "port": 2222, "username": "pretend", "password_env": "CLAIMS_PRETEND_PASSWORD",
    "host_key": "ssh-ed25519 AAAA... printed by claims pretend",
    "inbound": "inbound", "outbound": "outbound", "timeout_seconds": 30, "test": true, "allow_live": false
  }
}
```

| Field | Type | Meaning |
|---|---|---|
| `state_file` | text | Where the engine remembers what it sent |
| `first_claims` | whole number | How many claims of an agency go to a payer before it has accepted one. 5 is a good start, and 0 sends everything at once. A mistake in the setup then comes back on five claims and not on all of them. The rest wait under `held_back`. When a payer that took claims refuses five in a row, new ones wait too, and one a day goes to see whether it is over. Claims that must be filed within 14 days do not wait. A payer that says nothing for 5 days after Office Ally took a claim counts as content. Claims sent as a test do not count for real ones |
| `sender` | object | `submitter_id` (2 to 15 capitals or digits), `submitter_name`, `contact_name`, `contact_phone` |
| `connector` | object | The rest of this table |
| `host`, `port`, `username`, `inbound`, `outbound` |  | The SFTP server |
| `timeout_seconds` | whole number | How long the server may take to connect and let us in, 30 if left out. After that it may stay silent three times as long. Then the connection is dropped, so that a stuck server cannot keep the next run out. A slow server that goes on is not cut off. An upload that stops halfway counts as "nobody knows", and a person is asked |
| `password_env` | text | The *name* of the environment variable that holds the password. Never put the password in the file |
| `key_file` | text | A private key file, instead of `password_env` |
| `host_key` | text | The server's public key. Required, and any other server is refused |
| `test` | yes/no | Adds `OATEST` to file names and the test mark inside |
| `allow_live` | yes/no | Without it, only this computer can be reached |

## Output

### Missing

```json
{ "ready": false,
  "missing": [ { "agency_id": "BAY", "office_ally_payer_id": "T0003", "payer_name": "Pretend Health", "stops": "planned rides", "what": "Whether Pretend Health wants a physician certification for non-emergency trips is not on file. Enter it from the plan's contract.", "trips_of_this_payer": 12, "sources": [] } ] }
```

| Field | Meaning |
|---|---|
| `ready` | Nothing stops every claim. Some plans' terms may still be open |
| `missing` | The list, the worst first |
| `stops` | `every claim`, `emergencies`, `planned rides`, `shared rides`, `calls without a ride`, `claims on paper`, `nothing, but claims may go to the wrong payer` (one payer number under two names, or one payer under two numbers), `nothing, but a mistake in the setup would come back on every claim`, `nothing, but the checks get weaker`, or `nothing, but it is worth money` |
| `what` | What is missing, in words |
| `trips_of_this_payer` | How many trips in the batch name this payer |

### Report

| Field | Type | Meaning |
|---|---|---|
| `as_of`, `counts` |  | `counts` has `ready`, `held` and `not_billable` |
| `notices` | list of text | About the program and not about one trip: a built-in list of codes that ends within 45 days, or has ended. Left out when there is none |
| `results` | list | One for each trip |
| `status` | text | `ready`, `held` or `not_billable` |
| `filing_deadline` | date | The last day to file |
| `checks` | list | One line for each check: `rule`, `status` (`pass`, `fixed`, `held`, `not_needed`) and `reason` |
| `fixes` | list | `rule`, `field`, `before`, `after`, `reason`, `sources` |
| `holds` | list | `rule`, `reason`, `sources` |
| `ask` | object | On a hold that a billing office can settle: `what`, then `office_ally_payer_id` and `payer_name` for a plan's term, or `trip_ids`. Other holds need a fact from the crew, the patient or the payer |
| `notes` | list | `rule`, `text`, `sources`. They do not stop the claim |
| `sources` | list | `id`, `title`, `section`, `url`. An ID such as `U02` means no official source was found |
| `claim` | object | Only when ready |
| `billed_with_trip_id` | text | On a ready trip without a `claim` of its own: it is on the claim of this other trip of the same day, and `claim_id` is that claim's |
| `paper_only` | true or false | On a held trip: nothing is wrong with it, and the payer takes it only on paper. Texas Medicaid does this with claims that Original Medicare did not pass on. Print it with `claims print`; `-claim paper-only` prints all of these at once |

A held trip, shortened:

```json
{
  "agency_id": "BAY",
  "trip_id": "2004",
  "claim_id": "LMB4SCIPNX43H5",
  "status": "held",
  "filing_deadline": "2027-12-21",
  "holds": [
    {
      "rule": "pcs",
      "reason": "D. Castellan works for the ambulance company and may not sign the certification.",
      "sources": [
        {
          "id": "pcs-who",
          "title": "42 CFR 410.40, Coverage of ambulance services",
          "section": "(a)",
          "url": "https://www.ecfr.gov/current/title-42/section-410.40"
        }
      ]
    }
  ]
}
```

A fix:

```json
{
  "rule": "level_of_service",
  "field": "hcpcs",
  "before": "A0429",
  "after": "A0427",
  "reason": "J. Okafor did an ALS procedure: IV access. It was a 911 call answered at once.",
  "sources": [
    {
      "id": "level-definitions",
      "title": "42 CFR 414.605, Definitions",
      "section": "ALS assessment, ALS intervention, ALS1, ALS2, BLS, emergency response, SCT",
      "url": "https://www.ecfr.gov/current/title-42/section-414.605"
    },
    {
      "id": "level-manual",
      "title": "Medicare Benefit Policy Manual, chapter 10",
      "section": "30.1.1",
      "url": "https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/bp102c10.pdf"
    }
  ]
}
```

### Claim

Everything the 837P carries, so it can be compared and sent again.

| Field | Type | Meaning |
|---|---|---|
| `claim_id`, `agency_id`, `trip_id`, `test_data`, `date_of_service`, `filing_deadline` |  |  |
| `agency`, `patient` | object | As in the batch, after fixes |
| `payer`, `other_payers` |  | Each has `position` (`P`, `S`, `T`), `insurance_type_code` when Medicare is second, and `subscriber`. For an accident also `claim_number` and `employer`. `billed_on` or `phone_denial` when it went first and sent no statement |
| `lines` | list | `hcpcs`, `modifiers`, `units`, `charge_cents` |
| `total_cents` | whole number |  |
| `trips` | list | Only when the claim holds several trips, first ride first: `trip_id`, `ambulance`, `authorization`, `claim_note` and `diagnosis_pointers` (places in `diagnoses`, from 1). Each of the `lines` then has a `trip_id`. The claim's own `trip_id` and `ambulance` are the first trip's |
| `diagnoses`, `authorization`, `pcs_note`, `accident` |  |  |
| `admitted_on` | date | The day the patient was admitted to a hospital, when `inpatient_stay` says that the trip was on a day of the stay |
| `patient_paid_cents` | whole number | What the patient paid toward this claim |
| `claim_note` | text | The one free note a claim carries. Never set together with `pcs_note` |
| `frequency_code`, `original_payer_claim_number` | text | `7` and the payer's number on a replacement. Left out on an original |
| `assignment_code`, `assigns_benefits`, `release_code` |  | Assignment and release answers as the 837P writes them |
| `ambulance` | object | `origin`, `destination`, `miles`, `weight_lb`, `transport_reason_code`, `condition_codes`, `patients_on_board`, `transported`, `emergency` (a 911 call or its equal, answered at once). Every line of an emergency carries the mark for it (SV109), and so does box 24C on paper, except for Medicare and Texas Medicaid. Some states deny an ambulance claim without it |
| `institutional` | object | Only on a hospital's claim: `bill_type`, `visit_type`, `point_of_origin`, `patient_status`, `attending_physician`. `agency` is then the hospital. `condition_codes` (list) holds `B2` for a critical access hospital with the only ambulance around. For Medicare after another insurer also the codes for that, `occurrence_codes` (list of `code` and `date`), `value_codes` (list of `code` and `amount_cents`) and `remarks` |

### File made

| Field | Type | Meaning |
|---|---|---|
| `file_name`, `control_number` | text | Each number is used once, ever |
| `claims` | list | `claim_id`, `set_control` and `batch_ref`, which tie replies back to claims |

### Send result

| Field | Type | Meaning |
|---|---|---|
| `report` | object | The full report |
| `files` | list | Files sent |
| `held_back` | list | With `first_claims`: ready claims that wait for the first ones. `agency_id`, `office_ally_payer_id`, `payer_name`, `claims` (how many) and `why` |

### File sent again

A send result, plus `kept`: the claims of that file that did not go again, each with `agency_id`, `trip_id`, `claim_id`, `reason` and `sources`.

### Correct result

A send result, plus:

| Field | Type | Meaning |
|---|---|---|
| `sent` | list | `corrected_claim_id`, `claim_id`, and `sent_as`: the claim it went out on. **When the payer changed, `sent_as` is a new number.** Give it to `payments` as one of the coverage's `claim_numbers`, or it cannot match the money |
| `not_sent` | list | `corrected_claim_id`, `claim_id` and `reason` |
| `warnings` | list of text | Claims that went out and may come back, and why |

### Reply

| Field | Type | Meaning |
|---|---|---|
| `file_name`, `kind`, `from` | text | `kind` is `999`, `277CA`, `TA1`, `file_summary`, `edi_status`, `835` or `unknown`. `from` is `clearinghouse` or `payer` |
| `office_ally_file_id` | text | From the file name |
| `outcomes` | list | One for each claim or file |
| `claim_id`, `interchange_control`, `group_control`, `set_control`, `batch_ref` | text | Whichever the reply gives |
| `status` | text | `received`, `accepted`, `rejected` or `unclear` |
| `codes` | list | `category`, `code`, `entity` |
| `errors` | list | 999 only: `segment`, `position`, `loop`, `element`, `code`, `value` |
| `payer_claim_number`, `message` | text |  |

### Poll result

| Field | Type | Meaning |
|---|---|---|
| `replies` | list | New replies, as above |
| `problems` | list of text | Files that could not be read or matched |
| `resent` | list | Corrected files sent |
| `summary` | object | `counts` by status, then `needs_person` and `no_answer_yet`. Each entry has `agency_id`, `trip_id`, `claim_id`, `reason`, `sources`, `file_by` and `charge_cents`. Those with no more than 14 days left to file (`hurry`) come first, then the largest charges. A claim is listed as silent after 24 hours. `refused_alike` groups the refused ones that need a person: `agency_id`, `office_ally_payer_id`, `payer_name`, `codes`, `claims` (how many, two or more), `example_claim_id` and `reason`. One cause, such as an enrollment that ran out, can stop hundreds |

### State file

| Field | Type | Meaning |
|---|---|---|
| `next_control` | whole number | The next file number |
| `claims` | map | By `claim_id`: `status`, `reason`, `sources` and `attempts` |
| `status` | text | `sending`, `sent`, `received`, `at_payer`, `accepted`, `rejected`, `needs_person` or `mailed` |
| `trip_ids` | list | On a claim that holds several trips. `trip_id` is the first |
| `attempts` | list | `file_name`, `set_control`, `batch_ref`, `sent_at`, `why`, `changes` (`field`, `before`, `after`), `corrected_claim_id` and `approved_by` when it corrects a claim the payer had decided, `answers` (`reply_file`, `kind`, `from`, `status`, `codes`, `errors`, `message`) and the `claim` as sent |
| `files` | map | By file name: `control_number`, `office_ally_file_id`, `claim_ids` |
| `replies` | map | Reply files already read |
| `reopened` | list | In `claims`: the corrections for which a request to reopen was written |
| `reply_sizes` | map | The size of each reply that could not be read, or that is plain text and may have been cut short. When the file has another size later, it is read again |
| `early_replies` | map | Reply files that came before the 999 that says which of our files they are about, and since when. After three days a person is told. If the 999 comes within 30 days, the reply is still put on the right claim |
| `log` | list | `at`, `claim_id`, `what` |

The state is saved before each upload and once at the end of each `poll`, not after every reply. Replies stay in the mailbox, so a poll that dies is simply read again.

The state file holds claim data. Keep it out of the repository. The `work` folder is already ignored.

## Claims on paper

`print` fills in the CMS-1500 (02/12). It prints only what goes in the boxes. **Print it on the red forms you buy, at 100% size.** Payers' scanners cannot read a copy of the form.

    go run ./cmd/claims print -align -office paper/office.example.json -out work/paper
    go run ./cmd/claims print -in batch.json -settings s.json -office paper/office.example.json -claim ID -out work/paper
    go run ./cmd/claims mailed -settings s.json -file work/paper/ID.json -approved-by "Pat Example"

1. Print `align.pdf` on one form. If it sits too far left or high, set `offset`.
2. Print the claim. Do by hand what `by_hand` lists: signatures, attachments, facts the record lacks.
3. Mail it, then run `mailed`. From then on `send` leaves the claim alone. Until then nothing is written down.

- **A claim already on its way is not printed.** One that was refused, or that waits for a person after a refusal, can be. If the payer says the mail never came, or Office Ally says the file never came, add `-not-received` to both commands.
- **Nothing is cut to fit.** A claim with something too long for its box is listed under `not_printed`. Only the name of the pickup or drop-off place may be shortened. Its address may not.
- **Medicare** wants the pickup ZIP code in box 23, so a claim that also has an authorization cannot go on paper, nor can trips from two ZIP codes together. Medicare takes paper only from agencies it lets off electronic claims, such as those with fewer than 10 full-time employees.
- **Texas Medicaid** gets the agency's taxonomy code beside each line, at most 28 lines, place of service 9, the earlier payer with the day of its answer in box 11, and the hospital in box 32. Its NPI goes in 32a, from the drop-off place's `npi`, or by hand.
- **Texas Medicaid after Original Medicare is always paper.** Medicare passes on by itself the claims it paid. Wait 45 days for that. What did not come through, and every trip Medicare denied, goes to Texas Medicaid on this form with Medicare's notice. Those trips are marked `paper_only`, and `print -claim paper-only` prints all that are not mailed yet. A trip Medicare denied as not needed waits until a judge has decided the appeal ([one question](#the-questions-screen) settles it). Texas Medicaid takes nothing after 365 days from the trip, and an appeal does not stop that clock. Claims after a Medicare Advantage plan still go by wire.
- **A hospital's claim** takes the UB-04. `print` writes `ID.txt` with the number of each box, its name and its value, and refuses what is too long for the box. Someone types it into the form or into the hospital's own billing program. The boxes and their sizes are from [chapter 25 of Medicare's claims manual](https://cms.gov/regulations-and-guidance/guidance/transmittals/2017downloads/r3709cp.pdf). `mailed` works the same way.
- **Accidents, stays and emergencies:** the accident's date is in box 14 (431) and box 15 (439), the day of admission in box 18, and a `Y` in box 24C on each line of an emergency. Medicare wants box 15 empty and does not read 24C, and Texas Medicaid uses 24C for checkups, so these two get box 14 only.
- More than six lines take more sheets, each with its page number. The total is on the last one.
- The payer's answer comes by mail or in a payment file. `status` counts mailed claims but does not chase them.

### Office

The file given to `-office`. [An example](paper/office.example.json).

| Field | Type | Meaning |
|---|---|---|
| `offset` | object | `right_hundredths` and `down_hundredths` move the print, in hundredths of an inch. Less than zero moves it left or up |
| `payers` | map | By `office_ally_payer_id`: where paper claims go. `name`, `street`, `second_line` (may be left out), `city`, `state`, `zip` |
| `agencies` | map | By `agency_id`: `phone`, and `signature_on_file`, which is `true` only when the billing office keeps the agency's signed letter that allows it. `name_on_form` is a name of at most 29 characters for box 33, for an agency whose name is longer. Use the one the payer has on record |

### Printed

| Field | Type | Meaning |
|---|---|---|
| `forms` | list | `claim_id`, `trip_id`, `sheets` (how many), `pdf` (the file to print) or, for a hospital's claim, `boxes` (the text that says what goes in each box of the UB-04), `form` (the file for `mailed`) and `by_hand` |
| `by_hand` | list of text | What a person must still write, sign or attach |
| `not_printed` | list | `claim_id` and `reason` |

The `form` file holds the `claim` as printed, `errors` (empty), and `pages`. Each page has `boxes`: the `box`, its `value`, and the `line` and `column` where it starts.

## The questions screen

Only questions a billing office can answer are asked: a plan's terms, two trips or one, a signer who shares a crew member's name, a nearer facility, what a first hospital lacked, what to do with a trip Medicare never covers, Texas Medicaid's emergency code, and whether its denial is final. **Facts about the ride are never filled in here.** They are listed apart, under Waiting on others, and belong on the trip record.

- An answer about a plan counts for every trip of that agency with that plan, between its two dates.
- What the trip record or the contract already says is never overruled.
- Every answer keeps who gave it, when, and what it rests on. Taking one back adds a line and deletes nothing. Claims already sent stay sent.
- If two people answer the same question, the second is told and nothing is overwritten.
- **Sign-in.** With `LM_ACCESS_KEYS` set to the key file of the `access` part, every request needs its pass. `trips.look` shows an agency's questions, `trips.work` answers them, and the name on an answer comes from the pass. Without it, people type their name, which proves nothing. Then use it only on your own computer with made-up data.

### Its addresses

All answers are JSON. Errors are `{"error": "words for the person"}`: 400 something is missing or wrong, 401 no pass, 404 not there or not yours, 409 someone got there first, 415 not JSON, 421 a name this server does not answer to. Lists take `agency_id`, `offset` and `limit` (at most 500). `X-Stale` is set when the newest batch file could not be read.

| Address | Gives |
|---|---|
| `GET /api/session` | `signed_in`, `name`, `agencies`, `may_answer` (list of `agency_id`) |
| `GET /api/questions` | `as_of`, `totals`, `total`, `questions` |
| `GET /api/questions/{question_id}` | The question, its first 50 `trips` and `past_answers` |
| `POST /api/try` | What an answer would do. Saves nothing |
| `POST /api/answers` | Saves an answer, and says what it did |
| `POST /api/answers/{answer_id}/take-back` | Takes `{"why": "wrong plan year"}` |
| `GET /api/answers` | `total` and `answers`, newest first |
| `GET /api/elsewhere` | `reasons`: what the other held trips wait for |
| `GET /healthz` | `{"ok": true, "part": "claims"}`, without a pass |

An answer to save, and what comes back. `last_answer_id` is the question's own `last_answer_id`, or empty. `answered_by` is only read without a sign-in.

```json
{ "question_id": "qb00186d4472ae08e", "value": { "yes": false }, "basis": "contract amendment 2, page 3", "from": "2026-01-01", "to": "", "last_answer_id": "", "answered_by": "R. Quill" }
```

```json
{
  "answer": { "answer_id": "a7kq2m4x9c3w8z5b1", "question_id": "qb00186d4472ae08e", "what": "pays_without_transport", "agency_id": "BAY", "office_ally_payer_id": "TESTMER", "payer_name": "Meridian Health Plan",
    "value": { "yes": false }, "basis": "contract amendment 2, page 3", "from": "2026-01-01", "answered_by": "R. Quill", "answered_on": "2026-12-30", "at": "2026-12-30T09:00:00-06:00" },
  "now_ready": 0, "now_closed": 12, "still_held": 0, "still_held_by": [], "other_trips_changed": 0
}
```

| `what` | `value` |
|---|---|
| `pays_without_transport`, `authorization_for_non_emergency`, `pcs_for_non_emergency` | `yes`: true or false |
| `letters_without_transport` | `text`: `none` or `pickup_twice` |
| `emergency_condition_code` | `text`: a code from Texas Medicaid's list |
| `medicare_never_covers` | `text`: `bill_for_denial` or `no_medicare_claim` |
| `shared_ride` | `text`: `gm` or `none` |
| `claim_form` | `text`: `professional` or `institutional` |
| `filing_limit_days` | `days`: 1 to 1100 |
| `claim_filing_code` | `text`: two letters or digits |
| `separate_trips` | `yes`: true for two trips, or `keep_trip_id` for the one that stays |
| `signer_is_not_crew`, `medicare_denial_is_final`, `liability_claim_withdrawn` | `yes`: true |
| `nearest_facility` | `text`: its name, and `loaded_miles` |
| `service_first_hospital_lacked` | `text` |

| Field | Meaning |
|---|---|
| `trips_waiting`, `trips_with_nothing_else` | Trips behind a question, and those that wait for nothing but it |
| `first_trip_date`, `file_by`, `hurry` | The earliest trip, the nearest filing deadline among them that can still be met, and whether it is within 14 days. Those questions come first. So does the question for a plan's filing limit when the earliest trip is more than 60 days old, because some plans give 90 days |
| `trips_waiting_on_answers` | In `totals`, beside `ready`, `held`, `not_billable` and `questions`: trips held only by questions on this screen |
| `still_held_by`, `reasons` | `rule`, `reason` with its numbers taken out, `trips`, `example_trip_id`, `a_question_here`. `file_by` is the nearest filing deadline among them, and the example is that trip. In `api/elsewhere` the reasons with a deadline within 14 days (`hurry`) come first |
| `question_id`, `agency_name` | The same question always has the same ID |
| `answer_id`, `answered_by`, `user_id`, `answered_on`, `at` | Who answered, and when. `user_id` comes from the pass |
| `withdrawn` | On an answer that was taken back: `by`, `user_id`, `at`, `why` |
| `now_ready`, `now_closed`, `now_on_paper`, `still_held`, `other_trips_changed` | What an answer did: trips that can be billed, trips with nothing to bill, trips that wait only for the printer, trips that still wait, and trips outside the question that changed |
| `worked_out` | In `trips`: how the claim is worked out so far, the text that `claims explain` prints |
| `also_held_by` | In `trips`: the other reasons a trip waits. The rest of a trip is `agency_id`, `trip_id`, `date_of_service`, `patient`, `from`, `to`, `pickup_time`, `dropoff_time`, `miles`, `crew`, `file_by`, `status` |

### Answer file

One line for each answer or withdrawal. Lines are only added, and each is on the disk before the screen says it is saved. It holds an `answer` as above, or `{"withdraw": "a7kq…", "taken_back": {"by": "R. Quill", "user_id": "", "at": "…", "why": "wrong plan year"}}`. It names trips but no patients. Keep it out of the repository all the same. The `work` folder is already ignored.

Its tests: `go test ./desk`, and in a real browser `go build -o claims ./cmd/claims && node test/desk.js`.

## The checks

| Check | What it does |
|---|---|
| `record` | Needs a real date, a ground ambulance and two crew members with levels. |
| `payer_order` | Drops coverage that was not active, counts a policy listed twice once, holds a trip with two different Medicare or Medicaid numbers, then puts payers in order: injury insurance, job plan or Medicare by the employer-size and kidney rules (a Medicare Advantage plan stands where Medicare would), Medicare supplement, TRICARE, Medicaid last. VA has [its own rule](#veterans-affairs-and-tricare). |
| `patient_identity` | Compares the claim with the payer's own answer. One different detail is corrected. Two or more hold the trip. Holds what cannot be true: an age over 120, a death before the trip, a stand-in for a name (Unknown, Test, John Doe) that the payer has not confirmed, a number in a name, a signature from the future |
| `level_of_service` | Works out the code from dispatch and care: A0428, A0429, A0426, A0427, A0433 or A0434. It never looks at price. |
| `origin_destination` | Gives the two letters, checks that Medicare covers the route, and checks the nearest facility and hospital or nursing facility stays. |
| `modifiers` | Origin and destination letters, QL for a death before loading, GM for shared rides, ET for Texas Medicaid emergencies, GY when Medicare is asked to refuse. |
| `mileage` | Loaded miles from the odometer or chart. Medicare rounds up to a tenth below 100 miles and to a whole mile from 100. A payer after Medicare gets the miles Medicare was billed. More than 250 miles is held for Medicare, which would deny it. Miles that would have taken more than 100 miles an hour, from `pickup_time` to `dropoff_time`, are held for every payer: often a decimal point is in the wrong place. So is a trip of a mile or more between one address and the same address |
| `medical_necessity` | Needs a charted reason why other transport was unsafe. |
| `pcs` | Who signed the physician certification, when, and what to do when nobody would. Medicare Advantage plans that want one are held to the same 60 days for repeating trips, unless the contract gives another number. |
| `signature` | Patient, representative, or the crew's statement with all of its proof. |
| `authorization` | Medicare's repeating trips, Texas Medicaid's non-emergency trips, and the plan's own terms. |
| `duplicate` | Stops a claim already sent, and two trips that look like one. With `join_texas_days`, puts a Texas Medicaid day on one claim: the trips wait for each other, and for another payer's answer on any of them, until 14 days before the filing deadline, and go to a person if they disagree on the patient, policy or signature. |
| `filing_deadline` | Medicare one calendar year, Texas Medicaid and the plans that run it 95 days, Texas plans 95 days, TRICARE one year, VA by [the kind of trip](#veterans-affairs-and-tricare), or the plan's contract. |
| `claim_data` | Everything else the 837P needs, including an earlier payer's payment that must add up. |

## Veterans Affairs and TRICARE

**Veterans Affairs** (`va`)

- **Approved in advance:** the approval goes on file as an authorization of kind `va`, and its number on the claim. VA alone is billed, even when the patient has Medicare. The limit used is 180 days.
- **Emergency, not approved:** the claim goes out, and the engine says that someone must tell VA within 72 hours. It gives 30 days to file, the shortest of VA's limits. When those have passed it gives 90 days from the trip. After that a person has to prove that the two years for service-connected conditions apply.
- **Not an emergency, not approved:** held. VA will not pay for it.
- **Another payer as well, and no approval:** held, because the order depends on whether the condition is service-connected. Put the right payer first and say how you know in `payer_order_proof`.
- The member ID is VA's own number, 10 digits, a V and 6 digits, or the Social Security number. VA also wants the trip report, which goes separately.

**TRICARE** (`tricare`)

- It pays after every other payer except Medicaid, and nothing for a work injury that workers' compensation covers.
- It follows Medicare on miles, and pays only as far as the closest hospital able to give the care, unless the trip went to a military hospital.
- Whether a non-emergency trip needs approval comes from the contractor's list, entered under `contract` as for any plan.
- **It pays for [care without a transport](#care-without-a-transport)**, which Medicare does not.

## Ambulances a hospital owns

Medicare wants the hospital's own claim for these trips: the 837I, with the hospital's NPI. The engine makes it when `institution_based` is true and `institution` is filled in.

- Every line has revenue code 0540, and QN after the origin and destination letters, or QM when the ambulance only works for the hospital.
- The pickup ZIP code goes in value code A0. The number of patients goes in value code 32, in place of GM.
- A planned trip names the attending physician, with an NPI. Medicare refuses an emergency that names one.
- The mileage, certification and signature rules are the same as for other agencies.
- **Texas Medicaid** wants the ambulance claim (837P) even so. For other payers the engine asks once for each plan.
- Hospital claims go in files of their own, with `837I` in the name. `write` then makes two files and prints both.
- **Medicare after another insurer** (a job's health plan, no-fault, liability or workers' compensation): the claim carries what the insurer paid as a value code (12, 13, 14, 15, 43 or 47), what the contract allows as value code 44, and condition code 77 when nothing is left to pay. If the insurer paid nothing, it says when and why (occurrence code 24 and the remarks). The insurer's reasons go on the claim and not on its lines. An answer with any other reason than a deductible, a copay, a contract discount, no coverage or used-up benefits goes to a person.
- **A correction** (`correct`) goes to Medicare as a replacement, bill type xx7, with Medicare's number for the claim and the one code that says why: D1 when the miles change, D2 when the level or the modifiers do, and D9 with words for anything else. Medicare changes a member number only after the hospital cancels the claim, which a person must do. An agency that bills for itself has to [ask Medicare to reopen the claim](#a-mistake-on-a-claim-medicare-has-decided).
- **A claim that only asks for Medicare's refusal** has condition code 21, bill type xx0 and every charge as not covered, in place of GY.
- **Still done by a person:** claims to any other second payer, work accidents without an insurer's answer, and care without a transport.
- **On paper** it goes on the UB-04. The program does not print on that form, because the drawing with the exact places is sold. `print` writes a text instead that says what goes in each box ([Claims on paper](#claims-on-paper)).

If the same hospital also treated the patient that day, its billing office may have to put the trip on the claim for the visit. The engine says so on every such claim and cannot check it.

## Insurers that keep silent

Texas Medicaid pays last, and wants to see what the other insurer said. Two ways lead around an insurer that sends nothing:

- **110 days of silence.** Put `billed_on` on that payer. From day 110 the trip goes to Texas Medicaid, on paper, with a statement of the day the insurer was billed. The claim has to arrive within 365 days of the trip.
- **A denial by phone.** Put `phone_denial` on that payer, with who said it, when and why, and its `payer_phone` and `payer_address`. The claim goes out in a file at once. The 95 days run from the call.

Neither works for Medicare or a Medicare Advantage plan.

Such an insurer answered no lines, so Texas Medicaid gets the claim it would have got alone: with oxygen, supplies, an extra attendant and waiting time, and with the miles only to the nearer place.

**Other days Texas Medicaid counts from:** a new agency's enrollment (`texas_medicaid_enrolled_on`), and the day Medicaid was added for the patient (`eligibility_added_date`). Both end 365 days after the trip. An agency outside Texas has 365 days.

## Medicare after other insurers

- **The charge for the miles stays what the first insurer was billed**, also when Medicare counts them another way (whole miles from 100 on).
- **Miles past the nearest place.** The first insurer was billed for all of them in one line, and Medicare covers only the miles to the nearer place. The trip is held until a person writes that insurer's answer for the miles as two lines, one after the other: `A0425` for the miles Medicare covers and `A0888` for the rest. The hold gives both amounts. How much of the payment belongs to each is not something the engine can know.
- **An insurer for an accident that keeps silent.** Give `billed_on` for the no-fault or workers' compensation insurer. After 120 days Medicare is billed as the second payer, with $0.00 paid by the first and the day of the accident. Medicare pays on the condition that it gets the money back: if the insurer pays later, repay Medicare within 60 days. A health plan's silence never opens Medicare.
- **Liability insurance.** The agency must choose. It may keep its claim or lien against the liability insurer, or bill Medicare, and not both. After 120 days a note says so, and once the claim to the insurer is out, the questions screen asks. Medicare is billed when a person has answered `liability_claim_withdrawn`.
- **Two insurers before Medicare.** Medicare takes that only on paper, with both answers attached. The trip says `paper_only`.
- **Reasons Medicare refuses.** Since July 6, 2026 Medicare Part B refuses a claim by itself when the first insurer's answer has one of 31 reasons, such as 18 (duplicate) or 97 (part of another service). The engine holds the trip until that is settled with the insurer.
- Medicare wants the first insurer's address. Give `payer_address`.

## Texas Medicaid run by a health plan

Most people on Texas Medicaid have a health plan (STAR, STAR+PLUS, STAR Kids, STAR Health, CHIP), and the plan gets the claim. Use `other_medicaid` with `texas_medicaid_plan`. The state sets the terms, so nobody has to type in a contract:

- **95 days to file**, from the trip, from an earlier insurer's answer, or from the day Medicaid was added.
- **No authorization for an emergency.** The state forbids plans to ask for one. A hospital transfer counts as an emergency when the first hospital lacked the care: fill in `service_first_hospital_lacked`.
- **A planned trip needs the plan's approval**, asked for by the physician or the facility. No separate certification is needed.
- ET for an emergency, and GM with the other patients' names, as for Texas Medicaid.
- **A patient who also has Medicare** is different. Texas Medicaid itself then pays the ambulance share, and the engine asks for `texas_medicaid` in place of the plan.

A term in the plan's `contract` goes before these.

## Texas Medicaid's emergency codes

Texas Medicaid denies an emergency claim that has none of its 198 emergency condition codes among the diagnoses. Common ambulance diagnoses are not on the list, such as a hip fracture or a stroke. The list has general ones instead, such as pain, fever or a change in how awake the patient is.

When the crew charted a symptom that is on the list (`symptoms`), it goes on the claim, and nobody is asked. Otherwise the engine writes "Expect a denial" in the notes and names close codes. With `want_emergency_codes` set to `true` on the batch, it holds the trip and asks for the code. **Turn that on once somebody can answer.** Only a code the chart supports may go on the claim. The engine never picks one.

## Texas Medicaid treated at the scene, or taken elsewhere

After a 911 call answered at once, Texas Medicaid and the plans that run it also pay when the patient does not go to an emergency room.

- **Treated at the scene** under a physician, a physician assistant or a nurse practitioner who works with the agency: fill in `treatment_in_place` and leave `outcome` at `no_transport`. The claim has the emergency code for the care given, with W as the destination, and no miles. With telehealth it also has Q3014.
- **Taken to urgent care, a community mental health center, a federally qualified health center or a doctor's office**: the claim has the letter U, C, F or O. The agency needs an arrangement with the place made beforehand.

## Supplies, oxygen and other extra lines

Texas Medicaid pays these by themselves, once for each trip. Medicare counts them in the ride. The agency's `prices_cents` must have a price for each code. Without one the ride is billed alone, and a note says what was left out.

| Code | What | Billed when |
|---|---|---|
| A0382, A0398 | Disposable supplies, on a BLS or ALS ride | The crew charted them, or gave a drug into a vein or oxygen. Not on a specialty care ride |
| A0422 | Oxygen | The crew charted it, or it is among the drugs given |
| A0424 | Extra attendant | The record says why the crew could not do it alone. On a planned trip the approval must cover the attendant |
| A0888 | Miles past the nearest place able to give the care, for Medicare only | A person entered the nearer place and its miles. The line carries GY: Medicare refuses it and leaves the charge to the patient |
| A0420 | Waiting, in half-hours, two at most | More than 30 minutes, with a reason that fits in the claim note, by an agency that charges every patient for it, and for no more than the price of the ride |

- `disposable_supplies_used` and `oxygen_given` go before what the drugs suggest, both ways.
- Plans that run Texas Medicaid are billed the same way. Other plans get only the codes their contract lists in `separate_lines`.
- The next payer gets the same lines, because its claim has to match the first payer's answer.
- **Programs that read a claim must expect more than two lines.** In September 2018 Texas Medicaid set $18.69 for supplies, $14.37 for oxygen, $25.02 for an attendant and $10.07 for a half-hour. `rulebook` has the prices in force.

## Work accidents and car crashes

`accidents` finds out who has to pay. This part writes the bill.

- **The insurer's number for the accident** (`claim_number`) goes on the claim for `workers_comp`, `auto_no_fault` and `liability`: REF Y4 in the file, box 11b on paper.
- **Hurt at work:** with `employer` filled in, the employer is the policy holder and the patient is the employee, as these insurers expect.

**Texas workers' compensation** (`texas_regulated_plan` on a `workers_comp` payer) needs no contract:

- 95 days from the trip, whoever was billed before. A bill without the employer's name and address counts as not sent, so the trip is held for them.
- `member_id` is the patient's Social Security number. When the patient has none, the bill goes on paper (`paper_only`).
- Without the insurer's claim number the file says UNKNOWN, and a note asks for the number.
- No physician certification is needed, and no rule was found that a ride must be approved beforehand.
- The state has no fixed price for a ground ambulance. The insurer owes a fair and reasonable amount.

Insurers of other states and of the Federal government have other rules. Leave `texas_regulated_plan` out for them, and the engine asks for the terms.

## Trips Medicare never covers

Medicare pays for no ride to a doctor's office, for example. The next payer may still pay, and first wants to see that Medicare refused. The engine asks once for each trip:

- **`bill_for_denial`**: Medicare gets the claim with modifier GY on every line. No certification or authorization is needed for that. Medicare refuses it and leaves the charge to the patient (PR 96), and the next payer is billed for the same miles. A hospital says it with condition code 21 and not with GY.
- **`no_medicare_claim`**: the trip is marked `not_billable`. The agency may charge the patient, and needs no advance notice (ABN) for it.

The same two answers settle a trip whose chart gives no reason why a wheelchair van would not have done. The engine never offers them there, because the crew may only have left the reason out. Write the answer on the trip.

If the record is put right later and shows a covered trip, the answer no longer counts, and Medicare is billed as usual. A hospital's own ambulance does this with condition code 21, and a person bills it.

## Care without a transport

The crew treats the patient, and nobody is taken anywhere. Medicare and VA pay only for rides, and Texas Medicaid pays only for [treatment under a clinician](#texas-medicaid-treated-at-the-scene-or-taken-elsewhere). TRICARE and some plans pay for this. The engine writes one line, A0998, at the agency's own price and without miles, when:

- the payer is TRICARE, or its contract says `pays_without_transport`;
- the chart shows care, and `no_transport_reason` says that the patient refused the ride or was stable;
- for TRICARE, the agency bills every patient for such calls, not only those with TRICARE;
- `letters_without_transport` says how the payer wants the origin and destination letters. Some refuse the claim with them, others without. It is asked once for each plan.

Medicare and the others that pay for rides alone are passed over. Some plans want Medicare's refusal first. Say so with `medicare_denial_first` in that plan's contract: Medicare then gets A0998 with GY, and the plan is billed once Medicare has refused. When another plan comes first and does not pay, or has already answered, a person bills it.

`lines[].modifiers` can be empty on these claims. **Programs that read a claim must not expect one.**

## Sending, replies and corrections

1. `send` writes each claim down as `sending` before the upload starts. If the connection drops partway, the claim stops for a person. It is never sent again by itself, because it may have arrived.
2. Each claim gets its own transaction set, so one bad claim cannot sink the others in a file.
3. `poll` reads new files in `outbound` and never deletes any. A damaged or unknown file is reported, not guessed at.
4. A refused claim is corrected without a person only when **all** of these are true:
   - the reply is a 277CA with a standard code on the list below. Office Ally's text reports alone never lead to a correction;
   - today's trip records pass every check and now give a different value for the refused part;
   - nothing else on the claim changed;
   - the same version was not refused before, and the claim has been sent fewer than three times.
5. A corrected claim keeps its `claim_id` and goes as an original (frequency 1), since a refused claim never entered the payer's system. A refused replacement goes again as a replacement.
6. A claim the payer **decided** is a different matter. `correct` and `add-trips` send it again only for a named person, once for each correction. When a Medicare Advantage plan answered first, Texas Medicaid takes a second version only on paper, so neither sends it. A payer's number that already went out on a replacement is refused for 30 days, or until `send_by` comes close: a payer gives the replaced claim a new number, and the old one is refused.
7. A file nobody answers can be sent again with `release -file`, after Office Ally says it never came. If the first copy turns up later and the payer accepts both, the claim stops for a person.

| Code | May change only |
|---|---|
| 157, 158, 164, 504, 505 | Sex, birth date, member number, last name, first name |
| 252 | Authorization number |
| 254, 255 | Diagnosis codes |
| 453, 454, 476, 178, 400 | Service lines and total |
| 500 to 503 | ZIP, state, city, street |
| TA1 note 025 | Nothing. The file number was used before, so the same claim goes in a new file |

Any other code, a 999 format error, a possible duplicate, a late filing, or replies that disagree all go to a person.

## A mistake on a claim Medicare has decided

An agency that bills for itself cannot send Medicare a corrected claim. What to do depends on Medicare's answer:

| Medicare's answer | What to do |
|---|---|
| It could not process the claim (remark MA130, no appeal rights) | Put the record right and send a new claim: `correct` with `appeal_rights: false` |
| It decided the claim, and the claim had a small mistake | Ask Medicare to reopen it: `reopen`. A new claim would come back as a duplicate |
| It decided the claim, and you disagree with the decision | Appeal. `packets` writes those letters |

`reopen` writes a letter for each correction with the lines as they were sent and as they should be. The trip record must already be right, and nothing else on the claim may have changed. `by_hand` lists what a person must add. Medicare takes such a request within a year of its decision, and later only for a good reason. When `appeal_rights` is left out, `correct` sends a new claim as before and puts a warning in `warnings`.

### Requests to reopen

| Field | Meaning |
|---|---|
| `requests` | `corrected_claim_id`, `claim_id`, `trip_id`, `send_by` (a year after `decided_on`), `text` (the letter), `file` (where it is) and `by_hand` |
| `not_written` | `corrected_claim_id`, `claim_id` and `reason` |

## When a payer says it came too late

`proof` lists every sending of a claim and every answer to it, with the day, the payer's number for the claim and the reply's own words. A refused sending does not count as filed. The page goes with the appeal, beside the payer's own acceptance report.

| Field | Meaning |
|---|---|
| `verdict` | `in_time` or `too_late`: the payer itself accepted the claim, by the last day or after it. `not_from_payer`: only Office Ally confirmed it, and many payers want their own report. `none`: nobody did |
| `first_sent`, `clearinghouse_took_it`, `payer_took_it` | When it was first sent, and the first days on which each accepted it |
| `file_by` | The last day to file, as this program counts it |
| `payer_claim_number` | The payer's number for the claim |
| `text`, `file` | The page, and where it is |

The state keeps `on`, `by`, `payer_claim_number` and `as_received` of each reply for this. Replies read before 2026-12-31 do not have them.

## Office Ally

The connector follows Office Ally's 837P guide: host `ftp10.officeally.com`, port 22, claim files into `inbound`, replies from `outbound`, `837P` in every file name, and `OATEST` in every test name. Without `OATEST`, Office Ally treats a test as real. The 999 and 277CA files come only if you ask Office Ally to turn them on. Without them, this engine can show refusals but cannot correct them.

Before anyone goes live: get Office Ally's host key from Office Ally itself, compare it with what `connect` shows, send test files and have Office Ally confirm them, settle every item under Not verified that applies, and have a certified coder and a compliance person review the rules.

## Not verified

These could not be confirmed from an official page. The engine takes the careful path on each.

| ID | Not verified | What the engine does instead |
|---|---|---|
| U01 | The X12 implementation guides (TR3) for the 837P, 999 and 277CA are sold by X12 and were not read. | The 837P follows CMS's published edit list and Office Ally's guide. The files pass the open-source checker pyx12, but not yet a certified X12 validator. |
| U02 | Medicare Advantage rules for PCS, signatures, mileage rounding, authorization and deadlines. | Holds unless the plan's own contract terms are entered under payers[].contract. A plan that wants a certification is held to Medicare's 60 days for repeating trips, because 42 CFR 422.101(b)(2) ties these plans to Medicare's coverage conditions. Enter pcs_days_for_repeating_trips if the contract says otherwise. |
| U03 | Commercial, auto, liability, workers' compensation and other-state Medicaid rules, apart from the Texas 95-day limit. | Holds unless the terms are entered under payers[].contract. |
| U04 | Which procedures each State reserves for ALS staff. | Uses each agency's own als_procedures and bls_procedures lists. A procedure on neither list holds the trip. |
| U05 | Whether Novitas, Medicare's contractor for Texas, wants the miles past the nearest facility the way another contractor (Noridian) prints it: A0888 with the letters and GY, next to A0425. The manual says it for hospitals. | Holds the trip until a named person enters the nearer facility and its miles. Then it bills those miles, and the rest as A0888 with GY if the agency has a price for A0888. |
| U06 | The modifier letter for an emergency center that belongs to no hospital, of which Texas has many, and for the public health emergency destinations. No page names the letter for a critical access hospital or a rural emergency hospital either, but the regulation lists both with hospitals. | Uses H for both kinds of hospital. Uses D for the emergency center, says so, and treats a ride there as one Medicare does not cover. Holds the rest. |
| U07 | Whether a trip to a transfer point is covered when another ground ambulance takes over there. The manual settles it only for an air ambulance. | Bills to the transfer point when an air ambulance took over. Holds the others for a person. |
| U08 | How far charted miles may differ from the map. | Compares only when the agency sets map_tolerance_percent, and says it is the agency's own limit. |
| U09 | Mileage rounding for any payer other than Medicare. Texas Medicaid says only to bill the actual miles. | Sends the recorded miles when they have at most one decimal. Holds when they have more. |
| U10 | Where on the 837P to say that the PCS is on file. The regulation requires it but does not name the field. | Puts it in the claim note, NTE with code CER. Ask the Medicare contractor before going live. |
| U11 | PCS for a patient who lives at home and is under a physician's direct care. The regulation covers facility residents and patients with no direct physician care. | Asks for the PCS. |
| U12 | Which holidays move the Texas Medicaid deadline after 2027. Its manual lists those of 2026, and its calendar for 2027 was read in part, in a search service's excerpts. | Uses the same holidays in other years: New Year, Martin Luther King Jr. Day, Presidents' Day, Memorial Day, June 19, July 4, Labor Day, Columbus Day, Veterans Day, Thanksgiving and the day after, and December 24 to 26. A holiday on a weekend is not moved, but for July 4 on a Sunday. 77 days from the calendars of 2024 to 2027 come out the same. |
| U13 | Order of two plans of the same kind when the record does not settle it: two plans of the patient's own from two jobs, or two parents' plans for a child. | Puts the patient's own plan before one through somebody else, and a plan from a current job before a retiree's (28 TAC 3.3507). Holds otherwise, unless payer_order_proof says how the order was confirmed. |
| U14 | The claim filing code for Medicare Advantage and other plans. | Holds unless claim_filing_code is entered. Medicare uses MB, which CMS requires. |
| U15 | The published meanings of the ambulance condition codes (CRC) and transport reason codes (CR104). CMS lists the allowed values only. | Uses the meanings printed in public X12 code tables. Confirm them against the licensed guide. |
| U16 | Whether Texas Medicaid wants ET before or after the origin and destination letters. | Puts the origin and destination letters first. |
| U17 | Whether TMHP reads the electronic claim note for what the paper form asks in Block 19. Its manual says that the first 40 characters of the comment on an ambulance claim are read (6.2.3), and not which words it looks for. | Keeps the note within 40 characters, or sends the claim to paper. For a death before loading the note gives the day and time, and the modifier is Medicare's QL. |
| U18 | Patient signature rules for payers other than Medicare. | Does not check the signature rule. It still needs the assignment and release answers that the 837P carries. |
| U19 | Office Ally's own error code numbers and the section headings inside its text reports. | Shows the text to a person. Never corrects a claim from it. |
| U20 | Whether Office Ally's inbound folder accepts a temporary name followed by a rename, and Office Ally's SSH host key. | Uploads under the final name and checks the size. Refuses to connect without a host key that a person entered. |
| U21 | Which 277CA identifiers Office Ally returns for a claim sent twice under one claim_id. | Matches the file number first. If two sends could match, a person decides. |
| U22 | Whether a diagnosis or ZIP code is real after the lists end: September 30, 2027 for diagnoses and the end of 2027 for ZIP codes. CMS brings out new ones every quarter or year. | Checks both against the lists up to those days. After them it checks only how the code is written. The coding part builds the lists. |
| U23 | Order among auto, liability and workers' compensation when more than one applies. | Holds unless payer_order_proof says how the order was confirmed. |
| U24 | Whether a form that a representative signed before the trip covers later trips. Medicare says that a statement on file lasts until the patient or the representative takes it back, but it also wants to know why the patient could not sign that day. | Holds the trip. A form the patient signed counts when it says that it covers later trips. |
| U25 | Whether Texas Medicaid ever wants its own authorization after Medicare or a Medicare Advantage plan has covered the trip. The handbook asks for one in case Medicare denies, and has a separate line for STAR+PLUS. | Does not ask once the first payer has covered every line, unless star_plus is marked. Asks after a denial. |
| U26 | What each commercial, auto, liability and workers' compensation payer wants on its paper forms beyond the national instructions, and where it wants them mailed. | Follows the national instructions. Prints nothing without a mailing address that a person entered. |
| U27 | Which of VA and the patient's other coverage to bill first when VA did not approve the trip. It depends on whether VA treats the condition as service-connected. | Holds unless payer_order_proof says how the order was confirmed. The payer listed first is then billed first. |
| U28 | Whether the 180 days the law gives for care that VA approved also cover ambulance trips, and how VA wants miles rounded. | Uses 180 days and says so. Sends the recorded miles when they have at most one decimal. |
| U29 | The newest TRICARE ambulance pages. TRICARE's manual site refused our reader, so older editions were read through a search service. | Uses the federal regulation for payer order, deadline and the closest facility. Uses the older manuals for miles, military hospitals and care without a transport. |
| U30 | How each payer wants a call without a transport billed (A0998): with which letters, and whether it wants an earlier payer's refusal first. Published policies disagree. | Asks for the letters once per plan. Passes over Medicare, Texas Medicaid and VA, which pay for rides only. Holds when any other payer comes first. |
| U31 | How to attach a Medicare Advantage plan's explanation of benefits to a Texas Medicaid claim through Office Ally. Texas Medicaid's guide asks for an electronic attachment (275). | Sends the claim without it and says so. |
| U32 | Office Ally's payer IDs for hospital claims, which can differ from those for ambulance claims. | Uses the payer ID on the trip. Check it against the institutional column of Office Ally's payer list. |
| U33 | The hospital claim beyond Medicare's ambulance chapter: the national code book (NUBC) is sold and was not read. That covers visit type, point of origin and patient status, accidents, and a hospital that is the second payer's biller. | Takes the codes from the hospital's own billing office. Holds work accidents that no insurance covers, claims to anybody but Medicare after another payer, and care without a transport. |
| U34 | Whether every health plan that runs Texas Medicaid wants the same ambulance modifiers and authorizations as Texas Medicaid itself. The state binds them all to its filing times and to paying emergencies without authorization. The policy on planned trips is one plan's, and the list of modifiers is another's. | Bills them all like Texas Medicaid: ET for an emergency, GM and the other patients' names, and an authorization for a planned trip. The plan's contract can say otherwise about the authorization, the certification and the days to file. |
| U35 | What Texas Medicaid wants as the charge on Q3014, which it calls informational, when treatment in place was by telehealth. | Uses the agency's price for Q3014, or no charge when it has none. |
| U36 | How long a Medicare Advantage plan must give an agency it has no contract with. UnitedHealthcare's 2026 guide says such plans have to allow 365 days from the service. No CMS page that says so was found. | Uses 365 days when the coverage says no_contract. A limit under the plan's contract goes first. |
| U37 | Whether a planned ambulance ride needs an authorization under Texas workers' compensation. The Division's list (28 TAC 134.600(p)) names no ambulance, but it takes in care that the treatment guidelines do not address. | Does not ask for one, and says so in a note on a planned ride. An authorization on file goes on the claim. |
| U38 | Whether Office Ally passes a work accident claim on to Texas insurers with the employer as the policy holder and the insurer's claim number in the patient's part (REF Y4). The X12 guide for these claims is sold and was not read. The outside checker accepts the file. | Writes them that way, and UNKNOWN when nobody knows the claim number, as Texas asks. |
| U39 | How an electronic claim tells Texas Medicaid that another insurer has not answered in 110 days. The guide to claim files has places for a payment, a denial and a denial by phone, and none for silence. | Puts such a claim on paper, with a statement of the day the insurer was billed. |
| U40 | A hospital's claim to Medicare after another insurer: which occurrence code a no-fault or liability insurer gets (02 and 03 here), that the insurer's reasons go on the claim and not on its lines, and the two-letter remarks codes when it paid nothing. Two of Medicare's contractors publish slightly different tables. | Writes value codes 12, 13, 14, 15, 43 or 47, 44, occurrence codes 02, 03, 04, 24 and 33 and condition codes 02, 06 and 77 from the answer. Holds every reason outside a short list, money taken back, and more than one earlier insurer. Ask the Medicare contractor to look at the first such claim. |
| U41 | Which reason code belongs on a claim to Medicare when the first insurer has not answered in 120 days. The claim has to add up, so it needs one. Novitas, the contractor for Texas, says to choose the code that fits best. | Writes OA 192 for the whole charge, $0.00 paid, and the day the 120 days were over as the day of the answer. The claim note says that nobody answered. Ask Novitas which code it wants. |

## Still open

- **A policy holder who is not the patient.** The guide to claim files wants the holder's address, birth date and sex only when the holder is the patient ([Stedi's copy of the guide's rules](https://www.stedi.com/edi/hipaa/transaction-set/837-Q1), loop 2010BA). The file still sends them for a child or a spouse, because the made-up payers in `world` look a child up by them (`read837`: `DMG` after `NM1*IL`). When `world` also takes them from the patient (`DMG` after `NM1*QC`), set `HolderDetails` in `x12/write.go` to false. The outside checker takes the file both ways.
- **Two Texas Medicaid trips on one day** go on one claim only with `join_texas_days`, which `app` turns on. A trip found after the day's claim was sent waits until Texas Medicaid has decided that claim. Then a person sends both with `add-trips`. `correct` can change one trip of such a claim when the change names its `trip_id`. A change of payer for a whole day is still done by hand.
- **The questions screen stands by itself.** `app` does not show it or use its answers yet, and the sign-in part does not list its addresses. `desk.Routes()` lists them, and `(*desk.Answers).Apply` puts the answers on a batch.

### What the other parts can hand over

`claims` can use each of these today. Looked up in `app`'s code on 2026-12-31, 5 a.m.: none of them is passed on yet, except where the table says so. Without one, the trip waits for a person, goes to paper by hand, or earns less.

| Field | On | What it does |
|---|---|---|
| `payer_address`, `payer_phone` | a payer that goes first | Medicare and Texas Medicaid want them on the second claim |
| `phone_denial` | a payer | Texas Medicaid takes a no by phone in place of a letter |
| `no_contract` | a Medicare Advantage plan | Bills on Medicare's terms and stops asking for a contract |
| `texas_medicaid_enrolled_on` | the agency | The 95 days start on that day. `app` already passes on the same day for a patient, `eligibility_added_date` |
| `extras`, and prices for A0382, A0398, A0420, A0422 and A0424 | the trip, the agency | Texas Medicaid pays supplies, oxygen, waiting and an extra attendant by themselves. `payments` and `compliance` must learn the lines first |
| a price for A0888 | the agency | Miles past the nearest hospital get a line that the patient or the next payer can be billed for |
| `treatment_in_place` | the trip | Texas Medicaid pays care at the scene without a ride |
| `name_on_form` | the office | A short name for box 33 when the agency's name is too long |
| `critical_access_hospital`, `rural_emergency_hospital`, `freestanding_emergency_center` | the kind of a place | Small hospitals count as hospitals. A ride to an emergency center that belongs to no hospital is not covered by Medicare |
| `only_ambulance_within_35_miles` | a critical access hospital's `institution` | Medicare pays 101% of cost |
| `patient_paid_cents` | the trip | The claim says what the patient has paid. For Medicaid the engine says to give it back. `app` knows the amount |
| `inpatient_stay` | the trip | The day of admission goes on the claim, as the guide to claim files wants |
| `appeal_rights`, `decided_on` | a correction from `payments` | Whether Medicare decided the claim or could not process it (MA130). Without it a claim that Medicare has decided goes out again as a new one, and comes back as a duplicate |
| `liability_claim_withdrawn` | an answer on the trip | Medicare may be billed in place of a liability insurer |
| `Runner.FirstClaims` | the program | A few claims to each payer first (`first_claims`) |
| `Runner.Proof`, `Runner.Reopen`, `Runner.ReleaseAlike` | the program | The page that shows when a claim was filed, the request to Medicare to reopen a claim, and sending again everything that was refused for one reason |

## Sources

Read on 2026-12-30. Rules change, so check them again before relying on them.

**January 1, 2027** changes nothing that this engine does. Looked up on 2026-12-31:

- Medicare's rule for 2027 only moves the end of the temporary add-ons to December 31, 2027 ([CMS](https://www.cms.gov/ambulance-news-announcements)). The add-ons and the new rates matter to the part that knows prices.
- No ambulance code is new, changed or gone ([AAPC](https://www.aapc.com/blog/94568-2027-hcpcs-level-ii-update-key-changes-coders-need-to-know/)). None of the five new modifiers is about ambulances.
- Medicaid may pay for at most two months before an application, down from three. That matters when coverage is looked up, not when a claim is written.

| ID | Source | Part |
|---|---|---|
| `999-codes` | [CMS Encounter Data Submission guide, Appendix 4B, 999 acknowledgement](https://www.hhs.gov/guidance/sites/default/files/hhs-guidance-documents/Appendix_4B_Ack_Report_999_20190321.pdf) | IK5, AK9 |
| `assignment` | [42 CFR 414.610, Basis of payment](https://www.ecfr.gov/current/title-42/section-414.610) | (b) |
| `cah-ambulance` | [CMS Transmittal 2102: ambulances of critical access hospitals (Claims Processing Manual, chapter 4, 250.5)](https://cms.gov/regulations-and-guidance/guidance/transmittals/downloads/r2102cp.pdf) | condition code B2 |
| `comp-approval` | [28 TAC 134.600, Preauthorization of health care](https://texasworker.com/admin_code/134-600/) | (p) |
| `comp-deadline` | [28 TAC 133.20, Medical Bill Submission by Health Care Provider (Texas workers' compensation)](https://www.law.cornell.edu/regulations/texas/28-Tex-Admin-Code-SS-133-20) | (b) |
| `comp-electronic` | [28 TAC 133.502, Electronic Medical Billing Supplemental Data Requirements](https://regulations.justia.com/states/texas/title-28/part-2/chapter-133/subchapter-g/section-133-502) | (a) |
| `comp-fee` | [Texas DWC medical fee dispute decision M4-25-0536, June 13, 2025 (ground ambulance)](https://www.tdi.texas.gov/medcases/medfee25/m4250536.pdf) | Findings |
| `comp-form` | [28 TAC 133.10, Required Billing Forms/Formats (Texas workers' compensation)](https://www.law.cornell.edu/regulations/texas/28-Tex-Admin-Code-SS-133-10) | (f)(1) |
| `deadline-feb29` | [Medicare Claims Processing Manual, chapter 1](https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/clm104c01.pdf) | 70.1 and 70.3 |
| `deadline-medicare` | [42 CFR 424.44, Time limits for filing claims](https://www.ecfr.gov/current/title-42/section-424.44) | (a), (b) and (c) |
| `deadline-tx-medicaid` | [1 Tex. Admin. Code 354.1003](https://www.law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-354-1003) | (a) and (d) |
| `deadline-tx-plans` | [28 Tex. Admin. Code 21.2806](https://www.law.cornell.edu/regulations/texas/28-Tex-Admin-Code-SS-21-2806) | (a) |
| `death` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30.2.1 D and 30.2.4 (modifier QL) |
| `diagnosis` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30.1.2 (diagnosis code) |
| `duplicates` | [Medicare Claims Processing Manual, chapter 1](https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/clm104c01.pdf) | 120.2 B and 120.3 |
| `edits` | [CMS Transmittal 1947, 837P 005010X222A1 edits](https://www.cms.gov/regulations-and-guidance/guidance/transmittals/2017downloads/r1947otn.pdf) | the edit for this field |
| `emergency-mark` | [Colorado, Emergency Medical Transportation Billing Manual](https://hcpf.colorado.gov/emt-manual) | EMG indicator |
| `external-cause` | [ICD-10-CM Official Guidelines for Coding and Reporting, FY 2027](https://ftp.cdc.gov/pub/Health_Statistics/NCHS/Publications/ICD10CM/2027/ICD-10-CM-October-1-2026-FY27-Guidelines.pdf) | I.C.20.a.6 |
| `form` | [NUCC, 1500 Claim Form Reference Instruction Manual, version 12.0, July 2024](https://www.nucc.org/images/stories/PDF/1500_claim_form_instruction_manual_2024_07-v12.pdf) | Items 1 to 33 |
| `form-medicare` | [Medicare Claims Processing Manual, chapter 26](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c26pdf.pdf) | 10.2 to 10.4 and 30 |
| `form-pickup-zip` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30.1.2 |
| `form-texas` | [Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/1_06_claims_filing.pdf) | 6.5 |
| `ground-to-air` | [Medicare Benefit Policy Manual, chapter 10](https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/bp102c10.pdf) | 10.5 B |
| `gy` | [CMS Transmittal 1003 (One-Time Notification), Change Request 7489, effective January 1, 2012](https://www.cms.gov/regulations-and-guidance/guidance/transmittals/downloads/r1003otn.pdf) | All |
| `icd-guidelines` | [ICD-10-CM Official Guidelines for Coding and Reporting](https://www.cms.gov/medicare/coding-billing/icd-10-codes) | I.C.19.a, 7th characters |
| `icd-list` | [ICD-10-CM code files of CMS and CDC, fiscal years 2024 to 2027](https://www.cms.gov/medicare/coding-billing/icd-10-codes) | the list in force on the day of the trip |
| `inpatient` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30.1.4 |
| `institutional` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30 and 30.2 |
| `institutional-attending` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30.2.1 F |
| `institutional-codes` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30.2 and 30.2.1 |
| `institutional-edits` | [CMS Transmittal 10424, 837I 005010X223A2 edits](https://www.cms.gov/files/document/r10424otn.pdf) | the edit for this field |
| `joint-response` | [Medicare Benefit Policy Manual, chapter 10](https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/bp102c10.pdf) | 10.5 A |
| `level-definitions` | [42 CFR 414.605, Definitions](https://www.ecfr.gov/current/title-42/section-414.605) | ALS assessment, ALS intervention, ALS1, ALS2, BLS, emergency response, SCT |
| `level-manual` | [Medicare Benefit Policy Manual, chapter 10](https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/bp102c10.pdf) | 30.1.1 |
| `loaded-mileage` | [42 CFR 414.605, Definitions](https://www.ecfr.gov/current/title-42/section-414.605) | Loaded mileage |
| `lower-of` | [42 CFR 414.610, Basis of payment (ambulance fee schedule)](https://www.ecfr.gov/current/title-42/section-414.610) | (a) |
| `ma-ambulance` | [42 CFR 422.113, Special rules for ambulance services, emergency and urgently needed services](https://www.ecfr.gov/current/title-42/section-422.113) | (a) and (b)(2) |
| `ma-coverage` | [42 CFR 422.101, Requirements relating to basic benefits](https://www.ecfr.gov/current/title-42/section-422.101) | (b)(2) |
| `ma-no-contract` | [CMS, Provider Payment Dispute Resolution for Non-Contracted Providers](https://www.cms.gov/medicare/enrollment-renewal/health-plans/dispute-resolution) | All |
| `medicaid-in-full` | [Texas Administrative Code, Title 1](https://regulations.justia.com/states/texas/title-1/part-15/chapter-354/subchapter-a/division-11/section-354-1131) | 354.1131, payment in full |
| `medicaid-in-full-any` | [42 CFR 447.15, Acceptance of State payment as payment in full](https://www.ecfr.gov/current/title-42/section-447.15) | Whole section |
| `medicaid-last` | [42 CFR 433.139, Payment of claims](https://www.ecfr.gov/current/title-42/section-433.139) | (b) |
| `medigap` | [42 CFR 403.205, Medicare supplemental policy](https://www.ecfr.gov/current/title-42/section-403.205) | (a) |
| `mileage` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30.1.2 (mileage) |
| `miles-past` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30.2.4 |
| `miles-past-supplier` | [Noridian (a Medicare contractor), Ambulance Mileage, Part B](https://med.noridianmedicare.com/web/jfb/specialties/ambulance/mileage) | Non Reimbursable Situations |
| `modifiers` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30 A |
| `msp-chart` | [First Coast (a Medicare contractor), Quick reference chart for Medicare Secondary Payer claims; Medicare Secondary Payer Manual, chapter 3, 30.5](https://medicare.fcso.com/claims/quick-reference-chart-medicare-secondary-payer-msp-claims) | the chart |
| `msp-hospital` | [Medicare Secondary Payer Manual, chapter 3](https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/msp105c03.pdf) | 30.4, 40.1.2, 40.2, 40.3.1 and 50 |
| `msp-hospital-reasons` | [CMS Transmittals 116 MSP and 13932 OTN: the insurer's reasons on a hospital's claim](https://www.cms.gov/regulations-and-guidance/guidance/transmittals/downloads/r116msp.pdf) | 8486.5 and 14553 |
| `msp-prompt` | [CMS Transmittal 85 MSP: conditional payments after no-fault, liability and workers' compensation insurers](https://cms.gov/regulations-and-guidance/guidance/transmittals/downloads/r85msp.pdf) | 7355 |
| `msp-reasons` | [CMS Transmittal 13706 OTN: reasons of an earlier insurer that Medicare Part B refuses, from July 6, 2026](https://www.cms.gov/files/document/r13706otn.pdf) | 14318.2 to 14318.4.1 |
| `mue` | [Medicare NCCI Medically Unlikely Edits, practitioner table, first quarter of 2027](https://www.cms.gov/medicare/coding-billing/national-correct-coding-initiative-ncci-edits/medicare-ncci-medically-unlikely-edits) | A0425 to A0434 |
| `multiple-patients` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30.1.2 (modifier GM) |
| `nearest` | [Medicare Benefit Policy Manual, chapter 10](https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/bp102c10.pdf) | 10.3 and 10.3.5 |
| `necessity` | [42 CFR 410.40, Coverage of ambulance services](https://www.ecfr.gov/current/title-42/section-410.40) | (e)(1) |
| `no-payment-claim` | [Medicare Claims Processing Manual, chapter 1](https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/clm104c01.pdf) | 60.1.3 |
| `not-a-benefit` | [CMS Program Memorandum AB-03-106, July 2003](https://www.cms.gov/Regulations-and-Guidance/Guidance/Transmittals/downloads/AB03106.pdf) | 2.d |
| `note-field` | [CMS Medicare Billing training for the CMS-1500 and 837P](https://www.cms.gov/Outreach-and-Education/MLN/WBT/MLN4462429-MLN-WBT-1500/1500/lesson05/03/index.html) | Key Fields in Loop 2300, loop 2300 NTE and item 19 |
| `npi` | [45 CFR 162.406, Standard unique health identifier for health care providers](https://www.ecfr.gov/current/title-45/section-162.406) | (a) |
| `office-ally` | [Office Ally 837P Companion Guide, revised 01/25/2023](https://assets-global.website-files.com/63167bd0b4cc9f9b0f328964/63ebe14263a8a11f72d10be7_OA_837P_CompanionGuide_20230125.pdf) | 3 to 9 and appendices A to C |
| `overpaid-60-days` | [42 CFR 401.305, Requirements for reporting and returning of overpayments](https://www.ecfr.gov/current/title-42/section-401.305) | (b) |
| `paper-medicare` | [Medicare Claims Processing Manual, chapter 24](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c24.pdf) | 90 |
| `patient-paid` | [Stedi, 837 professional claim guide](https://www.stedi.com/edi/hipaa/transaction-set/837-Q1) | Loop 2300: AMT with F5, DTP with 435 |
| `payer-order` | [42 CFR 411.20 and 411.32, Medicare as secondary payer](https://www.ecfr.gov/current/title-42/section-411.20) | 411.20(a), 411.32(a) |
| `payer-order-advantage` | [42 CFR 422.108, Medicare secondary payer (MSP) procedures](https://www.ecfr.gov/current/title-42/section-422.108) | (b)(1) |
| `payer-order-age` | [42 CFR 411.172, group health plans and age](https://www.ecfr.gov/current/title-42/section-411.172) | (a) |
| `payer-order-disabled` | [42 CFR 411.101 and 411.206, large group health plans and disability](https://www.ecfr.gov/current/title-42/section-411.206) | 411.101, 411.206(a) |
| `payer-order-esrd` | [42 U.S.C. 1395y(b)(1)(C) and 42 CFR 411.162](https://www.law.cornell.edu/uscode/text/42/1395y) | 30-month period |
| `pcs-on-claim` | [42 CFR 410.41, Requirements for ambulance suppliers](https://www.ecfr.gov/current/title-42/section-410.41) | (c)(1) |
| `pcs-other` | [42 CFR 410.40, Coverage of ambulance services](https://www.ecfr.gov/current/title-42/section-410.40) | (e)(3) |
| `pcs-repetitive` | [42 CFR 410.40, Coverage of ambulance services](https://www.ecfr.gov/current/title-42/section-410.40) | (e)(2) |
| `pcs-who` | [42 CFR 410.40, Coverage of ambulance services](https://www.ecfr.gov/current/title-42/section-410.40) | (a) |
| `pickup-zip` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30.1.2 (origin) |
| `places` | [42 CFR 410.40, Coverage of ambulance services](https://www.ecfr.gov/current/title-42/section-410.40) | (f) |
| `plan-authorization` | [Superior HealthPlan Clinical Policy TX.CP.MP.507, Non-emergency ambulance (STAR, STAR+PLUS, STAR Health, STAR Kids, CHIP)](https://www.ambetterhealth.com/content/dam/centene/Superior/Provider/clinical-policies/TX.CP.MP.507.pdf) | Description and Policy A |
| `plan-claims` | [Texas Uniform Managed Care Manual, Chapter 2.0, Uniform Managed Care Claims Manual](https://www.hhs.texas.gov/sites/default/files/documents/laws-regulations/handbooks/umcm/2-0.pdf) | XII |
| `plan-dual` | [Superior HealthPlan policy TX.UM.10.07, Handling authorizations for transportation](https://Ambetter.SuperiorHealthPlan.com/content/dam/centene/Superior/policies/clinical-policies/Handling_Authorizations_for_Transportation_%20TX.UM.10.07%20-%20508.pdf) | C |
| `plan-emergency` | [1 TAC 353.4, Managed care organization requirements concerning out-of-network providers](https://law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-353-4) | (c)(2)(C) and (D) |
| `plan-modifiers` | [Community Health Choice, Provider Claims and Billing Guidelines, January 2026](https://provider.communityhealthchoice.org/wp-content/uploads/sites/2/2026/02/Provider-Claims-Billing-Guidelines-Jan-2026.pdf) | Services modifiers |
| `plan-order` | [28 TAC 3.3507, Rules for COB and Order of Benefits](https://www.law.cornell.edu/regulations/texas/28-Tex-Admin-Code-SS-3-3507) | (d)(1) to (3) |
| `reopen` | [42 CFR 405.980, Reopening of initial determinations](https://www.ecfr.gov/current/title-42/section-405.980) | (a)(3), (c) |
| `rsnat` | [CMS MLN6805343, Repetitive Scheduled Non-Emergent Ambulance Transport Prior Authorization Model, January 2026](https://www.cms.gov/files/document/mln6805343-repetitive-scheduled-non-emergent-ambulance-transport-prior-authorization-model.pdf) | all |
| `signature` | [42 CFR 424.36, Signature requirements](https://www.ecfr.gov/current/title-42/section-424.36) | (a) and (b) |
| `signature-crew` | [42 CFR 424.36, Signature requirements](https://www.ecfr.gov/current/title-42/section-424.36) | (b)(6) |
| `signature-on-file` | [Medicare Claims Processing Manual, chapter 26](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c26pdf.pdf) | 10.3, item 12 |
| `snf` | [Medicare Claims Processing Manual, chapter 15](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) | 30.2.2 |
| `status-codes` | [X12 Claim Status Category Codes and Claim Status Codes](https://x12.org/codes/claim-status-category-codes) | A0 to A8 |
| `transport-only` | [Medicare Benefit Policy Manual, chapter 10](https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/bp102c10.pdf) | 10 and 10.2.6 |
| `tricare-ambulance` | [32 CFR 199.4, Basic program benefits](https://www.ecfr.gov/current/title-32/section-199.4) | (d)(3)(v) |
| `tricare-deadline` | [32 CFR 199.7, Claims submission, review, and payment](https://www.ecfr.gov/current/title-32/section-199.7) | (d) |
| `tricare-last` | [32 CFR 199.8, Double coverage](https://www.ecfr.gov/current/title-32/section-199.8) | (c)(1) and (d) |
| `tricare-pay` | [TRICARE Reimbursement Manual 6010.61-M, chapter 1, section 14](https://manuals.health.mil/pages/DisplayManualHtmlFile/2024-05-30/AsOf/tr15/c1s14.html) | 3.2 |
| `tricare-policy` | [TRICARE Policy Manual 6010.60-M, chapter 8, section 1.1, change 130](https://manuals.health.mil/pages/DisplayManualHtmlFile/2024-08-02/AsOf/TP15/C8S1_1.html) | 3.5 |
| `tricare-release` | [TRICARE Reimbursement Manual 6010.61-M, chapter 1, section 14](https://manuals.health.mil/pages/DisplayManualHtmlFile/2024-05-30/AsOf/tr15/c1s14.html) | 3.6.6 and 3.6.7 |
| `tx-110-days` | [Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/1_06_claims_filing.pdf) | 6.1.4 |
| `tx-alternative` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.2.2.1, 2.4.4.2 and 2.4.7.1 |
| `tx-authorization` | [1 Tex. Admin. Code 354.1115](https://www.law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-354-1115) | (3) |
| `tx-calendar` | [TMHP, Filing Deadline Calendar for 2027](https://tmhp.com/sites/default/files/file-library/medicaid/tort/2027%20Filing%20Deadline%20Calendar.pdf) | 95 days |
| `tx-comments` | [Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/1_06_claims_filing.pdf) | 6.2.3 (claim filing errors) |
| `tx-crossover` | [Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/1_06_claims_filing.pdf) | 6.12.1 and 6.12.2 |
| `tx-death` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.4.13 |
| `tx-dual` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.4.3 |
| `tx-duplicate` | [Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/1_06_claims_filing.pdf) | 6.4.2.8.1 (28 lines) and the duplicate claim edit |
| `tx-emergency-codes` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.4.6 |
| `tx-extras` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.2, 2.2.5, 2.4.2.1, 2.4.9 and 2.4.11 |
| `tx-file` | [Texas Medicaid 837P Companion Guide D00020, January 2025](https://www.tmhp.com/sites/default/files/file-library/edi/acute-care-companion-guides/2025/pdf/D00020_837P_Acute_Care_Companion_Guide.pdf) | 7 and 10 |
| `tx-form` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.4.3.2 and the claim form section |
| `tx-handbook` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.2 to 2.4 |
| `tx-hospital-npi` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.4.1 and 2.4.4.2 |
| `tx-in-place` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.2.2.2, 2.2.6.10 and 2.4.7.2 |
| `tx-inpatient` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.2 |
| `tx-nearest` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.2.1 |
| `tx-newborn` | [Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/1_06_claims_filing.pdf) | 6.2.3.1 and 6.4.2.7 |
| `tx-no-transport` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.2.6.10 and 2.4.13 |
| `tx-not-needed` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.2.6.7 |
| `tx-nursing` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.2.6.8 |
| `tx-one-claim` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.4.4.2 (reminder) |
| `tx-one-number` | [Texas Medicaid Provider Procedures Manual, Section 6: Claims Filing, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/1_06_claims_filing.pdf) | 6.4.2.6 |
| `tx-restraint` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.3 |
| `tx-shared` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, December 2026](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) | 2.2.6.1 |
| `va-180-days` | [38 U.S.C. 1703D, Prompt payment standard](https://www.law.cornell.edu/uscode/text/38/1703D) | (b) |
| `va-90-days` | [38 CFR 17.1004, Filing claims](https://www.ecfr.gov/current/title-38/section-17.1004) | (d) |
| `va-ambulance` | [VA, Types of Veteran care](https://department.va.gov/vha/community-care/types-of-veteran-care/) | Ambulance transport |
| `va-claims` | [VA, Veteran care claims](https://www.va.gov/COMMUNITYCARE/revenue-ops/Veteran-Care-Claims.asp) | Before filing your claim |
| `va-emergency` | [38 CFR 17.1003, Emergency transportation](https://www.ecfr.gov/current/title-38/section-17.1003) | (a) to (e) |
| `va-limits` | [38 CFR 17.1005, Payment limitations](https://www.ecfr.gov/current/title-38/section-17.1005) | (a) |
| `va-medicare` | [42 CFR 411.8, Services paid for by a Government entity](https://www.ecfr.gov/current/title-42/section-411.8) | (a) |
| `va-notice` | [38 CFR 17.4020, Authorized non-VA care](https://www.ecfr.gov/current/title-38/section-17.4020) | (c) |
| `va-travel` | [38 CFR 70.4 and 70.20, Beneficiary travel](https://www.ecfr.gov/current/title-38/section-70.20) | 70.4(d) and 70.20(c) |
| `va-two-years` | [38 CFR 17.126, Timely filing](https://www.ecfr.gov/current/title-38/section-17.126) | (a) |
| `zip-list` | [CMS ZIP code to carrier locality file, used to price ambulance trips](https://www.cms.gov/medicare/payment/fee-schedules/ambulance) | the year of the trip |

## Checking the files with another tool

    pip install pyx12
    mkdir /tmp/out && CLAIMS_DUMP_DIR=/tmp/out go test ./x12 -count=1
    x12valid /tmp/out/*.837

## Folders

| Folder | What is in it |
|---|---|
| `engine` | The rules, sources and claim builder. It never sends anything |
| `x12` | The 837P writer and checker, and the reply readers |
| `oa` | The SFTP connector |
| `golive` | What is still missing before real claims can go |
| `pretend` | The pretend clearinghouse |
| `flow` | Sending, reading replies, correcting, and the state file |
| `codes` | The official lists of diagnosis and ZIP codes, copied from the coding part |
| `hold` | The lock that lets one run or one screen at a time use a file. One left by a program that died is taken over by itself |
| `paper` | The CMS-1500 form on paper |
| `desk`, `test` | The questions screen, and its browser test |
| `pass` | A copy of the sign-in part's pass reader |
| `sample` | The made-up batch |
| `cmd/claims` | The command line |
