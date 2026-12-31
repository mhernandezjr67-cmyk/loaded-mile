# Workspace

The screen an ambulance biller works in all day. One inbox for every agency, showing only what needs a person. The software's own work is on a second screen, each step with its reason and its proof.

All data here is made up. The server connects to nothing and answers only on this computer.

## Start it

```
cd workspace
go build -o workspace .
./workspace serve
```

Open http://127.0.0.1:8790. The first start takes about 3 seconds to read 100,000 trips.

| Command | What it does |
|---|---|
| `workspace serve -addr 127.0.0.1:8790 -state state -trips 100000` | Shows the made-up book. `-state` is the folder for what people did. |
| `workspace serve -book book.jsonl` | Shows a book file instead. It is read again within 5 seconds of changing. |
| `workspace export -trips 1000 book.jsonl` | Writes the made-up book as a file, as a pattern for real parts. |
| `workspace health -addr 127.0.0.1:8790` | Prints `ok`, or fails. `GET /healthz` is the same check. |

Delete the `state` folder to forget every answer and start over.

## The screens

| Screen | What it is for |
|---|---|
| Inbox | Every open item, due soonest first, then the most money. The item, its reason, its proof and its answers are beside the list. |
| Trip | Chart, claim, payments, papers and history side by side: three columns, or five at 1,700 pixels and wider. What needs you is on top. |
| Trips | Finds any trip by name, trip, claim or member number, birth date or date of service, typed either way. |
| Done for you | Every step the software took in the last 14 days. Older steps are in each trip's history. "This looks wrong" sends one to Second look. |
| Ask a question | Answers from saved records only. Every line links to its record. |

The queues follow the order a trip meets them: Papers, Coverage, Patient details, Coding, Sent back, Denials, Money, Patient bills, Gone quiet, Second look. A queue with nothing in it is not shown.

### Keys

| Key | What it does | Key | What it does |
|---|---|---|---|
| `j` `k`, arrows | Next, previous | `1` to `9` | Give that answer |
| `Enter` | Take the first answer | `u`, `Ctrl Z` | Undo |
| `o` | Open the trip | `b` | Back from a trip |
| `p` | Park it, or bring it back | `g` | Give it to someone |
| `n` | Add a note | `q` | Ask a question |
| `/` | Find a trip | `f` | Filter this list |
| `[` `]` | Previous, next queue | `x`, `Space` | Choose this one |
| `s` | Choose all of this kind | `a`, `Ctrl A` | Choose the whole list |
| `Shift` + arrows | Choose as you move | `Esc` | Let go, or close |
| `c` `l` `m` `r` `h` | On a trip: chart, claim, money, papers, history | `w` | On Done for you: this looks wrong |
| `i` `t` `d` | Inbox, trips, Done for you | `e`, `?` | Into the details, the list of keys |

Single keys can be turned off under `?`. Everything also works with Tab, arrows, Space, Enter and the buttons.

## How it behaves

- **Answers.** An answer with `wait_days` 0 settles the item. Any other answer moves it to Waiting, and it comes back on that day.
- **Due dates.** Parking or waiting never runs past a due date. The item comes back at least 3 days before it, unless the answer itself meets the deadline, such as sending the appeal.
- **Undo.** `u` takes back your own newest change, a whole bulk change at once. It never takes back what someone else did after you. History keeps both the change and its undoing.
- **Two people.** Each item has a version. If someone changed it while it was on your screen, your answer is refused and you are told who did what.
- **Quick fingers.** An answer needs its item to have been on the screen for a quarter of a second, so a double press cannot answer an item nobody has seen.
- **Bulk.** Items of one kind can share an answer. Bulk answers always ask first. Giving away or parking asks first above 25 items. An answer that needs something typed is never given in bulk.
- **Saving.** Every change is one line in `state/<book>.jsonl`, written to disk before the screen says it happened. Lines are only added.

### The ask box

It is a fixed reader, not a language model. It knows 20 questions about a trip and a set of counts about the book. It shows how it read the question. If a count uses a word it does not know, it refuses the question instead of ignoring the word. If the records do not answer, it says so and shows the closest ones.

