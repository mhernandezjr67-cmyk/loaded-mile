# Agency clients

The billing company's side with its ambulance agencies. Agencies sign in to see their own trips, send missing papers, and read a monthly statement. The company sees every agency on one page, checks that each dispatched trip was billed or has a reason, and invoices each agency under its contract. **Made-up data only. Nothing is mailed, emailed or charged.**

This is software, not legal or tax advice. Have a health care billing lawyer read the fee rules and an accountant read the tax note before any real use.

## Run it

Needs Go 1.26 or newer and PostgreSQL 16 or newer.

    export DATABASE_URL=postgres://owner:password@localhost/clients
    go build ./cmd/clients
    ./clients migrate     # build or update the tables; the login needs CREATEROLE
    ./clients demo        # three made-up agencies, six months of trips, five logins (printed once)
    ./clients serve       # http://127.0.0.1:8100: pages, JSON interface, monthly closing

The demo prints an authenticator secret for each login. Add it to any authenticator app as a time-based code. Run `./clients` alone to see every command. `serve` answers only on this computer. The program works as the limited database role `clients_app`.

| Setting | What it does |
| --- | --- |
| `DATABASE_URL` | The database |
| `ADDR` or `-addr` | Where `serve` answers; `127.0.0.1:8100` unless set |
| `-company` | The name on our invoices |
| `MAILROOM_DIR` | Accepted papers are also written here, each with the `.meta.json` note the `mailroom` folder reads. Empty means they are only offered as events |
| `APP_DATABASE_URL` | Only for `pull`: the joined program's database |
| `LM_CLIENTS_KEY` | Lets the `agencies` part start an agency here with `PUT /v1/agencies/ID`, or correct its name, contact and time zone. At least 24 letters; without it that address stays shut |
| `LM_ACCESS_KEYS` | The public key file of the `access` sign-in. With it, only people who come through there get in, and the sign-in described here is off |
| `LM_TRIAL` | When set, `serve` shows pages and closes nothing |

### With the joined program

`pull` reads the books in `app` and brings over what is new. It only reads there, and running it twice changes nothing. Run it as often as you like.

    ./clients add-agency -id BAY -name "Bayline EMS (made up)" -first 2026-03
    APP_DATABASE_URL=postgres://… ./clients pull -setup /path/to/app/data/setup.json

What a booking means is read from its accounts, so a new name in `app` changes nothing here. Each booking must move the trip's balance here exactly as it does there. If one does not, `pull` stops and names it instead of leaving it out. When `app` writes twice for the same paper, the agency is asked once.

## Test it

    TEST_DATABASE_URL=postgres://owner:password@localhost/clients_test go test -race ./...
    ./clients demo > demo.txt; ./clients serve & node test/pages.js http://127.0.0.1:8100 demo.txt
    DATABASE_URL=postgres://owner:password@localhost/empty_test ./clients prove -dir /tmp/proof

1. **Tests.** They wipe that database, so its name must end in "test". The login needs CREATEROLE. Without `TEST_DATABASE_URL` the database tests are skipped, or fail when `CI` is set.
2. **Pages.** Opens every page as each role at desktop and phone width. Needs Node with Playwright.
3. **Proof.** Plays a made-up year against the real program over HTTP. It repeats messages, sends some twice at once and kills the program at random. People sign in and approve contracts and invoices through the real pages. Then it compares every row with sums worked out separately from the program.

### Results on December 30, 2026

- **Proof:** 12 agencies, 12 months, 16,122 trips and 45,913 money entries in 6,219 messages, 1,805 of them repeats. The program was killed 18 times. All 144 statements and 142 invoices matched, with no gap in the invoice numbers.
- **Against the joined program:** two seasons played by `app prove` (1,500 and 500 trips) were read with `pull` and closed. Every month's charges, discounts, write-offs, collections, card money and closing balance matched the books in `app` to the cent. So did the total collected.
- **Can the checks fail?** Twelve rules were broken on purpose, one at a time, such as rounding a fee down, letting an old trip version win, or turning off the database's row rules. All twelve were caught.
- **Pages:** 160 page views with no error, nothing wider than the screen, and a label on every field.

Not tried: real agency data, a corrected bank deposit in a full `app` season (only in a test), and any network other than this computer.

## What each role may do

| | Company manager | Biller | Agency manager | Agency staff |
| --- | --- | --- | --- | --- |
| Agencies | All | Those given | Their own | Their own |
| Trips, papers, dispatch check | Yes | Yes | Yes | Yes |
| Send a paper | | | Yes | Yes |
| Ask for, accept or return a paper; explain a run | Yes | Yes | | |
| Statements and trip money | Yes | Yes | Yes | |
| Invoices | Yes | | Once approved | |
| Contracts, approvals, credits, payments to us, the log | Yes | | | |

An agency that asks for something belonging to another agency gets the same "nothing here" as for something that does not exist. Three layers check it: the page, the role rules, and row rules in PostgreSQL.

