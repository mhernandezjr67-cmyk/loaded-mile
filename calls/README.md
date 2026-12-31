# The phone desk

For the people who answer the phone in a billing office. Two things happen there all day. **Somebody calls:** a patient who does not understand a bill, a daughter who wants to help, a lawyer who wants a record. And **somebody has to call an insurer** about claims it never answered. This part says who may hear what, explains a bill in plain words, keeps every promise to call back, and turns an insurer's words into proof.

**Made-up data only.** It dials nothing, records no voice, sends nothing, and changes nothing in other parts. It answers only on this computer.

## Try it

Needs Go 1.26 or later and PostgreSQL 16 or later.

    cd calls
    export DATABASE_URL=postgres://.../an_empty_database
    go run . demo             # made-up calls
    go run . serve -sample    # a made-up office on http://127.0.0.1:8410

Press `n` for "Somebody is calling", then look for Beatrice Galindo, born 4/9/1951, ZIP code 77089. There are two people with that name.

| Setting | What it is |
|---|---|
| `DATABASE_URL` | Its own database, for the calls |
| `APP_DATABASE_URL`, `APP_SETUP` | The books of the joined program ([`app`](../app)), with a login that may read, and its `setup.json`. Not with `-sample` |
| `LM_TIMEZONE` | Where the office is. Empty: `America/Chicago` |
| `LM_ACCESS_KEYS` | The public keys of the shared sign-in. With them, only people with a signed pass get in |
| `LM_CALLS_KEY` | The key for other programs, at least 24 letters |
| `ACCESS_URL`, `LM_ACCESS_KEY` | Where to write down whose records were shown |
| `PRIVACY_URL`, `LM_PRIVACY_KEY` | [`privacy`](../privacy) is asked what the patient wanted before somebody hears about a ride |
| `APP_URL` | For links to the bill and the trip |

`ops` fills all of these in by itself.

## Somebody calls

1. **Who is on the line?** Eleven sorts of callers, from the patient to the police.
2. **Whom is it about?** Type what the caller says: a name, a birth date, a phone number, or the number on the letter. The list shows only a name, the agency and what matches. It never shows a birth date or an address, so nobody can read one out by mistake.
3. **Is it really them?** The name, the birth date and one more answer have to match. The program compares and says only "matches" or "does not match". Three wrong answers end the questions, also when the caller tries another name. The answers themselves are not kept.
4. **What may be said.** Then the page shows it, ride by ride, in sentences to read aloud, in English or Spanish.

| Caller | Hears | Also needed |
|---|---|---|
| The patient | Everything about their own rides and bills | |
| A child's parent | The same | The patient is under 18 |
| Holds legal papers | The same | Where the paper lies |
| Family or a friend | What is owed and why. Not the places, not the care | The patient's yes: when and how |
| Settles the estate | The same as family | Where the court paper lies |
| An insurer | What stands on the claim, for rides that were billed to it. Nothing of the patient's bill | |
| A hospital or doctor | The same as an insurer | |
| Our ambulance agency | Everything | |
| A lawyer | Nothing, not even whether we know the patient | |
| Police, court, office | Nothing. The privacy officer decides | |
| Somebody else | Nothing | |

A caller who gives the name of a patient who died hears nothing either. The desk is told to hand the call to a manager.

**What the patient asked for.** Before a ride is told, `privacy` is asked whether this caller may hear of it (`POST /may`). A ride that the patient paid for, and that a plan must not learn of, is left out for that plan, and the desk is told not to mention that something is missing. Another address that the patient wants is shown. If `privacy` does not answer within 4 seconds, the desk goes on and the page says that a wish may be missing.

**Why is there a bill?** The sentences come from the ledger, so they always add up to the full price: what each insurer paid, took back or got back, what came off, what the patient paid, what was forgiven, and what is left. When only a part of the open money is the patient's, both parts are named. When the bill is on hold, the reason is given, and that nothing has to be paid just now.

**Ask now.** If a question about the trip is open that the caller can settle, such as a missing insurance card, the page says what to ask while they are on the line.