## Plugging in the real parts

The screen reads trips through one Go interface, `records.Source`, in `records/records.go`:

```go
type Source interface {
	About() About
	Each(f func(Summary) error) error
	Trip(agencyID, tripID string) (*Trip, error)
}
```

There are two ways in:

1. **Write a book file.** Line 1 is About. Every line after it is one Trip. Write a new file and rename it into place. A file with a mistake is refused, and the last good one stays.
2. **Write a Go type** with those three methods, and give it to `desk.Open` in `main.go`.

`Trip.Check()` says what is wrong with a trip. Run it in the other part's tests. It fails when a step by the software has no reason, when a proof points at nothing, or when quoted words are not in the record.

To act on what people decided, a part calls `POST /api/decisions/collect`, then reads `GET /api/decisions`. Answers leave 5 minutes after they are given. Until then undo takes them back as if nothing happened. After that, undo is refused.

## The API

Shared rules: `agency_id`, `trip_id` and `claim_id` are text. Money is whole cents. Dates are `YYYY-MM-DD`. Times are `YYYY-MM-DDTHH:MM:SS-06:00`.

- Send `X-User-Id` with a `user_id` from the session on the inbox, changes, undo and ask.
- Send changes as `Content-Type: application/json`. Unknown fields are refused.
- Lists take `offset` and `limit`. `limit` is 0 to 500, and 0 gives only the counts.
- Errors are `{"error": "words for the person"}`: 400 the request is wrong, 401 no user, 403 another web site, 404 not there, 409 someone or something got there first, 415 not JSON, 421 a name this server does not answer to.

### GET /api/session

```json
{
  "you": "",
  "as_of": "2026-12-30",
  "made_up": true,
  "hold_seconds": 300,
  "agencies": [{"agency_id": "BAY", "name": "Bayline EMS"}],
  "users": [{"user_id": "msalinas", "name": "M. Salinas"}],
  "queues": [{"queue": "papers", "name": "Papers", "text": "A certification, authorization or signature is missing or will not hold up."}],
  "statuses": {"needs_person": "Needs a person"},
  "activity_kinds": [{"kind": "coded", "name": "Coded trips"}]
}
```

### GET /api/inbox

| Query | Meaning |
|---|---|
| `queue`, `kind`, `agency_id`, `payer` | Only these. `payer` is the whole name. |
| `owner` | A `user_id`, `none`, or `me` for mine and nobody's. Empty is everyone. |
| `state` | `open`, `parked`, `waiting`, `done` or `all`. Empty is `open`. |
| `q` | Words that start any word of the patient, numbers, dates or payer |
| `due` | Only items due on or before this day |
| `sort` | `money`, `oldest` or `due`. Empty is due within 14 days first, then the most money. |
| `at` | An `item_id`. The answer's `at` says where it is in the whole list, or -1. |

`by_queue` ignores the queue filter, `by_agency` the agency filter and `by_state` the state filter, so each count says what choosing it would show. `seq` grows with every change by anyone.

```json
{
  "as_of": "2026-12-30",
  "seq": 12,
  "total": {"items": 369, "amount_cents": 18546739},
  "all_queues": {"items": 369, "amount_cents": 18546739},
  "all_agencies": {"items": 369, "amount_cents": 18546739},
  "by_queue": {"papers": {"items": 46, "amount_cents": 1704372}},
  "by_agency": {"BAY": {"items": 50, "amount_cents": 2339865}},
  "by_state": {"open": {"items": 369, "amount_cents": 18546739}},
  "at": -1,
  "offset": 0,
  "rows": [{
    "item_id": "GUL-798845-auth-pan",
    "agency_id": "GUL",
    "trip_id": "798845",
    "claim_id": "LM1CY0YEC",
    "patient_name": "Montemayor, Nettie",
    "date_of_service": "2026-12-27",
    "payer": "Texas Medicaid",
    "queue": "papers",
    "kind": "auth-pan",
    "title": "No Medicaid authorization number",
    "amount_cents": 35484,
    "since": "2026-12-28",
    "due": "2026-12-30",
    "notes": 0,
    "state": {
      "state": "open",
      "until": "",
      "owner_id": "",
      "version": 1,
      "answer_id": "",
      "says": "",
      "next": "",
      "typed": "",
      "by": "",
      "at": "",
      "change_id": ""
    }
  }]
}
```

