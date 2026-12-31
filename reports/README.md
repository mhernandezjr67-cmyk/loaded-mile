# Reports

How the billing goes, for the billing company and its agencies: what came in, what is still open and **who has to act on it**, how fast payers pay, why they say no, and why one month brought more than another. Every number opens to the trips behind it.

It reads the books of the joined program ([`app`](../app)) and changes nothing there. **Made-up data only.**

## Try it

Needs Go 1.26 or later and a database that `app` has filled.

    export APP_DATABASE_URL=postgres://…  APP_SETUP=/path/to/app/data/setup.json
    go run . serve                                        # page at http://127.0.0.1:8975
    go run . month -agency BAY -month 2026-07 -out .      # PDF, JSON and spreadsheet as of the end of July
    go run . check -day 2026-07-31                        # works the main numbers out again with plain SQL and compares
    TEST_DATABASE_URL=postgres://… go test ./...

`check` ends with an error when a number differs. Run it now and then on real books too: it is the quickest way to notice that `app` books something in a new way.

## What it answers

| Question | How |
| --- | --- |
| Who has to act on open money? | Each trip's money is with one payer, the patient, the bank (a payer says it paid, and the deposit has not come) or the billing company. By days since the trip |
| How much of the money comes in? | Collected, divided by collected and lost. Open money is left out, and each month says how much of it is decided, so a new month is not judged too early |
| How fast? | Days until half and nine in ten are there. **Trips that still wait are counted too** (Kaplan-Meier). Leaving them out would make a slow payer look fast |
| Why did this month bring less? | Three causes: more or fewer trips, other payers and levels, more or less paid for the same kind of trip. They add up to the cent. Both months get the same 60 days for money to arrive |
| Which payer says no, and why? | First answers only, with what became of them. Shares carry the range that chance allows, because 1 of 8 is not a pattern |
| Where are we slow? | Trips without a chart, not charged, or waiting for our next step, with the oldest. And every open question by kind |
| Whose papers are missing? | By crew member. A name stands out only when chance does not explain it, after allowing for how many people are compared (Fisher's exact test) |

**Any day in the past.** "As it stood on" gives the report of that day. Nothing that is dated later is counted. **A chart or a payer's file that comes in days later with an earlier date does change it**, and the page and the paper say so. Keep the paper you sent.

## JSON

IDs are text. Money is whole cents. Dates are `YYYY-MM-DD`. A refusal is `{"code", "message"}`.

These five take the same filter: `agency_id` (needed), `as_of` (the newest day in the books), `from` and `to` (days of service, the last twelve months), `payer` (the first payer's ID, or `none`) and `level` (such as `A0429`).

| Call | Out |
| --- | --- |
| `GET /v1/report` | The report, below |
| `GET /v1/trips?cell=…` | `{"trips": [{"trip_id", "service_date", "payer", "level", "cents", "owed_cents", "where"}], "all": 126}`, the first 500. With `as=csv`, all of them as a spreadsheet |
| `GET /v1/report.pdf` | The report on paper. Sums only, no patient and no trip number |
| `GET /v1/months.csv` | The months as a spreadsheet, in dollars |
| `GET /v1/agencies` | `{"agencies": [{"agency_id", "name", "payers", "read_on"}], "trouble", "words", "ages"}`. Takes no filter |

Every number looks like this: `{"cell": "open/payer:MCR/31-60", "trips": 14, "cents": 612400}`. `cell` is what `/v1/trips` wants.

| Field of the report | Meaning |
| --- | --- |
| `rides`, `charged`, `taken_off`, `collected_cents`, `paid_by_payers`, `paid_by_patients`, `written_off`, `to_collections`, `open`, `credits` | Charged − taken off − collected − written off − collections = open − credits. A credit is a trip on which more was paid than owed |
| `announced` | Payers say they paid it, and the bank has not seen it |
| `days_open` | Open money, divided by an average day's charges over the last 90 days |
| `collected_of_decided`, and `settled` by month | `{"part_cents", "of_cents", "percent"}` |
| `paid_first_time`, `sent_back`, `denied`, `papers_missing` | `{"part", "of", "percent", "low", "high"}`. `low` to `high` is the 95 in 100 range (Wilson) |
| `speed` | `trip_to_claim`, `trip_to_first_money`, and `claim_to_answer` by payer: `{"trips", "done", "median_days", "most_days"}`. `null` means that so many are not there yet |
| `months`, `booked` | By the month of the trip, and by the month the money was booked |
| `ages` | `{"who": "payer:MCR", "name", "all", "by_age": [five numbers]}`. `who` is also `patient`, `bank` or `us` |
| `payers`, `denied_for`, `after_denial`, `waiting`, `crew` | The tables on the page |
| `change` | `before`, `after`, `was`, `is`, the three causes in cents, and `details` by payer and level |

## How it was tested

A season of the joined program was played with its own simulator: 5,000 trips at three agencies, 210 days, seed 11, `app` as of commit `34c3a81`. A copy of the database was put aside in the middle, on 2026-08-20.

- **A second way to every main number.** `check` compares with plain SQL. It ran for each agency on six days with the finished books (502 comparisons) and on four days with the copy (388). No difference.
- **The past stays the same.** The report for 2026-08-19 was made from the copy, and again from the finished books, seven months of made-up time later. All 818 numbers were the same, because every paper in that season came in on its own day. With late papers they differ: `world` counted 222 rides instead of 216 (world/BUGS.md 89).
- **Every number adds up to its trips.** 30 random books, every number of every report opened and added up.
- **The statistics** give the published results of the leukemia trial that textbooks use, and of standard tables.
- **The reader** is tested on `app`'s own table definitions. Money of a kind it does not know stops it, with the name of the kind.
- **Do the tests notice?** Five faults put into the engine on purpose were all caught by `check`.
- **The page** was tried in Chromium: wide, phone size, light and dark. The colors were checked for color blindness.
- **Size:** a report over 200,000 random trips takes half a second.

The numbers in that season say nothing about real payers. They pay after 17 days because the simulator says so.

## Found in the joined program

For the chat that owns `app`:

- **A trip can be forgotten.** Trip `CFA-260405-00828` in that season: the payer paid, the patient was given half off, the payer took everything back, a person answered `accept_it`, the patient's payment was refunded. After that the trip has $1,894.00 open, no question for a person, no `wake_at` and nobody billed. It was still so 17 months later, and the season never ended. To see it: `app prove -trips 5000 -days 210 -seed 11 -chaos 0 -kill-every 0 -drop-every 0` at `34c3a81`. Later fixes in `app` may have changed this. In a report such trips are under "The next step is ours".
- **Crew names are not in the books,** only their numbers, so the crew table shows numbers.

## Choices made

1. It keeps nothing of its own. The books are read into memory every five minutes. If that fails, the old numbers stay and the page says how old they are.
2. A trip's money is with one side at a time. A claim that waits for an answer comes before the patient, and the patient before us. Money under appeal is with the payer.
3. A payer's **first** answer counts for denials. Later answers count as what became of it.
4. A trip can have two reasons for a denial and is counted under both.
5. The page compares the two newest months whose trips have all had 60 days.
6. Crew members are shown by paperwork only, never by money.

## Not done and not verified

- **A trip's payer order, level of service and crew are today's,** also in a report for a past day, because the books keep no history of them. In the tested season this made no difference.
- **Money that a payer adds or keeps outside any trip** (interest, lump sums) is not in the reports, because it belongs to no trip.
- **No budget or comparison between agencies.** Each report is about one agency.
- **No sign-in of its own.** Alone, it answers everyone on this computer. Behind [`access`](../access), set `LM_ACCESS_KEYS`: people then need a pass with `bills.look` at the agency. Programs need `LM_REPORTS_KEY`. `access/gate/parts.json` does not list this part yet.
- **It trusts the books.** If `app` books something wrong, the report is wrong in the same way.
- An accountant should agree to these definitions before anyone uses them for taxes, bonuses or a contract.
