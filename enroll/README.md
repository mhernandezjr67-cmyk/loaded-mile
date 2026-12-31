# Enroll

Says whether an ambulance agency may bill a payer for a trip on that day, and lists the licenses and enrollments that run out next.

A claim can be perfect and still go unpaid because Medicare switched the agency off for three weeks, or because the application to a payer is still open. This part stops those claims before they are sent, keeps them from landing on the patient, and warns in time. Crew certificates are checked in `dispatch` and `compliance`, not here.

All data is made up. Nothing is sent to anyone.

## Run it

```
go run ./cmd/enroll check -record testdata/record.json -in testdata/trips.json
go run ./cmd/enroll deadlines -record testdata/record.json -as-of 2026-12-30
go run ./cmd/enroll serve -data ./data
go test ./...
```

`serve` listens on 127.0.0.1:8980 (`-addr` changes it) and only takes an address on this computer. For the sign-in see [Who gets in](#who-gets-in). `DATA_DIR` can name the folder instead of `-data`. `-as-of` is the day to answer for.

IDs are text, money is whole cents (`_cents`), dates are `YYYY-MM-DD`. A field this page does not name is an error.

## May this trip be billed?

`POST /v1/may-bill`, up to 5000 trips at once:

```json
{"as_of": "2026-12-30", "trips": [
  {"agency_id": "BAY", "trip_id": "T2", "claim_id": "LM00002", "payer_id": "MCR", "service_date": "2026-04-10",
   "pickup_state": "TX", "vehicle_id": "M7", "paid_cents": 41250}
]}
```

`as_of` may be left out; then it is today in the agency's time zone. `claim_id`, `vehicle_id` and `paid_cents` (what the payer has already paid) may be left out too.

```json
{"answers": [
  {"agency_id": "BAY", "trip_id": "T2", "claim_id": "LM00002", "payer_id": "MCR", "as_of": "2026-12-30", "record_version": 1,
   "may_bill": "no", "patient": "do_not_bill",
   "reasons": [{"code": "deactivated", "say": "The agency was shut out (deactivated) on the day of the trip.",
                "do": "Do not send the claim. A person decides whether to fight the payer's decision."}],
   "notes": [], "file_by": "2027-04-10", "file_by_why": "Medicare: one calendar year after the trip",
   "overpayment_to_review_cents": 41250}
], "not_answered": [
  {"agency_id": "BAY", "trip_id": "T9", "payer_id": "MCR", "error": "service_date must be a date like 2026-12-30"}
]}
```

| Field | Meaning |
|---|---|
| `may_bill` | `yes`, `hold` (something is open and may still turn out well) or `no` |
| `patient` | `as_usual`, or `do_not_bill`. On `hold` and `no` the patient must not be billed in the payer's place |
| `reasons` | What is in the way: `code`, `say`, and what to `do` |
| `notes` | Worth knowing, but not in the way |
| `file_by`, `file_by_why` | The last day the payer takes the claim. Watch it while a claim is on hold |
| `overpayment_to_review_cents` | Paid, although the answer is `no`. For compliance to look at. Nothing is paid back by itself |
| `not_answered` | Trips that could not be judged. **Not a yes** |

`yes` only means the agency may bill this payer. Whether the trip itself is covered and the claim is complete is for `coverage`, `coding` and `claims`.

| Reason | Answer | When |
|---|---|---|
| `payer_unknown` | hold | The payer is not in the record |
| `not_enrolled` | hold | No application was sent |
| `enrollment_open` | hold | Applied, not approved |
| `long_before_filing` | hold | Medicare: more than 30 days older than the application |
| `before_enrollment` | no | Older than the first day the payer allows |
| `deactivated`, `revoked`, `ended` | no | The agency was shut out on the day of the trip |
| `stayed` | hold | Medicare has paused the agency; the trip can still be paid if that ends well |
| `stay_not_restored` | hold | The pause is over, but nobody has recorded that Medicare found things in order |
| `shut_out_now` | hold | The trip was in good time, but the payer takes no claims from the agency now |
| `revalidation_missed` | hold | The enrollment was not renewed in time. For a Medicare trip from before the due date it is only a note |
| `license_unknown`, `vehicle_unknown` | hold | No license is recorded for that state and day |
| `license_renewal_open`, `vehicle_renewal_open` | hold | It ran out, and a renewal filed in time is not answered yet |
| `license_lapsed`, `vehicle_lapsed` | no | It ran out before the trip |
| `license_suspended`, `vehicle_suspended` | no | It was suspended on the day of the trip |
| `filing_day_passed` | hold | Too late to file, unless a person finds proof or an exception |
| `paid_but_not_allowed` | no | Comes with `overpayment_to_review_cents` |

Notes: `stay_restored`, `filing_limit_unknown`, `revalidation_missed`. A reason that comes from another payer this one leans on has that payer in front, such as `TXM:before_enrollment`. For a trip that has not happened yet, `no` becomes `hold`.

## What runs out next?

`GET /v1/deadlines?agency_id=BAY&as_of=2026-12-30`

```json
{"agency_id": "BAY", "as_of": "2026-12-30", "record_version": 1, "deadlines": [
  {"what": "revalidation", "about": "MCR", "due_date": "2027-02-28", "days_left": 60, "opens_date": "2026-07-28", "level": "soon",
   "do": "Renew the enrollment.", "otherwise": "The payer can stop paying and shut the agency out. The days in between are not paid."}
]}
```

`level` is `late`, `now` (30 days or fewer, or no date because it should be done today), `soon` (90) or `later` (210). Work without a `due_date` has `days_left` 0. Nothing is listed before `opens_date`, because Medicare sends back a renewal that comes too early.

| `what` | `about` | Due |
|---|---|---|
| `apply` | payer | Today |
| `reactivate` | payer | Today: pay starts again on the day Medicare receives the application |
| `end_pause` | payer | 60th day of the pause at the latest; the notice may give less |
| `last_claims` | payer | 60 days after Medicare revokes |
| `revalidation` | payer | The date the payer gave |
| `report_change` | change | 30 or 90 days after the change |
| `license_renewal` | license | Texas: 90 days before it runs out |
| `license_expiry` | license | Its last day |
| `license_suspended` | license | Today |
| `direct_deposit`, `electronic_payment_files` | payer | Today, when it is `off` |

## The record

`GET /v1/records/BAY` reads it and `PUT /v1/records/BAY` saves it, whole. A complete one is in [testdata/record.json](testdata/record.json).

`version` is the version you read, or 0 for a new agency. If somebody saved in between, the answer is 409 and nothing is lost: read again, and make the change there. Every version is kept.

| Field | Meaning |
|---|---|
| `agency_id`, `version`, `time_zone` | Such as `America/Chicago` |
| `saved_by`, `why` | The person behind this version |
| `payers`, `licenses`, `changes` | Lists, below |

**Payers**

| Field | Meaning |
|---|---|
| `payer_id`, `name` | |
| `kind` | `medicare`, `medicare_advantage`, `medicare_supplement`, `texas_medicaid`, `other_medicaid`, `commercial`, `auto_no_fault`, `liability`, `workers_comp` or `va` |
| `enrollment` | `required`, or `not_required` for a payer that takes claims from anyone |
| `filed_date`, `approved_date` | The day the payer received the application, and the day it said yes |
| `bill_from_date` | The first trip date it pays for, from the approval letter |
| `number_issued_date` | Texas Medicaid: the day the provider number was issued |
| `revalidation_due`, `revalidation_filed` | Next renewal. When it is approved, enter the next due date and clear the second |
| `gaps` | Times the agency was shut out: `kind`, `from`, `to` (the last day out; left out while it lasts), and `restored` for a stay that Medicare lifted in time. Kinds: `deactivated`, `stayed`, `revoked`, `ended` |
| `also_needs` | Other payers in this record that must be in order too. A Medicaid plan needs Medicaid |
| `filing_limit_days` | From the contract. Medicare and Texas Medicaid have their own rules |
| `direct_deposit`, `electronic_payment_files` | `on`, `waiting`, `off` or `not_offered` |

**Licenses.** One entry for each span of days. A renewal is a new entry, so trips from last year are judged by last year's license.

| Field | Meaning |
|---|---|
| `license_id`, `state`, `from`, `to` | `to` is the last good day |
| `kind` | `ems_provider`; `agreement` (lets the agency pick up in a state where it has no license); `vehicle`; `lab_waiver`; `other` |
| `vehicle_id` | Only for `vehicle`. A vehicle with no permit on record is not held up |
| `renewal_filed` | |
| `suspended` | List of `from`, `to` |

**Changes** Medicare must hear about: `change_id`, `payer_id`, `kind`, `date`, `reported_date`. Within 30 days: `ownership`, `authorized_official`, `adverse_legal_action`, `practice_location`. Within 90: `other`.

## The screen

`serve` also shows pages for people at `/`:

- **First page:** what runs out next, for every agency, the late ones first.
- **One agency:** its payers, licenses and changes, and a question box: may a trip of this day be billed to this payer?
- **Forms:** each one changes one thing and saves the whole record as a new version, with the name of the person and where they have it from. If somebody else saved in between, nothing is overwritten and the page says so.
- To enter the end of a gap or a suspension, use the same first day. To say that a change was reported, use the same ID.
- Nothing can be deleted on the screen. A wrong entry is corrected, and the old version stays in the file.

| Address | For |
| --- | --- |
| `GET /`, `GET /agencies/{agency_id}`, `GET /agencies/{agency_id}/check` | `bills.look` or `bills.work` at that agency |
| `POST /agencies`, `POST /agencies/{agency_id}/{payer, gap, license, suspension, change}` | `bills.work` at that agency |
| `GET /style.css`, `GET /healthz` | everybody |
| `/v1/...` | other programs only |

## Who gets in

Alone on one computer, everybody does, and a person types their name into each form. With `LM_ACCESS_KEYS` set (the key file of `access`), only two get in:

- **People**, with a pass from the sign-in. Their name comes from the pass, not from the form.
- **Programs**, with the key in `LM_ENROLL_KEY` (24 letters or more) as the password in the address: `http://rounds:KEY@127.0.0.1:8980`.

## Answers when something is wrong

| Status | Meaning |
|---|---|
| 403 | The caller is a web page, or used a name other than this computer's |
| 400, 415 | Not the JSON described here |
| 404 | No record for this agency |
| 409 | Somebody saved first |
| 422 | The record or request has mistakes; `error` names all of them |
| 503 | It could not be written to disk. Nothing was saved |

`GET /healthz` says the program is up. Records are in `records.jsonl`, one version a line, on disk before the answer goes out. A last line cut short by a crash is dropped, since nobody was told it was saved. Any other damage stops the start, because going back to older facts without a word could let wrong claims out.

## Where the rules come from

Checked in December 2026.

| Rule | Source |
|---|---|
| Medicare counts from the day it received the application, or the first day at a new location if later | 42 CFR 424.520(d) |
| Up to 30 days before that, 90 in a declared disaster | 42 CFR 424.521(a), as applied in HHS appeal decisions CR6041 and CR6546 |
| No pay for trips while deactivated; pay starts again on the day the application is received | 42 CFR 424.540(d), (e) |
| A pause lasts at most 60 days, and its trips can be paid if it ends in good order | 42 CFR 424.541 |
| 60 days for old claims after a revocation | 42 CFR 424.535(h) |
| The patient does not pay for the agency's enrollment trouble | 42 CFR 424.555 |
| Report changes in 30 or 90 days | 42 CFR 424.516(e) |
| Renew every 5 years, not more than 7 months early | 42 CFR 424.515; CMS revalidation page |
| Texas license: two years, renewal 90 days ahead, no trips after it runs out | 25 TAC 157.11(d), (o) |
| Texas Medicaid: renew at least every 5 years, opens 180 days ahead | HHSC and BCBSTX notices |
| Texas Medicaid: 95 days from the trip or from the new provider number, at most 365 days from the trip | Texas Medicaid enrollment form |

## Not verified

- The one-calendar-year limit for Medicare (42 CFR 424.44) and the 60 days for returning overpayments come from general knowledge and were not looked up again for this part.
- The text of 424.521 could not be opened. The 30 and 90 days come from appeal decisions that apply it.
- The Texas Medicaid 95-day text is from an older copy of the form. Check the current manual.
- Whether Medicare takes older claims during a deactivation. This part holds them.

## Not done

- `rounds` asks this one by the clock. `app` does not yet: it could call `/v1/may-bill` before a claim goes to `claims`.
- Other states' license rules, beyond first and last day.
- Medicare's own exceptions to the filing limit. They end in `filing_day_passed`, for a person.