### GET /api/items/{item_id}

A row, plus the item as its part wrote it, each proof with the words of its record, and the notes on the trip.

```json
{
  "item_id": "GUL-798845-auth-pan",
  "item": {
    "item_id": "GUL-798845-auth-pan",
    "queue": "papers",
    "kind": "auth-pan",
    "title": "No Medicaid authorization number",
    "why": "Texas Medicaid has no authorization number for this ride.",
    "amount_cents": 35484,
    "since": "2026-12-28",
    "due": "2026-12-30",
    "due_why": "The hospital's request is due by the next business day.",
    "rule": {"text": "The physician or the facility has to ask for it.", "title": "1 Tex. Admin. Code 354.1115", "url": "https://www.law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-354-1115"},
    "proof": [{"record_id": "paper-auth", "label": "Prior authorization", "quote": "no authorization number"}],
    "answers": [{
      "answer_id": "have-number",
      "label": "I have the number",
      "together": "",
      "says": "Entered the Medicaid authorization number",
      "next": "The claim goes with the next batch.",
      "wait_days": 0,
      "meets_due": false,
      "input": {"label": "Authorization number", "type": "text", "hint": "From the hospital or Texas Medicaid"}
    }],
    "owner_id": ""
  },
  "proof": [{
    "record_id": "paper-auth",
    "label": "Prior authorization",
    "quote": "no authorization number",
    "area": "papers",
    "title": "Prior authorization",
    "on": "",
    "text": "Texas Medicaid has no authorization number for this ride."
  }],
  "trip_notes": [{"change_id": "change-4", "at": "2026-12-30T09:12:00-06:00", "user_id": "msalinas", "text": "Called the planner."}]
}
```

The first answer is the one the software suggests. `together` is the label when many are answered at once, if it differs. `input.type` is `text` or `date`.

### GET /api/trips

Query: `q`, `agency_id`, `status`, `offset`, `limit`. An exact trip or claim number comes first, then the newest.

```json
{
  "total": 1,
  "offset": 0,
  "rows": [{
    "agency_id": "GUL",
    "trip_id": "798845",
    "claim_id": "LM1CY0YEC",
    "patient_name": "Montemayor, Nettie",
    "birth_date": "1972-12-06",
    "member_id": "024000145",
    "date_of_service": "2026-12-27",
    "payer": "Texas Medicaid",
    "service": "A0428",
    "charge_cents": 123360,
    "balance_cents": 123360,
    "status": {"status": "needs_person", "text": "No Medicaid authorization number"}
  }]
}
```

`status` is `needs_person`, `with_payer`, `with_patient`, `with_agency`, `sending` or `closed` from the records, or `parked`, `waiting` or `answered` from what people did here.

### GET /api/trips/{agency_id}/{trip_id}

A Trip, exactly as in a book file, plus the last five fields, which the screen adds.