**The end of a call** takes a reason, how it ended and a note. From then on nobody can change it, only add to it. "We call back" makes a promise with a day, a time and a number. The first page lists promises, the late ones first. A message on a machine does not keep a promise.

## Calling insurers

**Insurers** lists claims that should have had an answer by now: 12 days after sending when nobody said that the claim arrived, otherwise the insurer's usual days and 7 more. One call can serve several agencies.

The page has everything the insurer asks for: our NPI and tax ID, the member number spelled out in letters (Mike, Tango), the day, the charge, the approval number, and the day on which they accepted the claim, for when they say that they never got it. What everybody learns about reaching them stays there: the number, the hours, which keys to press, how many claims they take on one call.

Each answer is written down as it comes. The call ends with a name and a reference number, or a tick that they gave none. Then:

- The claim leaves the list until 3 days after the day they named (14 days when they named none).
- **Paid, denied, not on file, or something is missing:** that is work, and the first page shows it with one sentence of proof to copy into an appeal or a note.
- When the insurer's answer reaches the books, the work goes away by itself.
- `claims` can bill Texas Medicaid after a refusal by phone. `phone_denial` in the answer has exactly the fields it wants.

**Numbers** shows why people call, who, at which hour, how many promises were kept, and the hours spent on hold.

## Rights behind the shared sign-in

| May | Can |
|---|---|
| `bills.work` | Take and make calls, for their agencies only |
| `bills.look` | Read calls, promises, insurers and numbers of their agencies. Never open a patient |
| A program with `LM_CALLS_KEY` | Read what insurers said |

A call belongs to an agency once a patient is chosen. Before that, everybody at the desk sees that it goes on. Each patient that is shown is also written into the log of `access`. If `access` does not answer, the desk goes on, and the call itself still says who looked at whom.

## JSON

IDs are text named `agency_id`, `trip_id` and `claim_id`. Money is whole cents. Days are `YYYY-MM-DD`, moments are RFC 3339. Send `Content-Type: application/json`. Without the shared sign-in, `by` says who is at the desk. With it, `by` is ignored. A mistake comes back as `{"code": "born", "error": "Write the birth date like 7/4/1962."}` with 400, 403, 404, 409, 413 or 415.

### For other programs

`GET /v1/agencies/{agency_id}/answers?after=0` gives what insurers said about this agency's claims, up to 500, the oldest first. Send the last `seq` as `after` next time. Calls that still go on are left out.

```json
{
  "agency_id": "BAY",
  "answers": [{
    "seq": 7, "call_id": "CALL-7Q2MXN4A", "agency_id": "BAY", "claim_id": "LMWRUHGRMQKLX2", "trip_id": "BAY-261030-00174", "payer_key": "T0004", "payer": "Gulf Prairie Health",
    "said": {"agency_id": "BAY", "claim_id": "LMWRUHGRMQKLX2", "trip_id": "BAY-261030-00174", "result": "denied", "on": "2026-12-22", "cents": 0, "check": "", "number": "GPH-77188", "text": "No approval for the ride on file"},
    "sentence": "On December 29, 2026 at 10:02 AM, Dana R. of Gulf Prairie Health (800-555-0104) told K. Pham by phone that claim LMWRUHGRMQKLX2 was denied on December 22, 2026: No approval for the ride on file. Their claim number is GPH-77188. Reference number of the call: 77-20418.",
    "phone_denial": {"on": "2026-12-29", "spoke_with": "Dana R.", "reason": "No approval for the ride on fi"},
    "again_on": "2027-01-28", "work": "Read the refusal, and appeal it or accept it.", "at": "2026-12-29T10:02:00-06:00", "by": "K. Pham", "done": false
  }]
}
```

`result` is `working` (`on`: when they expect to finish), `paid` (`on`, `cents`, `check`), `denied` (`on`, `text`), `missing`, `needs` (`text`) or `other` (`text`). `number` is the insurer's own claim number. `phone_denial` is there only for `denied`; its fields are cut to the 25 and 30 letters that fit on a claim. `payer_key` is the insurer's number at the clearinghouse, or its name when it has none.