**With the shared sign-in**, jobs there become roles here, agency by agency: `bills.look`, `bills.work` and `people.manage` together make a manager, `bills.look` and `bills.work` a biller, `bills.look` and `people.manage` an agency manager, and `bills.look` alone agency staff. `bills.look` at every agency makes a reader, who sees statements and invoices and changes nothing.

**Two people.** Whoever writes a contract or a credit note cannot approve it. The program drafts the invoices, so one manager approves those.

## The dispatch check

Every run in the dispatch log is one of these. The count has no age limit, so an old missing trip stays in sight.

| State | When |
| --- | --- |
| `billed` | A charge is in the books |
| `working` | Being checked, waiting for a paper, or dispatched less than three days ago with no chart yet |
| `reason` | Not transported, or a written reason is on file |
| `missing` | Anything else, including a trip marked as billed with no charge in the books |

## The month

A month closes on the 5th of the next one at 6:00 a.m. agency time (`-close-day` changes the day). After that its statement never changes. The database refuses it.

Money that arrives for a closed month goes to the first open one, and the statement lists it as late. The closing balance is added up two ways. If they differ, the month stays open, the page says the books do not add up, and the other agencies carry on.

`closing = opening + charge − payer_payment − patient_payment − contractual − written_off − collections`

A `payer_adjustment` (interest, for example) belongs to no trip. It is shown and left out of the balance.

## Invoices

Each closed month with an approved contract gets a draft. Approval gives it the next number, with no gaps. Fees are set for each kind of payer: a percentage of money collected, an amount for each trip billed, or none. A contract can add a monthly minimum. If takebacks make a month negative, nothing is due and the credit moves to the next month.

