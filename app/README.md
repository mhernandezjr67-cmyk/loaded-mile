# The joined program

One ambulance billing program made from the parts in this repository. A trip starts as a booking or a chart and goes, with nobody pressing a button, through coding, checks, claim filing, replies, payment posting, denials, second payers and patient billing, to closed. People get only the questions a rule cannot answer.

**Made-up data only, and there is no live mode.** Every outside address must be on this computer or the program refuses to start. Before real use, a certified coder, a billing compliance person and a health care lawyer must review the rules of every part, and [What is not real yet](#what-is-not-real-yet) must be worked off.

## Start everything

Needs Go 1.26 or later and PostgreSQL 16 or later installed. Run this in the `app` folder:

    go run . up

That starts a private database, a made-up outside world, and the program, and opens these pages:

| Page | Address |
| --- | --- |
| Where every agency stands | http://127.0.0.1:8200 |
| The site where patients see and pay bills | http://127.0.0.1:8201 |
| Charting | http://127.0.0.1:8202 |
| Dispatch | http://127.0.0.1:8203 |
| The biller's work screen | http://127.0.0.1:8204 |

The clock runs fast: 300 trips go by in about ten minutes. Made-up people answer the questions. To answer them yourself, add `-by-hand`. `Ctrl+C` stops everything.

| Command | What it does |
| --- | --- |
| `up [-trips 300] [-day 2s] [-by-hand] [-dir FOLDER]` | Everything above |
| `serve [-addr 127.0.0.1:8200] [-data data]` | Only the program, on the real clock, with the database in `DATABASE_URL`. It uses five ports in a row. The first start writes made-up agencies to `data/setup.json` |
| `migrate [-data data]` | Builds or updates the tables |
| `prove -dir FOLDER [-trips 10000] [-seed 1]` | The proof below. `-chaos`, `-kill-every` and `-drop-every` set how rough it is |
| `audit -dir FOLDER` | Checks the books of an earlier proof again |

`DATABASE_URL` needs an owner login with `CREATEROLE`. With `serve` alone nothing outside is connected, so claims wait in line and nothing is lost. The `ops` folder already knows how to run this part, back it up and restart it.

Settings: `LM_WORKSPACE_WEB` and `LM_CHART_WEB` name the web folders of those two parts when the program runs outside this repository. The charting tablet page also needs `charting/build.sh` once.

## The proof

PROOF

### How it is done

`prove` starts the program as a separate process. Around it runs an outside world that shares no code with the program's books and writes down for itself what it did: ambulance crews with tablets, a dispatch desk, six payers, a clearinghouse, a bank, patients who open mail and pay or do not, and two office workers at each agency. Payers read the claim files byte by byte and decide by rules of their own. Then the program is killed, over and over:

- by itself, at the worst moments: between doing something and writing down that it was done
- from outside with `kill -9`, at random
- by stopping the database dead, with no chance to tidy up

At the end the audit reads the tables with plain SQL and compares them, trip by trip, with the outside world's records.

## How it fits together

```
 dispatch ──bookings──┐                                     ┌── eligibility (stand-in)
 charting ──charts────┤                                     ├── clearinghouse: claims/pretend, over SFTP
 mailroom ──papers────┤                                     ├── bank list (stand-in)
                      ▼                                     ├── letters by mail (stand-in)
        ┌──────────────────────── app ──────────────────────┤
        │ translates, files, posts, keeps the books         │
        └─▲───────▲────────▲────────▲────────▲────────▲─────┘
          │       │        │        │        │        │
        core   claims   rulebook compliance payments patients ── patient's mail and card (test)
       (stages) (coding, (second  (last gate, (posting, (bills,
                 X12)    opinion)  own log)    denials)   pay site)
                                                    learning (a brief each morning)
                                                    workspace (the biller's screen)
```

`core` decides what happens next to a trip. It never talks to the outside. It asks "the house", an address inside this program, to look up coverage, to send a claim and to give the payer's answer. The app answers those from the other parts.

| Step | Who does it | What the app adds |
| --- | --- | --- |
| Booking | `dispatch`, HTTP | A completed ride opens a trip, and one without a chart after 3 days becomes a question. The claim number goes back to dispatch |
| Chart | `charting`, HTTP, NEMSIS codes | The chart becomes a claims trip |
| Papers | `mailroom`, JSON files in a folder | Signatures and physician certifications join the trip they name |
| Coverage | stand-in | Asked once at the start, and again when a payer says no |
| Coding | `claims` engine, then `rulebook` | Two independent opinions. If they disagree, the claim goes to a person |
| Stages | `core` | The app hands it the trip and answers its requests |
| Last gate | `compliance` | Every claim is checked against its chart, crew and the exclusion list before it leaves, and logged there |
| Filing | `claims` X12 and flow | Claims of a day share a file. The file is saved before the first byte leaves |
| Replies | `claims` X12 readers | TA1, 999, 277CA and text reports. A proven correction, such as a new member number, is sent again |
| Payments | `payments` | 835 files are posted line by line and matched with the bank. Interest is booked apart |
| Denials | `payments` drafts, `core` asks, a person sends | An appeal takes one click by a named person |
| Second payer | `core` orders it, `claims` writes it | If the first payer passed the claim on, no second copy is sent |
| Patient | `patients` | The balance must match our books before a bill goes. A later change by a payer sends a new balance: a lower bill, or a refund |
| Closed | app | Only when nothing is owed, sent or asked |

## What keeps it safe

**A crash at any point.** Each step is one database transaction that saves the trip, its history, the money and the messages it causes. Messages go out from a saved list after that. If the program dies between sending and noting it, the message goes again and the receiver knows it by its ID.

**Never bill twice.**

1. The database allows one open claim for each trip and payer.
2. A claim file has a number and is saved whole before it leaves. After an unclear upload, or three days without any reply, the program sends the same file with the same number, which the clearinghouse refuses if it had the first. After five tries a person is asked. The pretend one does this. **Confirm that a real one does.** If not, set `RepeatsRefused` to false and a person is asked instead.
3. A second claim to a payer needs an answer to the first, and compliance has a person confirm it.

**Never post twice.** A payment line is known by payer, trace number and line. Every entry in the books names the one event behind it, and the database refuses a second. Entries cannot be changed, and each set must add up to zero.

**Agencies apart.** The database shows a connection only the rows of the agency it named, the owner's login included. A reply that names two agencies, or none, is shown to neither.

**Every step saved.** `GET /v1/agencies/{agency_id}/trips/{trip_id}` lists a trip's whole history with who did what. The database refuses to change it.

**One worker.** A second copy of the program waits and takes over when the first one dies.

## What people are asked

`core`, `patients` and the app's own books each keep questions. `GET /v1/agencies/{agency_id}/work` shows them as one list, and the work screen shows the ones about a trip.

The work screen has no sign-in, because the `workspace` part has none. So answers given there count only when they need no approver. Money, giving up a claim and compliance questions take a person's own key.

`Authorization: Bearer <key>` is needed for everything under `/v1/agencies`. A key belongs to one person at one agency; `setup.json` holds only its SHA-256. Money is whole cents, dates are `YYYY-MM-DD`, and `agency_id`, `trip_id` and `claim_id` are text.

| Call | Answer |
| --- | --- |
| `GET /healthz` | `{"ok": true, "mode": "test", "clock": "..."}` |
| `GET /v1/agencies/{agency_id}/totals` | Trips by stage and outcome, and the books |
| `GET /v1/agencies/{agency_id}/work?limit=200` | `{"work": [{"work_id", "from", "trip_id", "code", "why", "amount_cents", "actions", "since"}]}` |
| `POST /v1/agencies/{agency_id}/work/{work_id}` | Send `{"action", "words", "fields", "fix"}`. `fix` is laid over the claims trip, such as `{"mileage": {"charted_miles": 12.4}}` |
| `GET /v1/agencies/{agency_id}/trips/{trip_id}` | Stage, books and history of one trip |

Errors are `{"code", "message"}` with 400, 401, 403, 404, 409, or 503 for "try again, nothing was changed".

## Swapping a part

Each stand-in sits behind a Go interface in `parts/`. Write another type with the same methods and set it in `join/app.go`.

| Interface | Now | Needed for real use |
| --- | --- | --- |
| `Eligibility` | A made-up service over HTTP (`POST /eligibility`) | A 270/271 connection |
| `Bank` | A made-up list (`GET /bank/deposits`) | The bank's file or connection |
| `Post` | A made-up mail service (`POST /letters`): appeals, refunds, questions, paper requests | A mail or fax service |
| `Mail` | The mailroom's `clear` folder. In the proof the made-up world writes the files, in the mailroom's own format | The mailroom part writing to that folder |
| `Bookings`, `Charts` | `dispatch` and `charting`, run inside this program | Give their addresses instead |
| `Guard` | `compliance` | `BasicGuard` is there for when it is off |
| `Rules` | `rulebook` | |
| Clearinghouse | `claims/oa` SFTP, to the pretend one of the `claims` part | Office Ally credentials, and its answers to the questions in `claims/README.md` |

## Where the parts disagree

Nothing outside `app` was changed. The app translates all of these.

| What | One side | Other side | What the app does |
| --- | --- | --- | --- |
| `claim_id` | `claims` makes one for each trip and payer, always the same | `core` makes a new random one for every claim; `payments`, `patients` and our books use one for the whole trip | Payers see core's. Numbers are swapped in the 837, every reply and the 835 |
| Length of `claim_id` | `core` allows 64 letters | Text status reports cut at 14 | All are 14 or shorter |
| Payer kinds | `claims`, `core`, `compliance`: `texas_medicaid`, `medicare_supplement` | `payments`, `patients`, `dispatch`, `learning` and `workspace` each have their own words | Tables in `parts/` and `join/` |
| Payer numbers | `claims`: Office Ally's payer ID | 835 files: the payer's own remit ID. `core` has only a name when a patient types one in | The setup lists all of them |
| Miles and units | `claims`: thousandths. `payments`: tenths. `core`, `workspace`: text | `charting`: decimal numbers | Exact conversion, never through rounding twice |
| Places | `claims`, `core`: words. `rulebook`, `payments`: letters | `charting`: NEMSIS codes. `dispatch`: its own words | Tables. "Nursing home" in a chart does not say skilled or custodial, so the agency's own list of places decides |
| Dates and times | Most: `YYYY-MM-DD` and `HH:MM` | `charting`: full times with a zone. X12: `YYYYMMDD` | Turned into the agency's local day |
| Weight | `charting`: kilograms | `claims`, `dispatch`: pounds | Converted |
| Names | `dispatch`: one field | Others: first and last | The chart's name wins |
| Emergency | `core`: `immediate_response` | `charting`: two codes, type of service and response | Both must say so |
| Who signed | `charting`: "Physician" | `claims`: `attending_physician` | Taken as the attending physician, whom the chart names. For any other signer the chart does not say why the physician could not sign, so a person does |
| `qmb_only` | `core`: is in the QMB group | `claims`: has only QMB and no full Medicaid | Kept apart |
| Level of service | `core` has a short coder of its own | `claims` has the full rules | The care section is shaped so both reach the same code. If not, a person decides. ALS 2 and specialty care always do |
| Authorization | `core` asks for every planned trip | Some payers need none | The house answers `NOT-NEEDED` |
| Corrected claims | `core` and `payments` send a replacement, frequency 7 | `claims` writes and checks only first claims | The app adds the mark and the payer's number to the finished file |
| Same question again | `compliance` has a person confirm every corrected claim | `claims` corrects some by itself, such as a new member number | `compliance` wins. The question shows what our records say |
| Payer's answer | `payments`: by line and reason code | `core`: one total and one reason for each claim | Added up. The bank must have the money first |
| "The patient owes all" (PR-27, PR-31) | `payments` lists it as the patient's share | `core` needs a denial to look for other coverage | Told to core as a denial |
| Second payer | `core` always bills it | The first payer may already have passed the claim on | Core is told yes, and nothing more is sent |
| Late change by a payer | `payments` works it out at any time | `core` is finished after the bill | The app sends `patients` the new balance itself |
| Money taken back whole | `payments` may call it a contract reduction when a second payer has paid | `core` is done with the trip | The app sees it in the postings and asks a person: appeal it or accept it |
| `status` of a bill | `patients`: `collections` | `core` does not know the word and would ask forever | Told as `closed` |
| Events | `patients` hands each one out once | Both `core` and the books need them | The app takes them and keeps a copy for core |
| Write-offs and refunds | Asked in `core`, `payments` and `patients` | Each has its own list and its own people | One list, one set of people. `payments` insists on a named approver, whom core's message leaves out, so the name comes from core's log |
| Silent payer | `core` stops looking once it asks a person | The answer may still come | The app gives core the late answer |
| Mail | `mailroom`: files with random names, no order | Others: events in order | The database remembers each file |
| Papers | `mailroom` reads a signer's name but not who they are, and has no kind for a patient's signature form | `claims` needs the signer's role, and a signature that allows billing | A person who has read the page says it, under their own name |
| Chart date of a trip | `charting` and `dispatch` name trips themselves | | A ride booked in dispatch must be charted under dispatch's `trip_id` |
| Tables | `dispatch`: no schema name. `charting`: SQLite | Others: PostgreSQL with a schema | A schema of its own, and a file in the data folder. The `ops` backup covers both |
| Address | `charting`, `dispatch` and `core` all want port 8090 | | The app gives each its own |
| Errors | `dispatch`: nested under `error`. `core`: `error` | Others: `code` | Read either way |

## Faults in the parts

`world/BUGS.md` lists faults found in the other folders. They were not fixed here. What they mean for this program:

- **Worked around:** numbers of claims and takebacks by a second payer (1, 4), a full takeback that nobody hears of (3), lost claim files (17), corrected claims nobody could send (21), and the missing step from chart to claim (30).
- **Caught, and sent to a person:** where `core` picks a lower level or more miles than the `claims` rules allow (7, 8). The two must agree or the claim waits.
- **Still there:** a planned trip denied for a missing authorization that the payer does not ask for is proposed as a write-off (5), and rural miles look overpaid (14). A person sees both.

## What is not real yet

- **No live connection exists,** and none can be switched on by a setting.
- Coverage checks, the bank, outgoing mail and cards are made-up stand-ins.
- The tablets' "full protocol dose" and standing orders are not in the chart, so a level that depends on them goes to a person.
- `compliance` also offers monthly samples, patterns, overpayment deadlines and audit packets. Its log here has what they need, but nobody is asked to run them yet. Its patient bill check is not used; `patients` applies the same laws itself.
- A payer's lump adjustments other than interest are booked and shown, but not split by trip.
- Money a payment file gives for a patient we cannot match stays in the books as unmatched, with a question. Posting it to the right trip by hand is not built.
- The proof does not use the `world` folder's year. It needed crews, desks and patients that work through each part's own address, so it has a smaller world of its own. Playing the `world` year through this program would be a good second check.
- One bad fact cannot be undone: a closed trip reopens when a payer sends more, never because someone edits an old chart.

## Tests

    TEST_DATABASE_URL=postgres://owner:password@localhost/app_test go test ./...

The database name must end in `test`: its tables are dropped first. The test takes about two minutes. It runs a small season through the real program, kills it, and checks every dollar the same way as the proof.

## The folders

| Folder | What is in it |
| --- | --- |
| `join` | The engine: stages, house, filing, money, patients, questions, books (`schema.sql`) |
| `parts` | Every other part behind an interface, and the translations |
| `bridge` | Two tiny modules that let `core` and `patients` run in this process, because their code is internal to them |
| `world` | The made-up outside |
| `prove` | The crash driver and the audit |
