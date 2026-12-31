# Ambulance compliance

This part protects an ambulance billing company from audits and fraud claims. It compares every claim with its chart before the claim goes out and stops the ones that are not true. It watches for patterns an auditor would notice, tracks money that must go back, checks staff against an exclusion list, samples finished claims every month, and builds the packet when an audit letter comes. Everything a program or a person decides goes into a log that shows any later change.

**Made-up data only.** Every person, agency and number in this folder is invented.

**This is not ready for real claims.** Read [Not verified](#not-verified) first, and have a health care lawyer and a certified coder review the rules. The program never sends anything to anyone. People do.

## Try it

Needs Go 1.26 or later. Run these in the `compliance` folder.

    go build -o compliance-tool ./cmd/compliance
    ./compliance-tool -data demo-data demo                      # the whole loop, in a new folder
    ./compliance-tool sample_input > in.json                    # nine made-up claims
    ./compliance-tool -data my-data check < in.json             # check them
    go test ./...                                               # good and bad claims for every check
    COMPLIANCE_LIVE=1 go test ./engine -run TestQuotes          # find every quote on its official page

The third command sends the good claims to a person instead of clearing them, because no staff list is loaded and nobody was checked against the exclusion list. The demo loads both first.

Every action reads one JSON value and prints one JSON value. Errors go to standard error, and the exit code is 1. Use `{}` for an action that needs no input.

    compliance -data FOLDER ACTION < in.json > out.json

Other Go programs can use `loadedmile/compliance/engine` directly. Each action is one method there.

## Where it sits

1. The claims engine makes a claim. Give `check` its `trips`, its `agencies` and each `claim`, unchanged. The field names are the same in both programs.
2. Send only what `send` allows. It answers for the exact claim you give it, and logs a yes as sent.
3. When a payer decides, call `finish`. Give the payments engine's `credits` to `overpayment_import`.
4. Run `bill_check` before any bill goes to a patient.
5. Every day, show `today` to someone. Every month, run `screen`, `patterns` and `sample`.

## Rules for all JSON

- IDs are text: `agency_id`, `trip_id` and `claim_id`.
- Money is whole cents, and its field names end in `_cents`.
- Dates are `YYYY-MM-DD`. Clock times are `HH:MM`, 24-hour, local.
- Miles and units are plain numbers with up to three decimals.
- A yes/no field may be left out. **Left out means nobody recorded it**, which is not the same as `false`.
- A field name the program does not know is an error, so a typing mistake cannot pass for a missing record.
- The records shared with the claims engine are the exception: agency, trip, claim and history. That program learns new fields, and one of them must not stop a day's work here. Such a field is skipped, and `not_used` in the answer of `check`, `send`, `history_load` and `bill_check` names it, like `trips.destination.npi`. Look there after a change to your own program: a misspelled field is on the list too. `send` cannot notice a change in a field it does not read.
- `as_of` is the day to count from. It is today when left out. The log also keeps the real clock time.
- `by` and `passphrase` prove that a person did something. An action that needs them says so below.
- Records of one agency are never used on another's.

## Actions

| Action | What it does | Needs a person |
|---|---|---|
| `check` | Compares claims with their charts |  |
| `release` | Lets a held claim go, with a reason | `claims` |
| `send` | The last gate before a claim leaves |  |
| `finish` | Records that payers decided claims |  |
| `claim_show` | Shows the exact claim and chart that were checked |  |
| `history_load` | Files claims sent before this program was in use |  |
| `bill_check` | Stops a bill to a patient who does not owe it |  |
| `bill_release` | Lets a held patient bill go | `claims` |
| `patterns` | Compares a month with each agency's own past |  |
| `pattern_answer` | Records what was found about a flag | `claims` |
| `overpayments` | Lists money that may have to go back, with deadlines |  |
| `overpayment_open` | Records the first sign of an overpayment |  |
| `overpayment_import` | Takes the credits the payments engine found |  |
| `overpayment_step` | Moves an overpayment along, up to the refund | `refunds` |
| `staff_load` | Replaces an agency's staff and vendor list |  |
| `screen` | Checks all staff against an exclusion list file |  |
| `screens` | Lists staff who may be, or are, on an exclusion list |  |
| `screen_answer` | Settles a possible match | `screens` |
| `sample` | Draws a month's random sample, or shows its review |  |
| `samples` | Lists samples with claims still to review. `all` includes the finished ones |  |
| `review` | Records the review of one sampled claim | `samples` |
| `letter_add` | Opens a case for an audit letter |  |
| `letters` | Lists letters with the countdown and what is missing |  |
| `letter_extend` | Records a new due date | `packets` |
| `letter_close` | Records how the audit ended | `packets` |
| `record_add` | Puts a document in a case |  |
| `record_remove` | Takes a document out of a case | `packets` |
| `packet` | Builds the indexed PDF and asks for approval |  |
| `packet_sent` | Records that the approved packet was sent | `packets` |
| `disclosure_draft` | Drafts a disclosure and asks for approval |  |
| `disclosure_sent` | Records that an approved disclosure was sent | `disclosures` |
| `disclosures` | Lists what was sent out |  |
| `approvals` | Lists what is waiting for a person |  |
| `approve` | Says yes to the exact content shown | the matching one |
| `reject` | Says no, and why | the matching one |
| `people_set` | Adds or changes people | `manage` |
| `people` | Lists them |  |
| `passphrase_change` | Replaces a person's own passphrase | anyone listed |
| `settings` | Reads or changes the house choices | `manage` to change |
| `today` | Lists everything due, most urgent first |  |
| `log` | Reads the log |  |
| `checkpoint` | Gives the newest hash, to keep somewhere else |  |
| `verify` | Checks the log and every stored file. Works even when the log will not open |  |
| `demo` | Runs the whole loop on made-up data in an empty folder |  |
| `sample_input` | Prints made-up input for `check` |  |
| `sources` | Prints every source and every unverified item |  |

## Checking claims

### check

The claim is compared with the chart, and with every other claim on file for the same agency. The answer has a `decision`:

- `clear`: nothing stands in the way.
- `review`: a person may let it go with `release`.
- `stop`: only fixing the claim or the chart clears it. Nobody can release it.

A missing record never counts as good news.

`check` input:

```json
{
  "as_of": "2026-12-30",
  "agencies": [
    {
      "agency_id": "BAY",
      "name": "Bayline EMS",
      "npi": "9000000015",
      "tax_id": "00-1234567",
      "address": {"street": "12 Dock St", "city": "Houston", "state": "TX", "zip": "77089"},
      "institution_based": false,
      "accepts_assignment": true,
      "als_procedures": ["iv_access", "cardiac_monitor"],
      "bls_procedures": ["vital_signs", "splinting", "oxygen"],
      "prices_cents": {
        "A0425": 2200,
        "A0426": 110000,
        "A0427": 165000,
        "A0428": 87500,
        "A0429": 115000,
        "A0433": 195000,
        "A0434": 230000
      },
      "map_tolerance_percent": 15
    }
  ],
  "trips": [
    {
      "agency_id": "BAY",
      "trip_id": "T-1",
      "date_of_service": "2026-12-14",
      "pickup_time": "09:05",
      "dropoff_time": "09:41",
      "vehicle": "ground",
      "outcome": "transported",
      "patient": {
        "last_name": "Pickering",
        "first_name": "Dale",
        "birth_date": "1944-07-15",
        "sex": "F",
        "address": {"street": "2716 Juniper Pass", "city": "Houston", "state": "TX", "zip": "77089"}
      },
      "patients_on_board": 1,
      "call": {"emergency_line": true, "immediate_response": true, "als_assessment_needed_by_call": true},
      "crew": [{"name": "J. Okafor", "level": "paramedic"}, {"name": "T. Lindqvist", "level": "emt"}],
      "care": {
        "als_assessment_by": "J. Okafor",
        "procedures": [{"name": "iv_access", "done_by": "J. Okafor"}, {"name": "cardiac_monitor", "done_by": "J. Okafor"}],
        "medications": []
      },
      "origin": {
        "kind": "residence",
        "name": "Home",
        "address": {"street": "2716 Juniper Pass", "city": "Houston", "state": "TX", "zip": "77089"},
        "is_patients_home": true
      },
      "destination": {
        "kind": "hospital",
        "name": "St. Brendan Medical Center",
        "address": {"street": "4100 Heron Bay Ln", "city": "Houston", "state": "TX", "zip": "77030"}
      },
      "nearest_appropriate": true,
      "mileage": {"odometer_at_pickup": 48210.2, "odometer_at_destination": 48219.6, "charted_miles": 9.4, "mapped_miles": 9.1},
      "necessity": {
        "why_other_transport_unsafe": "crushing chest pain with sweating, needs a heart monitor on the way",
        "moved_by_stretcher": true
      },
      "diagnoses": ["R07.9"],
      "signature": {
        "kind": "patient",
        "signed_date": "2026-12-14",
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
      ]
    }
  ],
  "claims": [
    {
      "claim_id": "C-1",
      "agency_id": "BAY",
      "trip_id": "T-1",
      "test_data": true,
      "date_of_service": "2026-12-14",
      "filing_deadline": "2027-12-14",
      "agency": {
        "name": "Bayline EMS",
        "npi": "9000000015",
        "tax_id": "00-1234567",
        "address": {"street": "12 Dock St", "city": "Houston", "state": "TX", "zip": "77089"}
      },
      "patient": {
        "last_name": "Pickering",
        "first_name": "Dale",
        "birth_date": "1944-07-15",
        "sex": "F",
        "address": {"street": "2716 Juniper Pass", "city": "Houston", "state": "TX", "zip": "77089"}
      },
      "payer": {
        "position": "P",
        "kind": "medicare",
        "name": "Medicare Part B",
        "office_ally_payer_id": "T0001",
        "member_id": "0F62-HN3-DA80",
        "claim_filing_code": "MB",
        "patient_relationship_code": "18",
        "subscriber": {
          "last_name": "Pickering",
          "first_name": "Dale",
          "birth_date": "1944-07-15",
          "sex": "F",
          "address": {"street": "2716 Juniper Pass", "city": "Houston", "state": "TX", "zip": "77089"}
        }
      },
      "other_payers": [],
      "lines": [
        {"hcpcs": "A0427", "modifiers": ["RH"], "units": 1, "charge_cents": 165000},
        {"hcpcs": "A0425", "modifiers": ["RH"], "units": 9.4, "charge_cents": 20680}
      ],
      "total_cents": 185680,
      "diagnoses": ["R07.9"],
      "assignment_code": "A",
      "assigns_benefits": true,
      "release_code": "Y",
      "ambulance": {
        "origin": {
          "kind": "residence",
          "name": "Home",
          "address": {"street": "2716 Juniper Pass", "city": "Houston", "state": "TX", "zip": "77089"},
          "is_patients_home": true
        },
        "destination": {
          "kind": "hospital",
          "name": "St. Brendan Medical Center",
          "address": {"street": "4100 Heron Bay Ln", "city": "Houston", "state": "TX", "zip": "77030"}
        },
        "miles": 9.4,
        "condition_codes": [],
        "patients_on_board": 1,
        "transported": true
      }
    }
  ],
  "chart_notes": [
    {
      "agency_id": "BAY",
      "trip_id": "T-1",
      "narrative": "Found on the couch, pale and sweating. Pain 9 of 10 since 08:30. Twelve lead done.",
      "coded_by": "nadia"
    }
  ],
  "replaces": [],
  "history": []
}
```

`check` output:

```json
{
  "as_of": "2026-12-30",
  "counts": {"clear": 0, "review": 0, "stop": 1},
  "results": [
    {
      "agency_id": "BAY",
      "trip_id": "T-7",
      "claim_id": "C-7",
      "decision": "stop",
      "findings": [
        {
          "check": "right_chart",
          "result": "pass",
          "why": "The claim, the chart and the agency match.",
          "sources": ["keep-records"]
        },
        {
          "check": "level_of_service",
          "result": "stop",
          "why": "A0427 bills ALS 1, and the chart does not support it: no care at that level is charted. This is upcoding.",
          "sources": ["als1", "not-as-claimed", "false-claim"]
        }
      ],
      "released": false
    }
  ],
  "sources": [
    {
      "id": "als1",
      "title": "42 CFR 414.605",
      "section": "ALS1",
      "url": "https://www.ecfr.gov/current/title-42/section-414.605",
      "quote": "either an ALS assessment by ALS personnel or the provision of at least one ALS intervention"
    }
  ]
}
```

The example shows two of the findings. The real answer lists them all.

| Field | Type | Meaning |
|---|---|---|
| `agencies` | list | The agencies, as the claims engine reads them. See [Agency](#agency) |
| `trips` | list | The charts. See [Trip](#trip) |
| `claims` | list | What is about to go out. See [Claim](#claim) |
| `chart_notes` | list | Optional. What the trip record has no field for. See [Chart note](#chart-note) |
| `replaces` | list | Optional. `agency_id`, `claim_id` and `replaces_claim_id`, when a claim corrects an earlier one |
| `dropped` | list | Optional. `agency_id` and `claim_id` of claims checked earlier that never went out and never will, such as one made again under a new number. They no longer count as copies, and `send` refuses them. One that was sent is not dropped and still counts |
| `never_left` | list | Optional. `agency_id`, `claim_id` and `why` of claims that `send` had cleared and that stayed here after all, because no file was made for them. The log keeps both facts, and the claim may be checked and sent as if for the first time. A claim that a payer has decided did leave, so it is not changed |
| `history` | list | Optional. Claims sent elsewhere, as the claims engine keeps them: `claim_id`, `agency_id`, `trip_id`, `member_id`, `npi`, `date_of_service`, `hcpcs`, `route_modifier`, `total_cents`, `status`. One marked `rejected` never reached the payer, so it does not count |

Output:

| Field | Type | Meaning |
|---|---|---|
| `counts` | object | How many are `clear`, `review` and `stop` |
| `results` | list | One for each claim: `agency_id`, `trip_id`, `claim_id`, `decision`, `findings`, `released` |
| `released` | yes/no | A person already released this exact claim and chart |
| `sources` | list | The full text of every source named in the findings: `id`, `title`, `section`, `url`, `quote` |

A finding:

| Field | Type | Meaning |
|---|---|---|
| `check` | text | Which check. See the table below |
| `result` | text | `pass`, `stop`, `review`, `note` or `not_needed` |
| `why` | text | The reason, in words |
| `sources` | list | IDs of the official sources |
| `unverified` | list | IDs of items under [Not verified](#not-verified) that this answer leans on |

### What each check looks for

| Check | Stops | Asks a person | Sources |
|---|---|---|---|
| `right_chart` | No chart. Claim and chart dated differently. Another agency's NPI. A trip in the future | - | `keep-records`, `before-billing`, `not-as-claimed` |
| `right_patient` | Name, birth date, sex or member number that is not the chart's. Coverage that was not active. A payer record that shows someone else. A name spelled the way that payer's own answer has it passes with a note, when the member number, the birth date, the sex and one of the two names are the chart's | Coverage nobody checked | `not-as-claimed`, `false-claim`, `name-on-card` |
| `transport_happened` | Nobody was carried. A different number of patients on board | Not a ground ambulance. A death before loading, when neither Medicare nor Texas Medicaid pays | `no-transport`, `tx-death`, `not-as-claimed` |
| `claim_lines` | A trip billed as more than one unit. The same line twice. A total that does not add up. A diagnosis or authorization number the chart does not have. A short code that was only filled up to seven places (`T07` to `T07.XXXA`) passes with a note | A code outside this program. A diagnosis that says more than the chart's short code | `one-unit`, `false-statement-any-plan`, `code-placeholder` |
| `level_of_service` | **Upcoding.** ALS, ALS 2, specialty care or emergency billed without the care, the staff or the call to support it | Care that might support it, if someone settles a fact | `emergency`, `als-assessment`, `als1`, `als2`, `sct`, `necessity-level`, `not-as-claimed` |
| `crew_certified` | Fewer than two crew. No EMT. ALS billed with no ALS staff. A certificate missing or not valid that day | Crew not on the staff list | `crew`, `crew-papers` |
| `crew_not_excluded` | A crew member excluded from Federal programs, or a possible match nobody settled | Never screened, or the list was over a month old | `excluded`, `screen-monthly`, `screen-verify` |
| `medical_necessity` | **Unsupported necessity.** No reason in the chart. Claim codes for a stretcher, restraint, bleeding or bed-confined that the chart does not show | A reason that says nothing. Words such as "walked to the stretcher". A patient charted as able to stand, walk and sit | `necessity`, `necessity-level`, `necessity-manual` |
| `physician_certification` | Missing, unsigned, undated, too old, too late, or signed by someone who may not. A claim that says one is on file when none is | Signed two days later with no clock times | `pcs-repetitive`, `pcs-other`, `pcs-late`, `pcs-who`, `pcs-not-proof` |
| `prior_authorization` | A Texas Medicaid trip with no approved number for that date, unless Medicare covered it first | A repeating Medicare trip with none | `tx-prior-auth`, `rsnat` |
| `origin_destination` | A route or address that is not the chart's. A place Medicare does not cover. A nearer place that could have helped | Nobody recorded whether it was the nearest | `route-letters`, `destinations`, `death` |
| `mileage` | **Wrong mileage.** More than the loaded miles, rounded the way Medicare says. No miles in the chart. Odometer and chart that disagree. After a death before loading: any miles for Medicare, and more than the miles to the pickup for Texas Medicaid | Far over the map distance | `loaded-miles`, `tx-death`, `miles-tenth`, `miles-whole`, `oig-miles` |
| `signature` | **Missing or invalid signatures.** None. No date. Signed while charted as unconscious, or after death. A signer who may not sign. A crew signature without the facility's proof. The same image as another trip | Signed before the trip. A patient who refused | `signature`, `signature-other`, `signature-crew`, `signature-facility`, `tx-no-signature` |
| `chart_changes` | A change with no author, date or label. Any change nobody mentioned since the last check. Any change during an audit | A labelled late entry | `late-entries`, `do-not-alter` |
| `duplicate` | **Duplicate billing.** The same trip and payer twice. A claim already sent. Two payers both billed as first. Two trips that look like one | Two trips on one day whose times differ. A correction | `duplicates`, `duplicate-paid` |
| `overlapping_trips` | The same patient, or the same crew member, on two trips at once | - | `not-as-claimed`, `false-claim` |
| `patient_status` | A trip after the patient died. A hospital inpatient. A nursing facility stay that pays for the trip | - | `inpatient`, `snf`, `not-as-claimed` |

For private plans the law cited is `false-any-plan`, not `false-claim`. Rules that belong to Medicare are not forced on other plans. They give a note marked unverified, and the checks that the claim is true still apply.

### release, send, finish

`release` input:

```json
{
  "by": "maria",
  "passphrase": "maria likes made-up data",
  "agency_id": "BAY",
  "claim_id": "C-9",
  "as_of": "2026-12-30",
  "reason": "Crew confirmed two staff carried his weight."
}
```

`release` output:

```json
{
  "agency_id": "BAY",
  "claim_id": "C-9",
  "released": ["medical_necessity: The chart says \"walked\", which argues against needing an ambulance."]
}
```

The release covers this exact claim and chart, and only the points in `released`. If either changes, or a new problem turns up, it no longer counts.

`send` takes each claim just as it is about to leave. It refuses a claim that was never checked, that changed since the check, or that was already sent. It also runs every check again, so a copy or an exclusion found since then still stops it. `why_not` lists the reasons.

`send` reads `as_of` and `claims`, a list of [claims](#claim). Each result has `may_go` and `why_not`.

`send` output:

```json
{
  "as_of": "2026-12-30",
  "results": [
    {"agency_id": "BAY", "trip_id": "T-1", "claim_id": "C-1", "may_go": true, "why_not": []},
    {
      "agency_id": "BAY",
      "trip_id": "T-8",
      "claim_id": "C-8",
      "may_go": false,
      "why_not": ["mileage: The claim bills 19 miles. The odometer supports 11.8 at most."]
    }
  ]
}
```

`finish` input:

```json
{
  "claims": [
    {"agency_id": "BAY", "claim_id": "C-1", "finished_date": "2027-01-20", "outcome": "paid", "paid_cents": 92840},
    {"agency_id": "BAY", "claim_id": "C-3", "finished_date": "2027-01-22", "outcome": "paid", "paid_cents": 56000}
  ]
}
```

| Field | Type | Meaning |
|---|---|---|
| `finished_date` | date | When the payer decided |
| `outcome` | text | `paid`, `denied` or `closed` |
| `paid_cents` | cents | What it paid |
| `recorded` | number | Output. How many were recorded |

### claim_show and history_load

`claim_show` reads an `agency_id` and `claim_id`. It returns the `trip`, `claim` and `chart_note` exactly as they were sent (or last checked, if not sent), with `state`, `release`, `sent_on` and `finished`.

| Field | Type | Meaning |
|---|---|---|
| `state` | object | The check: `file` (the stored claim and chart), `claim_hash`, `checked_on`, `decision`, `passed` (names of checks passed), `findings`, `facts`, `coded_by`, `test_data`, `loaded` |
| `facts` | object | What later checks compare: scrambled keys `person`, `member`, `payer`, `crew`, `certifier`, `story` and `pickup`, then `date`, `start`, `end`, `hcpcs`, `route`, `miles`, `total_cents`, `payer_kind`, `position`, `riders`, `signed_by`, `sign_image`, `bedbound` |
| `release` | object | `by`, `on`, `reason`, `file`, `what` |
| `finished` | object | `on`, `outcome`, `paid_cents` |

`history_load` reads the same input as `check`. It files old claims without checking them, so patterns have a past to compare with and old copies are caught. It returns `loaded`, how many.

## Records

### Agency

```json
{
  "agency_id": "BAY",
  "name": "Bayline EMS",
  "npi": "9000000015",
  "tax_id": "00-1234567",
  "address": {"street": "12 Dock St", "city": "Houston", "state": "TX", "zip": "77089"},
  "institution_based": false,
  "accepts_assignment": true,
  "als_procedures": ["iv_access", "cardiac_monitor"],
  "bls_procedures": ["vital_signs", "splinting", "oxygen"],
  "prices_cents": {"A0425": 2200, "A0426": 110000, "A0427": 165000, "A0428": 87500, "A0429": 115000, "A0433": 195000, "A0434": 230000},
  "map_tolerance_percent": 15
}
```

`als_procedures` and `bls_procedures` are the agency's own lists of what State law keeps for ALS staff and what it does not. `map_tolerance_percent` is how far the charted miles may be over the map. It is 15 when left out. `taxonomy` is optional. `institution_based`, `accepts_assignment`, `tax_id` and `prices_cents` are kept but not checked here.

### Trip

The chart, exactly as the claims engine reads it. The example under [check](#check) is a whole one.

| Field | Type | Meaning |
|---|---|---|
| `pickup_time`, `dropoff_time` | time | When the patient was on board. Used to find overlapping trips |
| `vehicle` | text | `ground` |
| `outcome` | text | `transported`, `died_before_loading`, `died_after_loading`, `died_before_dispatch` or `no_transport` |
| `patient` | object | `last_name`, `first_name`, `middle_name`, `birth_date`, `death_date`, `sex`, `address` (`street`, `city`, `state`, `zip`), `weight_lb`, `esrd` (end-stage kidney disease), `facility_resident`, `under_physician_care`, `medicare_basis`, `esrd_medicare_start` |
| `patients_on_board` | number | How many patients rode |
| `call` | object | `emergency_line` (a 911 call), `immediate_response`, `als_assessment_needed_by_call` (the reported problem needed ALS staff to assess it), `scheduled`, `repetitive` |
| `crew` | list | `name` and `level`: `emt`, `aemt`, `paramedic` or `other` |
| `care` | object | `als_assessment_by`, `procedures` (`name`, `done_by`), `medications` (`name`, `route`, `administrations`, `full_protocol_dose`, `done_by`), `specialty_care` (`beyond_paramedic_scope`, `provider`, `care`). An IV drug has route `iv_push` or `iv_infusion` |
| `origin`, `destination` | object | `kind`, `name`, `address`, `is_patients_home`. Kinds: `diagnostic_site`, `custodial_facility`, `hospital_dialysis`, `hospital`, `transfer_point`, `dialysis_center`, `skilled_nursing`, `physician_office`, `residence`, `scene`, `physician_stop` |
| `nearest_appropriate` | yes/no | The nearest place able to give the care |
| `transport_reason` | text | Read for words that argue for or against an ambulance |
| `mileage` | object | `odometer_at_pickup`, `odometer_at_destination`, `charted_miles`, `mapped_miles`, `miles_to_pickup` (for a patient who died before loading) |
| `necessity` | object | `why_other_transport_unsafe`, `cannot_get_up_without_help`, `cannot_walk`, `cannot_sit_in_chair`, `moved_by_stretcher`, `unconscious_or_in_shock`, `physically_restrained`, `visible_bleeding` |
| `snf_stay` | object | `part_a_covered`, `billing_exclusion` |
| `inpatient_stay` | object | `admitted`, `discharged` |
| `diagnoses` | list | ICD-10 codes |
| `symptoms` | list | Optional. ICD-10 codes of what the crew found beside the diagnoses. They may be on the claim too |
| `emergency_condition_code` | text | Optional. One of Texas Medicaid's emergency codes that a person said the chart supports. Give who said it, and when, under `changes` in the chart note |
| `accident` | object | `kind`, `date`, `state` |
| `pcs` | object | The physician certification: `signer_name`, `signer_role`, `signer_employer` (`attending_physician`, `treating_facility` or `ambulance_company`), `signer_knows_patient`, `attending_physician_could_not_sign`, `certifies_necessity`, `signed_date`, `signed_time`, `obtained_date` |
| `pcs_attempts` | list | `date`, `to`, `proof`: `signed_return_receipt` or `delivery_service_receipt` |
| `signature` | object | `kind` (`patient`, `representative` or `crew`), `signer_name`, `relationship` (`legal_guardian`, `benefits_payee`, `arranges_care` or `care_agency`), `signed_date`, `authorizes_billing`, `assigns_benefits`, `releases_information`, `why_patient_could_not_sign`. For the crew: `crew_member`, `crew_statement_date`, `nobody_else_could_sign`, `receiving_facility`, `received_date`, `received_time`, `facility_proof` (`facility_statement`, `signed_trip_report`, `admission_sheet`, `medical_record`, `facility_log` or `other_internal_record`), `facility_proof_date` |
| `authorizations` | list | `kind` (`texas_medicaid`, `medicare_rsnat` or `plan`), `number`, `decision`, `valid_from`, `valid_to`, `requested_by` |
| `repetitive_one_way_trips_before` | number | Earlier one-way trips in this repeating run |
| `payers` | list | `kind`, `name`, `office_ally_payer_id`, `member_id`, `group_number`, `active_on_date_of_service`, `claim_filing_code`, `subscriber`, `eligibility` (`checked_date`, `member_id`, `last_name`, `first_name`, `birth_date`, `sex`), `group_plan` (`from_current_employment`, `employer_size`, `multi_employer`), `covers_this_injury`, `qmb_only`, `eligibility_added_date`, `texas_regulated_plan`, `contract` (`source`, `filing_limit_days`, `authorization_for_non_emergency`, `pcs_for_non_emergency`), `adjudication` (`date`, `lines` with `hcpcs`, `paid_cents` and `adjustments` of `group`, `reason`, `amount_cents`) |
| `payer_order_proof`, `draft` |  | Kept, not used here. `draft` holds `hcpcs`, `modifiers`, `mileage_units`, `payer_order` |

Payer kinds: `medicare`, `medicare_advantage`, `medicare_supplement`, `texas_medicaid`, `other_medicaid`, `commercial`, `auto_no_fault`, `liability`, `workers_comp`.

### Claim

What the claims engine puts in its report under `claim`. The example under [check](#check) is a whole one.

| Field | Type | Meaning |
|---|---|---|
| `claim_id`, `agency_id`, `trip_id` | text | Its own ID, and the trip it bills |
| `test_data` | yes/no | `true` for made-up data. A packet with any test claim says so on every page |
| `date_of_service`, `filing_deadline` | date | The deadline is kept, not checked here |
| `agency` | object | `name`, `npi`, `tax_id`, `taxonomy`, `address` |
| `patient` | object | `last_name`, `first_name`, `middle_name`, `birth_date`, `death_date`, `sex`, `address` |
| `payer` | object | `position` (`P` first, `S` second, `T` third), `kind`, `name`, `office_ally_payer_id`, `member_id`, `group_number`, `claim_filing_code`, `insurance_type_code`, `patient_relationship_code`, `subscriber`, `adjudication` |
| `other_payers` | list | The same, for the other plans |
| `lines` | list | `hcpcs`, `modifiers`, `units`, `charge_cents` |
| `total_cents` | cents | The lines added up |
| `diagnoses` | list | Each must be in the chart |
| `authorization`, `pcs_note` | text | Each must be backed by the chart |
| `assignment_code`, `assigns_benefits`, `release_code`, `accident` |  | `assigns_benefits` must be backed by a signed form |
| `ambulance` | object | `origin`, `destination`, `miles`, `weight_lb`, `transport_reason_code`, `condition_codes`, `patients_on_board`, `transported` |

### Chart note

| Field | Type | Meaning |
|---|---|---|
| `narrative` | text | What the crew wrote |
| `signature_image_sha256` | text | SHA-256 of the signature picture. Two trips with the same one is a copy |
| `coded_by` | text | The person or program that coded the claim. They may not review it later |
| `changes` | list | Corrections and late entries: `field` (a trip field such as `necessity` or `mileage`, or `narrative`), `author`, `date`, `labelled` (the chart itself says it is a late entry), `reason` |

## Patient bills

`bill_check` runs before a bill goes to a patient. `coverage` must list every plan the patient had that day.

`bill_check` input:

```json
{
  "as_of": "2027-02-01",
  "trips": [],
  "bills": [
    {
      "bill_id": "B-1",
      "agency_id": "BAY",
      "trip_id": "T-1",
      "claim_id": "C-1",
      "test_data": true,
      "bill_date": "2027-02-01",
      "sent_to": {"last_name": "Pickering", "first_name": "Dale", "birth_date": "1944-07-15", "date_of_service": "2026-12-14"},
      "amount_cents": 23210,
      "coverage": [
        {
          "kind": "medicare",
          "name": "Medicare Part B",
          "decision": "denied",
          "denial_cause": "not_medically_necessary",
          "patient_owes_cents": 0,
          "qmb": false
        }
      ],
      "patient_paid_cents": 0,
      "signed_notice": {"kind": "ABN", "signed_date": "2026-12-14"},
      "plan_first_billed": "2026-12-30"
    }
  ]
}
```

`trips` holds each bill's [trip](#trip). It is left empty here to save space, and a bill without its trip is stopped.

| Field | Type | Meaning |
|---|---|---|
| `bills` | list | What is about to go out. Its fields follow |
| `bill_id`, `bill_date` | text, date | The bill |
| `sent_to` | object | `last_name`, `first_name`, `birth_date`, `date_of_service`. Compared with the chart |
| `amount_cents` | cents | What this bill asks for |
| `coverage` | list | `kind`, `name`, `decision` (`paid`, `denied`, `waiting` or `not_billed`), `denial_cause` (`not_medically_necessary`, `not_covered`, `agency_mistake`, `late_filing`, `no_authorization`, `not_active` or `other`), `patient_owes_cents` (the figure on the plan's own remittance), `qmb` (Qualified Medicare Beneficiary) |
| `no_coverage_confirmed` | yes/no | Needed when `coverage` is empty |
| `patient_paid_cents` | cents | Already paid on this trip |
| `other_open_bills` | list | Bill IDs already out for this trip |
| `signed_notice` | object | `kind` and `signed_date` of a notice signed before the trip |
| `plan_first_billed` | date | When the first plan was billed |

The output has the same shape as `check`, with `bill_id` in place of `claim_id`. `bill_release` reads `by`, `passphrase`, `agency_id`, `bill_id` and `reason`, and returns the bill's result.

| Check | Stops | Asks a person | Sources |
|---|---|---|---|
| `right_person` | Not the patient in the chart. Wrong date. No chart | The patient has died | `disclose-not-allowed`, `keep-records` |
| `patient_owes` | Medicaid, a Qualified Medicare Beneficiary, a work injury. More than the plan says the patient owes. A refusal that was the agency's fault. A Medicare refusal with no signed notice. Coverage nobody looked for | Any other refusal | `assignment`, `medicaid-full`, `tx-medicaid-no-bill`, `qmb`, `tx-work-injury`, `patient-did-not-know`, `patient-notice` |
| `plans_decided` | A plan has not decided yet | - | `assignment`, `tx-bill-late` |
| `already_billed` | Another bill is out for this trip | - | `assignment` |
| `billed_in_time` | The first plan was billed after the first day of the 11th month | - | `tx-bill-late` |

## Patterns

`patterns` measures one month and compares it **only with the same agency's own past**: the last 12 months, and also its first months on file, so a slow climb shows. It counts claims that were sent or loaded. A flag is a reason to look. It is not proof.

| Measure | What rises | Sources |
|---|---|---|
| `als_share` | ALS trips | `own-benchmark`, `not-as-claimed` |
| `emergency_share` | Emergencies | `own-benchmark`, `emergency` |
| `highest_levels_share` | ALS 2 and specialty care | `own-benchmark`, `als2` |
| `unlikely_level_share` | Levels that do not fit where the trip went | `oig-level` |
| `average_miles` | Miles for each trip | `oig-miles` |
| `whole_mile_share` | Whole-number miles | `own-benchmark`, `miles-tenth` |
| `trips_per_patient` | Trips for each patient | `oig-frequent` |
| `dialysis_share` | Dialysis trips | `oig-frequent` |
| `bed_confined_share` | Patients charted as bed-confined | `own-benchmark`, `necessity` |
| `crew_signed_share` | Crew signatures | `own-benchmark`, `signature-crew` |
| `one_certifier_share` | Certifications from one signer | `own-benchmark`, `pcs-who` |
| `one_pickup_share` | Facility pickups from one place | `own-benchmark` |
| `repeated_story_share` | Charts worded like another patient's | `own-benchmark`, `false-record` |

`patterns` input:

```json
{"agency_id": "BAY", "month": "2026-12"}
```

`patterns` output:

```json
{
  "month": "2026-07",
  "agencies": [
    {
      "agency_id": "BAY",
      "trips": 100,
      "flags": [
        {
          "flag_id": "BAY|2026-07|als_share",
          "agency_id": "BAY",
          "month": "2026-07",
          "measure": "als_share",
          "words": "Trips billed as ALS",
          "this_month": 80,
          "usual": 50,
          "compared_with": "its last 12 months",
          "claims": ["C-101", "C-102"],
          "sources": ["own-benchmark", "not-as-claimed"]
        }
      ],
      "measured": [
        {
          "measure": "als_share",
          "words": "Trips billed as ALS",
          "unit": "percent",
          "counted": 100,
          "this_month": 80,
          "usual": 50,
          "months_compared": 6,
          "result": "higher"
        }
      ]
    }
  ],
  "reminder": "A flag is a reason to look. It is not proof of anything wrong.",
  "cannot_see": "This cannot see patients with stolen numbers, patients who got no care at either end, partial hospitalization trips, or patients shared with other companies. That needs data from Medicare or from other suppliers.",
  "sources": [
    {
      "id": "own-benchmark",
      "title": "OIG Compliance Program Guidance for Ambulance Suppliers, 68 FR 14245",
      "section": "Claims reviews",
      "url": "https://www.govinfo.gov/content/pkg/FR-2003-03-24/pdf/03-6866.pdf",
      "quote": "to develop a benchmark against which to measure performance"
    }
  ],
  "unverified": ["U-patterns", "U-pattern-data"]
}
```

| Field | Type | Meaning |
|---|---|---|
| `agency_id` | text | Leave out for every agency |
| `month` | text | `YYYY-MM` |
| `flags`, `measured` | list | For each agency: what rose, and every measure taken |
| `measure`, `words` | text | Which measure, by name and in words |
| `this_month` | number | The figure for this month |
| `compared_with` | text | In a flag: which part of its past |
| `unit` | text | `percent` or `number` |
| `counted` | number | How many trips or patients the figure rests on |
| `usual` | number | The agency's own usual figure |
| `months_compared` | number | How many earlier months |
| `result` | text | `usual`, `higher` or `not_enough_history` |
| `claims` | list | In a flag: the claims behind it |
| `answer` | object | In a flag, once someone looked: `flag_id`, `explanation`, `action`, `by`, `on` |
| `reminder`, `cannot_see` | text | What a flag does not mean, and what this cannot detect |

`pattern_answer` reads `by`, `passphrase`, `flag_id`, `explanation` and `action` (what was done, or "none needed"), and returns the flag.

## Overpayments

An overpayment starts as `looking`. A person decides `owed` or `not_owed`. Once owed, the clock runs. It ends as `returned`.

How the deadline is counted for Medicare:

- 60 days from the day it was identified (`return-60`).
- While related claims are looked into, the clock stops, for no longer than 180 days from that same first day (`return-180`). It then goes on with the days that were left. Tests use the two examples CMS published (`return-remainder`).
- It also stops while OIG or CMS has a disclosure, or while more time to pay is being asked for (`return-paused`).
- The money must be found within 6 years of when it came in (`return-6-years`).

Medicaid and Medicare Advantage money gets 60 days with no stop. For other plans and patients, 60 days is only a target. Both are marked unverified.

`overpayment_open` input:

```json
{
  "as_of": "2027-03-20",
  "agency_id": "BAY",
  "claim_id": "C-4",
  "found_by": "a biller",
  "cause": "Paid twice by the same payer",
  "paid_on": "2027-02-11",
  "amount_cents": 92840
}
```

`overpayments` output:

```json
{
  "as_of": "2027-03-01",
  "overpayments": [
    {
      "overpayment_id": "OP-1",
      "agency_id": "BAY",
      "claim_id": "C-1",
      "trip_id": "T-1",
      "payer_kind": "medicare",
      "payer_name": "Medicare Part B",
      "found_by": "sample SM-1",
      "cause": "mileage: The odometer photo shows two miles less.",
      "found_on": "2027-02-03",
      "paid_on": "2027-01-20",
      "status": "owed",
      "identified_on": "2027-02-03",
      "amount_cents": 4400,
      "how_counted": "Review of the claim against its chart.",
      "investigation": {
        "started_on": "2027-02-13",
        "steps": [{"on": "2027-02-13", "what": "Pulled every trip by that crew since August.", "by": "sam"}]
      },
      "clock": {
        "due_date": "2027-09-21",
        "days_left": 204,
        "paused": true,
        "due_date_if_the_pause_does_not_hold": "2027-04-04",
        "due_date_if_the_pause_ends_today": "2027-04-20",
        "words": "Paused while related claims are looked into. The date shown is the latest it could be.",
        "sources": ["return-60", "return-statute", "return-reason", "return-how", "return-180", "return-remainder"],
        "unverified": ["U-pause-count"]
      }
    }
  ]
}
```

| Field | Type | Meaning |
|---|---|---|
| `overpayment_id` | text | Such as `OP-1` |
| `claim_id`, `trip_id` | text | The claim, if there is one |
| `payer_kind`, `payer_name` | text | Who paid. A payer kind, or `patient`. Taken from the claim when it is on file |
| `found_by`, `cause` | text | What turned it up, and what went wrong |
| `found_on`, `paid_on`, `identified_on`, `returned_on` | date | First sign, when the money came in, when a person knew, when it went back |
| `status` | text | `looking`, `owed`, `not_owed` or `returned` |
| `amount_cents` | cents | May be left out until it is known |
| `claims` | list | `claim_id` and `amount_cents` for each. They must add up |
| `how_counted` | text | How the amount was worked out |
| `investigation` | object | `started_on`, `ended_on`, `steps` (`on`, `what`, `by`) |
| `pauses` | list | `kind`, `from`, `to`, `proof` |
| `approval_id`, `file` | text | The refund a person must approve, and the stored notice |
| `method`, `proof`, `reason` | text | How it went back, the proof, or why it is not owed |
| `clock` | object | `due_date`, `days_left` (below zero when late), `paused`, `due_date_if_the_pause_does_not_hold`, `due_date_if_the_pause_ends_today`, `words`, `sources`, `unverified` |

`overpayments` reads `as_of`, `agency_id` and `all` (`true` to include settled ones), all optional.

### overpayment_step

`overpayment_step` input:

```json
{
  "by": "sam",
  "passphrase": "sam likes made-up data",
  "as_of": "2027-03-15",
  "overpayment_id": "OP-1",
  "step": "investigation_end",
  "what": "Two claims in all.",
  "amount_cents": 8800,
  "claims": [{"claim_id": "C-1", "amount_cents": 4400}, {"claim_id": "C-3", "amount_cents": 4400}],
  "how_counted": "Two miles too many on each claim."
}
```

| Field | Type | Meaning |
|---|---|---|
| `step` | text | See below |
| `on` | date | When it happened, if not on `as_of` |
| `what` | text | What happened. Always needed |
| `pause_kind` | text | `oig_self_disclosure`, `cms_self_referral_disclosure` or `extended_repayment_request` |

| Step | What it needs |
|---|---|
| `owed`, `not_owed` | `what`: why |
| `investigation_start`, `investigation_step` | `what`: what was looked at. With no step for 30 days, the clock says the pause may not hold |
| `investigation_end` | `amount_cents` for everything found, and `how_counted` |
| `pause_start`, `pause_end` | `pause_kind` |
| `draft_refund` | `method`. It writes the notice and asks for approval. A new draft cancels the old approval |
| `returned` | An approved refund, `method`, and the proof in `what` |

Every step returns the overpayment.

`overpayment_import` input:

```json
{
  "as_of": "2027-03-20",
  "payer_kinds": {"LONEPRAIRIE": "commercial"},
  "credits": [
    {
      "agency_id": "BAY",
      "claim_id": "OLD-7",
      "owner": "LONEPRAIRIE",
      "amount_cents": 12000,
      "why": "Paid twice.",
      "status": "refund_proposed"
    }
  ]
}
```

`credits` is the list of that name in the payments engine's output: `agency_id`, `claim_id`, `owner`, `amount_cents`, `why`, `status`. `payer_kinds` says what kind each `owner` is, for claims not on file here. A credit already imported is skipped.

## Staff and the exclusion list

`staff_load` input:

```json
{
  "agency_id": "BAY",
  "staff": [
    {
      "staff_id": "S1",
      "last_name": "Okafor",
      "first_name": "Jonah",
      "chart_name": "J. Okafor",
      "birth_date": "1988-04-02",
      "npi": "9000000023",
      "certificates": [
        {
          "level": "paramedic",
          "number": "P-1001",
          "state": "TX",
          "valid_from": "2024-01-01",
          "valid_to": "2028-01-01"
        }
      ]
    },
    {
      "staff_id": "S2",
      "last_name": "Lindqvist",
      "first_name": "Tove",
      "chart_name": "T. Lindqvist",
      "birth_date": "1992-11-19",
      "certificates": [{"level": "emt", "number": "E-2002", "state": "TX", "valid_from": "2024-01-01", "valid_to": "2028-01-01"}]
    },
    {
      "staff_id": "S3",
      "last_name": "Marchetti",
      "first_name": "Rosa",
      "chart_name": "R. Marchetti",
      "birth_date": "1979-07-30",
      "other_names": [{"last_name": "Bellini", "first_name": "Rosa"}],
      "certificates": [{"level": "emt", "number": "E-2003", "state": "TX", "valid_from": "2024-01-01", "valid_to": "2028-01-01"}]
    },
    {"staff_id": "V1", "business_name": "Gulf Linen Supply"}
  ]
}
```

| Field | Type | Meaning |
|---|---|---|
| `staff_id` | text | Your own ID |
| `chart_name` | text | How charts write the name, such as `J. Okafor`. Two people may not share one |
| `other_names` | list | `last_name`, `first_name`. Maiden or former names |
| `business_name` | text | For a vendor |
| `birth_date`, `npi` |  | Both make matching surer |
| `certificates` | list | `level`, `number`, `state`, `valid_from`, `valid_to` |
| `staff` | number | Output. How many were loaded |

`screen` compares everyone with an exclusion list file. Use OIG's downloadable list, or any list saved in the same columns: `LASTNAME`, `FIRSTNAME`, `MIDNAME`, `BUSNAME`, `NPI`, `DOB`, `EXCLDATE`, `REINDATE`, `WVRSTATE`. Get the file from [OIG](https://oig.hhs.gov/exclusions/exclusions_list.asp). This program does not download it.

`screen` input:

```json
{"as_of": "2027-01-12", "path": "list.csv", "list_date": "2027-01-08"}
```

`screen` output:

```json
{
  "as_of": "2027-01-12",
  "list": {
    "list": "OIG LEIE",
    "list_date": "2027-01-08",
    "sha256": "99a42977e31b0ab13f4dfe6201e09ce894ad8990d7973f788e6e8ad4b2549858",
    "rows": 1,
    "loaded_on": "2027-01-12"
  },
  "not_on_list": 3,
  "needs_a_person": [
    {
      "agency_id": "BAY",
      "staff_id": "S3",
      "result": "possible_match",
      "list_date": "2027-01-08",
      "checked_on": "2027-01-12",
      "matches": [
        {
          "row": "1de289e053e2e00367eed7feeb5c73fa4433bb1d6a48a73209fc3e009f0dc29e",
          "list": "OIG LEIE",
          "why": "the same name, with a birth date missing",
          "excluded_on": "2027-01-03"
        }
      ]
    }
  ],
  "warnings": [],
  "sources": [
    {
      "id": "screen-monthly",
      "title": "OIG Special Advisory Bulletin on the Effect of Exclusion, May 8, 2013",
      "section": "How frequently to screen",
      "url": "https://oig.hhs.gov/exclusions/files/sab-05092013.pdf",
      "quote": "screening employees and contractors each month best minimizes potential overpayment and CMP liability"
    }
  ],
  "unverified": ["U-name-match", "U-texas-exclusions"]
}
```

| Field | Type | Meaning |
|---|---|---|
| `list` | text | Input: the list's name. `OIG LEIE` when left out. Output: `list`, `list_date`, `sha256`, `rows`, `loaded_on` |
| `path`, `list_date` | text, date | The file, and the day it was published |
| `not_on_list` | number | How many had no match |
| `needs_a_person` | list | `agency_id`, `staff_id`, `result` (`possible_match` or `excluded`), `list_date`, `checked_on`, `excluded_on`, `matches` |
| `matches` | list | `row` (names the line of the list), `list`, `why`, `excluded_on`, `waiver_state`, `answer` |
| `warnings` | list | Such as a list more than a month old |

A list from a State never stands in for OIG's: `list_date` for each person is always the date of the OIG list. A possible match on any list stops every claim that person worked on until someone settles it. Only OIG's online search can prove a match (`screen-verify`).

`screen_answer` input:

```json
{
  "by": "ines",
  "passphrase": "ines likes made-up data",
  "as_of": "2027-01-12",
  "agency_id": "BAY",
  "staff_id": "S3",
  "row": "1de289e053e2e00367eed7feeb5c73fa4433bb1d6a48a73209fc3e009f0dc29e",
  "answer": "different_person",
  "proof": "Searched online with her SSN. No match. Screenshot saved."
}
```

`answer` is `same_person` or `different_person`. It is remembered for that line of the list. The output is the new result with `next` (what to do) and `claims_to_look_at` (claims already sent with an excluded person on the crew).

`screens` takes an `agency_id`, or nothing for all, and gives the same `needs_a_person` list from the last search. It searches nothing.

## Monthly samples

`sample` draws once for each agency and month, and never again, so nobody can keep drawing until they like the result. A claim recorded late joins the next month's draw. `today` lists every month that was not drawn, the oldest first, so a month nobody looked at is not forgotten. Draw them in that order.

`samples` takes `agency_id` and `all`, both optional, and gives `samples`: a list of what `sample` gives.

To repeat a draw: take the SHA-256 of `seed|claim_id` for every claim in the pool, sort, and take the first ones.

`sample` input:

```json
{"as_of": "2027-02-02", "agency_id": "BAY", "month": "2027-01"}
```

`review` input:

```json
{
  "by": "ines",
  "passphrase": "ines likes made-up data",
  "as_of": "2027-02-03",
  "sample_id": "SM-1",
  "claim_id": "C-1",
  "errors": [{"kind": "mileage", "note": "The odometer photo shows two miles less."}],
  "overpaid_cents": 4400,
  "underpaid_cents": 0,
  "notes": "Read the chart and the photo."
}
```

`review` output:

```json
{
  "sample_id": "SM-1",
  "agency_id": "BAY",
  "month": "2027-01",
  "seed": "983525ccb310edfb63f84ea3f5ca9358",
  "pool_count": 2,
  "file": "75796fc9685552e93c789f026dbeabc26bbec5797f2b87d903a324518212efcc",
  "claims": ["C-3", "C-1"],
  "drawn_on": "2027-02-02",
  "reviewed": 1,
  "left_to_review": ["C-3"],
  "claims_with_errors": 1,
  "error_percent": 100,
  "likely_low_percent": 20.7,
  "likely_high_percent": 100,
  "paid_cents": 92840,
  "overpaid_cents": 4400,
  "money_error_percent": 4.7,
  "look_wider": false,
  "reviews": [
    {
      "sample_id": "SM-1",
      "claim_id": "C-1",
      "errors": [{"kind": "mileage", "note": "The odometer photo shows two miles less."}],
      "overpaid_cents": 4400,
      "underpaid_cents": 0,
      "notes": "Read the chart and the photo.",
      "by": "ines",
      "on": "2027-02-03",
      "overpayment_id": "OP-1"
    }
  ],
  "words": "1 of 2 reviewed. 1 had an error. Across all 2 claims the true share is probably between 20.7% and 100.0%.",
  "sources": [
    {
      "id": "sample-random",
      "title": "OIG Compliance Program Guidance for Ambulance Suppliers, 68 FR 14245",
      "section": "Claims reviews",
      "url": "https://www.govinfo.gov/content/pkg/FR-2003-03-24/pdf/03-6866.pdf",
      "quote": "an acceptable number of claims should be randomly selected"
    }
  ],
  "unverified": ["U-sample-size", "U-sample-errors"]
}
```

| Field | Type | Meaning |
|---|---|---|
| `sample_id` | text | Such as `SM-1` |
| `seed`, `pool_count`, `file`, `drawn_on` |  | How it was drawn, from how many, the stored list, and when |
| `claims` | list | The claims to review |
| `errors` | list | `kind` (`level`, `necessity`, `mileage`, `signature`, `certification`, `duplicate`, `patient`, `route` or `other`) and `note`. Empty means the claim was right |
| `overpaid_cents`, `underpaid_cents` | cents | Money paid wrong. An overpayment opens the same day, because now someone knows |
| `notes` | text | Anything else |
| `reviewed`, `left_to_review`, `claims_with_errors`, `reviews` |  | Progress so far. A review also has `by`, `on` and `overpayment_id` |
| `error_percent`, `likely_low_percent`, `likely_high_percent` | number | The share with errors, and the 95% range (Wilson) for every claim that month |
| `money_error_percent`, `paid_cents` |  | Overpaid money as a share of what was paid on the reviewed claims |
| `look_wider` | yes/no | The money in error passed the limit in `settings` |
| `words` | text | The same in a sentence |

The person who coded or released a claim cannot review it (`sample-reviewer`).

## Audit letters

### letter_add

`letter_add` input:

```json
{
  "as_of": "2027-04-10",
  "agency_id": "BAY",
  "agency_name": "Bayline EMS",
  "sender": {"kind": "mac", "name": "Made-Up Medicare Contractor", "address": "PO Box 1, Nowhere, TX 00000"},
  "reference": "ADR-0001",
  "letter_date": "2027-04-05",
  "received_date": "2027-04-10",
  "stage": "after_payment",
  "claim_ids": ["C-1"]
}
```

`letter_add` output:

```json
{
  "case_id": "AU-1",
  "agency_id": "BAY",
  "agency_name": "Bayline EMS",
  "sender": {"kind": "mac", "name": "Made-Up Medicare Contractor", "address": "PO Box 1, Nowhere, TX 00000"},
  "reference": "ADR-0001",
  "letter_date": "2027-04-05",
  "received_date": "2027-04-10",
  "stage": "after_payment",
  "subpoena_or_demand": false,
  "due_date": "2027-05-20",
  "due_date_from": "the rule: 45 days from the letter's date",
  "claims": [{"claim_id": "C-1", "trip_id": "T-1", "file": "065473efba1e2370d1fdc74f0ff0e471a17b9e384d222820a464faba55cf0bbc"}],
  "opened_on": "2027-04-10",
  "status": "open",
  "days_left": 40,
  "words": "40 days left.",
  "needs": [
    {
      "claim_id": "C-1",
      "kind": "run_report",
      "why": "It shows what was wrong with the patient, the care given and the miles.",
      "sources": ["keep-records"],
      "have": false
    },
    {
      "claim_id": "C-1",
      "kind": "mileage_record",
      "why": "It proves the loaded miles.",
      "sources": ["loaded-miles"],
      "have": false
    },
    {
      "claim_id": "C-1",
      "kind": "signature_form",
      "why": "It lets the agency bill.",
      "sources": ["signature"],
      "have": false
    },
    {
      "claim_id": "C-1",
      "kind": "crew_certificates",
      "why": "They prove the crew was qualified that day.",
      "sources": ["crew-papers"],
      "have": false
    },
    {
      "claim_id": "C-1",
      "kind": "dispatch_record",
      "why": "It shows the 911 call, the reported problem and the immediate response.",
      "sources": ["emergency", "als-assessment"],
      "have": false
    }
  ],
  "missing": [
    "C-1: Run report. It shows what was wrong with the patient, the care given and the miles.",
    "C-1: Mileage record. It proves the loaded miles.",
    "C-1: Signature form. It lets the agency bill.",
    "C-1: Crew certificates. They prove the crew was qualified that day.",
    "C-1: Dispatch record. It shows the 911 call, the reported problem and the immediate response."
  ],
  "problems": [],
  "next": ["Keep every record as it is. Do not correct, add to or delete a chart that is under review."],
  "records": [],
  "sources": [
    {
      "id": "answer-45",
      "title": "42 CFR 405.929",
      "section": "(b)(1)",
      "url": "https://www.ecfr.gov/current/title-42/section-405.929",
      "quote": "will be provided 45 calendar days to submit additional documentation in response to a contractor's request"
    }
  ],
  "unverified": ["U-letter-late"]
}
```

| Field | Type | Meaning |
|---|---|---|
| `sender` | object | `kind`, `name`, `address`. Kinds: `mac`, `rac`, `smrc`, `cert`, `upic`, `medicaid`, `plan`, `oig`, `justice_department`, `court`, `other` |
| `agency_name`, `reference` | text | For the index |
| `letter_date`, `received_date` | date | The letter's own date, and the day it came |
| `stage` | text | `before_payment` or `after_payment` |
| `subpoena_or_demand` | yes/no | Adds the lawyer step |
| `printed_due_date` | date | The date on the letter. It wins over any rule |
| `claim_ids` | list | What the letter asks about |
| `asks_for` | list | Extra record kinds it names |
| `case_id` | text | Such as `AU-1` |
| `due_date`, `due_date_from`, `days_left`, `words` |  | The countdown, and where the date came from |
| `claims` | list | `claim_id`, `trip_id`, `file`. The claim and chart are frozen as they stood that day |
| `needs` | list | `claim_id`, `kind`, `why`, `sources`, `have`. What proves this claim, worked out from the claim itself |
| `missing` | list | What is not in yet, in words |
| `problems` | list | Records with a doubt, and charts that changed after the letter |
| `next` | list | What to do now |
| `records` | list | What is in the case |
| `opened_on`, `status`, `outcome` |  | `open`, `sent` or `closed` |
| `packet`, `sent` | object | See below. `sent` has `on`, `method`, `proof`, `by` |

With no printed date, Medicare contractors get 45 days from the letter's date (`answer-45`) and a UPIC gets 30 (`answer-30`). For any other sender no date is guessed. The case says to get one.

`letters` reads `as_of`, `agency_id`, `case_id` and `all`, all optional, and returns `letters`, a list of cases, soonest first. `letter_extend` reads `by`, `passphrase`, `case_id`, `due_date` and `proof`. `letter_close` reads `by`, `passphrase`, `case_id` and `outcome`. Both return the case.

### record_add

`record_add` input:

```json
{
  "as_of": "2027-04-12",
  "case_id": "AU-1",
  "claim_id": "C-1",
  "kind": "run_report",
  "title": "Run report for T-1",
  "path": "run.pdf",
  "made_on": "2026-12-14",
  "shows": {"last_name": "Pickering", "first_name": "Dale", "birth_date": "1944-07-15", "date_of_service": "2026-12-14"}
}
```

| Field | Type | Meaning |
|---|---|---|
| `claim_id` | text | Leave out for a record that covers the whole case: `crew_certificates`, `vehicle_license` or `other` |
| `kind` | text | `run_report`, `signature_form`, `facility_proof`, `physician_certification`, `certification_attempts`, `prior_authorization`, `dispatch_record`, `mileage_record`, `crew_certificates`, `vehicle_license`, `facility_records`, `patient_notice`, `remittance` or `other` |
| `title`, `path` | text | Its name, and a PDF, JPEG, PNG or text file |
| `made_on` | date | The day the record itself was made |
| `shows` | object | Whose record the page says it is: `last_name`, `first_name`, `birth_date`, `date_of_service` |

A record for another patient or another day is refused. So is a claim the letter never asked about, and a PDF that needs a password. If `shows` is left out, the person who approves must confirm whose it is.

It returns the case. A record in it has `record_id`, `case_id`, `claim_id`, `kind`, `title`, `format`, `pages`, `file`, `made_on`, `added_on`, `problems` and `removed`. `record_remove` reads `by`, `passphrase`, `case_id`, `record_id` and `reason`. The document stays stored, and the reason stays in the log.

### packet

`packet` input:

```json
{"as_of": "2027-04-20", "case_id": "AU-1", "save_to": "packet.pdf"}
```

`packet` output:

```json
{
  "file": "d78b152b8375d7add50b068ac0c11f893ddb9a6565e771913a0060c78958e174",
  "pages": 3,
  "made_on": "2027-04-20",
  "approval_id": "AP-2",
  "items": [
    {
      "number": 1,
      "claim_id": "C-1",
      "kind": "claim_copy",
      "title": "Claim as billed",
      "from_page": 2,
      "to_page": 2,
      "made_on": "2027-04-20",
      "sha256": "9989077915b754d8dff62b0d87f47b5e8e2f5c6efd3f0109b02901f0e4f58a3a"
    },
    {
      "number": 2,
      "claim_id": "C-1",
      "kind": "run_report",
      "title": "Run report for T-1",
      "from_page": 3,
      "to_page": 3,
      "made_on": "2026-12-14",
      "sha256": "01307a12a75d86bc5aab2c404914a073f9f4f193dc4cb30d0d9eafb1a5f4f2c9"
    }
  ],
  "missing": [
    "C-1: Mileage record. It proves the loaded miles.",
    "C-1: Signature form. It lets the agency bill.",
    "C-1: Crew certificates. They prove the crew was qualified that day.",
    "C-1: Dispatch record. It shows the 911 call, the reported problem and the immediate response."
  ],
  "holds": ["RE-1"],
  "sha256": "d78b152b8375d7add50b068ac0c11f893ddb9a6565e771913a0060c78958e174",
  "must_acknowledge": [
    "C-1: Mileage record. It proves the loaded miles.",
    "C-1: Signature form. It lets the agency bill.",
    "C-1: Crew certificates. They prove the crew was qualified that day.",
    "C-1: Dispatch record. It shows the 911 call, the reported problem and the immediate response."
  ],
  "days_left": 45,
  "words": "45 days left.",
  "saved_to": "packet.pdf"
}
```

| Field | Type | Meaning |
|---|---|---|
| `save_to`, `saved_to` | text | Where the PDF goes |
| `items` | list | The index: `number`, `claim_id`, `kind`, `title`, `from_page`, `to_page`, `made_on`, `sha256` |
| `pages`, `made_on` |  | The whole packet |
| `missing` | list | What is not in it. This is for you. The PDF does not list it |
| `holds` | list | The records inside, so a later change is noticed |
| `approval_id`, `sha256` | text | What to approve |
| `must_acknowledge` | list | Each point the person must copy back to show they saw it |

The first page is the index: every record with its pages, the day it was made and a fingerprint. Each page is numbered. A record made after the letter says so. If anything is added or removed later, the packet must be made and approved again.

`packet_sent` reads `by`, `passphrase`, `case_id`, `sent_on`, `method` and `proof`. It works only after approval, and adds a line to each patient's list of disclosures.

## Disclosures

`disclosure_draft` input:

```json
{
  "as_of": "2027-03-21",
  "agency_id": "BAY",
  "kind": "payer_notice",
  "to": {"kind": "mac", "name": "Made-Up Medicare Contractor", "address": "PO Box 1, Nowhere, TX 00000"},
  "purpose": "Tell the contractor about two overpaid claims",
  "what": "Two claims were billed with too many miles. Check 1001 returns the money.",
  "overpayment_ids": ["OP-1"]
}
```

| Field | Type | Meaning |
|---|---|---|
| `kind` | text | `self_disclosure`, `payer_notice`, `record_release` or `other`. A sent audit packet is listed as `audit_packet` |
| `to` | object | `kind`, `name`, `address` |
| `purpose`, `what` | text | Why, and what is being told |
| `overpayment_ids` | list | Their facts and amounts are added to the text |
| `claim_id` | text | Needed for a `record_release` |
| `text`, `sha256`, `approval_id`, `must_acknowledge` |  | Output. The draft, and what to approve |
| `disclosure_id`, `status`, `sent_on`, `method`, `proof`, `case_id`, `file` |  | `draft` or `sent` |

`disclosure_sent` reads `by`, `passphrase`, `disclosure_id`, `sent_on`, `method` and `proof`. `disclosures` reads `agency_id` and an optional `claim_id`, and returns `disclosures`. With a `claim_id` it is the list that patient may ask for: everything sent about them in six years (`disclose-list`).

## People and approvals

A person approves every packet, refund and disclosure. The program cannot do it: an approval needs the person's own passphrase, and it is tied to the SHA-256 of what they saw. If the content changes, the approval is gone.

`people_set` input:

```json
{
  "people": [
    {
      "person_id": "maria",
      "name": "Maria Delacroix",
      "may": ["manage", "claims"],
      "new_passphrase": "at least 12 characters"
    }
  ]
}
```

| Field | Type | Meaning |
|---|---|---|
| `person_id`, `name` | text | A real person's first and last name |
| `may` | list | `manage`, `claims`, `refunds`, `packets`, `disclosures`, `samples`, `screens` |
| `active` | yes/no | `false` when they leave |
| `new_passphrase` | text | Kept scrambled (PBKDF2-SHA-256, 600,000 rounds), outside the log |
| `people` | list | Output: `person_id`, `name`, `may`, `active` |

The first call needs no `by`. After that, only someone with `manage` can change the list. `passphrase_change` reads `by`, `passphrase` and `new_passphrase`. Refused tries are logged.

`approvals` output:

```json
{
  "approvals": [
    {
      "approval_id": "AP-1",
      "kind": "refund",
      "agency_id": "BAY",
      "ref": "OP-1",
      "sha256": "7eea971df8238e042ea550d1d2da589f41e9a9fe348835c34228c6c155bf3c67",
      "summary": "Return $88.00 to Medicare Part B for mileage: The odometer photo shows two miles less.",
      "must_acknowledge": [],
      "status": "waiting",
      "asked_on": "2027-03-16"
    }
  ]
}
```

`approve` input:

```json
{
  "by": "sam",
  "passphrase": "sam likes made-up data",
  "as_of": "2027-04-20",
  "approval_id": "AP-2",
  "sha256": "d78b152b8375d7add50b068ac0c11f893ddb9a6565e771913a0060c78958e174",
  "acknowledge": [
    "C-1: Mileage record. It proves the loaded miles.",
    "C-1: Signature form. It lets the agency bill.",
    "C-1: Crew certificates. They prove the crew was qualified that day.",
    "C-1: Dispatch record. It shows the 911 call, the reported problem and the immediate response."
  ]
}
```

`approvals` reads `agency_id` and `all`, both optional. `reject` reads `by`, `passphrase`, `approval_id` and `reason`. An approval has `approval_id`, `kind`, `agency_id`, `ref`, `sha256`, `summary`, `must_acknowledge`, `status` (`waiting`, `approved`, `rejected` or `replaced`), `asked_on`, `by`, `on` and `reason`. Give back every line of `must_acknowledge` in `acknowledge`.

### settings

`settings` input:

```json
{
  "by": "maria",
  "passphrase": "maria likes made-up data",
  "settings": {
    "sample_size": 40,
    "sample_error_percent": 5,
    "pattern_standard_deviations": 3,
    "pattern_smallest_change_percent": 10,
    "pattern_least_trips": 20,
    "pattern_least_months": 3,
    "remind_days": 14,
    "investigation_quiet_days": 30
  }
}
```

| Setting | Default | Meaning |
|---|---|---|
| `sample_size` | 30 | Claims to review each month for each agency |
| `sample_error_percent` | 5 | Share of money in error that calls for a wider look |
| `pattern_standard_deviations` | 3 | How far above usual a month must be |
| `pattern_smallest_change_percent` | 10 | Points for a share, percent for an average |
| `pattern_least_trips`, `pattern_least_months` | 20, 3 | Too little to judge below this |
| `remind_days` | 14 | When `today` calls something urgent |
| `investigation_quiet_days` | 30 | How long without a step before the clock warns |

Send `{}` to read them. To change any, send all of them.

### today

`today` output:

```json
{
  "as_of": "2027-04-16",
  "due": [
    {
      "kind": "overpayment",
      "agency_id": "BAY",
      "ref": "OP-2",
      "what": "Nobody has decided yet. The 60 days start the day someone knows it is an overpayment, or the day they chose not to look. Look now.",
      "urgent": true
    },
    {
      "kind": "overpayment",
      "agency_id": "BAY",
      "ref": "OP-3",
      "what": "Nobody has decided yet. The 60 days start the day someone knows it is an overpayment, or the day they chose not to look. Look now.",
      "urgent": true
    },
    {
      "kind": "overpayment",
      "agency_id": "BAY",
      "ref": "OP-1",
      "what": "18 days left.",
      "due_date": "2027-05-04",
      "days_left": 18,
      "urgent": false
    },
    {"kind": "sample", "agency_id": "BAY", "ref": "SM-1", "what": "1 sampled claim still to review.", "urgent": false},
    {
      "kind": "screening",
      "agency_id": "BAY",
      "ref": "BAY",
      "what": "The exclusion list last used is from 2027-01-08. Check staff against this month's list.",
      "urgent": false
    }
  ]
}
```

`kind` is `audit_letter`, `overpayment`, `approval`, `claims`, `sample`, `screening`, `exclusion` or `pattern`. `ref` is the ID to use. `urgent` ones come first. The list is in `due`, with `what`, `due_date` and `days_left`.

## The log

Everything is in `log.jsonl`, one JSON object on each line. Nothing is ever changed or removed. When the program opens, it rebuilds all it knows from the log, and refuses to work if any line was changed.

`log` output:

```json
{
  "entries": [
    {
      "seq": 19,
      "at": "2026-12-30T21:35:20.410Z",
      "who": "person:maria",
      "action": "claim_released",
      "agency_id": "BAY",
      "trip_id": "T-9",
      "claim_id": "C-9",
      "data": {
        "by": "maria",
        "on": "2026-12-30",
        "reason": "Crew confirmed two staff carried his weight.",
        "file": "4ff5edbf36343137ca6e6066a44e11e877a7e84ff755e595f0a3b2365d1fcf0d",
        "what": ["medical_necessity: The chart says \"walked\", which argues against needing an ambulance."]
      },
      "prev": "d06b921f2ca2bbf1cb1ed2f9aeb3be47605075b70a594725e82e6782ef079abd",
      "hash": "91af2b15333a385bed3be01441e51bb0afe575daa8c19d573427ae67a1b2c058"
    }
  ]
}
```

| Field | Type | Meaning |
|---|---|---|
| `seq`, `at` | number, time | Line number, and the computer's clock in UTC |
| `who` | text | `software:compliance` or `person:ID` |
| `action`, `agency_id`, `trip_id`, `claim_id`, `ref` | text | What was done, to what |
| `data` | object | The decision itself |
| `prev`, `hash` | text | The hash of the line before, and of this one |

`log` reads any of `agency_id`, `trip_id`, `claim_id`, `ref`, `who` and `action`, and returns the matching `entries`.

**To check it without this program:** take a line without its last 75 characters, add `}`, and take the SHA-256. It must equal `hash`. `prev` must equal the `hash` of the line above, or 64 zeros on the first line. A test does this in Python.

Charts, claims, packets and staff lists are stored under their own SHA-256 in `files`, and the log names each one.

**What a hash chain cannot do.** Someone with full control of the computer could cut lines off the end, or rewrite the whole log and make it agree again. So keep a copy of the newest hash somewhere else, such as an email to a second person. `checkpoint` prints it: `seq`, `hash`, `at`. Every packet's index prints it too.

`verify` reads `checkpoints`, a list of the ones you kept, and returns `ok`, `entries`, `problems` (`where`, `why`), `newest` and `limits`.

### The data folder

| What | Why it matters |
|---|---|
| `log.jsonl` | IDs, not names. Still treat it as patient records, because the reasons describe care |
| `files` | Whole charts, claims and packets. Keep the folder on an encrypted disk that few people can open |
| `lock` | Makes two programs take turns |

Back up the whole folder. Records must be kept for 7 years from the date of service (`keep-7-years`). Nothing here deletes any.

## Not verified

No official page was found, or could be opened, for these. The program does the safer thing and says so in `unverified` each time.

| ID | What is not known | What it does until then |
|---|---|---|
| U-map-limit | How far the charted miles may be from the map before an auditor objects. | Asks a person when the chart is over the map by more than the agency's own limit (15% if none is set) and by at least 3 miles. |
| U-words | Which words in a chart make necessity weak or contradict it. No official list exists. | Uses its own word list. A match only asks a person. It never proves anything. |
| U-scope | Which procedures and drugs State law keeps for ALS staff. | Uses the lists the agency supplies. If the lists do not settle it, a person decides. |
| U-emergency-equivalent | Whether an immediate response to a direct call, not through 911, counts as an emergency where 911 exists. | Asks a person. |
| U-codes | How to check codes other than A0425 to A0429, A0433 and A0434, including air ambulance and paramedic intercept. | Asks a person. |
| U-plan-rules | What plans other than Original Medicare and Texas Medicaid ask for: covered places, certification, prior approval, rounding, and how they want the name written when their card and the chart differ. | Uses the contract terms on the trip if there are any. If not, it adds an unverified note and still checks that the claim is true. |
| U-tx-after-medicare | Whether Texas Medicaid wants its own prior authorization once Medicare or a Medicare Advantage plan has covered the trip. Its ambulance handbook, section 2.4.3, says to ask for one at the same time, in case Medicare denies. | Lets the claim go with a note when the first payer covered every line. Asks for the authorization when it did not. |
| U-plan-signature | Whether each other plan needs a patient signature. | Asks a person when none is on file. |
| U-lifetime-signature | Whether a form signed before the trip covers later trips. | Asks a person. |
| U-two-trips | How each payer wants two real trips on one day marked so they are not taken as copies. | Asks a person when both trips have times that show two trips. Stops the claim when they do not. |
| U-corrected-claims | How each payer wants a corrected claim marked. | Asks a person to release a claim that replaces an earlier one. |
| U-snf | The full list of nursing facility services that may be billed apart from a Part A stay. | Accepts the exceptions named on the trip and asks for one when it is missing. |
| U-chart-gap | How late a chart entry may be before it carries less weight. | Any labelled change to a part of the chart that supports payment goes to a person. |
| U-patterns | What size of change an auditor would notice in one agency. | Flags a month more than 3 standard deviations above the agency's own months and above a smallest change. A person can change both. |
| U-pattern-data | Three of the seven warning signs OIG used need Medicare's own data: no service at either end, stolen patient numbers, and partial hospitalization. A fourth, patients shared between suppliers, needs other companies' data. | Not checked. The report says so each time. |
| U-sample-size | How many claims to review each month. OIG says it cannot give a number. | Takes 30, or all of them if there are fewer. A person can change it. |
| U-sample-errors | How many errors in a sample mean that more claims must be looked at. | Warns at 5% of the money. A person can change it. |
| U-pause-count | How the days are counted when a pause starts or ends partway through a day. | Follows CMS's example: the start day still counts, and the count goes on the day after the pause ends. |
| U-return-medicaid | Whether the 180-day pause applies to Medicaid money. The federal rule with the pause covers Medicare Parts A and B only. | Gives Medicaid money 60 days with no pause. |
| U-return-advantage | How the 60 days work for money from a Medicare Advantage plan. The law covers the program, but the detailed rule does not cover these plans. | Gives it 60 days with no pause. |
| U-return-plans | Deadlines to return money to commercial and other plans, and to patients. They depend on contracts and State law. | Shows 60 days as a target, marked unverified. |
| U-letter-due | How long other senders give for an answer: Medicaid, commercial plans, and any sender not listed. | Uses the date printed on the letter. If there is none, it gives no date and asks a person to get one. |
| U-letter-late | Whether a sender counts from the letter's date or the day it arrived. | Counts from the letter's date, which is the earlier one. |
| U-texas-exclusions | The Texas HHSC exclusion list page refused to open, so its format and rules were not read. SAM.gov was not read either. | Checks any list saved in the OIG file's columns. It does not say those lists were checked. |
| U-name-match | How close two names must be to count as a possible match. | The same NPI, the same name, or the same birth date with a close name goes to a person. |
| U-accounting | Whether records sent to a payer's reviewer must be on the patient's list of disclosures, since payment disclosures are left out. | Lists every one, which is the safer side. |
| U-self-disclosure | What a self-disclosure must contain. The submission form was not read. | Drafts the facts only and says a lawyer must finish it. |
| U-lawyer | When a letter needs a lawyer. That is a legal judgment. | Says to call one for any letter from OIG, the Justice Department or a prosecutor, and for any subpoena or demand. |
| U-balance-bill | State and plan limits on billing a patient above the plan's figure, for commercial plans. | Allows only the amount the plan says the patient owes. Anything above that goes to a person. |
| U-notice | Exactly which Medicare notice makes a patient responsible for a refused trip, and when an ambulance may use one. | Stops the bill if no signed notice is on file. With one, a person decides. |

## Sources

Every page was read on 2026-12-30. `COMPLIANCE_LIVE=1 go test ./engine -run TestQuotes` opens each one and looks for the quoted words. `sources` prints the quotes. It returns `read_on`, `sources` and `unverified` (`id`, `what`, `what_it_does_until_confirmed`).

| ID | Source |
|---|---|
| `necessity` | [42 CFR 410.40, (e)(1)](https://www.ecfr.gov/current/title-42/section-410.40) |
| `necessity-level` | [42 CFR 410.40, (e)(1)](https://www.ecfr.gov/current/title-42/section-410.40) |
| `necessity-manual` | [Medicare Benefit Policy Manual, chapter 10, 10.2.1](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/bp102c10.pdf) |
| `pcs-repetitive` | [42 CFR 410.40, (e)(2)(i)](https://www.ecfr.gov/current/title-42/section-410.40) |
| `pcs-other` | [42 CFR 410.40, (e)(3)(i)](https://www.ecfr.gov/current/title-42/section-410.40) |
| `pcs-late` | [42 CFR 410.40, (e)(3)(iv)](https://www.ecfr.gov/current/title-42/section-410.40) |
| `pcs-who` | [42 CFR 410.40, (a)](https://www.ecfr.gov/current/title-42/section-410.40) |
| `pcs-not-proof` | [42 CFR 410.40, (e)(3)(v)](https://www.ecfr.gov/current/title-42/section-410.40) |
| `keep-records` | [42 CFR 410.40, (e)(3)(v)](https://www.ecfr.gov/current/title-42/section-410.40) |
| `destinations` | [42 CFR 410.40, (f)](https://www.ecfr.gov/current/title-42/section-410.40) |
| `crew` | [42 CFR 410.41, (b)](https://www.ecfr.gov/current/title-42/section-410.41) |
| `crew-papers` | [42 CFR 410.41, (c)(2)](https://www.ecfr.gov/current/title-42/section-410.41) |
| `emergency` | [42 CFR 414.605, Emergency response](https://www.ecfr.gov/current/title-42/section-414.605) |
| `als-assessment` | [42 CFR 414.605, ALS assessment](https://www.ecfr.gov/current/title-42/section-414.605) |
| `als1` | [42 CFR 414.605, ALS1](https://www.ecfr.gov/current/title-42/section-414.605) |
| `als2` | [42 CFR 414.605, ALS2](https://www.ecfr.gov/current/title-42/section-414.605) |
| `sct` | [42 CFR 414.605, SCT](https://www.ecfr.gov/current/title-42/section-414.605) |
| `loaded-miles` | [42 CFR 414.605, Loaded mileage](https://www.ecfr.gov/current/title-42/section-414.605) |
| `miles-tenth` | [Medicare Claims Processing Manual, chapter 15, 30.1.2](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) |
| `miles-whole` | [Medicare Claims Processing Manual, chapter 15, 30.1.2](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) |
| `route-letters` | [Medicare Claims Processing Manual, chapter 15, 30](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) |
| `one-unit` | [Medicare Claims Processing Manual, chapter 15, 30.2.1](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) |
| `inpatient` | [Medicare Claims Processing Manual, chapter 15, 30.1.4](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) |
| `snf` | [Medicare Claims Processing Manual, chapter 15, 30.2.2](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf) |
| `no-transport` | [Medicare Benefit Policy Manual, chapter 10, 10.2.6](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/bp102c10.pdf) |
| `death` | [Medicare Benefit Policy Manual, chapter 10, 10.2.6](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/bp102c10.pdf) |
| `signature` | [42 CFR 424.36, (a)](https://www.ecfr.gov/current/title-42/section-424.36) |
| `signature-other` | [42 CFR 424.36, (b)](https://www.ecfr.gov/current/title-42/section-424.36) |
| `signature-crew` | [42 CFR 424.36, (b)(6)](https://www.ecfr.gov/current/title-42/section-424.36) |
| `signature-facility` | [42 CFR 424.36, (b)(6)(ii)(C)](https://www.ecfr.gov/current/title-42/section-424.36) |
| `late-entries` | [Medicare Program Integrity Manual, chapter 3, 3.3.2.5](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/pim83c03.pdf) |
| `duplicates` | [Medicare Claims Processing Manual, chapter 1, 120.2](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c01.pdf) |
| `duplicate-paid` | [OIG Compliance Program Guidance for Ambulance Suppliers, 68 FR 14245, Appendix and section III](https://www.govinfo.gov/content/pkg/FR-2003-03-24/pdf/03-6866.pdf) |
| `before-billing` | [OIG Compliance Program Guidance for Ambulance Suppliers, 68 FR 14245, Pre-billing review](https://www.govinfo.gov/content/pkg/FR-2003-03-24/pdf/03-6866.pdf) |
| `not-as-claimed` | [42 CFR 1003.200, (a)(1)](https://www.ecfr.gov/current/title-42/section-1003.200) |
| `false-claim` | [31 U.S.C. 3729, (a)(1)(A)](https://www.govinfo.gov/content/pkg/USCODE-2024-title31/html/USCODE-2024-title31-subtitleIII-chap37-subchapIII-sec3729.htm) |
| `false-record` | [31 U.S.C. 3729, (a)(1)(B)](https://www.govinfo.gov/content/pkg/USCODE-2024-title31/html/USCODE-2024-title31-subtitleIII-chap37-subchapIII-sec3729.htm) |
| `false-any-plan` | [18 U.S.C. 1347, (a)](https://www.govinfo.gov/content/pkg/USCODE-2024-title18/html/USCODE-2024-title18-partI-chap63-sec1347.htm) |
| `false-statement-any-plan` | [18 U.S.C. 1035, (a)](https://www.govinfo.gov/content/pkg/USCODE-2024-title18/html/USCODE-2024-title18-partI-chap47-sec1035.htm) |
| `do-not-alter` | [18 U.S.C. 1519](https://www.govinfo.gov/content/pkg/USCODE-2024-title18/html/USCODE-2024-title18-partI-chap73-sec1519.htm) |
| `excluded` | [42 CFR 1001.1901, (b)(1)](https://www.ecfr.gov/current/title-42/section-1001.1901) |
| `screen-monthly` | [OIG Special Advisory Bulletin on the Effect of Exclusion, May 8, 2013, How frequently to screen](https://oig.hhs.gov/exclusions/files/sab-05092013.pdf) |
| `screen-verify` | [OIG Special Advisory Bulletin on the Effect of Exclusion, May 8, 2013, LEIE](https://oig.hhs.gov/exclusions/files/sab-05092013.pdf) |
| `return-60` | [42 CFR 401.305, (b)(1)(i)](https://www.ecfr.gov/current/title-42/section-401.305) |
| `return-180` | [42 CFR 401.305, (b)(3)(ii)](https://www.ecfr.gov/current/title-42/section-401.305) |
| `return-paused` | [42 CFR 401.305, (b)(2)](https://www.ecfr.gov/current/title-42/section-401.305) |
| `return-remainder` | [CMS final rule, 89 FR 97710, December 9, 2024, Preamble on 42 CFR 401.305(b)(3)](https://www.govinfo.gov/content/pkg/FR-2024-12-09/pdf/2024-25382.pdf) |
| `return-how` | [42 CFR 401.305, (d)(1)](https://www.ecfr.gov/current/title-42/section-401.305) |
| `return-6-years` | [42 CFR 401.305, (f)](https://www.ecfr.gov/current/title-42/section-401.305) |
| `return-statute` | [42 U.S.C. 1320a-7k, (d)](https://www.govinfo.gov/content/pkg/USCODE-2024-title42/html/USCODE-2024-title42-chap7-subchapXI-partA-sec1320a-7k.htm) |
| `return-reason` | [42 U.S.C. 1320a-7k, (d)(1)(B)](https://www.govinfo.gov/content/pkg/USCODE-2024-title42/html/USCODE-2024-title42-chap7-subchapXI-partA-sec1320a-7k.htm) |
| `keeping-it` | [31 U.S.C. 3729, (b)(3)](https://www.govinfo.gov/content/pkg/USCODE-2024-title31/html/USCODE-2024-title31-subtitleIII-chap37-subchapIII-sec3729.htm) |
| `answer-45` | [42 CFR 405.929, (b)(1)](https://www.ecfr.gov/current/title-42/section-405.929) |
| `answer-45-before-pay` | [42 CFR 405.903, (b)(1)](https://www.ecfr.gov/current/title-42/section-405.903) |
| `answer-30` | [42 CFR 405.929, (c)](https://www.ecfr.gov/current/title-42/section-405.929) |
| `no-answer` | [42 CFR 405.930](https://www.ecfr.gov/current/title-42/section-405.930) |
| `keep-7-years` | [42 CFR 424.516, (f)(1)](https://www.ecfr.gov/current/title-42/section-424.516) |
| `sample-random` | [OIG Compliance Program Guidance for Ambulance Suppliers, 68 FR 14245, Claims reviews](https://www.govinfo.gov/content/pkg/FR-2003-03-24/pdf/03-6866.pdf) |
| `sample-size` | [OIG Compliance Program Guidance for Ambulance Suppliers, 68 FR 14245, Claims reviews](https://www.govinfo.gov/content/pkg/FR-2003-03-24/pdf/03-6866.pdf) |
| `sample-reviewer` | [OIG Compliance Program Guidance for Ambulance Suppliers, 68 FR 14245, Claims reviews](https://www.govinfo.gov/content/pkg/FR-2003-03-24/pdf/03-6866.pdf) |
| `own-benchmark` | [OIG Compliance Program Guidance for Ambulance Suppliers, 68 FR 14245, Claims reviews](https://www.govinfo.gov/content/pkg/FR-2003-03-24/pdf/03-6866.pdf) |
| `oig-miles` | [OIG report OEI-09-12-00351, Measure 2](https://oig.hhs.gov/documents/evaluation/3118/OEI-09-12-00351-Complete%20Report.pdf) |
| `oig-frequent` | [OIG report OEI-09-12-00351, Measure 3](https://oig.hhs.gov/documents/evaluation/3118/OEI-09-12-00351-Complete%20Report.pdf) |
| `oig-level` | [OIG report OEI-09-12-00351, Measure 5](https://oig.hhs.gov/documents/evaluation/3118/OEI-09-12-00351-Complete%20Report.pdf) |
| `oig-not-proof` | [OIG report OEI-09-12-00351, Methodology](https://oig.hhs.gov/documents/evaluation/3118/OEI-09-12-00351-Complete%20Report.pdf) |
| `disclose-oversight` | [45 CFR 164.512, (d)(1)](https://www.ecfr.gov/current/title-45/section-164.512) |
| `disclose-not-allowed` | [45 CFR 164.502, (a)](https://www.ecfr.gov/current/title-45/section-164.502) |
| `disclose-minimum` | [45 CFR 164.502, (b)(1)](https://www.ecfr.gov/current/title-45/section-164.502) |
| `disclose-list` | [45 CFR 164.528, (a)(1)](https://www.ecfr.gov/current/title-45/section-164.528) |
| `self-disclosure` | [OIG Health Care Fraud Self-Disclosure](https://oig.hhs.gov/compliance/self-disclosure-info/self-disclosure-protocol/) |
| `medicaid-full` | [42 CFR 447.15](https://www.ecfr.gov/current/title-42/section-447.15) |
| `tx-medicaid-no-bill` | [1 Tex. Admin. Code 354.1131, (c)](https://www.law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-354-1131) |
| `qmb` | [CMS MLN7936176, Prohibition on Billing Qualified Medicare Beneficiaries](https://www.cms.gov/files/document/mln7936176-prohibition-billing-qualified-medicare-beneficiaries.pdf) |
| `assignment` | [42 CFR 414.610, (b)](https://www.ecfr.gov/current/title-42/section-414.610) |
| `patient-did-not-know` | [42 U.S.C. 1395pp, (a)](https://www.govinfo.gov/content/pkg/USCODE-2024-title42/html/USCODE-2024-title42-chap7-subchapXVIII-partE-sec1395pp.htm) |
| `patient-notice` | [42 CFR 411.404, (b)(1)](https://www.ecfr.gov/current/title-42/section-411.404) |
| `tx-bill-late` | [Tex. Civ. Prac. & Rem. Code 146.003, (a)](https://tcss.legis.texas.gov/resources/CP/htm/CP.146.htm) |
| `tx-work-injury` | [Tex. Labor Code 413.042, (a)](https://tcss.legis.texas.gov/resources/LA/htm/LA.413.htm) |
| `tx-prior-auth` | [Texas Medicaid Provider Procedures Manual, section 5, 5.1.8](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/1_05_prior_authorization.pdf) |
| `tx-death` | [Texas Medicaid Provider Procedures Manual, Ambulance Services Handbook, 2.4.13](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/2_01_ambulance_services.pdf) |
| `tx-no-signature` | [Texas Medicaid Provider Procedures Manual, section 6, CMS-1500 block 12](https://www.tmhp.com/sites/default/files/file-library/resources/provider-manuals/tmppm/pdf-chapters/2026/2026-12-december/1_06_claims_filing.pdf) |
| `rsnat` | [CMS, Prior Authorization of Repetitive, Scheduled Non-Emergent Ambulance Transport](https://www.cms.gov/data-research/monitoring-programs/medicare-fee-service-compliance-programs/prior-authorization-and-pre-claim-review-initiatives/prior-authorization-repetitive-scheduled-non-emergent-ambulance-transport-rsnat) |
| `name-on-card` | [Medicare Claims Processing Manual, chapter 26, 10.2, item 2](https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c26.pdf) |
| `code-placeholder` | [ICD-10-CM Official Guidelines for Coding and Reporting, fiscal year 2026, I.A.4 and 5](https://www.cms.gov/files/document/fy-2026-icd-10-cm-coding-guidelines.pdf) |