`GET /v1/agencies/{agency_id}/waiting` gives `{"due": ["BACK-3F6QK2LM", "7"]}`: promises for today or earlier, and answers with open work. `GET /healthz` gives `{"ok": true, "part": "calls"}`.

### A call with a person

| Address | Send | Answer |
|---|---|---|
| `POST /v1/calls` | `{"by", "we_called", "caller", "back_id"}` | The call |
| `GET /v1/calls/{id}` | | The call, with `later` |
| `POST /v1/calls/{id}/find` | `{"name", "born", "phone", "number"}` | `{"people", "more"}` |
| `POST /v1/calls/{id}/check` | `{"agency_id", "person", "said", "proof"}` | `{"call", "may"}` |
| `GET /v1/calls/{id}/told?lang=es` | | What may be said |
| `POST /v1/calls/{id}/end` | `{"reasons", "note", "outcome", "back"}` | The call |
| `POST /v1/calls/{id}/notes` | `{"by", "text"}` | The call |
| `GET /v1/calls?from=&to=&kind=&before=` | | `{"calls", "more"}`, 100 at a time, the newest first. `before` is the last `call_id` you have |
| `POST /v1/promises/{id}` | `{"by", "why", "move": {"on", "until"}}` | Moves a promise, or ends it when `move` is `null` |

The caller is `{"kind": "family", "name": "Ana Galindo", "firm": "", "relation": "daughter", "phone": "2815550190"}`. `kind` is `patient`, `parent`, `holder`, `family`, `estate`, `insurer`, `provider`, `agency`, `lawyer`, `officer` or `other`.

`said` holds what the caller answered: `{"name": "...", "born": "...", "street": "...", "zip": "...", "phone": "...", "day": "...", "member": "...", "number": "..."}`. `phone` and `member` may be the last four. A call then looks like this:

```json
{
  "call_id": "CALL-JJL36ZRM", "we_called": false, "caller": {"kind": "patient", "name": "Mrs. Galindo", "firm": "", "relation": "", "phone": "2815550142"},
  "started_at": "2026-12-30T13:23:00-06:00", "by": "D. Reyes", "agency_id": "BAY", "person": "6029ae9ec3f394e29a8b", "patient": "Beatrice Galindo",
  "facts": [{"what": "name", "good": true}, {"what": "born", "good": true}, {"what": "zip", "good": false}, {"what": "street", "good": true}], "proof": "", "told": "all",
  "reasons": ["why"], "note": "Explained it.", "outcome": "done", "talk": {"rep": "", "reference": "", "no_reference": false, "hold_minutes": 0}, "ended_at": "2026-12-30T13:29:00-06:00",
  "later": [{"at": "2026-12-31T09:00:00-06:00", "by": "K. Pham", "text": "She paid on the website."}]
}
```

`told` is the most that could be said: `all`, `money`, `claim` or `nothing`. `outcome` is `done`, `back`, `handed`, `they`, `voicemail`, `nobody` or `ended`. `reasons` are `why`, `amount`, `insurance`, `paid`, `plan`, `help`, `not_me`, `address`, `copy`, `records`, `claim`, `died`, `complaint` and `other`. A promise is `{"on": "2027-01-04", "until": "15:30", "phone": "2815550142", "name": "Mrs. Galindo", "about": "The rest"}`.

What may be said:

