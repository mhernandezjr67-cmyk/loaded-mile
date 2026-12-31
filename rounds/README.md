# Rounds

Runs the errands between the parts that no part runs by itself, and keeps one list of what people should know.

`enroll`, `coding`, `series`, `owed` and `facilities` each answer a question that costs or saves money, and each says in its README that nobody asks it yet. Rounds reads the joined program's books (`app`), asks them by the clock, and puts what they say on one page, the most urgent first. **It changes nothing in the books, sends nothing to anyone and decides nothing.** Made-up data only.

## Run it

Needs Go 1.26 or newer, the joined program's PostgreSQL database, and the parts you want asked.

    export APP_DATABASE_URL=postgres://…
    go run . once  -config rounds.example.json          # every errand once, prints the list as JSON
    go run . once  -config rounds.example.json owed     # only this one
    go run . serve -config rounds.example.json          # by the clock; the list is at http://127.0.0.1:8995

| Setting | Meaning |
| --- | --- |
| `APP_DATABASE_URL` | The joined program's database. It is only read, in read-only transactions |
| `-config` | Which parts there are, `rounds.json` in the data folder unless given. A part that is not named is left alone |
| `APP_SETUP`, `ENROLL_URL`, `CODING_URL`, `OWED_URL`, `SERIES_URL`, `DISPATCH_URL` | Used in test mode (`LM_TEST`) when there is no config file. `ops` sets the addresses by itself |
| `-data` or `DATA_DIR` | Where `book.json` is kept: what was found, and what people wrote about it |
| `ROUNDS_FACILITIES_KEY_<agency_id>` | The key from `facilities add-key`, one for each agency |
| `LM_ACCESS_KEYS`, `LM_ROUNDS_KEY` | The shared sign-in's keys, and a key for programs. People then need `bills.look` to see an agency's findings and `bills.work` to settle them |
| `LM_TRIAL` | When set, `serve` shows the list and runs nothing |

## The errands

| Errand | Asks | What ends up on the list |
| --- | --- | --- |
| `enroll` | May this agency bill this payer for this trip? Every payer of every trip that is open or was paid | The reason why not, the last day to file, and money that was paid and may have to go back |
| `coding` | Are the codes on trips that are still open good on the day of the trip? | A diagnosis that no payer accepts, with the exact ones to choose from |
| `series` | Hands over dispatch's planned rides, from 90 days back to 90 days ahead, and asks about each repeating Medicare ride | Rides to hold until Medicare approves them, an approval whose number is not on the trip, and work due within 14 days |
| `owed` | Did the private plan pay what Texas law says, and in time? | How much is missing, with a drafted letter for each trip, and what the plan's settings still need |
| `facilities` | Hands over trips where something points to a hospital or nursing home: a Medicare Part A stay, an inpatient stay, a refusal for a missing authorization or for being part of the stay | Trips a facility owes, so that nobody bills the insurance or the patient |
| `commands` | Runs a program of another part, such as `clients pull` or `reports check` | Only when it ends with an error and `when_it_says_no` is set |

When something it needs is not set, `serve` still opens the page and says what is missing.

An errand that fails tries again after 30 seconds, then after a longer time each round, and the page says since when it has not worked. What it found before stays.

## Findings: `GET /v1/findings?agency_id=BAY`

```json
{"findings": [{
  "finding_id": "fnd-0123456789abcdef", "errand": "owed", "agency_id": "BAY", "code": "UNI/owed",
  "say": "Harbor Union Plan paid less, or later, than Texas law says (Texas Insurance Code 1301.166). A letter is drafted for each trip.",
  "do": "Read the drafts, and approve or drop each one. Do not bill the patient for this money.",
  "trip_ids": ["BAY-260302-00003"], "amount_cents": 42355, "due_date": "2026-12-01",
  "drafts": [{"trip_id": "BAY-260302-00003", "text": "DRAFT - not to be sent without a person's approval …"}],
  "first_seen": "2026-06-30T20:00:00Z", "last_seen": "2026-06-30T20:00:00Z"
}],
 "errands": [{"errand": "owed", "at": "2026-06-30T20:00:00Z", "last_good": "2026-06-30T20:00:00Z", "told": "169 claims to private plans judged"}]}
```

- One finding holds every trip of one agency with the same trouble. IDs are text, money is whole cents, dates are `YYYY-MM-DD`, times are UTC.
- `all=true` also gives those that were dealt with, under `done`.
- `failures_in_a_row` and `why` are on an errand that does not work now.

`POST /v1/findings/{finding_id}/done` with `{"by": "Dana Whitlow", "note": "Called the plan"}` takes it off the list. **It comes back when a new trip joins it.** When the trouble itself is over, the finding goes by itself.

Errors are `{"code", "message"}` with 400, 401, 403, 404, 422 or 503. `GET /healthz` answers `{"ok": true, "test": true}`.

## Choices made

- **It asks again from the beginning every time** and does not remember what it asked. That is slower, and nothing can be missed or counted twice after a crash.
- **It only goes to addresses on this computer,** because it hands over patients' names.
- **A payer with a contract:** the price comes from the setup when that is a share of the charge or a price for each code. A share of Medicare's price is left to `payments`.
- **A trip goes to `facilities` only when something points to a facility.** That part would otherwise ask a person about every nursing home resident.
- **The purpose of a ride is not in the books,** so `facilities` asks a person when it matters.
- **`facility.owes` is taken off that part's list only after it is written down here.** Its other news, such as invoices to mail, is left there.

## Tests

`go test ./...` asks the real parts, not stand-ins: `owed`, `enroll` and `series` inside the test, `coding` and `facilities` as programs of their own, the last one with its database. It needs PostgreSQL 16 or newer for that one and skips it otherwise, except when `CI` is set.

## Not done

- `collections` and `accidents` are being built and join when they are ready.
- The findings are not on `app`'s own work list yet. `workspace` could read `/v1/findings`.
- `access/gate/parts.json` and `ops/parts.json` do not list this part yet. The entry `ops` needs is in `together/FOUND.md` 16.
- What a person approves here still has to be sent by hand. `gateway` has no kind of letter for a demand under Texas law.
- Nobody has reviewed the wording. Billing experts and a lawyer must do so before real use.
