# Mailroom

Reads the paper mail of an ambulance billing office and sorts it. It takes scans, faxes, email attachments and PDFs, works out what each paper is, pulls out the key facts, shows where on the page each came from, ties the paper to its patient and trip, and finds the date an answer is due. Clear papers go on as JSON. Unclear, unsigned and legal ones wait for a person on a review screen.

**Made-up data only.** Every patient, payer, hospital and paper here is invented. Do not put real patient data in this repository.

**Nothing leaves the computer.** Pages are read by [Tesseract](https://github.com/tesseract-ocr/tesseract) and [Poppler](https://poppler.freedesktop.org/), two free programs that run locally. The mailroom opens no outside connection and never sends a reply. It writes drafts.

## Start

Needs [Go](https://go.dev/dl/) 1.26 or newer, Tesseract 5 with English, and Poppler.

| System | Install |
|---|---|
| Debian, Ubuntu | `sudo apt install tesseract-ocr poppler-utils` |
| Mac | `brew install tesseract poppler` |
| Windows | `winget install UB-Mannheim.TesseractOCR` and `winget install oschwartz10612.Poppler`, then add both to PATH. Not tested on Windows yet |

```
cd mailroom
go build -o mailroom .
./mailroom samples -out work/first                       # 240 made-up papers
./mailroom run   -in work/first/inbox -trips work/first/trips.json -out work/first/out -today 2026-12-30
./mailroom score -truth work/first/truth.json -out work/first/out
./mailroom serve -trips work/first/trips.json -out work/first/out
```

Then open http://127.0.0.1:8787.

| Command | What it does |
|---|---|
| `run` | Reads every file in a folder once |
| `serve` | Opens the review screen. With `-in DIR` it also reads files as they are dropped into that folder |
| `samples` | Makes a set of made-up mail with its answer key |
| `score` | Holds a run against the answer key |
| `look FILE` | Prints what is read from one file, to find out why it went where it did |

## What goes in

### Files

PDF, TIFF (many pages, any usual fax compression), JPEG, PNG, GIF and email (`.eml`, attachments only). One file can hold many documents with their pages in any order. Limits: 200 pages and 100 MB a file.

### `<file>.meta.json`, optional, beside each file

```json
{"channel": "fax", "received_on": "2026-12-18", "agency_id": "BAY"}
```

| Field | Meaning | When left out |
|---|---|---|
| `channel` | `mail`, `fax`, `email` or `pdf` | Guessed from the file name |
| `received_on` | The day it came. Some deadlines count from it | The file's own date |
| `agency_id` | Whose mailbox it came to. Papers for another agency are then never matched | Any agency may match |

### `trips.json`

```json
{
  "agencies": [{"agency_id": "BAY", "name": "Bayline EMS"}],
  "trips": [{
    "agency_id": "BAY",
    "trip_id": "BAY-26-01517",
    "claim_id": "LM76100137",
    "patient": {"name": "Jessup, Otis B", "dob": "1948-03-09"},
    "service_date": "2026-10-09",
    "origin": "Willow Bend Nursing & Rehab",
    "destination": "St. Brendan Medical Center",
    "payer": "Gulfstar Advantage",
    "member_id": "0AB12345678",
    "payer_claim_number": "2964280692960",
    "auth_number": "PA8152508",
    "repetitive": false,
    "charge_cents": 114780,
    "records": [{"type": "patient_care_report", "file": "charts/BAY-26-01517/patient_care_report.pdf"}]
  }]
}
```

The list is read again when the file changes, so another program can write it anew at any time. Write it beside, then rename it over the old one. While it is broken or gone, the last good list stays in use.

`agency_id`, `trip_id` and the patient's name are required. Each `trip_id` may appear once. The rest is optional, but the less there is, the more goes to a person. `repetitive` marks scheduled repeat rides such as dialysis. Record types: `patient_care_report`, `dispatch_record`, `physician_certification`, `signature_form`, `itemized_bill`, `claim_form`, `mileage_log`, `crew_certifications`, `ecg_strips`, `hospital_face_sheet`.

## What comes out

| Place in the output folder | What it holds |
|---|---|
| `clear/<doc_id>.json` | Papers sent on, one file each |
| `review/<doc_id>.json` | Papers waiting for a person |
| `handled/<doc_id>.json` | Papers a person closed without sending on |
| `replies/<doc_id>.json`, `.txt` | Draft replies to records requests |
| `pages/<doc_id>-<page>.jpg` | Each page, turned upright |
| `intake.jsonl` | One line for each file that came in |
| `index.json` | The mailroom's own memory of what it has seen |

IDs are text. Money is whole cents. Dates are `YYYY-MM-DD`. `doc_id` comes from the file's contents, so the same file always gets the same one. A file is written whole or not at all.

### A document

The same shape in `clear`, `review` and `handled`.

```json
{
  "schema": "loadedmile.mailroom.document/1",
  "doc_id": "d-05121bad9653-2",
  "status": "clear",
  "kind": "denial_letter",
  "kind_confidence": 0.9122,
  "source": {
    "file": "0150-batch.pdf", "sha256": "05121bad…", "channel": "mail", "received_on": "2026-12-24",
    "pages": [4, 6], "pages_in_file": 7
  },
  "match": {
    "status": "trip", "agency_id": "NLM", "trip_id": "NLM-26-01423", "claim_id": "LM95810811",
    "patient": {"name": "Delacroix, Octavio F", "dob": "1957-04-20"},
    "trip_ids": ["NLM-26-01423"],
    "agreed": ["claim_id", "patient_name", "service_date"], "differs": []
  },
  "facts": [{
    "name": "service_date", "type": "date", "value": "2026-10-11", "as_read": "10/11/2026",
    "confidence": 0.9682, "checked": "trip_list",
    "box": {"page": 1, "x": 0.2018, "y": 0.2527, "w": 0.0747, "h": 0.0109,
            "original": [[0.7473, 0.2018], [0.7473, 0.2765], [0.7364, 0.2765], [0.7364, 0.2018]]}
  }],
  "not_found": [],
  "payment_lines": [],
  "signature": null,
  "deadline": {
    "reply_by": "2027-03-24", "for": "appeal", "how": "counted", "counted_from": "received_on", "days": 90,
    "quote": "within 90 calendar days of receipt of this notice.", "box": {"page": 1, "…": "…"}
  },
  "other_deadlines": [],
  "requested_records": [],
  "related": [],
  "reasons": [],
  "pages": [{"page": 1, "file_page": 4, "image": "pages/d-05121bad9653-2-1.jpg", "turned_degrees": 270, "tilt_degrees": 0}],
  "reviewed": null
}
```

| Field | Meaning |
|---|---|
| `kind` | `pcs`, `authorization`, `face_sheet`, `payment_statement`, `denial_letter`, `records_request`, `insurance_card`, `check`, `legal_letter`, `signature_form` (a patient, or somebody for them, lets the agency bill) or `other` |
| `source.pages` | Pages of the file that make up this document, in reading order |
| `source.attachment` | The attachment's name, when it came by email |
| `match.status` | `trip`: one trip. `patient`: the patient is certain and `trip_ids` lists the trips it covers. `lines`: a payment statement for many trips, matched line by line. `unsure`, `none` |
| `facts[].type` | `name` (Last, First Middle), `date`, `money` (`name` ends in `_cents`), `id`, `code` or `text` |
| `facts[].checked` | `trip_list`: agrees with the trip list. `read_twice`: two readings of the same spot agree. `read_once`, `readings_differ`, `person` |
| `facts[].other_reading` | The second reading, when it differed |
| `box` | Where it is printed, as shares of the page from 0 to 1. `x`, `y`, `w`, `h` are on the picture in `pages`. `original` is the four corners on the page as it arrived. Empty (`null`) when a person typed the value |
| `not_found` | Facts this kind of paper usually carries that were not found. **Check this list: a clear paper can still have gaps** |
| `payment_lines[]` | `agency_id`, `trip_id`, `claim_id`, `patient_name`, `service_date`, `billed_cents`, `allowed_cents`, `paid_cents`, `patient_owes_cents`, `matched`, `box` |
| `signature` | `present`: `yes`, `no` or `unclear`. `how`: `ink`, `electronic`, or `person` when somebody said so. `signed_on`, `box`. On a signature form also `who`: `patient`, `representative` or `crew` |
| `signers[]` | On a signature form, every place to sign: `who` (also `facility`), `present`, `signed_on`, `box` |
| `deadline.for`, `.how` | `reply`, `appeal` or `call`. `stated` on the paper, `counted` from a date, or set by a `person` |
| `requested_records[]` | `record_type` (empty when not a known kind), `as_read`, `box` |
| `reply_draft` | Path of the draft reply, when there is one |
| `related` | Other documents this one belongs with, such as a check and its statement |
| `reasons[]` | `code` and `message`: why a person must look. Empty on a paper that went on by itself |
| `reviewed` | `by`, `at`, `note` and `changes[]` (`field`, `from`, `to`), once a person has decided. `reasons` stays as it was |

Fact names by kind, when printed on the paper:

| Kind | Facts |
|---|---|
| `pcs` | `patient_name`, `patient_dob`, `service_date`, `origin`, `destination`, `signer_name`, `signature_date`, `trip_id`, `claim_id`, `member_id` |
| `authorization` | `patient_name`, `patient_dob`, `payer_name`, `auth_number`, `member_id`, `valid_from`, `valid_to`, `service_code`, `service_date`, `decision` |
| `face_sheet` | `patient_name`, `patient_dob`, `facility_name`, `medical_record_number`, `admit_date`, `payer_name`, `member_id` |
| `payment_statement` | `payer_name`, `payment_number`, `payment_date`, `total_paid_cents` |
| `denial_letter` | `patient_name`, `payer_name`, `claim_id`, `payer_claim_number`, `service_date`, `letter_date`, `denial_code`, `denied_cents`, `patient_dob`, `member_id`, `reference_number`, `trip_id` |
| `records_request` | `requester_name`, `patient_name`, `patient_dob`, `service_date`, `letter_date`, `reference_number`, `claim_id`, `payer_claim_number`, `member_id`, `trip_id`, `signature_date` |
| `insurance_card` | `patient_name`, `payer_name`, `member_id`, `group_number` |
| `check` | `payer_name`, `payment_number`, `check_date`, `amount_cents`, `amount_in_words_cents`, `claim_id`, `payer_claim_number`, `trip_id` |
| `legal_letter` | `sender_name`, `patient_name`, `patient_dob`, `service_date`, `letter_date`, `reference_number`, `claim_id` |
| `signature_form` | `patient_name`, `patient_dob`, `service_date`, `signature_date`, `signer_relationship`, `why_patient_could_not_sign`, `trip_id`, `claim_id`, `member_id`, `signer_name` |
| `other` | `patient_name`, `patient_dob`, `service_date`, `letter_date`, `claim_id`, `trip_id` |

Social Security numbers and the bank numbers on checks are never picked out. They are still visible in the page pictures, so treat the output folder as private.

### Why a paper goes to a person

| Code | Meaning |
|---|---|
| `legal` | From a lawyer or a court |
| `unsigned`, `signature_unclear`, `signature_not_dated` | A PCS form, a signature form or a check without a proper signature |
| `who_signed_unclear` | A signature form that does not say plainly who signed it |
| `no_reason_given`, `no_relationship`, `facility_not_signed` | Somebody signed for the patient, and the form lacks what [42 CFR 424.36](https://www.ecfr.gov/current/title-42/section-424.36) asks for then: why the patient could not, who the signer is, or, when only the crew signed, the place that received the patient |
| `signed_too_early`, `signed_after_ride` | A PCS for repeat rides signed more than 60 days before the ride ([42 CFR 410.40(e)](https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-B/part-410/subpart-B/section-410.40)) or after it. For other rides, signed more than two days after |
| `unknown_kind`, `unsure_kind` | None of the ten kinds, or signs of two |
| `no_match`, `unsure_match`, `line_not_matched` | No trip fits, or more than one could |
| `facts_disagree` | Something printed does not agree with the trip list |
| `missing_fact`, `unsure_fact` | A needed fact was not found, or was hard to read |
| `no_deadline_found`, `deadline_unclear`, `deadline_passed` | No date to answer by, a doubtful one, or one already gone |
| `not_approved` | An authorization that is not a plain yes |
| `check_amounts_differ`, `total_does_not_add_up`, `payment_does_not_match` | The money does not agree with itself |
| `new_member_id`, `payer_not_known`, `payer_differs` | Coverage that is not what is on file |
| `requester_not_known`, `asks_for_everything`, `item_not_recognized`, `record_not_on_file` | A records request that needs judgment |
| `missing_page`, `loose_page` | Pages that did not come, or that say nothing about where they belong |
| `possible_duplicate` | Looks like a second copy |
| `file_unreadable`, `nothing_to_read` | Damaged, locked, empty, or only blank sheets and a fax cover |

### A draft reply

```json
{
  "doc_id": "d-565ab38b9ce8-1",
  "status": "ready_to_check",
  "hold_reasons": [],
  "to": "Pelican Mutual Auto",
  "reference_number": "RR-628869",
  "agency_id": "NLM", "trip_id": "NLM-26-01385", "claim_id": "LM57539640",
  "reply_by": "2027-01-02",
  "enclosures": [{"record_type": "ecg_strips", "name": "ECG strips", "file": "charts/NLM-26-01385/ecg_strips.pdf"}],
  "not_on_file": [],
  "not_recognized": [],
  "on_file_not_asked": ["Patient care report", "Itemized bill"],
  "letter": "December 30, 2026\n\nPelican Mutual Auto\n\nYour reference: RR-628869\n…"
}
```

`status` is `ready_to_check` or `hold`. A draft encloses only the records asked for, from the one trip asked about. `on_file_not_asked` shows the checker what was left out and never appears in the letter. No draft is written when the trip is uncertain or the request is for everything.

### `intake.jsonl`

```json
{"file": "0020.eml", "sha256": "4035dd7f…", "received_on": "2026-12-14", "pages": 1, "blank_pages": 1, "fax_covers": 0, "documents": ["d-4035dd7f684c-1"], "seen_before": false}
```

`problem` is added when part of a file could not be opened. Every page is in a document, or counted as blank or as a cover.

## The API

`serve` answers this computer only. People on other computers come in through [`access`](../access), which signs them in. Set `LM_ACCESS_KEYS` to that program's `data/keys/public.txt`, and every request but `/healthz` needs a pass it signed. A person then sees, opens and decides only papers of the agencies in the pass, and the decision carries their name. A paper needs someone with every agency when it names no agency yet, has a payment line nobody was matched to, or mentions another agency's trip. `POST /api/intake` then needs `agency_id`, and `not_yours` counts papers that turned out to be another agency's. Anything that changes data needs the header `X-Mailroom: 1`. Errors look like `{"error": "…"}`.

| Request | Answer |
|---|---|
| `GET /healthz` | `{"ok": true}`, or 503 when Tesseract or Poppler is missing |
| `GET /api/documents?status=clear` | `{"documents": […]}`. `status` can be `review`, `clear`, `handled` or left out |
| `GET /api/documents/{doc_id}` | One document |
| `POST /api/intake?name=fax.tif&channel=fax&received_on=2026-12-18&agency_id=BAY` | Send the file as the body. Gives `{"documents": […]}`. Only `name` is required |
| `GET /api/replies/{doc_id}` | The draft reply |
| `GET /api/trips?q=jessup` | `{"trips": […]}`, up to 20, for picking the right one |
| `POST /api/documents/{doc_id}/decision` | The document after the decision |

```json
{"action": "release", "by": "Pat", "note": "", "kind": "", "trip_id": "NLM-26-01423", "reply_by": "2027-03-24", "facts": {"denied_cents": 114780},
 "signature": {"present": "yes", "signed_on": "2026-10-09", "who": "representative"}}
```

`action` is `release` (send it on) or `handled` (close it). `by` is required. Send only what changes. A legal letter can only be closed, never sent on.

`signature` is what the person sees on the paper: `present` is `yes` or `no`, `signed_on` may be left out, and `who` is for a signature form. A PCS form or a signature form whose signature could not be judged goes on only with it. A paper of no known kind goes on only when the person says it is signed.

## How it decides

1. **Open.** The file's contents decide what it is, not its name. Hidden text in a PDF is trusted only where ink shows.
2. **Clean.** Turn upright, level, even out the light, darken faded ink, take off ruled lines.
3. **Read.** Each page twice in different ways, then each fact a third time by itself, enlarged.
4. **Put pages together.** By page numbers, then by shared names and numbers.
5. **Sort and pull facts.** Fixed rules, no guessing model, so the same paper always gives the same answer.
6. **Match.** Two things must agree, one of them saying who the patient is, and no other trip may fit about as well.
7. **Route.** Any doubt at all stops the paper.

## Accuracy

All papers are drawn by a program, then made crooked, faded, stained, photographed, faxed or shuffled into one pile. Nobody has tried real mail. Expect real mail to do worse.

### On layouts the rules know

731 fresh papers (849 pages) in 63 layouts of the nine kinds, plus junk mail. None of these papers was used to adjust the rules.

| Measure | Result |
|---|---|
| Pages lost | 0 |
| Sorted into the right kind | 708 of 731 (96.9%) |
| Key facts right | 3693 of 4132 (89.4%) |
| Key facts wrong, not found | 55, 384 |
| Facts pointed to the right place on the page | 3438 of 3459 (99.4%) |
| Payment statement lines fully right | 242 of 274 (88.3%) |
| Tied to the right patient and trip | 578 of 633 (91.3%) |
| Tied to a wrong trip | 0 |
| Signature called right | 142 of 160 (88.8%) |
| Reply date right | 199 of 227 (87.7%) |
| Requested records read exactly | 64 of 68 (94.1%) |
| **Papers that need a person and reached one** | **300 of 300 (100.0%)** |
| **Went on by themselves** | **259 of the 430 that could** |
| **Went on with a mistake** | **0** |
| Went on with a fact not found | 31 (named in `not_found` when it is a usual fact) |

Measured again on 2026-12-31 with signature forms added as a tenth kind. The program before that change gives the same on the same papers, to within 3 facts. The figures first printed here were 1 to 2 points higher.

| How it arrived | Papers | Right kind | Facts right | Patient and trip | Went on, of those that could |
|---|---|---|---|---|---|
| Clean scan | 57 | 100% | 95% | 98% | 26 of 36 |
| PDF made by a program | 33 | 97% | 96% | 100% | 19 of 20 |
| Crooked, 2 to 9 degrees | 138 | 100% | 94% | 96% | 57 of 79 |
| Faded | 160 | 100% | 96% | 96% | 66 of 95 |
| Fax | 44 | 98% | 89% | 97% | 9 of 28 |
| Coarse fax | 42 | 95% | 75% | 74% | 6 of 25 |
| Sideways or upside down | 90 | 100% | 94% | 99% | 31 of 46 |
| Phone photo | 63 | 97% | 91% | 96% | 20 of 41 |
| Stained, punched, dark edge | 81 | 98% | 85% | 82% | 25 of 51 |
| Close to unreadable | 23 | 35% | 4% | 6% | 0 of 9 |

| Kind | Papers | Right kind | Facts right | Patient and trip | Went on, of those that could |
|---|---|---|---|---|---|
| PCS forms | 80 | 98% | 79% | 90% | 30 of 53 |
| Authorizations | 81 | 99% | 91% | 98% | 27 of 59 |
| Face sheets | 76 | 97% | 87% | 97% | 40 of 59 |
| Payment statements | 77 | 96% | 92% | 83% | 36 of 59 |
| Denial letters | 77 | 94% | 93% | 94% | 36 of 67 |
| Records requests | 75 | 100% | 96% | 99% | 14 of 20 |
| Insurance cards | 75 | 100% | 94% | 88% | 51 of 69 |
| Checks | 76 | 95% | 90% | 86% | 25 of 44 |
| Legal letters | 75 | 93% | 86% | 81% | none may |
| None of the nine | 39 | 97% | – | – | none may |

Another 112 facts were read that the answer key does not list, so they were not scored.

### On layouts it had never seen

This is the fairer guess for a payer or hospital you have not dealt with before. Each row is the first run, before anything was changed because of it.

| Papers | Right kind | Went on | Went on with a mistake | What came of it |
|---|---|---|---|---|
| Second set, 243 papers | 42% | 18 | 0 | Sorting was rebuilt around ideas and not exact phrases |
| Third set, 245 papers | 81% | 56 | 3 (5%) | Three faults fixed |
| 150 papers drawn by the `world` folder, written by someone else | 100% | 88 | 9 (10%) | All nine had one cause: "Date of this notice" was not known as a label, so the reply date was counted from the wrong day. Fixed and tested. Afterwards 0 of 89, and 0 of 88 on a second batch |

So on a new layout, **some papers can go on with a mistake until that layout has been checked**. When a new payer's paper first arrives, have a person look at the first few that go on. The reports are in [results/](results).

### Signature forms

The form in which a patient, a relative or the crew allows billing. It has more shapes than any other paper, so four sets were drawn, each with layouts the rules had not seen. Each was scored **before** anything was learned from it, and again at the end.

| Set, papers | | Right kind | Signature and signer right | Went on | Went on with a mistake |
|---|---|---|---|---|---|
| 2, 123 | First look | 46% | 43% | – | 2 |
| | Now | 93% | 88% | 18 of 88 | 1 (a second copy of one PCS form was not noticed) |
| 3, 122 | First look | 76% of the forms | 48% | 5 forms | 2 |
| | Now | 95% | 73% | 22 of 88 | 0 |
| 4, 124 | First look | 87% | 41% | 10 of 82 | 1 |
| | Now | 95% | 80% | 28 of 82 | 0 |

So **on an agency's own form expect about 4 in 10 signatures to be judged right at first**. The rest go to a person, and that is meant so: a wrong "signed by the patient" makes a claim false. Two out of three forms still go to a person even on known layouts. Send a blank copy of each agency's form when it starts, and have its layout added.

## Choices made without asking

- **Doubt goes to a person.** The rules accept many needless checks to avoid sending on a mistake.
- **No usual deadlines are filled in.** When a paper gives no date to answer by, a person is told. The mailroom does not fall back on Medicare's or anyone's standard limit.
- **"Days of receipt" counts from `received_on`.** Working days skip weekends and federal holidays.
- **A lawyer's records request** is sorted as `records_request`, marked `legal`, and its draft is on hold.
- **Only payers in the trip list can be sent records without a check of who is asking.** Even patients are checked, since a letter does not prove who wrote it.
- **A signature is ink or an electronic-signature line.** The mailroom does not judge whose it is.
- **A missing record stops the reply**, in case it exists somewhere else.
- **A second copy** is kept, linked to the first, and shown to a person.
- **Rules, not an AI model.** They run on any server, give the same answer each time and can be explained. The price is weaker reading of layouts nobody has planned for.
- **Files, not a database**, so other parts can pick papers up from a folder.

## Known limits

- **Never tried on real mail.** All the figures above are from drawn papers.
- **Handwriting is not read.** Handwritten facts go to a person as missing. Only typed facts were tested.
- **English and US date order only.**
- **Whether a form's boxes are ticked** is read only on records requests, and on signature forms for who signed.
- **On a poor copy the caption under a signature can lose words.** When the form's text says somebody signs for the patient and only a patient's place was found, a person decides.
- **A certification written as a letter, dated only at the top,** goes to a person: the date beside the signature is missing.
- **One mailroom per output folder.** Two running at once on the same folder would clash.
- **Old pages are never deleted.** Keep the output folder on an encrypted disk and set how long to keep it.

## For the other parts

- **`app`**: patient signature forms now come as `kind: "signature_form"`, with `signature.who` (patient, representative or crew), `signer_relationship` and `why_patient_could_not_sign`. In `join/intake.go` a new kind falls to `paper_to_read`. Add a case beside `other`: when `signature.present` is `yes`, ask `patient_signature_form` or `not_usable`, and show who signed.
- A paper of kind `other` goes on only after a person said that it is signed.
- The trip list may change while the mailroom runs. It is read again at once.

## Tests

`go test ./...` takes about a minute and skips the page-reading tests when Tesseract or Poppler is missing. It checks that no page is lost, no paper is tied to a wrong trip, every paper that needs a person reaches one, a reply never includes what was not asked for, and the screen refuses other computers and other websites.
