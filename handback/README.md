# Handback

An agency's data belongs to the agency. This part gives all of it back in plain files, whenever the agency asks and not only at the end: every trip, patient, claim and cent as lists for any spreadsheet, every claim file and payment file byte for byte, every patient report, every letter. It proves each package against the books before anybody gets it. When an agency ends its contract, it also follows the steps, from the last ride to the destruction of what is left.

It reads the books of [`app`](../app) with a login that can change nothing. It sends nothing and destroys nothing. **Made-up data only.** This is software, not legal advice.

- A billing company may not lock an agency out of its patients' data, also not in a quarrel about money ([HHS, question 2074](https://www.hhs.gov/hipaa/for-professionals/faq/2074/may-a-business-associate-of-a-hipaa-covered-entity-block-or-terminate-access/index.html)).
- At the end of the contract it has to give back or destroy all of it, where that is feasible, and to protect what has to stay ([45 CFR 164.504(e)(2)(ii)(J)](https://www.law.cornell.edu/cfr/text/45/164.504)).

## Run it

```sh
export APP_DATABASE_URL=postgres://reader@127.0.0.1:5432/app   # a login that can only read
export APP_SETUP=/path/to/app/setup.json
go build -o handback .
./handback make -agency BAY -out bay.zip       # one package, and what was proved

export HANDBACK_DB=postgres://user@127.0.0.1:5432/handback     # its own database; DATABASE_URL works too
export DATA_DIR=/path/to/a/folder                              # packages wait here to be fetched
./handback serve                               # http://127.0.0.1:8420
```

Alone, the page only answers the computer it runs on. With `LM_ACCESS_KEYS` set, it takes the signed pass from `access`:

| | Needs at that agency | So |
|---|---|---|
| See what was packed, and by whom | `bills.look` | Billers, the agency's manager, auditors, the owner |
| Make a package, take it, delete it | `bills.look` and `people.manage` | The agency's own manager, and the owner. No biller |
| Say that an agency leaves | `bills.work` and `people.manage` | The owner |

Other programs get in with the key in `LM_HANDBACK_KEY`.

## What is in a package

A zip with one folder:

| | |
|---|---|
| `START-HERE.txt` | What everything is, with the meaning of every column |
| `lists/` | Tables in CSV, UTF-8: `trips`, `patients`, `claims`, `claim_lines`, `payer_payments`, `payments`, `deposits`, `money`, `patient_bills`, `patient_bill_entries`, `payment_plans`, `patient_requests`, `letters`, `questions`, `history`, `still_open` |
| `files/sent/` | Every claim file as it went out (X12 837) |
| `files/received/` | Every file that came back (X12 835, 277, 999 and text) |
| `files/charts/` | Every patient report with its signatures (JSON) |
| `files/letters/` | Every letter to a patient. The code that opens a bill on the patient page is taken out |
| `files/papers/` | What was read from papers that came by mail or fax (JSON) |
| `manifest.json` | Every file with its size and SHA-256, and the totals |

- **As of one moment.** All of it is read in one snapshot, whatever `app` does meanwhile.
- **For another billing program** there is one plain list of everything that changed a balance, `payments.csv`. `money.csv` has the same as double entries. `still_open.csv` is the work the next office takes over, with the claim numbers the insurers know.
- **A value that a spreadsheet would run as a formula** gets a `'` before it. Phone numbers and amounts stay as they are.

## What is proved

After writing, the package is opened again like a stranger would. The sums it is held against are asked from the database in another way.

1. Every file is there and has the SHA-256 the list gives.
2. There are as many trips, patients, claims, payment lines, entries, steps, questions, bills, letters, claim files and files that came back as in the books.
3. On every trip the charge, less everything that was paid or taken off, is what is still owed.
4. All charges and all that is owed are the same as in the books.
5. Every trip's patient is in the list of patients.
6. Every entry in the books adds up to zero, and the bank has the same amount.
7. Every claim that went out is in the file it went out in.
8. Every payment line is in the file it came from, and together they are what the books say.
9. Every patient's bill is the sum of its entries.

If one of them fails, nobody gets the package, and the page says what does not agree. A package that was given out leaves its totals, its proof and its SHA-256 here, and the log says who took it. The file itself is deleted after 72 hours.

## When an agency leaves

Write down the last ride that is billed here, and until when the open claims are finished. The page then gives the steps with their days: who bills next, telling the insurers where money goes, the last package, giving it over, the agency's word that it can open it, and the destruction. It refuses an order that would lose something:

- The last package has to be made after everything has ended, or it does not hold everything.
- Nothing counts as destroyed before the agency wrote that it can open the package.

The letter for the last package and the statement about the destruction are ready to sign. **The days between the steps (5, 10, 30 and 60) are choices made here**, not law. The contract decides.

## Addresses

All below `/v1/agencies/{agency_id}`. Errors are `{"code":"…","error":"…"}`.

| Address | What it does |
|---|---|
| `GET` (the agency itself) | The packages, what is agreed about leaving, the steps, and what is not finished today |
| `POST /packages` | Begins a package and answers at once with its `package_id`. One at a time for each agency |
| `GET /packages/{package_id}` | `state` is `making`, `ready`, `not_proved`, `failed` or `gone` |
| `GET /packages/{package_id}/file` | The zip. Written in the log first |
| `DELETE /packages/{package_id}/file` | Deletes it before its time |
| `PUT /leaving` | `{"version": 0, "leaving": {…}}` with the version that was changed |
| `GET /letter` | The letter as text |
| `GET /log` | Who did what |

```json leaving
{"last_ride_on": "2027-03-31", "finish_until": "2027-06-30", "next_biller": "Other Billing LLC", "payers_told_on": "2027-03-15", "reason": "Joined the county's own service",
 "given_on": "2027-07-02", "given_to": "Chief Rosa Diaz, by encrypted drive", "received_on": "2027-07-09", "kept": "Our invoices to the agency, for seven years, for tax",
 "destroyed_on": "2027-08-20", "destroyed_by": "Sam Ortiz", "destroyed_how": "Deleted from the database and from all backups", "called_off": false}
```

## How it was tested

- **Two seasons of `app prove`** with 500 made-up trips each and three agencies, one finished and one held in the middle with 225 trips still open. All six packages were proved.
- **Another billing program reads it.** The part [`migrate`](../migrate) took the lists in as if they came from a stranger. It knew nearly every column by its heading and asked a person five things. Its own proof then came out right, with every charge, payment and balance the same to the cent. A test does this each time.
- **The proof was tested by breaking packages** in ten ways, each time with a list of files that was made to fit: a payment larger, a trip gone, an entry off by one cent, a claim with another number. It noticed all ten.
- **Nothing of another agency** is in a package, checked in every file.
- **Size:** 50,000 trips with a million steps and 71,000 files took 48 seconds and 190 MB of memory.
- **Stopped in the middle,** the program leaves no half package behind.

Run the tests with `HANDBACK_TEST_APP` and `HANDBACK_TEST_DB` naming two databases whose names end in `test`. Everything in the first one is dropped.

## What to know before relying on it

- **It holds what `app` keeps:** the trips, charts, claims, books, patients' bills and letters. What other parts keep for themselves is not in it, such as the schedule in `dispatch`, drug counts in `drugs`, vehicles in `fleet`, or audits in `audits`.
- **Signatures and charts are JSON,** and not the printed report.
- **It destroys nothing.** `privacy` knows how long papers have to be kept. Deleting is done by a person, who then writes it down here.
- **The zip is not encrypted.** Whoever hands it over has to do that. The page says so.
- **How long an agency needs its records** is for the agency and its lawyer.