```json
{
  "may": {"level": "all", "tell": "", "rule": "45 CFR 164.514(h): check who somebody is before saying anything.", "needs": ""},
  "agency": "Bayline EMS (made up)", "agency_id": "BAY", "agency_phone": "555-010-0142", "patient": "Beatrice Galindo", "language": "en", "owes_cents": 11030,
  "rides": [{
    "trip_id": "BAY-261101-00001", "service_date": "2026-11-01", "state": "pay", "head": "You owe $110.30 for this ride. It is due on January 5, 2027.",
    "say": ["The full price was $1,253.40.", "Medicare Part B paid $441.20 on November 21, 2026."], "ask": [],
    "money": {"charged_cents": 125340, "insurers_paid_cents": 44120, "patient_paid_cents": 0, "taken_off_cents": 70190, "written_off_cents": 0, "collections_cents": 0, "other_cents": 0, "open_cents": 11030},
    "owes_cents": 11030, "rest_cents": 0, "due_on": "2027-01-05", "from": "Residence", "to": "Lakeshore General Hospital",
    "lines": [{"what": "Basic life support, emergency", "cents": 115000}], "claims": [], "has_code": true
  }],
  "wishes": ["The patient wants to be reached there (R-7K2M9QXA).", "Write to this address only: PO Box 7, Waco"], "left_out": 0, "unasked": false, "not_theirs": 0, "others": [],
  "contact": {"street": "12 Heron Bay Ln", "city": "Houston", "state": "TX", "zip": "77089", "phones": ["2815550142"]},
  "before": [{"call_id": "CALL-HRZQKWIQ", "started_at": "2026-12-19T09:05:00-06:00", "by": "D. Reyes", "we_called": false, "caller": {"kind": "patient", "name": "Beatrice Galindo"}, "reasons": ["why"], "note": "Explained it.", "outcome": "done", "proof": ""}]
}
```

`needs` says what is missing: `check`, `minor`, `paper` or `yes`, with the question in `asks`. `state` is `pay`, `plan`, `hold`, `wait`, `paid`, `nothing`, `agency` or, for insurers and hospitals, `claim`. `claims` there are `{"payer", "number", "sent_on", "accepted_on", "result", "answered_on"}`. `rest_cents` is open, but not the patient's to pay now. `left_out` counts rides that this caller must not hear of, `unasked` means that `privacy` did not answer, and `not_theirs` counts rides that were never billed to the insurer on the line, with the insurers they went to in `others`.

### A call to an insurer

| Address | Send | Answer |
|---|---|---|
| `GET /v1/insurers` | | `{"insurers"}`: `payer_key`, `name`, `claims`, `cents`, `oldest_sent_on`, `file_by`, `asked`, `on_the_phone`, `hold_minutes`, `calls`, `reach`, `version`, `changed_by`, `changed_at` |
| `GET /v1/insurers/{key}` | | The same insurer with `us`, `claims`, `asked` and its last `calls` |
| `POST /v1/insurers/{key}` | `{"by", "version", "reach": {"phone", "hours", "tips", "most_claims"}}` | `{"ok": true}` |
| `POST /v1/insurers/{key}/calls` | `{"by"}` | The call |
| `POST /v1/calls/{id}/answers` | One `said`, as above. `trip_id` may be empty | `{"ok": true}` |
| `POST /v1/calls/{id}/finish` | `{"reached", "talk": {"rep", "reference", "no_reference", "hold_minutes"}, "note"}` | The call |
| `POST /v1/answers/{seq}/done` | `{"by", "note"}` | `{"ok": true}` |

`us` is `{"agency_id", "name", "npi", "tax_id", "address", "phone"}` for each agency with a claim there. A claim:

```json
{
  "agency_id": "BAY", "claim_id": "LMWRUHGRMQKLX2", "trip_id": "BAY-261030-00174", "patient": "Briar Madeupr", "born": "1956-05-22", "member_id": "0H81A92EH73", "service_date": "2026-10-30",
  "from": "Residence", "to": "Lakeshore General Hospital", "cents": 177760, "sent_on": "2026-10-30", "accepted_on": "2026-10-31", "proof": "The reply says it was accepted for processing (A2:20:PR).",
  "replaces": "", "approval": "", "codes": ["A0427", "A0425"], "diagnoses": ["R079"], "file_by": "2027-10-30", "why": "They have this claim and have not answered it.", "soon": false, "last": null
}
```

`replaces` is the insurer's number of the claim that this one replaces. `soon` means that the last day to file is within 45 days; those stand first, then the most money. `last` is their newest answer, with `call_id`, `said`, `again_on`, `at` and `by`.

### The rest

