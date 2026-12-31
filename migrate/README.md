# Migrate

Moves an ambulance billing company out of an old system (AIM, AngelTrack, spreadsheets) and into Loaded Mile: patients, insurance, trips, claims, balances, payments and notes. It proves that nothing was lost, can be undone completely, and lets both systems run side by side until they agree.

**Made-up data only.** Every person, payer and number here is invented. Do not put real patient data in this repository.

**Nothing leaves the computer.** It opens no outside connection and sends nothing. Billing goes on only in the parts you hand its files to.

## Start

Needs [Go](https://go.dev/dl/) 1.26 or newer. Nothing else.

```
cd migrate
go build -o migrate .
./migrate samples -out work/try -style a                   # a made-up old system
./migrate serve -in work/try/export -work work/try/books   # then open http://127.0.0.1:8793
```

The screen walks through seven steps: set up, columns, practice run, problems, same person, go live, side by side. Everything on it can also be done from the command line. Run `./migrate help` for the list.

## How a move goes

1. **Put the exports in one folder.** CSV or other text tables, Excel (`.xlsx`, and `.xls` from Excel 97 on), NEMSIS 3, 837P and 835. The program looks inside a file, not at its name.
2. **Add `old-totals.json`** with the old system's own totals, copied from its own reports. This is what makes the proof mean something.
3. **Approve the columns.** The program proposes what each column is. It asks about everything it is not sure of, and a person approves each layout. Next month's file with the same headings is recognized.
4. **Practice.** Does everything going live does, in a folder of its own.
5. **Work the problems.** Some stop the move until they are fixed or a named person accepts them.
6. **Go live**, and undo if you want to. An undo brings back the version before, byte for byte.
7. **Run both side by side.** A fresh export of the old system is held against the new one each day. When both agree for enough days in a row, the old one can be switched off.

Every export must be a **full** export. What was there last time and is missing now stops the move until somebody looks.

## What must be exported from AIM or AngelTrack

**We do not know what an AIM or AngelTrack export looks like, and nothing here pretends to.** The program was built and tested on made-up exports in three invented styles. Before the first real move, ask for these from a test account, or with every name and number replaced:

| | From each system, with its headings, about 100 rows |
|---|---|
| 1 | Patients: number, name, birth date, sex, address, phone |
| 2 | Insurance of each patient: which is first, payer, member and group number, kind of payer |
| 3 | Trips: trip number, patient number, date, pickup and destination, miles, level, how it ended |
| 4 | Claims: claim number, trip number, payer, charge, date billed, status, balance |
| 5 | Charge lines: claim number, code, modifiers, units, amount |
| 6 | Payments: one row for each payment, adjustment, write-off and refund, each with a number, type, date and amount |
| 7 | Aging: every open balance, split into insurance and patient |
| 8 | Notes: claim or patient number, date, author, text |
| 9 | One 837P and one 835 file that belong to claims in the list |
| 10 | One NEMSIS file, if charts come from it |
| 11 | The printed totals for the same day: patients, trips, claims, charges, payments, adjustments, write-offs, what is owed |

And answers to these: Does the claim number in the 837 match the one in the claim list? When a claim goes to a second payer, does it get a new number? Are payments shown below or above zero? Are voided claims in the totals? Can one trip number have two patients?

## The rules it follows

**Nothing disappears.** Every row ends up in exactly one place: brought in, the same as another record, repeated, or set aside with a reason. Blank lines, titles, repeated headings and totals are counted too. Columns with no place in our records stay beside each record under `extra`.

**The proof.** After writing, the books are read back from the disk and added up again. The left side comes straight from the text in the files, the right side from the books. Then the old system's own totals are compared, to the cent. A proof that fails can not be accepted by anybody. It has to be explained and fixed.

**Money is never changed to make it fit.** If a claim's charge, payments and balance do not add up in the old system, the entries stay as they are and the claim is listed. Where the old system gives only a total and no single payments, the total comes in as one entry marked `opening`.

**A claim sent to a second payer** repeats its charge. It is counted once, and all the money shows on the first claim.

**Same person.** Two records are joined by themselves only when all of this is true:

- first name, last name and birth date are the same, and
- the Social Security number or an insurance member number is the same, and
- nothing speaks against it: sex, middle name, Jr or Sr, date of death, Social Security number, Medicare number.

Records that may be one person but lack that are asked about. Nobody is joined through a third record if two of them contradict each other. A joined record is kept whole under `joined`.

**Two spellings of one person.** When a person says that two differently written records are the same, `migrate same -right RECORD` says which one is written as on the insurance card (`record_id` in `pairs`, and `choose` says that it matters). Without that, the program keeps the spelling most of the records share, then a name other patients also have, then the record with an insurance number, then the one with the most trips. It lists the person under `spelling_not_settled`.

**Private numbers.** Social Security numbers are used in memory to match people and are never written anywhere. Card, bank and license numbers are not read in at all.

**Old numbers stay.** `trip_id` and `claim_id` are the old numbers wherever the shared rules allow, so a payment that arrives next month still finds its claim. The same record keeps its id at every later import, also after an undo.

**An 835 or 837 fills gaps, and never overrules the office's own list.** If the old payment list is there, an 835 only confirms it. Money that is in the 835 and not in the list is set aside for a person.

## What goes in

### `old-totals.json`, beside the exports

Leave out what you do not have. Without the file, a named person has to accept that there is nothing to compare with.

<!-- example: totals -->
```json
{
  "as_of": "2026-12-30",
  "patients": 1130, "insurance": 1234, "trips": 3000, "claims": 3145, "open_claims": 1057, "payment_entries": 6460, "notes": 698,
  "charge_cents": 432901760, "paid_cents": 164332504, "adjusted_cents": 181008659, "written_off_cents": 16053436, "balance_cents": 71591418
}
```

`adjusted_and_written_off_cents` can stand in for the two when the old system keeps one number for both.

### Settings (`migrate setup`, or the first step on the screen)

<!-- example: settings -->
```json
{
  "agencies": [{"agency_id": "BAY", "name": "Bayline EMS"}],
  "cutover_on": "2027-02-01",
  "clean_days_to_finish": 5,
  "patient_share_confirmed_by": "",
  "npi": {"BAY": "9000000015"}
}
```

| Field | Meaning |
|---|---|
| `agencies` | Every ambulance service in the export. With more than one, the trips or claims need a column that says which |
| `cutover_on` | Trips from this day on are billed by the new software |
| `clean_days_to_finish` | Comparisons in a row without a difference before side by side may end |
| `patient_share_confirmed_by` | Who confirmed that patient balances in the old system are what payers assigned to the patient. While empty, such balances are not handed to patient billing |
| `npi` | Goes on the list of claims already billed |

### Approving columns (`migrate approve -answer FILE`)

<!-- example: answer -->
```json
{
  "layout_id": "L-1f0c9a77e2",
  "person": "Pat Example",
  "date": "2026-12-30",
  "holds": "payments",
  "columns": {"Trans Type": "payment.kind", "Batch": ""},
  "date_order": {"Trans Date": "month_first"},
  "words": {"payment.kind": {"PMT": "payment", "RFD": "refund"}},
  "credits_negative": true
}
```

| Field | Meaning |
|---|---|
| `holds` | What one row is: `patients`, `insurance`, `trips`, `claims`, `lines`, `payments`, `balances`, `notes`, or `nothing` for a cover page |
| `columns` | Heading to field. An empty field keeps the values beside the record. Name every column in the `ask` list, also to confirm it |
| `date_order` | `month_first` or `day_first`, when the dates do not settle it |
| `words` | What each word in a type or status column means. The allowed answers are in `internal/columns/words.go` |
| `credits_negative` | This ledger writes payments below zero |
| `without` | Facts this file does not hold, written as in the `ask` list after `missing: `, such as `"How the trip ended"` |

A sheet can lack a fact that matters: how a trip ended, the date and source of a payment, a first name, a birth date. Then `ask` holds `missing: How the trip ended`, and `not_recognized` names the columns nobody knew. Answer with the column that holds it (`columns`), or say that the file does not have it (`without`). Naming every column in `not_recognized`, also as empty, counts as having looked. Without the ending of a trip, calls that carried nobody look like trips to bill.

A date column that can be read both ways stays open until `date_order` has an answer. This also holds for a column that became a date column with the answer itself. `approve` then gives the layout back as `waiting`.

The fields are in `internal/columns/fields.go`, each with the headings that suggest it.

### Activity of the new software, for side by side (`-activity FILE`)

Either this short form or the output of `payments` as it is.

<!-- example: activity -->
```json
{"claims": [{"claim_id": "C70040", "trip_id": "25-000039", "charge_cents": 167640, "paid_cents": 80468, "adjusted_and_written_off_cents": 67056, "balance_cents": 20116, "sent": true}]}
```

`sent` means the new software itself has sent a claim to a payer.

## What comes out

Everything is in the work folder.

| | |
|---|---|
| `columns.json`, `decisions.json`, `settings.json` | What people approved and decided |
| `practice/` | The last practice run |
| `report.json` | Its proof and its problems |
| `books/v00001/` and so on | Each version that went live. Never changed again |
| `books/live` | The number of the live one |
| `books/log.jsonl` | Who did what and when. Each line carries the fingerprint of the one before, so a changed line shows |
| `undone-v00002.json` | The ids that left with an undo, for the other parts |
| `side-by-side/2026-12-30.json` | Each day's comparison |
| `out/` | Files for the other parts |
| `ids.json` | Which id each old number got |

A version holds one JSON record on each line, in `patients.jsonl`, `trips.jsonl`, `claims.jsonl`, `payments.jsonl`, `notes.jsonl`, `problems.jsonl` and `pairs.jsonl`, with a `manifest.json` that lists the source files and a SHA-256 of everything.

### Patient

<!-- example: patient -->
```json
{
  "patient_id": "10172", "agency_ids": ["BAY"], "old_numbers": ["10172"],
  "last_name": "Bramlett", "first_name": "Irving", "middle_name": "Y", "suffix": "", "birth_date": "1943-03-30", "death_date": "", "sex": "M",
  "phone": "(713) 555-3452", "email": "", "address": {"street": "802 Harbor St", "city": "Friendswood", "state": "TX", "zip": "77546"},
  "insurance": [{"order": 1, "payer_name": "Medicare Part B Sample", "payer_no": "T0001", "payer_kind": "medicare", "member_id": "0J05GW7HD10", "group_no": ""}],
  "aging": [], "joined": [], "from": ["patients.csv:44", "insurance.csv:42"], "extra": {"Created By": "ADMIN"}
}
```

`from` names the file and row of everything that went into a record. `aging` holds balances the old system kept for the person and not for one claim.

### Trip

<!-- example: trip -->
```json
{
  "trip_id": "25-000040", "agency_id": "BAY", "old_number": "25-000040", "patient_id": "10172", "old_patient_number": "10172",
  "date_of_service": "2025-03-11", "pickup_time": "21:50", "dropoff_time": "22:08", "status": "transported", "level": "BLS-E", "miles_tenths": 97,
  "reason": "Fall, hip pain, unable to stand", "incident_no": "I5942457",
  "origin": {"name": "Residence", "address": {"street": "802 Harbor St", "city": "Friendswood", "state": "TX", "zip": "77546"}},
  "destination": {"name": "Lakeshore General Hospital", "address": {"street": "900 Cutwater Dr", "city": "Webster", "state": "TX", "zip": "77598"}},
  "insurance": [], "from": ["trips-2025-H1.csv:41"]
}
```

`miles_tenths` is whole tenths: 97 is 9.7 miles. `status` is `transported`, `no_transport`, `cancelled`, `void` or empty.

### Claim

<!-- example: claim -->
```json
{
  "claim_id": "C70040", "agency_id": "BAY", "trip_id": "25-000039", "patient_id": "10164", "old_number": "C70040", "order": 1, "status": "closed", "open": false,
  "insurance": [{"order": 1, "payer_name": "Medicare Part B Sample", "payer_no": "T0001", "payer_kind": "medicare", "member_id": "0U44JT8DC44", "group_no": ""}],
  "billed_on": "2025-03-13", "payer_claim_no": "2680240060314", "authorization_no": "", "diagnoses": ["R07.9"],
  "lines": [{"line_no": "1", "code": "A0427", "modifiers": ["RH"], "units_tenths": 10, "charge_cents": 165000, "from": "charges.csv:72", "from_ledger": false}],
  "replies": [{"date": "2025-04-21", "payer_name": "Medicare Part B Sample", "payer_status": "1", "paid_cents": 80468, "patient_share_cents": 20116, "reasons": "CO-45=670.56 PR-2=201.16", "from": "payments-sample.835#payments:3407"}],
  "charge_cents": 167640, "payer_paid_cents": 100584, "patient_paid_cents": 0, "other_paid_cents": 0, "adjusted_cents": 67056, "written_off_cents": 0, "balance_cents": 0,
  "copy_of": "", "old_balance_cents": 0, "old_system": {"charge_cents": 167640, "balance_cents": 0}, "aging": [], "adds_up": "yes", "from": ["claims.csv:41"]
}
```

| Field | Meaning |
|---|---|
| `balance_cents` | Our own sum: charge less everything paid, adjusted and written off |
| `old_balance_cents`, `old_system` | What the old system says. `null` or missing when it says nothing |
| `adds_up` | `yes`, `no` or `not_known` |
| `copy_of` | Filled in when this is the same bill sent on to the next payer |
| `status` | `not_billed`, `open`, `paid`, `denied`, `patient_owes`, `collections`, `written_off`, `closed` or `void` |
| `replies` | What payers answered, from 835 files |

### Payment

<!-- example: payment -->
```json
{
  "payment_id": "500083", "agency_id": "BAY", "claim_id": "C70024", "trip_id": "25-000023", "patient_id": "10091", "old_number": "500083",
  "kind": "payment", "paid_by": "payer", "payer_name": "Gulf Prairie Health Sample", "date": "2025-03-24", "amount_cents": 68696, "check_no": "E48339781", "reason": "",
  "from": ["ledger-2025.csv:41"], "as_written_cents": -68696, "from_column": "payment.amount"
}
```

`kind` is `payment`, `adjustment`, `write_off`, `refund`, `takeback`, `provider_adjustment` or `no_money`. Whatever the old system did, `amount_cents` is above zero when it lowers what is owed, and below zero for refunds and takebacks. `as_written_cents` is the number as the file had it.

### Note

<!-- example: note -->
```json
{"note_id": "N-C660031F90", "agency_id": "BAY", "patient_id": "10636", "trip_id": "25-000172", "claim_id": "C70184", "date": "2025-12-06", "author": "MRO", "text": "Left message for patient about balance.", "from": ["notes.csv:48"]}
```

### Problem

<!-- example: problem -->
```json
{"problem_id": "money_unreadable-3E1B0C9A77", "kind": "money_unreadable", "table": "ledger-2026.csv", "row": 52, "record": "C70841", "text": "Amount is \"(32.86)O\"", "amount_cents": 0, "row_text": "503516 | C70841 | 1/6/2026 | PMT | PT | | (32.86)O | | Payment plan"}
```

All kinds, and which of them stop a move, are in `internal/load/problems.go`.

### Difference between the two systems

<!-- example: difference -->
```json
{"what": "billed_by_both", "trip_id": "26-002985", "claim_id": "LMNEW1", "text": "trip 26-002985: the old system has claim C73201 and the new one sent claim LMNEW1"}
```

`what`, worst first: `billed_by_both`, `billed_by_wrong_system`, `missing_in_new`, `missing_in_old`, `charge_differs`, `paid_differs`, `adjusted_differs`, `balance_differs`.

## Files for the other parts (`migrate hand`)

| File in `out/` | For | What is in it |
|---|---|---|
| `claim-history.json` | `claims`, as `history` in its batch | Every claim already billed, so it is never billed again |
| `core-trips.jsonl` | `core`, each line to `POST /v1/trips` | Only trips nobody has billed |
| `patient-balances.jsonl` | `patients`, each line to `POST /v1/balances` | What patients owe |

`summary.json` counts what was left out of each and why. A balance is left out when the kind of insurance is not known, since a Medicaid patient must never be billed, and when nothing shows that the payer gave that share to the patient.

**Not possible yet:** open claims can not be handed to `payments`. It has no way to start a claim that is already partly paid, and would take the whole charge as open. That needs a change there.

**An undo here does not reach into the other parts.** `undone-v….json` lists the ids to take out of them.

## Test it

```
go test ./...                                        # about 15 seconds
go test ./internal/table -fuzz FuzzReadFile          # broken files, as long as you like
./migrate trial -out work/t1 -trips 50000 -style a   # a whole move and its score. Styles a, b, c
./migrate damage -out work/d1 -style a -count 400    # break one thing at a time
```

### Whole moves, 2026-12-30

50,000 made-up trips in each style, on a machine with 2 processors. Each export has an answer key the program never sees.

| | Many CSV files, with 837, 835 and NEMSIS | One Excel workbook | One flat list, two agencies |
|---|---:|---:|---:|
| Records brought in | 233,577 | 233,151 | 254,497 |
| Of these, every value right | 233,577 | 233,151 | 254,497 |
| Dollars, against the old system's own totals | to the cent | to the cent | to the cent |
| Duplicate people that could be proven, joined | 480 of 480 | 510 of 510 | no numbers to prove any |
| Duplicates without proof, asked about | 213 of 213 | 203 of 203 | |
| **Different people joined by mistake** | **0** | **0** | **0** |
| Questions about people | 443 | 225 | 644 |
| Practice run | 10 s | 10 s | 8 s |
| Memory | 1.2 GB | 0.9 GB | 0.7 GB |

Records are patients, trips, claims and payments. In the flat list, patients are counted by trip, because it has no patient numbers. The same person wrote the exports and the program, so real exports will do worse.

**Headings it was not built with.** A list of 104 headings in 8 tables, written after the program and tried once: 67 were right, 22 right but asked about, 10 wrong but asked about, and 5 left unused without asking. None was given a wrong meaning in silence. The list is a test now, and the program has since learned from it.

### Damage

One thing broken in a good export, 400 times in each of two styles: a row gone, a file cut off, a stray quotation mark, a changed digit, two values swapped and so on.

| | CSV files | Flat list |
|---|---:|---:|
| The move stopped | 270 | 323 |
| A person was told | 60 | 34 |
| The change made no difference | 52 | 30 |
| **Nobody was told** | **18** | **13** |

What went unnoticed was a changed digit, a blank, a swap or an extra value in a field that nothing else in the export repeats, such as a ZIP, a member number or a memo.

### Other checks

- **Power cuts:** 60 go-lives and undos, most of them killed at a random moment. Every time one whole version was live afterwards and the log was unbroken.
- **Files other programs wrote:** a workbook saved by openpyxl and by LibreOffice, as `.xlsx` and `.xls`, reads the same in every cell. All 721 sample care reports of the NEMSIS project, versions 3.4 to 3.5.1, are read.
- **Files other parts wrote:** 423 claims in an 837 from `claims` and 77 payment files from `world`, moved with nothing else. The charges and the bank deposits match a separate count to the cent, and a file sent twice was recognized.
- **8,000 damaged workbooks** did not crash it.
- **Six agencies' old books made by another session** (`world`, 5,000 trips, headings this program had not seen, and a person who answers only what is asked): at first it left out how trips ended, payment dates and birth dates, and told nobody. Now 57 of 62 columns are understood, the other 5 are asked about, and 25,035 of 25,035 records are right. The program has learned from those headings, so this is no longer a first look.
- **The real parts took what it hands over:** `core` and `patients`, running on a real database, accepted every trip and balance. `claims` held a trip that the old system had already billed.

## Known limits

- The three export styles were invented here. A real AIM or AngelTrack export will bring headings and habits nobody thought of. The program will ask more questions then. Whether it will also get something wrong, only real samples can show.
- A single wrong digit in a phone number, address, ZIP, member number or memo can not be noticed when nothing else in the export repeats it.
- From NEMSIS it takes what billing needs: names, times, places, insurance and the narrative. Vital signs, medicines and procedures stay in the source file. The report's own number is kept with the trip.
- The original files are not copied into the books, because they may hold Social Security numbers. Keep them yourself as long as the law asks for.
- 837 files for hospitals and dentists, Excel 95 and older, `.ods`, and workbooks with a password are refused with a message that says what to do.
- The screen answers only this computer. For real people put it behind [`access`](../access) and set `LM_ACCESS_KEYS` to that program's `data/keys/public.txt`. Then it needs a pass with `trips.work` at every agency, because an import holds the whole old system, and names come from the sign-in.
- The books are not encrypted. For real use, keep the work folder on an encrypted disk.
- `patient_share_confirmed_by`, the same-person rule and the treatment of patient balances should be read by a billing compliance person or a health care lawyer before real use.

## Choices made

- **Files instead of a database.** A version that is never changed makes the undo exact and the proof simple, and there is no server to run.
- **Full exports only.** With partial ones nobody could tell a deleted record from one that was not exported.
- **Two witnesses for a person.** A name and birth date alone never join two records, even at the same address. That leaves a few questions for a person, and never mixes up two charts.
- **Trips already billed are not given to `core`,** because it would bill them again.
- **A wrong total can not be waved through.** Other problems can be accepted by a named person who repeats the count and the amount shown.

## Folders

| | |
|---|---|
| `internal/table` | Reads the file formats |
| `internal/value` | Reads dates, money, names |
| `internal/columns` | Works out the columns, keeps approvals |
| `internal/load` | Makes and links records, finds the same person, lists problems |
| `internal/books` | Versions, undo, log, proof |
| `internal/office` | The steps of a move, side by side, files for other parts |
| `internal/web` | The screen |
| `internal/fake`, `internal/score` | Made-up old systems and the score against their answer key |
