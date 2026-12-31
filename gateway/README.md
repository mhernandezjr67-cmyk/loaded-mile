# Gateway

Reads bank files, sends letters and faxes and proves they arrived, and passes coverage questions on to [`coverage`](../coverage). It gives `app` the one outside address that `parts.Outside` expects, in place of the made-up stand-ins.

**Made-up data only. There is no live mode.** Every address must be on this computer, and `made_up_data` must be `true`, or it will not start. No real bank, fax line or post office has been used. Read [Not done and not verified](#not-done-and-not-verified) first.

## Try it

Needs Go 1.26 or later and PostgreSQL 16 or later.

    export DATABASE_URL=postgres://user@127.0.0.1:5432/some_database
    go run . demo          # page at http://127.0.0.1:8960, with a made-up fax service whose day passes in minutes
    go run . serve         # the first start writes data/setup.json, made up
    go run . bank -file statement.bai
    go run . prove         # needs an empty database
    TEST_DATABASE_URL=postgres://user@127.0.0.1:5432/postgres go test ./...

Without `TEST_DATABASE_URL` most tests are **skipped**, and Go still prints `ok`. `ops` can start it as it is: it has `serve`, `migrate`, `-addr` and `/healthz`, reads `DATA_DIR`, and sends nothing when `LM_TRIAL` is set.

To connect `app`, give it `http://127.0.0.1:8960` as its outside address, and put the address of `coverage` into `coverage_url` here.

## What it promises

| | |
| --- | --- |
| A bank file | Counts whole or not at all. The same file, or the same lines in another file, count once |
| A damaged file | Is refused with the reason, and a person is asked. So are test, same-day and correction files, and other currencies |
| Money taken back | Lowers the deposit it belongs to. If two fit, or none, a person is asked. If the deposit comes in later, it is settled then |
| A deposit without a payment number | Still goes on, under a name starting `BANK-` |
| A letter | Is one letter however often it is handed over. The same `letter_id` with other words is refused |
| A fax | Counts as delivered only when every page arrived. It is tried 4 times, then goes by mail |
| A letter that says "enclosed" | Never leaves without its papers. It asks [`packets`](../packets) for them, waits while one is missing, and goes out by itself when they are there. Without `packets` it goes out alone, and its history and the page say so |
| A letter that fails or hangs | Is shown to a person: at once when it fails, after 1 day for a fax and 21 days for mail when nobody can say |
| Coverage | The answer of `coverage` goes through unchanged. Half an answer becomes `503`, never "no coverage" |

## Setup: `data/setup.json`

An unknown field is an error, so a password cannot be left here by mistake.

```json
{
  "made_up_data": true,
  "coverage_url": "http://127.0.0.1:8970",
  "carrier_url": "http://127.0.0.1:8961",
  "packets_url": "http://127.0.0.1:8965",
  "agencies": [{
    "agency_id": "AG1", "name": "Bayou Sample EMS", "npi": "1234567893", "phone": "713-555-0100",
    "address": ["100 Sample Street", "Houston, TX 77001"],
    "payers": [{"office_ally_payer_id": "SAMPLE1", "name": "Sample Payer", "fax": "713-555-0111", "mail": ["Appeals", "PO Box 1", "Dallas, TX 75001"]}],
    "paper_requests_to": {"fax": "713-555-0122"},
    "accounts": [{"number": "000111221", "format": "bai2", "not_from_payers": ["CARD PROCESSOR"], "rules": {}, "bank": {"name": "Sample Bank", "fax": "713-555-0133"}}]
  }]
}
```

`format` is `bai2`, `ofx` or `csv`. One account uses one format, because the same money in two formats would count twice. An empty `carrier_url` means letters wait.

`rules`, all optional:

| Field | Meaning |
| --- | --- |
| `skip_control_sums` | BAI2: this bank leaves its sums at zero. The record counts are still checked |
| `ids_change` | OFX and CSV: the bank gives a line a new number in every download |
| `date_column`, `amount_column` (add `direction_column` when the amounts have no sign and a column says `CREDIT` or `DEBIT`) or `credit_column` and `debit_column`, `text_column`, `reference_column`, `check_column`, `account_column`, `date_format` | CSV: which column is which. Lines above the column names are skipped, and commas too many at the end of a row are harmless. A file with a column that says the opposite of an amount's sign is refused |
| `no_last_newline` | CSV: this bank does not end its last row. Otherwise such a file is refused, because it may be cut off |

## JSON in and out

IDs are text. Money is whole cents. Dates are `YYYY-MM-DD`, moments RFC 3339. A refusal is `{"code": "letter_changed", "message": "words for a person"}`. `4xx` means asking again will not help; `5xx` means try later. Every `POST` but the bank file is `application/json`, and unknown fields are refused.

### What `app` calls

| Call | In | Out |
| --- | --- | --- |
| `POST /eligibility` | See `coverage/README.md` | The same |
| `GET /bank/deposits?agency_id=AG1&after=0` | `after` is the last `seq` you have | `{"deposits": [{"seq": 7, "deposit_id": "DEP-9F…", "agency_id": "AG1", "date": "2026-03-02", "amount_cents": 482150, "trace": "8260302001"}]}` in order, at most 2,000 |
| `POST /letters` | Below | `{"received": true}` |

The same `deposit_id` again, with a higher `seq`, **replaces** the earlier amount. Zero means the bank took it all back.

```json
{"letter_id": "L-1", "kind": "appeal", "agency_id": "AG1", "npi": "1234567893", "claim_number": "C1001", "office_ally_payer_id": "SAMPLE1",
 "payer_claim_number": "9926001", "amount_cents": 48215, "text": "You denied this claim…"}
```

`kind` is `appeal`, `records`, `question`, `refund`, `paper_request` or `bank_question`. A `bank_question` has the payment number in `claim_number` and goes to the `bank` of the agency's accounts. If they have different banks, a person picks one. A `paper_request` has the trip in `claim_number`, and `signature` or `physician_certification` in `text`. It asks for the paper. It never fills one in.

### Bank files

| Call | Out |
| --- | --- |
| `POST /bank/files?account=…` with the file itself as the body and its name in `X-File-Name`. `account` is only for CSV | `{"file_id": "…", "status": "read", "lines": 40, "new_lines": 12, "deposits": 9, "deposits_changed": 1, "questions": 0}`. `status` is `read`, `refused` (with `why`) or `seen_before` |
| `GET /bank/files` | `{"files": [{"file_id", "name", "read_at", "status", "why", "lines", "new_lines"}]}`, the last 200 |

### Letters and questions

| Call | In | Out |
| --- | --- | --- |
| `GET /letters?agency_id=&status=` | `status`: `waiting`, `sent`, `delivered`, `needs_person` or `closed` | `{"letters": [{"letter_id", "agency_id", "kind", "status", "channel", "sent_to", "sha256", "pages", "carrier_ref", "received_at", "delivered_at", "why"}]}`, the last 500 |
| `GET /letters/{id}?agency_id=` | | One of these, with `history`: `[{"at", "by", "what"}]` |
| `GET /letters/{id}/document?agency_id=` | | The PDF exactly as sent |
| `POST /letters/{id}/resolve` | `{"agency_id", "by", "action": "send", "note", "fax": "713-555-0199", "mail": []}`, or `"action": "close"` | `{"ok": true}` |
| `GET /questions?agency_id=` | Leave `agency_id` empty for the billing company's own | `{"questions": [{"question_id", "agency_id", "kind", "subject", "text", "opened_at"}]}`. `kind` is `bank` or `letter` |
| `POST /questions/{id}/close` | `{"agency_id", "by", "note"}`, for `bank` questions | `{"ok": true}` |
| `GET /agencies` | | Agencies, their payers, and what is connected |

`packets_url` is called at `POST /printed`, see `packets/README.md`.

### What a mail and fax service has to offer

`POST /jobs` with `{"key", "channel": "fax", "to", "pages", "pdf": "base64"}` answers `{"ref"}`. **The same `key` again must not send again.** `GET /jobs/{ref}` answers `{"state", "pages", "at", "why"}`, where `state` is `queued`, `delivered`, `busy`, `no_answer`, `failed`, `wrong_number` or `returned`. A real vendor needs a small translator to this. If a vendor has no such key, a crash at the wrong moment can send a letter twice.

## Proof

`prove` runs a made-up bank and fax service that keep the truth to themselves. It cuts files off, changes digits, sends files late, twice and overlapping, loses the fax service's answers, and stops the program in the middle of its work. Then it compares every payment number and every letter. The reports are in [`results`](results).

| | World 1 | World 2 | World 3 | Nothing broken |
| --- | --- | --- | --- | --- |
| Made-up days, three agencies | 180 | 180 | 180 | 90 |
| Times the program was stopped in the middle | 725 | 704 | 738 | 0 |
| Bank files, of those damaged | 679, 74 | 671, 55 | 696, 73 | 270, 0 |
| Bank lines | 5,462 | 5,599 | 5,668 | 2,872 |
| Deposits | 3,559 | 3,541 | 3,685 | 1,825 |
| Taken back, corrected | 742, 162 | 751, 186 | 779, 160 | 382, 77 |
| Take-backs nobody could place, all shown to a person | 96 | 120 | 93 | 57 |
| Letters | 6,480 | 6,480 | 6,480 | 1,620 |
| Arrived exactly once, at the right place | 6,480 | 6,480 | 6,480 | 1,620 |
| Went by mail after the fax failed | 650 | 649 | 669 | 0 |
| Differences from the truth | 0 | 0 | 0 | 0 |

- **Real kills:** the program, driven by `app`'s own client code, was killed with `kill -9` 69 times while 25 files of 3,000 lines came in. All 75,000 deposits were right to the cent. This was done once by hand and is not in the tests.
- **Do the tests notice?** 19 faults were put into the code on purpose, and each is now caught. Three were missed at first. That led to three new tests, and one of them found a real mistake: a bank's settings could be taken from another agency's account.
- **The page** was tried in Chromium, wide and phone size, light and dark.

## Choices made

1. Coverage checks were first built here too. `coverage` was claimed 11 seconds earlier, so they were removed here and the notes handed over.
2. A file that does not add up is refused whole. Nothing is guessed from the good half.
3. Same-day bank files are refused, because their lines can still change.
4. When a take-back fits two deposits equally well, a person decides.
5. After 4 failed fax tries, or a wrong number, a letter goes by mail without asking, if there is an address.
6. A returned letter always goes to a person, never to a guessed address.
7. A letter that hangs is shown to a person, and the program goes on trying meanwhile.
8. One account, one file format.
9. When a letter speaks of enclosed papers and none can be found, it does not leave, also when a person gives another fax number.

## Not done and not verified

- **A request for a signature names only the trip number.** `app` gives no patient name, so the office that gets it may not know who is meant.
- **No sign-in of its own.** Alone, it answers everyone on this computer, and typed names are not checked. For real people put it behind [`access`](../access): set `LM_ACCESS_KEYS` to that program's `data/keys/public.txt`. Then people need its pass and see only their own agencies, names come from the sign-in, and bank files need the right at every agency. `app` and the other programs then need `LM_GATEWAY_KEY`, 24 letters or more, as the password in the address: `http://app:KEY@127.0.0.1:8960`.
- **No real bank's files have been read.** BAI2 and OFX follow the public descriptions. Banks differ, above all in type codes and where they put the payment number. Try a month of a bank's real files before trusting it.
- **Files are not fetched.** Somebody or something has to hand them over. There is no SFTP.
- **"RETURN" in a bank text.** A returned check is taken off when its number and whole amount fit a deposit. Tax returns and fees are the agency's own bills and ask nobody. A returned item without a number is a question only when a deposit of the same amount came in during the 60 days before.
- **A spreadsheet cut exactly between two rows looks whole.** Its missing rows come with the next download. BAI2 and OFX show such a cut.
- **No money is sent.** A refund letter is only a letter.
- Whether faxes and this cover page meet privacy law, and how long letters and bank files must be kept, is for a health care lawyer.
- Everything is kept forever. Nothing is deleted.