```json
{
  "agency_id": "GUL",
  "trip_id": "798845",
  "claim_id": "LM1CY0YEC",
  "patient_name": "Montemayor, Nettie",
  "birth_date": "1972-12-06",
  "member_id": "024000145",
  "date_of_service": "2026-12-27",
  "payer": "Texas Medicaid",
  "service": "A0428",
  "status": "needs_person",
  "status_text": "No Medicaid authorization number",
  "charge_cents": 123360,
  "balance_cents": 123360,
  "recent": [{"record_id": "event-1", "at": "2026-12-28T05:08:00-06:00", "kind": "stopped", "did": "Stopped and asked a person"}],
  "items": [],
  "patient": {"sex": "F", "address": "5360 Fenner St, Alvin, TX 77511", "phone": "(555) 555-0143"},
  "chart": {
    "unit": "Ambulance 15",
    "crew": ["T. Lindqvist, EMT", "P. Nakagawa, EMT"],
    "from": "Harbor Point Heart Hospital",
    "to": "Willow Bend Nursing & Rehab",
    "sections": [{"record_id": "chart-dispatch", "title": "Dispatch", "text": "Scheduled discharge from the hospital."}]
  },
  "claim": {
    "record_id": "claim",
    "sent_on": "",
    "payer_claim_number": "",
    "diagnoses": [{"code": "Z74.01", "text": "Bed confinement status"}],
    "lines": [{"record_id": "line-1", "hcpcs": "A0428", "text": "BLS, non-emergency", "modifiers": ["HN"], "units": "1", "charge_cents": 87500}],
    "checks": [{"record_id": "check-hold", "name": "No Medicaid authorization number", "result": "stop", "text": "Texas Medicaid has no authorization number for this ride."}],
    "replies": [{"record_id": "reply-1", "on": "2026-12-28", "from": "the clearinghouse", "text": "The clearinghouse accepted the claim."}]
  },
  "payments": [{"record_id": "pay-1", "on": "2026-12-28", "kind": "payment", "from": "Texas Medicaid", "amount_cents": 35484, "code": "", "text": "Texas Medicaid paid $354.84."}],
  "papers": [{"record_id": "paper-auth", "kind": "auth", "title": "Prior authorization", "on": "", "state": "missing", "text": "Texas Medicaid has no authorization number for this ride."}],
  "history": [{"record_id": "event-1", "at": "2026-12-28T05:08:00-06:00", "user_id": "autopilot", "kind": "stopped", "did": "Stopped and asked a person", "reason": "Texas Medicaid has no authorization number for this ride.", "proof": [{"record_id": "paper-auth", "label": "Prior authorization", "quote": "no authorization number"}]}],
  "agency_name": "Gullwing Ambulance",
  "open_items": [],
  "notes": [],
  "done_here": [],
  "status_now": {"status": "needs_person", "text": "No Medicaid authorization number"}
}
```

- Every `record_id` is unique on its trip. A proof points at one.
- `checks.result` is `pass`, `stop` or `note`. `papers.state` is `on_file`, `problem` or `missing`.
- `payments.kind` is `payment`, `denial`, `adjustment`, `takeback`, `patient_payment` or `statement`.
- `recent` holds the software's steps from the last 14 days, oldest first.
- `items` holds the open items, in the shape shown under `/api/items`. `open_items` holds the same ones with their state, in the shape of that whole answer.
- `done_here` entries are like `history`, plus `"undone": true` when they were undone.

### GET /api/activity

Query: `kind`, `agency_id`, `q`, `offset`, `limit`. Newest first.

```json
{
  "total": 39149,
  "today": 3346,
  "by_kind": {"posted": 2210},
  "offset": 0,
  "rows": [{
    "agency_id": "TID",
    "trip_id": "731204",
    "patient_name": "Winslow, Isidro",
    "payer": "Gulfstar Advantage",
    "flagged": false,
    "record_id": "event-9",
    "at": "2026-12-30T06:12:00-06:00",
    "user_id": "autopilot",
    "kind": "posted",
    "did": "Posted $94.52 from the patient",
    "reason": "It clears the whole balance.",
    "proof": [{"record_id": "pay-4", "label": "Patient payment", "quote": "paid $94.52"}],
    "proof_text": [{"record_id": "pay-4", "label": "Patient payment", "quote": "paid $94.52", "area": "payments", "title": "Patient payment, the patient", "on": "2026-12-30", "text": "The patient paid $94.52 online."}]
  }]
}
```

### POST /api/changes

One change to one item, to many, or to everything a filter shows.

| `kind` | Also needs |
|---|---|
| `answer` | `answer_id`, and `typed` when the answer has an `input` |
| `assign` | `owner_id`. Empty takes the owner off. |
| `park` | `until` |
| `unpark` | Nothing |
| `note` | `agency_id`, `trip_id`, `text` |
| `flag` | `agency_id`, `trip_id`, `record_id` of a step by the software, and `text` if there is more to say |

```json
{
  "request_id": "5f0c1a",
  "kind": "answer",
  "answer_id": "have-number",
  "typed": "SAMPLE123456",
  "items": [{"item_id": "GUL-798845-auth-pan", "version": 1}]
}
```