**Percentages.** When Medicare pays a billing agent directly, the agent's pay may not be related to the amounts billed or collected ([42 CFR 424.73](https://www.law.cornell.edu/cfr/text/42/424.73), and [424.80](https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-B/part-424/subpart-F/section-424.80) for suppliers). Medicaid's rule is similar and also ties the pay to the cost of processing ([42 CFR 447.10(f)](https://www.law.cornell.edu/cfr/text/42/447.10)). So when a contract says payers pay the billing company, a percentage for Medicare or Medicaid is refused. The program cannot judge whether a flat fee matches your cost.

**Sales tax is not calculated.** Texas leaves out of taxable insurance services the billing work done before a claim is first submitted ([HB 1445](https://capitol.texas.gov/tlodocs/87R/billtext/html/HB01445F.htm)). Denials, posting and patient bills come after that. Ask an accountant how they are taxed.

## JSON interface

Send `Authorization: Bearer <key>` from `./clients add-key AGENCY_ID LABEL`. A key opens one agency. Money is in whole cents and dates are `YYYY-MM-DD`. The tests send these examples to the real program.

| Call | What it does |
| --- | --- |
| `POST /v1/feed` | Tell us what changed at an agency |
| `GET /v1/events?limit=100` | What other parts should know, oldest first |
| `POST /v1/events/{event_id}/ack` | Take one off the list; twice is harmless |
| `GET /v1/statements/{YYYY-MM}` | A closed month |
| `GET /healthz` | 200 when the database answers |

### `POST /v1/feed`

Every list may be left out. An unknown field is refused. A message is stored whole or not at all.

<!-- feed -->
```json
{
  "message_id": "msg-1",
  "agency_id": "BAY",
  "trips": [{
    "trip_id": "BAY-1", "version": 1, "service_date": "2026-03-02", "patient": "Sample, Pat", "unit": "Medic 1",
    "from": "Residence", "to": "Sample Hospital", "payer": "Medicare Part B", "payer_kind": "medicare",
    "status": "waiting_for_paper", "reason": ""
  }],
  "runs": [
    { "run_id": "R-1", "version": 1, "service_date": "2026-03-02", "time": "09:40", "unit": "Medic 1", "call": "Fall", "outcome": "transported", "trip_id": "BAY-1" },
    { "run_id": "R-2", "version": 1, "service_date": "2026-03-02", "time": "14:05", "unit": "Medic 1", "call": "Fall", "outcome": "transported", "trip_id": "" }
  ],
  "entries": [
    { "entry_id": "e-1", "trip_id": "BAY-1", "date": "2026-03-04", "kind": "charge", "payer": "Medicare Part B", "payer_kind": "medicare", "amount_cents": 125000 },
    { "entry_id": "e-2", "trip_id": "BAY-1", "date": "2026-02-27", "kind": "payer_payment", "payer": "Medicare Part B", "payer_kind": "medicare", "amount_cents": 40000 }
  ],
  "requests": [
    { "request_id": "req-1", "trip_id": "BAY-1", "run_id": "", "kind": "pcs", "why": "No doctor's certificate came with the chart.", "asked_on": "2026-03-05", "due_on": "2026-03-10", "status": "open" }
  ]
}
```

It answers:

<!-- taken -->
```json
{ "trips": 1, "runs": 2, "entries": 2, "requests": 1, "late_entries": 1 }
```

- **`message_id`**: the same message again gives the same answer and changes nothing. The same ID with something else in it is refused (409).
- **`version`**: an older version never replaces a newer one. Send the whole trip or run each time.
- **`entry_id`**: an entry is taken once and never changes. Send a new entry for a correction. Amounts are positive for the usual direction, so a takeback is a negative `payer_payment`.
- **`status`**: `waiting_for_chart`, `checking`, `waiting_for_paper`, `sent`, `denied`, `patient_billed`, `closed`, `not_billed` (needs a `reason`).
- **`payer_kind`**: `medicare`, `medicare_advantage`, `medicaid`, `commercial`, `auto`, `workers_comp`, `other`, `patient`.
- **`outcome`**: `transported`, `cancelled`, `refused`, `no_patient`, `standby`, `other_unit`.
- **Entry `kind`**: `charge`, `payer_payment`, `patient_payment`, `contractual`, `written_off`, `collections`, `payer_adjustment`.
- **Request `kind`**: `chart`, `signature`, `pcs`, `authorization`, `face_sheet`, `dispatch_record`, `insurance_card`, `other`. Send `"status": "cancelled"` when it is no longer needed.

A refusal has a code for programs and a message for people. 400 means fix it, 401 and 403 mean the wrong key, 409 means it clashes with something stored, and 503 means send it again.

<!-- problem -->
```json
{ "code": "bad_kind", "message": "entries[0].kind \"charges\" is not known." }
```

### `GET /v1/events`

<!-- events -->
```json
{
  "events": [{
    "event_id": "paper-req-1", "type": "paper.accepted", "at": "2026-03-06T15:00:00Z",
    "body": {
      "request_id": "req-1", "trip_id": "BAY-1", "run_id": "", "kind": "pcs", "accepted_by": "Billie Sample",
      "files": [{ "file_id": "fil_ab12", "name": "pcs.pdf", "type": "application/pdf", "sha256": "9f2c…" }]
    }
  }]
}
```

| `type` | `body` |
| --- | --- |
| `paper.accepted` | As above. The file goes to `MAILROOM_DIR` |
| `statement.ready` | `month`, `closing_cents`, `collected_cents` |
| `invoice.issued`, `credit.issued` | `invoice_id`, `number`, `month`, `total_cents`, `due_on` |

### `GET /v1/statements/{YYYY-MM}`

`aging_cents` is the open balance by age of the trip: 0 to 30, 31 to 60, 61 to 90 and over 90 days. `late` holds the first 200 late entries.

<!-- statement -->
```json
{
  "agency_id": "BAY",
  "agency_name": "Bayline EMS (made up)",
  "month": "2026-03",
  "opening_cents": 0,
  "moves_cents": {"charge": 125000, "payer_payment": 40000, "patient_payment": 0, "contractual": 0, "written_off": 0, "collections": 0, "payer_adjustment": 0},
  "closing_cents": 85000,
  "collected_cents": 40000,
  "payer_adjustment_cents": 0,
  "by_payer": [{"payer_kind": "medicare", "trips_billed": 1, "charge_cents": 125000, "collected_cents": 40000}],
  "aging_cents": [85000, 0, 0, 0],
  "runs": {"billed": 1, "working": 0, "reason": 0, "missing": 1},
  "missing_runs": [{"run_id": "R-2", "service_date": "2026-03-02", "time": "14:05", "unit": "Medic 1", "call": "Fall", "outcome": "transported", "trip_id": "", "state": "missing", "why": "No chart, no bill and no reason", "by": "", "asked": false}],
  "late_count": 1,
  "late": [{"entry_id": "e-2", "trip_id": "BAY-1", "date": "2026-02-27", "kind": "payer_payment", "amount_cents": 40000}],
  "closed_at": "2026-04-05T07:00:00-05:00"
}
```

## Limits

- **The sign-in here is for trying it alone.** It has a password, a one-time code, a lockout and session limits, and no password reset. For everything else set `LM_ACCESS_KEYS`.
- **An invoice cannot be sent from here.** Print it or save it as a PDF.
- **A bounced payment to us cannot be undone yet.** A credit larger than what is still owed leaves the agency with a negative balance to settle by hand.
- **`pull` runs when someone runs it.** `app` has no list of dispatched runs, so runs from there are made from its trips. A dispatched trip that never reached `app` shows up only if `dispatch` sends its runs to `/v1/feed`.
- **Size.** With one agency of 100,000 trips on the test machine, closing 23 months took about 4 seconds and the slowest pages under 1 second. The all-agencies page adds up one agency after another.

## What other folders would need to change

Nothing here changes them. These would complete the picture:

- **`dispatch`**: send each finished or cancelled run to `POST /v1/feed` as `runs`. Then the dispatch check covers trips that never got a chart.
- **`app`**: run `pull` on a schedule, or send its changes to `/v1/feed` itself.
- **`mailroom`**: point its input folder at `MAILROOM_DIR`.
- **`access`**: its gate asks for `bills.work` to send a paper, which an agency manager does not have. `POST /a/{agency}/papers/{id}/send` should need `bills.look`. This part checks again that only the agency's own people send papers. The gate's text can also stop saying that this part asks for its own sign-in.
- **`ops`**: start `clients serve`, and give it `MAILROOM_DIR`.
