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

A `doubt_id` changes when the paper changes, so "I compared them" never covers a newer version. The database itself refuses to change a finished packet, a paper, a decision or a release.

## How it was tested

- **Nothing is left out:** 40 made-up charts with a random value in every field that `charting` has, made through charting's own rules and printed. Another program (`pdftotext`) reads the paper, and every value has to be on it.
- **Real letters:** the wording was taken from letters that the `payments` part wrote, one for each mix of papers.
- **Real charting server** in the tests, with its own sample charts. `dispatch` and `gateway` are small stand-ins there.
- **All as real programs,** once by hand: `charting`, this part, `gateway` and a made-up fax service. Two letters waited, a person settled them on the page in Chromium, and the fax service got 8 pages each: cover, letter, index and papers. A third letter named another patient than the chart, and waited until a person had looked.
- **Do the tests notice?** 16 faults were put in on purpose. Ten were caught at once. Three more needed new tests and are caught now. In the other three cases a second guard gave the same result.

## Choices made

1. A letter never leaves without a promised paper, also when a person would like it to. The letter would say something untrue.
2. Only what the letter names is sent. Nothing is added because it might help.
3. Printouts are not signed or certified by the program. It never fills in a certification or a signature.
4. The billing program sums up a dispatch record as "answered at once as an emergency" or "booked ahead". These two sentences are checked against dispatch. Every other quote must stand on the paper word for word.
5. A contract's amount is not checked here. It is a sum of the billing program.
6. A letter's patient and a paper's patient are compared by name only, because letters carry no birth date. Capitals, accents and middle names do not count.
7. The list of releases is plain. The `privacy` folder keeps the list of disclosures that patients may ask for, and can read `GET /releases`.

## Not done and not verified

- **What the patient signed is not on the paper,** because the tablet shows no wording above the signature box. A payer may ask what was agreed to. A lawyer has to give the text, and `charting` has to show it and keep it.
- **Appeals leave with an empty signature line.** `payments` ends each letter with "Name and signature of the person approving this appeal". The approval is recorded in `app`, but nobody signs the paper.
- **Added papers are not read.** The program trusts the person about what stands on a scan. `mailroom` can read scans, and is not connected here.
- **No sign-in of its own.** Alone, it answers everyone on this computer, and typed names are not checked. For real people put it behind [`access`](../access): set `LM_ACCESS_KEYS` to that program's `data/keys/public.txt`. Then people need its pass with `mail.look` or `mail.work` at the agency, and names come from the sign-in. Programs need `LM_PACKETS_KEY`, 24 letters or more, as the password in the address. This part shows `LM_DISPATCH_KEY` and `LM_GATEWAY_KEY` to the other two. **`access/gate/parts.json` does not list this part yet,** so the gate does not lead here.
- **Electronic attachments (X12 275, asked for with a 277): TAKEN here, being built** on 2026-12-31 in `packets/edi`. Until then papers go by fax and mail only. Medicare's esMD is not part of it.
- Whether a payer accepts these printouts, how much of a record may be sent for one question, and how long all this must be kept, needs a health care lawyer and a certified coder.
- Everything is kept forever.

## Folders

| Folder | Holds |
| --- | --- |
| `record/` | Printing charts and dispatch records |
| `desk/` | Reading letters, keeping papers, binding, the JSON interface and the page |
| `letter/`, `paper/`, `bundle/` | Printing a letter, laying out pages, joining PDFs |
| `door/`, `pass/` | Who may do what. `pass` is a copy from `access` |

The fonts are Liberation Sans, under the SIL Open Font License. See `paper/FONTS.txt`.