`version` 0 does not check. Sending the same `request_id` twice changes things once. Instead of `items`, `match` takes the inbox filters:

```json
{
  "request_id": "5f0c1b",
  "kind": "assign",
  "owner_id": "kpham",
  "match": {"queue": "denials", "owner": "me", "state": "open", "except": ["BAY-701234-short"], "expect": 55}
}
```

If the filter no longer shows `expect` items, nothing changes and the answer is 409. The result:

```json
{
  "change_id": "change-13",
  "says": "Entered the Medicaid authorization number: SAMPLE123456",
  "next": "The claim goes with the next batch.",
  "changed": [],
  "skipped": [{"item_id": "BAY-701234-short", "why": "D. Reyes already answered this: Accepted the payment as it is."}],
  "seq": 13
}
```

`changed` holds inbox rows as they are now.

### POST /api/undo

```json
{"request_id": "5f0c1c", "change_id": "change-13"}
```

Without `change_id` it takes back the user's newest change. The result has the same shape as a change.

### POST /api/ask

```json
{"question": "Why was this denied?", "agency_id": "TWO", "trip_id": "773564"}
```

`agency_id` and `trip_id` are the trip on the screen, or empty.

```json
{
  "answered": true,
  "understood": "Why was it denied or refused?",
  "trip": null,
  "lines": [{
    "text": "Meridian Health Plan denied it on Dec 26, 2026, code CO-197. The payer's words: No authorization on file.",
    "links": [{"to": "record", "label": "Denial, Meridian Health Plan", "agency_id": "TWO", "trip_id": "773564", "record_id": "pay-1", "quote": "No authorization on file."}]
  }],
  "which": null,
  "closest": []
}
```

- `trip` is the trip it answered about, in the shape of a row from `/api/trips`.
- `which` has the shape of `/api/trips` when several trips fit a name. Ask again with one of them.
- `closest` holds records that share words with the question when there is no answer: `agency_id`, `trip_id`, `record_id`, `area`, `title`, `on`, `text`.
- `links.to` is `record`, `inbox` (with `filter`), `trips` (with `status`) or `activity` (with `kind`).

### POST /api/decisions/collect and GET /api/decisions

Collect takes `{}` and hands out every answer older than `hold_seconds`:

```json
{"through": 41}
```

Then read them, as often as needed, with `after` set to the last `seq` you finished:

```json
{
  "decisions": [{
    "seq": 41,
    "change_id": "change-13",
    "at": "2026-12-30T09:15:00-06:00",
    "user_id": "msalinas",
    "agency_id": "GUL",
    "trip_id": "798845",
    "claim_id": "LM1CY0YEC",
    "item_id": "GUL-798845-auth-pan",
    "kind": "auth-pan",
    "answer_id": "have-number",
    "typed": "SAMPLE123456",
    "until": ""
  }]
}
```

`seq` has gaps where a person undid an answer in time.

## Tests

```
go test ./...
go build -o workspace . && node test/open.js
```

`go test` checks all 100,000 made-up trips and takes about half a minute. `-short` checks 10,000. With `-race` the full check takes about 8 minutes.

`node test/open.js` needs Playwright with Chromium. It starts the server with 100,000 trips and uses every screen and every key in a real browser. It also checks names, headings, contrast and sizes, two people at once, a restart, dark colors, a wide screen, 200% zoom and a phone, and it measures speed. `SHOTS=1` saves pictures in `test/shots`.

## Before real patients

- **By itself it has no sign-in.** `X-User-Id` says who is asking and nothing proves it, so the server listens on this computer only. Put it behind the `access` folder: set `LM_ACCESS_KEYS` to the path of that folder's `data/keys/public.txt`. Every request then needs a signed pass, the person comes from the pass, and only their agencies are shown. `you` in the session is then their `user_id`.
- **Answers do nothing yet beyond this screen.** The other parts have to collect them.
- **Rules shown on items are short summaries** with a link to the source. The claims part decides with the full text.
- **A person who uses a screen reader every day has not tried it yet.** The roles, names and announcements are tested, which is not the same thing.
