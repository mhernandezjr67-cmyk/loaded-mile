# Recheck: is the insurance of a booked ride still good?

Dialysis riders are booked weeks ahead. In between, and above all on January 1, people change plans. The ride is then driven under the old insurance, with an approval that no longer counts, and the new plan refuses it. Every other part looks at the insurance when the ride is billed, which is too late.

This part asks **before** the ride. It reads the booked rides from `dispatch`, asks the payers through `coverage`, compares the answer with the booking, and shows a person what is wrong and how many rides hang on it.

**It changes nothing.** A person corrects the booking in `dispatch`, and the finding goes away by itself. Made-up data only, and there is no live mode.

## Run it

Needs Go 1.26 or newer, and `dispatch` and `coverage` running.

    go run . serve -config recheck.example.json -data ./data      # then open http://127.0.0.1:8995
    go test ./...                                                 # with PostgreSQL: runs the real dispatch and coverage

| Setting | Meaning |
| --- | --- |
| `test` | Must be `true` |
| `dispatch_url`, `dispatch_user` | Where dispatch is, and the name for reading its billing list (`billing`) |
| `coverage_url` | Where coverage is |
| `app_setup` | The joined program's `setup.json`. Read from it: `agencies` with `agency_id`, `timezone` and `payers` (`payer_id`, `name`) |
| `days_ahead`, `every` | How far ahead to look (10), and how often (`10m`) |

Without a config file, and with `LM_TEST` set, it takes `DISPATCH_URL`, `COVERAGE_URL` and `APP_SETUP`, as `ops` gives them. When something is missing it still opens and says what. `-data` or `DATA_DIR` is where `checks.jsonl` is kept, every version of every answer. With `LM_TRIAL` it asks nobody.

## When it asks

One question for each patient, booking and month, about the first ride of that month:

1. **At once,** when rides are booked, or the plan or member number on them is changed.
2. **Again on the first of the month,** by the agency's own clock. Plans change on that day, and payers know it only then.
3. **When a payer did not answer:** after 15 minutes, then less and less often, up to every 8 hours.

Emergencies are never asked about, because nobody waits for insurance before one.

Dispatch keeps a name as one text. "Maria De La Cruz" is tried as Cruz, La Cruz and De La Cruz until the payer knows her.

## What it finds

| `kind` | Meaning | What to do |
| --- | --- | --- |
| `changed` | Another insurance is in force. Approvals from the old one do not count | Correct the booking, and get a new approval |
| `ended` | Nobody we could ask covers the patient any more | Ask for the new card before the ride |
| `found` | Booked without insurance, and there is some | Put it on the booking |
| `not_asked` | Booked without insurance, and no payer we could ask knows the patient. Only the patient knows of a private plan | Ask before the ride |
| `new_number` | The same insurance under another number | Correct the number |
| `pays_first` | Another insurance may have to pay first | Find out which |
| `hospice` | The patient is in hospice care | Ask the hospice who pays |
| `died` | A payer gives a date of death | Make sure, and cancel the rides |
| `person` | The payers could not settle it. `say` tells why | Call the patient or the facility |
| `no_answer` | No usable answer three times | Look at the payer's page. It goes on asking |

A person can also close a finding with a name and a note. It opens again only when the payers say something else.

## For other programs: `GET /v1/work`

```json
{"findings": [{"check_id": "chk-5070c0fe48d51db3", "agency_id": "BAY", "patient_id": "PAT-PMDSGG4GA5SE", "patient_name": "Dale Pickering",
   "booked": {"payer_name": "Medicare Part B", "payer_kind": "medicare", "member_id": "0EG4TE5MK71"},
   "service_date": "2027-01-04", "asked_at": "2027-01-01T06:30:00Z",
   "verdict": {"kind": "changed", "say": "The ride is booked with Medicare Part B, and it does not cover the patient that day. Another one does.", "do": "Put the new insurance on the booking.", "now": "Gulfstar Advantage, number GA7781"},
   "tries": 0, "trip_ids": ["TRP-1", "TRP-2"], "from_date": "2027-01-04", "to_date": "2027-01-06", "approvals_from_the_old_insurance": ["UTN00000000001"]}],
 "still_without_an_answer": 0, "patients_checked": 41, "dispatch_read_at": {"BAY": "2027-01-01T06:30:00Z"}, "trouble": {}}
```

`now` is the insurance in force, in words. `tries` counts questions in a row without an answer. `trouble` says, for each agency, why the last look did not work. A closed check also has `done_by`, `done_at` and `note`, and is no finding any more.

| Address | Who |
| --- | --- |
| `GET /`, `GET /v1/work` | `bills.look` or `bills.work`. Everybody sees only their own agencies. Programs with `LM_RECHECK_KEY` see all of them |
| `POST /checks/{check_id}/done` | `bills.work` at that agency |
| `GET /healthz`, `GET /style.css` | Everybody |

Alone on one computer everybody gets in, and a typed name is written down, not checked. With `LM_ACCESS_KEYS` set, people need a pass from `access` ([gate.json](gate.json) is its door there), and programs the key as the password. `LM_DISPATCH_KEY` and `LM_COVERAGE_KEY` are sent to those two when they are set.

## Not done

- It does not see a change in the middle of a month until the next month, unless the booking changes. Payers often charge for each question, so asking daily is a choice for the office.
- Nobody is told by mail or text. The list has to be opened. `rounds` could take `GET /v1/work` into its own list.
- `dispatch` only knows `medicare`, `medicaid` and `commercial` as kinds of payer. The comparison goes by the name on the booking, which has to be one that `coverage` knows.
