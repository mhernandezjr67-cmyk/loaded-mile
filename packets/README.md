# Packets

Prints the records of an ambulance trip, and makes sure that a letter which says "enclosed" really has its papers with it.

Before this, `app` wrote appeals that end with "From the records enclosed: run report, physician certification", and the letter went out alone.

**Made-up data only. There is no live mode.** Every address must be on this computer, and `made_up_data` must be `true`. Read [Not done and not verified](#not-done-and-not-verified) first.

## How it works

1. `gateway` gets a letter to send and asks here first.
2. This part reads which papers the letter promises. The billing program lists them like this: `- Run report of 2026-12-28 (TRIP-run_report-1): "words of the record"`.
3. It prints the papers it can from the crew's chart and from dispatch. Others, such as a scanned physician certification, are added by a person.
4. If anything is missing or doubtful, the letter **waits**, and a person sees why.
5. When all is there, everything is bound into one PDF with an index and page numbers. `gateway` gets the printed letter with these papers behind it, and sends that.

A letter waits when:

- a promised paper is not there, or its chart is unfinished, has two corrections that disagree, or has a late entry nobody decided about
- the letter names another patient than the paper
- the letter gives another date than the paper
- the letter quotes words that are not on the paper
- the letter says "attached" and does not say what

Nobody can send it without a promised paper. A person can add the paper, say after comparing that it is right, or close the letter in `gateway`.

## Try it

Needs Go 1.26 or later, PostgreSQL 16 or later, and the `charting` part running.

    export DATABASE_URL=postgres://user@127.0.0.1:5432/some_database
    export PACKETS_CHARTING_USER=BILL-1 PACKETS_CHARTING_PIN=135791    # charting's made-up billing sign-in
    go run . serve                                                      # page at http://127.0.0.1:8965
    go run . print -agency BAY -trip 261228-SMPLA1 -out .               # the papers of one trip, no database needed
    TEST_DATABASE_URL=postgres://user@127.0.0.1:5432/postgres go test ./...

Without `TEST_DATABASE_URL` the tests of the desk are **skipped**, and Go still prints `ok`. Some tests also need `pdftotext` (package poppler-utils). In `gateway`'s setup, put `"packets_url": "http://127.0.0.1:8965"`.

`data/setup.json`, written on the first start. An unknown field is an error:

```json
{
  "made_up_data": true,
  "charting_url": "http://127.0.0.1:8090", "dispatch_url": "", "gateway_url": "http://127.0.0.1:8960",
  "agencies": [{"agency_id": "BAY", "name": "Bayline EMS", "npi": "1234567893", "time_zone": "America/Chicago",
                "charting_id": "BAY", "dispatch_id": "AGY-BAY"}]
}
```

`charting_id` and `dispatch_id` are needed only when those parts know the agency by another name.

## The papers

| Kind | Where it comes from |
| --- | --- |
| `run_report` | Printed from `charting`: every value the crew recorded, every correction with the old value, who, when and why, and every late entry |
| `signature` | Printed from `charting`, with the signatures as they were drawn. An empty box says "Nothing is drawn" |
| `mileage_record` | Printed from `charting`: the odometer readings, and corrections to them |
| `dispatch_record` | Printed from `dispatch`: the call, the times and the log, without the price quote and the billing notes |
| `physician_certification`, `certification_attempts`, `prior_authorization`, `authorization_not_needed`, `filing_acceptance`, `eligibility`, `contract`, `abn`, `denial`, `facility_records`, `crew_certificates`, `vehicle_license`, `other` | Added by a person as PDF, JPEG or PNG. The person says what date and what signer stand on it |

If the chart or dispatch cannot give a record, one that a person added is used. A `contract` is added once under its number, and serves every letter that names it.

Printing adds nothing and corrects nothing. A character the font does not have is printed as its number, such as `[U+674E]`, and a person has to look. Facts that a newer tablet sends and this program does not know are printed too.

`compliance` can use the same printouts for its audit packets: `GET /print/run_report?agency_id=BAY&trip_id=…` gives the file for `record_add`.

## Electronic attachments

From **May 26, 2028**, health plans have to take papers for claims electronically in one standard form (rule CMS-0053-F of March 24, 2026): the X12 **277** asks for papers, the X12 **275** brings them, and an HL7 document may stand around each paper. Some payers do this already. The page has a tab **Payers ask** for it.

1. Add the payer's request file. Each claim in it becomes a request, sorted by the last day. The same file twice counts once.
2. Press **Answer**, give the trip, and choose the papers for each thing the payer asks for. If there is none, say why. Nothing can be left out by accident. The reason stays here, and does not go to the payer.
3. The program compares the patient and the day with the chart. If they do not fit, it makes no file until a person writes down what they found.
4. Download the file, upload it at the payer or clearinghouse, and press **I uploaded it**. From then on it stands in the list of releases.
5. Add the payer's answers (TA1, 999 or 824). A refused file opens the request again. "Read without a fault" does not mean that the papers were tied to the claim, and the page says so.

Papers can also go with a claim that nobody asked about yet: open the trip and press **Make a file for a claim**. The claim must carry the control numbers that you get.

Payers differ, so `data/setup.json` says for each agency how each payer takes files. The agency then also needs `street`, `city`, `state` and `zip`:

```json
"attachment_payers": [{"payer_id": "MADEUP1", "name": "Made-up Health Plan", "office_ally_payer_id": "", "version": "6020", "form": "cda", "one_paper": false,
  "sender_id": "BAYTEST", "receiver_id": "MADEUP1", "id_qualifier": "ZZ", "submitter_id": "BAYTEST", "claim_ref": "X1", "pdf_code": "MB", "max_mb": 64}]
```

| Field | Meaning |
| --- | --- |
| `payer_id` | The payer's number in the files (`NM109`) |
| `version` | `6020` (006020X314, the one in the rule) or `5010` (005010X210, which many still use) |
| `form` | `pdf`: the paper itself. `cda`: the paper inside an HL7 Unstructured Document |
| `one_paper` | All papers bound into one, for payers that take one for a claim |
| `claim_ref` | The `REF` with our claim number. Without it: `EJ` in 5010, `X1` in 6020 |
| `pdf_code` | `CAT02` for a PDF. Most want `MB`, one wants `IA` |

The other fields have a usual value when they are left out, except `payer_id`, `name`, `sender_id` and `receiver_id`.

**Where the layout comes from:** the public companion guides of NGS Medicare, CMS (esMD), Optum, Cigna, Molina, Texas Medicaid and Blue Cross Blue Shield of Kansas. They agree on the frame and differ in details. **Not settled by them:** whether a payer wants the time in `BGN04` (left out), which `DTP` holds the last day (`106` is read, others are shown), and which code names our claim (`EJ`, `X1` and `QC` are read). The names of codes were looked up at loinc.org. A code that is not in the program's short list is shown as a bare number, never guessed.

## JSON in and out

IDs are text. Dates are `YYYY-MM-DD`, moments RFC 3339. A refusal is `{"code", "message"}`. `503` means try later and never "there is none". Every `POST` but the file upload is `application/json`, and unknown fields are refused.

| Call | In | Out |
| --- | --- | --- |
| `POST /enclosures` | The letter, exactly as `app` gives it to `gateway` (see `gateway/README.md`) | `{"packet_id", "pages", "sha256", "items": [Item], "pdf": "base64"}`. No papers promised: `pages` is 0. Still waiting: `422` with the reason in `message`. Asking again is safe, and a finished packet stays the same byte for byte |
| `POST /printed` | `{"letter": the letter, "sheet": {"from": [], "to": [], "date", "subject", "about": [["Our claim number", "C1"]], "text", "fax": true}}`. `sheet` is what stands on the printed page | `{"packet_id", "papers", "pages", "sha256", "pdf": "base64"}`: the printed letter with its papers behind it, and a cover page for a fax. `422` while it waits. This is what `gateway` calls |
| `GET /packets?agency_id=&status=` | `status`: `waiting`, `ready` or `nothing` | `{"packets": [Packet]}`, the newest 200 |
| `GET /packets/{letter_id}?agency_id=` | | Packet |
| `GET /packets/{letter_id}/document?agency_id=` | | The PDF |
| `POST /packets/{letter_id}/decide` | `{"agency_id", "by", "action": "compared", "doubt_id", "note"}` or `{"agency_id", "by", "action": "choose", "trip_id", "kinds": ["run_report"], "note"}` | Packet |
| `POST /records` | `{"request_id", "agency_id", "by", "trip_id", "office_ally_payer_id", "claim_number", "payer_claim_number", "kinds": [], "words"}`. The same `request_id` sends once | `{"letter_id"}`. Writes a `records` letter and gives it to `gateway` |
| `POST /documents?agency_id=&trip_id=&kind=&date=&signer=&title=&reference=&by=` | The file as the body, its name in `X-File-Name`. `reference` instead of `trip_id` for a contract. At most 40 MB | Document |
| `GET /documents?agency_id=&trip_id=` | | `{"documents": [Document]}` |
| `GET /documents/{id}/file?agency_id=` | | The PDF |
| `POST /documents/{id}/remove` | `{"agency_id", "by", "why"}` | `{"ok": true}`. It stays stored |
| `GET /print/{kind}?agency_id=&trip_id=` | One of the four printed kinds | The PDF. `409` with the reason when it may not go out |
| `GET /releases?agency_id=&trip_id=&after=` | `after` is the last `seq` you have | `{"releases": [{"seq", "agency_id", "trip_id", "letter_id", "packet_id", "office_ally_payer_id", "purpose", "papers": [], "sha256", "at"}]}`. What was handed to `gateway`. Whether it arrived is in `gateway` |
| `POST /requests?agency_id=&by=` | A payer's 277 file as the body, its name in `X-File-Name` | `{"found", "new"}`. A file with a claim of another agency is refused whole |
| `GET /requests?agency_id=&all=yes` | Without `all`: only what still needs a person | `{"requests": [Request]}`, the last day first |
| `POST /requests/{id}/answer` | `{"request_id": your own number, "agency_id", "by", "trip_id", "answers": [{"kinds": ["run_report"], "none": ""}], "compared": ""}`. One answer for each of `ask.wants`, in its order | File. `422` with code `compare`: something does not fit, look and send `compared`. The same `request_id` makes one file |
| `POST /requests/{id}/close` | `{"agency_id", "by", "why"}` | `{"ok": true}` |
| `POST /attachments` | `{"request_id", "agency_id", "by", "trip_id", "payer_id", "claim_number", "member_id", "kinds": [], "compared": ""}` | File, for a claim about which nobody asked. Each paper has a `control_number` for `PWK06` |
| `GET /attachments?agency_id=&trip_id=` | | `{"attachments": [File]}`, for one trip or the last 500 |
| `GET /attachments/{id}/file?agency_id=` | | The X12 file |
| `POST /attachments/{id}/news` | `{"agency_id", "by", "state", "words"}`. `state`: `uploaded`, `dropped` (before it is uploaded), or what the payer's website says: `arrived` or `refused` | File |
| `POST /replies?agency_id=&by=` | A payer's TA1, 999 or 824 as the body, its name in `X-File-Name` | `{"replies": [{"kind", "number", "id", "state", "words", "attachment_id"}]}`. No `attachment_id`: no file of this agency fits |
| `GET /agencies`, `GET /healthz` | | |

```json
{
  "packet_id": "PK-NL45YAV42JWN", "agency_id": "BAY", "letter_id": "appeal-1", "status": "waiting", "letter": {},
  "missing": [{"kind": "physician_certification", "date": "2026-12-27", "trip_id": "261228-SMPLA1", "reference": "261228-SMPLA1-physician_certification-2", "why": "Nobody has added it yet."}],
  "doubts": [{"doubt_id": "9c1f…", "kind": "run_report", "trip_id": "261228-SMPLA1", "text": "The letter quotes words that are not on the paper.", "quote": "She could not stand at all."}],
  "items": [{"number": 1, "title": "Patient care report", "date": "2026-12-28", "source": "The crew's chart", "from_page": 2, "to_page": 5, "sha256": "…"}],
  "pages": 0, "sha256": "", "asked_at": "2026-12-30T22:38:47Z", "made_at": null
}
```

A Document has `document_id`, `agency_id`, `trip_id`, `kind`, `reference`, `title`, `date`, `signer`, `file_name`, `pages`, `sha256`, `added_by`, `added_at`, `removed_at`, `removed_by` and `removed_why`.

A Request has `request_id`, `state` (`open`, `made`, `answered`, `look` or `closed`), `days_left`, `can_write` (the setup knows this payer), `files` and `ask`:

```json
{"payer_id": "47163", "payer_name": "MADE-UP HEALTH PLAN", "npi": "1234567893", "first_name": "DENISE", "last_name": "HARGROVE", "member_id": "0T25",
 "payer_claim_number": "PC-1", "claim_number": "CLM-1", "case_number": "", "from": "2026-12-28", "to": "2026-12-28", "asked_on": "2026-12-29", "due": "2027-01-05",
 "contact": "RECORDS DESK", "reach": "telephone 8005550100", "address": "", "batch": "REQ1",
 "wants": [{"category": "R4", "code": "67796-3", "list": "LOI", "name": "EMS patient care report", "kinds": ["run_report"]}]}
```

A File has `attachment_id`, `number`, `state` (`made`, `uploaded`, `arrived`, `look`, `refused` or `dropped`), `papers` (`title`, `date`, `pages`, `sha256`, `control_number`, `asked`), `notes`, `size`, `sha256`, `news` and who made it when. In `GET /releases` its `purpose` is `claim_attachment`, and `letter_id` and `packet_id` are its `attachment_id`.

A `doubt_id` changes when the paper changes, so "I compared them" never covers a newer version. The database itself refuses to change a finished packet, a paper, a decision or a release.

## How it was tested

- **Nothing is left out:** 40 made-up charts with a random value in every field that `charting` has, made through charting's own rules and printed. Another program (`pdftotext`) reads the paper, and every value has to be on it.
- **Real letters:** the wording was taken from letters that the `payments` part wrote, one for each mix of papers.
- **Real charting server** in the tests, with its own sample charts. `dispatch` and `gateway` are small stand-ins there.
- **All as real programs,** once by hand: `charting`, this part, `gateway` and a made-up fax service. Two letters waited, a person settled them on the page in Chromium, and the fax service got 8 pages each: cover, letter, index and papers. A third letter named another patient than the chart, and waited until a person had looked.
- **Electronic attachments:** every paper comes out of the file byte for byte, read by our own reader and by a small Python program that shares nothing with it. The HL7 document passes HL7's own schema (`CDA.xsd` from the public HL7/CDA-core-2.0). A file cut off at any byte is refused, and 200,000 damaged files did not make the reader fall over. Eight people who answer the same request at the same moment make one file. In Chromium with the real `charting`: request, answer, download, upload, the payer's 999. That run found a fault that the tests had missed (the patient's sex was not in the document). 35 faults put in on purpose: 20 caught at first, all 35 after more tests.
- **Do the tests notice?** For the rest, 16 faults were put in on purpose. Ten were caught at once. Three more needed new tests and are caught now. In the other three cases a second guard gave the same result.

## Choices made

1. A letter never leaves without a promised paper, also when a person would like it to. The letter would say something untrue.
2. Only what the letter names is sent. Nothing is added because it might help.
3. Printouts are not signed or certified by the program. It never fills in a certification or a signature.
4. The billing program sums up a dispatch record as "answered at once as an emergency" or "booked ahead". These two sentences are checked against dispatch. Every other quote must stand on the paper word for word.
5. A contract's amount is not checked here. It is a sum of the billing program.
6. A letter's patient and a paper's patient are compared by name only, because letters carry no birth date. Capitals, accents and middle names do not count.
7. An electronic answer names the patient as the payer wrote the name, not as the chart does. The payer has to find its own claim.
8. A paper that is sent in an HL7 document names this program as its author and nobody as its signer.
9. The list of releases is plain. The `privacy` folder keeps the list of disclosures that patients may ask for, and can read `GET /releases`.

## Not done and not verified

- **What the patient signed is not on the paper,** because the tablet shows no wording above the signature box. A payer may ask what was agreed to. A lawyer has to give the text, and `charting` has to show it and keep it.
- **Appeals leave with an empty signature line.** `payments` ends each letter with "Name and signature of the person approving this appeal". The approval is recorded in `app`, but nobody signs the paper.
- **Added papers are not read.** The program trusts the person about what stands on a scan. `mailroom` can read scans, and is not connected here.
- **No sign-in of its own.** Alone, it answers everyone on this computer, and typed names are not checked. For real people put it behind [`access`](../access): set `LM_ACCESS_KEYS` to that program's `data/keys/public.txt`. Then people need its pass with `mail.look` or `mail.work` at the agency, and names come from the sign-in. Programs need `LM_PACKETS_KEY`, 24 letters or more, as the password in the address. This part shows `LM_DISPATCH_KEY` and `LM_GATEWAY_KEY` to the other two. **`access/gate/parts.json` does not list this part yet,** so the gate does not lead here.
- **Electronic files are not sent by the program.** A person downloads and uploads them, and every file is marked as a test (`ISA15` is `T`). See [Electronic attachments](#electronic-attachments).
- **The licensed guides were not read:** X12's 275 and 277 guides and HL7's attachment guides cost money or need an account. No payer or clearinghouse has seen a file from here. Test with each one first.
- **`claims` cannot put a control number into a claim yet** (segment `PWK`, `PWK02` = `EL`, `PWK05` = `AC`, `PWK06` = the number). Until then, papers *with* a claim only work when somebody adds the segment. Answers to a request need nothing from `claims`. For Texas Medicaid after a Medicare Advantage plan (`claims`, open question U31), its guide wants `PWK01` = `OZ`, one paper for a claim, and `TRN02` equal to `PWK06`.
- **No Medicare esMD,** which uses another guide (006020X316).
- Whether a payer accepts these printouts, how much of a record may be sent for one question, and how long all this must be kept, needs a health care lawyer and a certified coder.
- Everything is kept forever.

## Folders

| Folder | Holds |
| --- | --- |
| `record/` | Printing charts and dispatch records |
| `desk/` | Reading letters, keeping papers, binding, the JSON interface and the page |
| `edi/` | Electronic attachments: writing the 275 and the HL7 document, reading the 277, TA1, 999 and 824 |
| `letter/`, `paper/`, `bundle/` | Printing a letter, laying out pages, joining PDFs |
| `door/`, `pass/` | Who may do what. `pass` is a copy from `access` |

The fonts are Liberation Sans, under the SIL Open Font License. See `paper/FONTS.txt`.
