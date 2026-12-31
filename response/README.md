# Response times

A city or county that hires an ambulance service writes into the contract how fast it must arrive, how often, and what it costs when it does not. This part measures every emergency call against that contract, shows during the month how much room is left, keeps what the city was asked to forgive, and makes the monthly report.

**Made-up data only. There is no live mode.** It sends nothing: a person sends the report. Read [Not done and not verified](#not-done-and-not-verified) first.

## Try it

Needs Go 1.26 or later and PostgreSQL 16 or later.

    export DATABASE_URL=postgres://user@127.0.0.1:5432/an_empty_database
    go run . demo                 # page at http://127.0.0.1:8945, with a made-up year in three cities
    go run . serve                # an empty one. The first start writes data/setup.json
    go run . prove                # a year in three cities with crashes, compared with the truth
    TEST_DATABASE_URL=postgres://user@127.0.0.1:5432/postgres go test ./...

Without `TEST_DATABASE_URL` the tests that need a database are **skipped**, and Go still prints `ok`.

## How it works

1. Calls come from the city's dispatch center as a spreadsheet, or from our own [`dispatch`](../dispatch).
2. Each call is held against the contract: which limit it had, how long it took, on time or late.
3. The page shows each line of the contract with its share, and "3 more late calls and it still passes".
4. A person asks the city to leave a call out, and writes down the city's answer. Nothing changes before that answer.
5. When the period has ended, a person makes the report (PDF, and a spreadsheet with every call). It never changes. If calls change later, the page says so, and a corrected report gets the next number and the reason.

**Nothing makes the share better in silence:**

- A call without an arrival, or with times that contradict each other, is "not clear". **It counts as late** until a person settles it, with the proof.
- An arrival more than two days after the call is a mistake in the file, so it is not clear either. The years 1900 and 9999 mean "no time". Rows of one call that disagree about a change of category are not taken.
- When nobody can say which limit a call has, no report can be made.
- Shares are never rounded up: 89.996% is not 90%.
- What a file said stays beside each correction. The report lists every call that was corrected by hand.
- A call in the hour that comes twice in autumn can sometimes be read as 10 or as 70 minutes. Then the program asks, and does not choose.

## The contract

Every contract differs, so it is data in `data/setup.json`. `pretend/world.go` has three examples.

| Field | Meaning |
| --- | --- |
| `period`, `percent` | `month` or `quarter`, and how many of 100 calls must be on time |
| `clock_from` | `received`, `complete` (address and complaint are known) or `dispatched` |
| `count_in` | `seconds`, or `minutes`: then 10:01 counts as 11 |
| `categories` | The most urgent first. `dispatch_priorities` says which priority of our `dispatch` it is: `emergency`, `urgent` or `scheduled` |
| `zones` | `zone_id`, `name`, and `shape` (corners as latitude and longitude) for calls that come without a zone |
| `limits` | `category`, `zones` (left out: all), `within` such as `8:59`, `never_over`. **Each entry is judged by itself.** Every category needs exactly one in every zone |
| `few_calls` | `{"under": 100, "use_last": 100}`: with fewer than 100 calls in a period, the last 100 are judged |
| `cancelled` | `judge`: late only when the limit had passed by then. `leave_out` |
| `downgraded` | `lower_unless_late`: the lower standard, unless the higher one had passed already. `lower` |
| `exemptions` | `ask_within_days` (0: with the report), `causes`, `never_a_cause`, and `overload` such as 4 calls in 60 minutes |
| `damages` | `steps` (`under_percent`, `cents`; only the lowest that fits), `each_point_below_cents`, `part_of_a_point_counts`, `each_late_call_cents`, `each_minute_late_cents`, `each_never_over_cents`, `calls_only_when_missed`, `most_in_a_period_cents` |
| `breach` | `{"missed": 3, "of": 6}`: three missed periods of the last six |
| `report_due` | `{"day": 20}` or `{"business_day": 7, "holidays": []}`, in the month after |
| `columns` | What the city's file calls our columns |

An **upgrade** always gives the shorter of two limits: the time so far and the higher standard, or the lower standard. All three real contracts that were read say this.

## The city's file

CSV with commas, semicolons or tabs. Columns: `call_id`, `received`, `arrived` and `category` are needed, also the one the clock starts from. `complete`, `dispatched`, `cancelled`, `zone`, `unit`, `carries` (`No` for a car that cannot carry a patient) and `changes` (`P1@2026-12-31 14:05:09; P3@…`) may be missing.

Times look like `2026-12-31 14:05:09`, `12/31/2026 2:05:09 PM` or `2026-12-31T14:05:09-06:00`. **Seconds are needed.** A call may have one row for each unit: the first one sent and the first one there that can carry a patient count. A row that cannot be read is refused with its number and the reason, and with it the whole call. The same file twice changes nothing, and an empty cell never erases a time that was known.

## JSON

IDs are text. Money is whole cents. Dates are `YYYY-MM-DD`, times in answers are local to the contract or RFC 3339. A refusal is `{"code", "message"}`. Unknown fields are refused. The same `message_id` counts once. Every `GET` takes `agency_id` and `contract_id`.

| Call | In | Out |
| --- | --- | --- |
| `GET /v1/contracts` | nothing | `{"agencies": [{"agency_id", "name", "contracts", "may_work", "dispatch"}]}` |
| `GET /v1/period?period=2026-12` | Without `period`: now | Period, below |
| `GET /v1/calls?period=&state=&line=` | `state`: `on_time`, `late`, `unclear`, `left_out` or `running` | `{"calls": [Call]}` |
| `GET /v1/calls/{call_id}` | | `call`, `times`, `changes`, `versions` (what each file said), `corrections`, and `or_shorter` when its times can be read two ways |
| `POST /v1/calls?agency_id=&contract_id=&by=` | The file as the body, its name in `X-File-Name` | `{"calls", "new", "changed", "same", "refused": [{"row", "call_id", "why"}]}` |
| `POST /v1/corrections` | `{"message_id", "agency_id", "contract_id", "call_id", "field", "value", "proof", "by"}`. `field`: a time, `category`, `zone`, or `times` with `long` or `short` | `{"ok": true}` |
| `POST /v1/exemptions` | `{"message_id", "agency_id", "contract_id", "call_id", "cause", "words", "pause", "by"}`. `pause` such as `4:00`: only the clock stood still | `{"exemption_id"}` |
| `POST /v1/exemptions/{id}/answer` | `{"agency_id", "contract_id", "granted", "who", "on", "words", "by"}` | `{"ok": true}`. The city may change its mind: the last answer counts |
| `POST /v1/reports` | `{"message_id", "agency_id", "contract_id", "period", "by", "note"}`. `note` is needed from the second one on | Report |
| `POST /v1/reports/{id}/sent` | `{"agency_id", "contract_id", "by", "how"}` | `{"ok": true}` |
| `GET /v1/reports/{id}/pdf`, `/csv`, `/json` | | The report as it was made |

```json
{
  "agency_id": "BAY", "contract_id": "PALM", "name": "City of Palm Bend", "percent": 90, "ended": false, "report_due": "2027-01-20",
  "sum": {"period": "2026-12", "lines": [{"line": 0, "name": "Life-threatening", "category": "P1", "within": "8:59", "calls": 118, "on_time": 106, "late": 11, "unclear": 1, "left_out": 0, "never_over": 1,
      "judged_calls": 118, "judged_on_time": 106, "older_calls": 0, "percent_hundredths": 8983, "passed": false, "room": 0, "need": 2}],
    "running": 0, "without_a_line": 0, "outside": 0, "damages": [{"line": 0, "what": "Below 90%", "count": 1, "cents": 200000}], "damages_cents": 200000, "damages_at_the_most": false},
  "if_granted": null, "broken": ["Missed 3 times in a row"], "past": [], "todo": [{"kind": "unclear", "call_id": "PB26-04875", "text": "…", "late": false}], "reports": [], "mark": "…"
}
```

`room`: so many more late calls, and it still passes. `need`: so many calls on time in a row, and it passes again. Both are -1 when older calls are judged too. `if_granted` is the same sum if the city grants everything that waits. `kind` in `todo`: `report`, `send`, `changed`, `no_line`, `unclear`, `waiting`, `overload` or `review`.

A Call has `call_id`, `start`, `line`, `state`, `why`, `took`, `limit`, `late_by`, `never_over`, `category`, `category_at_first`, `zone`, `unit`, `corrected`, `overload`, `ask_by` and `asked`.

**Settings:** `DATABASE_URL`, `DATA_DIR`, `DISPATCH_URL` (used when `dispatch_url` in the setup is empty), `LM_DISPATCH_KEY`. Alone, it answers everyone on this computer. Behind [`access`](../access), set `LM_ACCESS_KEYS`: people then need `dispatch.look` or `dispatch.work` at the agency, and programs `LM_RESPONSE_KEY`. `access/gate/parts.json` does not list this part yet.

## How it was tested

- **Three times 400 made-up days in three cities** (`results/`): 36,000 calls, files that lost arrivals and zones, old files sent again, 285 crashes in the middle of saving, lost answers, exemptions granted, refused and taken back, corrected reports, both clock changes. Every call, share and sum was compared each week with the truth, which is worked out in another way (`prove/`): 843,478 comparisons, none wrong. Afterwards every call was made again from the rows that are only added, and was the same.
- **The first runs did find faults:** a call of 10 minutes read as 70 in the hour that comes twice, and an error instead of the report when the first answer had been lost. Both are fixed and tested. 20,000 calls around that hour are now each read right or asked about.
- **Do the tests notice?** 46 faults put in on purpose: 39 caught at first, all 46 after more tests.
- **With the real `dispatch`:** an emergency booked there stood here as "under way" at the next look.
- **The page** in Chromium: ask the city, write down the answer, correct a call, make and send the report. An accessibility checker (axe) found nothing, light and dark. At 320 pixels nothing sticks out.
- **Size:** 100,000 calls take 0.4 seconds.

## Where the rules come from

The rules are modeled on what these public documents ask for. The names and most sums in the examples are invented.

- [City of Pasadena, Texas, EMS agreement](https://www.pasadenatx.gov/DocumentCenter/View/10905/City-of-Pasadena-EMS-Agreement): seconds, a longest time, 10 days to appeal, overload, a train that stops the clock, a fixed sum below 90%
- [Matagorda County, Texas, request for proposals 2025](https://newtools.cira.state.tx.us/upload/page/5719/RFP%20EMS%20Ambulance%20Services%204.2.2025%209.35%20AM.pdf): zones, the last 100 calls, cancelled and reassigned calls, the seventh business day
- [La Habra, California, request for proposals 2020](https://lhcm.org/DocumentCenter/View/10156/RFP-EMS-Transportation-Services---Jan2020?bidId=): quarters, full minutes, steps of damages

They were read through summaries, not word by word by a lawyer.

## Choices made

1. "Not clear" counts as late. It is the only choice that cannot flatter the agency.
2. The damages are worked out and shown, never booked. Only the city can ask for them, and it may waive them.
3. The program points at an overload or a call over the longest time. It never asks for an exemption by itself, and says nothing about whether one is deserved.
4. Reports carry call numbers and times. There is no address, patient or caller in them, and this part does not keep any.
5. A call that comes in at 23:59 belongs to that day's month, however late the ambulance arrives.
6. Without an arrival, a call is "under way" for six hours and "not clear" after that.
7. A correction by a person stays, whatever a later file says.

## Not done and not verified

- **No real contract was entered.** Before anyone relies on a figure, a person has to compare the setup with the signed contract line by line, and one past month with the city's own report.
- **The city's figures count,** not these. If the contract says that the city measures, this is a second opinion.
- **Our own `dispatch` has no change of priority during a call,** so upgrades and downgrades only come with the city's file.
- **A reassigned ambulance** needs nothing special: the clock runs until the first one that can carry a patient arrives. The report does not name reassignments.
- Percentages of anything else that contracts ask for (scheduled rides on time, chart quality, staffing) are not measured. [`quality`](../quality) has the clinical ones.
- Everything is kept forever.