- `GET /v1/me`: `you`, `work` (may take calls), `today`, `agencies`, `insurers` (their names), and the choices `kinds`, `facts`, `reasons`, `outcomes`, `results`.
- `GET /v1/today`: `promises` (`back_id`, `call_id`, `patient`, `kind`, `back`, `tries`, `late`, `promised_by`), `answers`, `open` (calls that go on), `claims` and `cents` (to phone insurers about).
- `GET /v1/numbers?days=30`: `days`, `calls_in`, `calls_out`, `minutes`, `reasons`, `kinds`, `hours`, `promises_kept`, `promises_late`, `promises_open`, `not_matched`, `claims_answered`, `hold_minutes`. The three lists hold `id` and `count`.

## Where things are

- `books/`: reads `app` and patient billing. `quiet.go` finds the claims without an answer.
- `desk/`: the rules. `who.go` who hears what, `check.go` the answers, `why.go` the sentences, `call.go` and `insurer.go` how calls end. It reads and writes nothing.
- `store/`: the calls in PostgreSQL, and the list that callers are found by. It is brought up to date once a minute, and made again once a day or when the books have more trips than it does, such as after an import. With 100,000 trips making it takes 24 seconds in the background, a change is there after 27 ms, and somebody is found in less than 50 ms.
- `web/`: JSON and the screen. `fake/`: the made-up office. `door/`, `pass/`: the shared sign-in.

## Tests

    TEST_DATABASE_URL=postgres://.../something_test CI=1 go test -race ./...
    DATABASE_URL=postgres://.../something_test AXE=path/to/axe.min.js node test/screen.js

- **Real books.** `books` is tested on the tables that `app` and `patients` make today, read from their folders. On 2026-12-31 the whole part was also run over a made-up season of `app`: 430 rides of 308 people. Every person was found, and on every ride the sentences and the ledger came to the same cent. That run found two mistakes, now fixed: money that was paid twice and given back was not explained, and money still with the insurer looked like the patient's.
- **The rules.** Every sort of caller with and without what it needs, 40 ways to give an answer, every state of a bill in both languages.
- **Breaks.** 52 small faults were put in one by one. 39 were noticed at once, 11 after tests were added for them, and one showed a line that did nothing, which is gone. One has no test: a guard for two people who save in the same instant.
- **The screen.** 139 checks in Chromium: the whole call by keyboard, every sort of end, two people at once, phone size, dark, large letters. axe finds nothing. No screen reader has read it yet.

## Not verified

- **The privacy rules** in `desk/who.go` (45 CFR 164.502, 164.504, 164.506, 164.508, 164.510, 164.512, 164.514) are from general knowledge. Nobody here has read their text for this. A privacy lawyer should go through the table above.
- **"The name, the birth date and one more"** is our choice. As far as we know, the rule asks for a reasonable check and names no number.
- **Under 18** is when a parent may hear everything. State law has exceptions, such as care that a minor may agree to alone. The program does not know them.
- **Texas law** on what may be said about a debt, and to whom, was not looked at.
- **The Spanish sentences** were not read by a translator.
- **How many claims an insurer takes on one call, its hours and its number** are never guessed. They are empty until somebody types them.

## Choices

1. Nobody can look up a patient for a lawyer, the police or a stranger, so that nobody is tempted to say yes or no.
2. Family hears no places, because the name of a hospital or a clinic can tell what is wrong with somebody.
3. A message on a machine says a name, the agency and a number, and nothing of a bill.
4. No card numbers by phone. The caller pays on the website with the code on the letter.
5. The desk changes nothing in the bill itself. A link opens it in patient billing, where changes have their own rules.
6. An office closes at 5 PM. A promise without a time is late after that.
7. An insurer is known by a word of its name. "Medicare" finds Medicare Part B. When no word fits, the page names the insurers that were billed, and the person at the desk decides whether it is the same company.
8. When `privacy` is away, the desk goes on with a warning, because somebody is on the line. A wish is asked for only after the caller is known, so before we call a patient ourselves, look in Privacy whether they want to be called at all.
