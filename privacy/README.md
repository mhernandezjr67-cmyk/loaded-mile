# Privacy

Keeps what the privacy rules ask of an ambulance agency and its billing company: patients' requests and their deadlines, who got which record, how long papers are kept, and what to do after a breach.

**Made-up data only. There is no live mode.** It sends nothing, and it deletes nothing. This is software, not legal advice. A health care lawyer has to read the rules in it before real use, starting with [Not verified](#not-verified).

## What it does

- **Requests.** A copy of the record, a copy sent to someone else, a correction, a list of who got the record, a limit on who is told, another way to be reached. It counts every deadline from the day the request came, and shows the earliest one first. It allows only the reasons for a refusal that the rule allows. It writes the letters.
- **It knows the rule that changes in 2027.** A request that comes on or after July 19, 2027 has to be answered in 15 days, not 30. The program looks at the day the request came and uses the right rule by itself. In Texas it also counts the state's 15 business days.
- **Records that went out.** `packets` reports what it sends. People add what left another way. When a patient asks, the list is ready: six years back, without what the rule leaves out.
- **May this go out?** Other parts can ask before they send a record. A patient who paid in full can forbid telling the health plan, and then the answer is no.
- **Papers.** Each trip has a day until which its papers are kept, and the reason. A lawsuit, an open request or an open breach holds them. Two people have to agree before papers are destroyed, and the certificate number is kept.
- **Breaches.** Who has to be told, and by when: the agency, the people, the Secretary of Health, the media, the Texas attorney general, the credit bureaus. It counts each agency by itself. A decision that it is no breach needs all four things looked at in writing.

## Try it

Needs Go 1.26 or newer and PostgreSQL 16 or newer.

    export DATABASE_URL=postgres://user@127.0.0.1:5432/some_database
    go build -o privacy .
    ./privacy demo      # two made-up agencies, in an empty database
    ./privacy serve     # http://127.0.0.1:8370

| Setting | What it does |
| --- | --- |
| `DATABASE_URL` | The database. Everything is in the schema `privacy`, made at the start |
| `ADDR` or `-addr` | Where it listens. Only on this computer |
| `-every` | How often the other parts are read. 5 minutes unless set |
| `APP_DATABASE_URL` | A login that can read the books of `app`. `ops` gives one that can change nothing. See [What it reads](#what-it-reads) |
| `APP_SETUP` | The `setup.json` of `app`: the agencies, and which payers are Medicare |
| `PACKETS_URL`, `LM_PACKETS_KEY` | Address and key of `packets`. What it sent out is read from `GET /releases` |
| `LM_ACCESS_KEYS` | `data/keys/public.txt` of [`access`](../access). Then only signed-in people and programs with the key get in |
| `LM_PRIVACY_KEY` | The key for other programs, 24 letters or more. They send it as the password in the address |

### Who may do what

| Right in `access` | Here |
| --- | --- |
| `mail.look` | Read requests, records sent, papers and settings of that agency |
| `mail.work` | Take requests, write down what happened, make a lot of papers, hold papers |
| `people.manage` | Change settings, end a hold, approve a destruction |
| `people.manage` at every agency | Work on breaches |
| `log.look` at every agency | Read breaches |
| Another program, with the key | Save trips, report a record that went out, ask whether one may go, hold papers, ask about one trip, read the lots |

### What it reads

Every five minutes, and once with `./privacy pull`:

| From | What | What it is for |
| --- | --- | --- |
| `app`, `setup.json` | Agencies: name, address, state, time zone | Only an agency that is new here. Later changes are made on the Settings page and stay |
| `app`, its books | Each trip's patient, birth date, day and payers | Whose trip it is |
| | `books_closed`: the trip is closed and no question about it is open | Papers of open books are kept |
| | `last_money_on`: the day of the last booking for the trip, of any kind | The six years for money paid back count from there |
| `packets` | What went to a payer | The list of who got a patient's records |

A closed trip opens again when `app` asks a new question about it, such as a payer who wants money back. A birth date that is no day counts as not known, and then the papers are kept. What is wrong with one agency does not keep the others waiting. Reading 100,000 trips takes 9 seconds here, and only what changed is written.

## The interface

JSON in and out. Days are `YYYY-MM-DD`. Money is whole cents. An unknown field is an error. An error looks like `{"code": "until", "error": "The new day has to be after ..."}`. With the sign-in, names come from the pass, and `by` counts for nothing.

`GET /v1/counts` is only for programs with the key: `{"open": 1, "late": 0}`, the open breaches and those with a missed day.

Addresses under `/v1/agencies/{agency_id}`:

| Address | In | Out |
| --- | --- | --- |
| `GET /work` | | `{"today", "work": [Work]}`, the most urgent first |
| `GET /settings`, `PUT /settings` | an Agency | the Agency |
| `PUT /trips` | `{"trips": [Trip]}`, at most 5,000 | `{"saved": 2}` |
| `GET /requests` | | `{"requests": [...]}`, each with its View |
| `POST /requests` | a Request without `request_id` and `events` | `{"request": Request, "view": View}` |
| `GET /requests/{request_id}` | | the same |
| `POST /requests/{request_id}/events` | an Event | the same |
| `GET /requests/{request_id}/letters/{which}` | `more_time`, `granted`, `refused`, `reviewed` or `list` | `{"letter": Letter, "for_staff": [...]}` |
| `GET /sent?trip_id=` | | `{"sent": [Sent]}`, the newest 500. A struck line has `struck` |
| `POST /sent` | a Sent | `{"added": true, "seq": 12}`. The same `source` and `source_id` twice is written once |
| `POST /sent/{seq}/strike` | `{"why"}` | `{"ok": true}`. The line stays readable |
| `GET /pauses`, `POST /pauses` | a Pause | the Pause |
| `POST /may` | an Ask | an Answer |
| `GET /keeping` | | `{"today", "trips", "destroyed", "nobody_can_say", "over_and_held", "ready_count", "ready": [...], "next_day"}` |
| `GET /keeping/{trip_id}` | | `{"trip": Trip, "until", "why": [...], "held_by": [...]}` |
| `GET /holds`, `POST /holds`, `POST /holds/{hold_id}/end` | a Hold, or `{"why"}` | the Hold, or `{"ok": true}` |
| `GET /lots`, `POST /lots` | `{"trip_ids": [...]}` | a Batch |
| `POST /lots/{batch_id}` | `{"do": "approve"}`, `{"do": "done", "how", "proof"}` or `{"do": "stop"}` | the Batch |
| `GET /log` | | who changed settings, holds and lots |

Addresses for the whole company: `GET` and `POST /v1/breaches`, `GET /v1/breaches/{breach_id}`, `POST /v1/breaches/{breach_id}/change` with `{"words": {...}, "people": [Person]}`, `POST /v1/breaches/{breach_id}/events` with a BreachEvent, `GET /v1/breaches/{breach_id}/letters/{n}`, `GET /v1/me` (who asks, and every list below) and `GET /healthz`.

### Agency

```json
{"agency_id": "BAY", "name": "Bayline EMS (made up)", "address": "100 Example Road, Sampleton, TX 75000", "state": "TX", "timezone": "America/Chicago",
 "contact": "Privacy office, 555-010-0142", "tell_within_days": 10, "we_tell_people": true,
 "keeping": {"years": 10, "until_age": 21, "checked_with": "L. Example, lawyer", "state_law": "What the state asks for", "set_by": "R. Example", "set_on": "2026-12-31"}}
```

`tell_within_days` and `we_tell_people` come from the contract with the agency. 0 days means that it says nothing, and the rule's 60 count. Without `checked_with`, no papers may be destroyed.

### Trip

```json
{"agency_id": "BAY", "trip_id": "BAY-26-001", "patient": {"name": "Pat Madeup", "dob": "1950-01-02", "died_on": ""}, "service_date": "2026-12-01",
 "medicare": true, "books_closed": true, "last_money_on": "2027-02-01", "destroyed_on": "", "batch_id": ""}
```

`books_closed` says that no more money is expected either way, and `last_money_on` is then the last payment, refund or takeback. Until a program says so, the papers are kept. The last two are filled in here. A list without `died_on` leaves the day as it is, unless the birth date is another one.

### Request and Event

```json
{"agency_id": "BAY", "request_id": "R-7K2M9QXA", "kind": "copy", "patient": {"name": "Pat Madeup", "dob": "1950-01-02"}, "trip_ids": [],
 "asked_by": "representative", "asker_name": "Terry Sample", "received_on": "2027-01-04", "written": true, "electronic": true, "what": "All of it, by email",
 "to": "", "address": "", "signed": false, "since": "", "plan": "", "paid_in_full": false, "who_is_not": "",
 "events": [{"seq": 1, "on": "2027-01-05", "by": "R. Example", "type": "who", "text": "Called the number on file"}]}
```

- `kind`: `copy`, `send`, `correct`, `list`, `limit` or `reach`. `asked_by`: `patient`, `parent`, `representative` or `other`. No `trip_ids` means everything.
- `electronic`: we hold it on a computer and can give it that way. `to`, `address` and `signed` are for `send`, `address` also for `reach`, `since` for `list`, `plan`, `paid_in_full` and `who_is_not` for `limit`.
- Event `type`: `who`, `asked`, `more_time` (with `until`), `fee` (with `cents`), `granted`, `refused` (with `ground`, and `judge` for danger or harm), `withdrawn`, `ask_review`, `reviewed` (with `judge`), `disagrees`, `attach`, `answer_back` (with `copy`), `told` (with `to`), `ended` (with `to`), `note`. `granted` with `part` also needs `ground` and `text` for the rest.
- `ground` for a copy: `therapy_notes`, `for_a_case`, `jail`, `research`, `privacy_act`, `promised`, `danger`, `other_person`, `representative`, `not_held`. For a correction: `not_ours`, `not_in_record`, `not_open`, `right`.

### View, Due and Work

```json
{"state": "open", "closed_on": "", "due": [{"on": "2027-01-25", "what": "Give them the electronic record (Texas)", "source": "access-texas", "kind": "must", "state": "open", "done_on": ""}],
 "next_due": "2027-01-25", "to_do": ["Check who is asking. ..."], "good_to_know": [], "letters": [], "in_force": false}
```

`state` of a request: `open`, `done`, `part`, `refused` or `withdrawn`. Of a day: `open`, `met`, `late` or `missed`. `kind` is `must`, or `ours` for a day we chose. `in_force`: a limit, an address or a disagreement that counts now. A Work line has `on`, `what`, `about`, `late`, `ours`, `rule`, `kind`, `id` and `trip_id`.

### Sent, Pause and Letter

```json
{"seq": 12, "agency_id": "BAY", "trip_id": "BAY-26-001", "patient": {"name": "Pat Madeup", "dob": "1950-01-02"}, "on": "2026-12-20", "to": "Sheriff (made up)", "address": "",
 "what": "Run report", "why": "A crash", "basis": "police", "by": "R. Example", "source": "typed", "source_id": "S-7K2M9QXA"}
{"pause_id": "P-7K2M9QXA", "agency_id": "BAY", "patient": {}, "to": "Sheriff (made up)", "official": "Sgt. Example", "written": false, "from": "2027-01-01", "until": "2027-01-31", "by": "R. Example"}
{"title": "Your request is done", "to": "Pat Madeup", "lines": ["Dear Pat Madeup,"], "table": [], "lacks": []}
```

`basis`, not on the patient's list: `care_pay_run`, `to_patient`, `signed`, `family`, `by_the_way`, `custody`, `security`, `limited`. On it: `law`, `public_health`, `abuse`, `oversight`, `court`, `police`, `death`, `organs`, `study`, `threat`, `military`, `work_injury`, `mistake`, `unknown`.

### Ask and Answer

`name` is the plan or the person. For a plan with another name than the one the patient named, the answer is `ask` and not `no`, because names are written in many ways. Without a name it is `no`.

```json
{"agency_id": "BAY", "trip_id": "BAY-26-001", "patient": {}, "to": "plan", "name": "Gulf Plan (made up)", "purpose": "payment", "emergency": false}
{"go": "no", "why": ["The patient asked that Gulf Plan is not told, and we agreed (R-7K2M9QXA)."], "use_address": "", "send_along": []}
```

`to`: `plan`, `patient`, `family`, `provider` or `other`. `purpose`: `treatment`, `payment`, `operations` or `other`. `go`: `yes`, `ask` (a person decides) or `no`. `use_address`: where this patient wants to be reached. `send_along`: requests whose statement of disagreement has to go with the record.

### Hold and Batch

```json
{"hold_id": "H-7K2M9QXA", "agency_id": "BAY", "trip_ids": [], "why": "Lawsuit", "from": "2027-01-05", "by": "R. Example", "ended_on": "", "ended_by": "", "ended_why": ""}
{"agency_id": "BAY", "batch_id": "D-7K2M9QXA", "made_on": "2027-01-05", "made_by": "R. Example", "trip_ids": ["BAY-15-001"], "approved_on": "", "approved_by": "",
 "done_on": "", "done_by": "", "how": "", "proof": "", "stopped_on": "", "kept_after_all": [], "state": "waiting"}
```

No `trip_ids` in a hold means every trip of the agency. `state` of a lot: `waiting`, `approved`, `done` or `stopped`.

### Breach, Person and BreachEvent

```json
{"breach_id": "B-7K2M9QXA", "title": "Lost tablet", "what_happened": "A tablet was lost.", "happened_on": "", "found_on": "2027-01-04", "on_a_computer": true, "encrypted": false,
 "what_they_can_do": "", "what_we_do": "", "contact": "",
 "people": [{"agency_id": "BAY", "patient": {"name": "Pat Madeup", "dob": "1950-01-02"}, "state": "TX", "address": "1 Example Road", "trip_ids": [], "what": ["name", "diagnosis"], "next_of_kin": ""}],
 "events": [{"seq": 1, "on": "2027-01-05", "by": "R. Example", "type": "decided", "result": "low_chance", "which": "", "factors": {"what": "", "who": "", "seen": "", "undone": ""}, "who": "", "agency_id": "", "state": "", "until": "", "written": false, "text": ""}]}
```

Event `type`: `decided` (`breach`, `low_chance` with all four `factors`, or `exception` with `which`: `own_staff`, `inside`, `unread`), `told` (`who`: `agency`, `people`, `hhs`, `media`, `attorney_general`, `credit_bureaus`, and the proof in `text`), `wait`, `note`, `closed`, `reopened`. Its view also has `people`, `by_state`, `by_agency` and `letter_lacks`.

## How it was tested

    TEST_DATABASE_URL=postgres://.../privacy_test go test -race ./...
    DATABASE_URL=postgres://.../privacy_test node test/screen.js

Both drop the schema `privacy` first.

- **Dates** at every edge: the last day of the old rule and the first of the new one, leap years, weekends, the 249th, 250th, 500th and 501st person. The patient's list is counted a second way over 300 random histories.
- **Any order.** 20,000 random requests with random events. Never two answers, never more time twice, never a day past the longest one.
- **At the same time.** Twenty people answer one request, and one answer counts. A hold and a destruction meet 15 times, and no paper is held first and destroyed after.
- **Do the tests notice?** 40 rules were broken on purpose, one at a time. 37 were caught at once and 2 more after new tests. The last is a row lock with a second guard behind it: the database refuses a second event with the same number.
- **The screen** in Chromium: 83 checks over every page and button, with axe, in light, dark and phone size.

- **The books.** The tests build the tables from `app`'s own file, so a change there shows here. A season of 400 made-up trips played by `app` itself was read, and then 100,000 copies of them. 18 breaks in the reading: 16 caught, 1 more after a better test. The last is the read-only setting, a second guard behind a login that cannot write.

Not tried: real agencies, a running `packets`, a screen reader used by a person, Safari and Firefox.

## Not verified

The page **Settings** shows each rule, its source and how it was checked. These need a lawyer's eye first:

1. **The change of July 19, 2027** (91 FR 74965) was read at postedfees.com, which quotes the Federal Register page by page. The Register itself did not open here. That a request counts under the rule of the day it **came** is our reading.
2. **Texas, 15 business days** (Health and Safety Code 181.102): read as quoted in Texas bills of 2025, not in the chapter. Holidays are not skipped, which makes the day early.
3. **Not read, from general knowledge:** 45 CFR 164.402 (what a breach is, the four things, the three exceptions), 164.406 (media), 164.412 (police), 164.414 (proof), 164.530(j) (six years), 31 U.S.C. 3731(b) and 42 CFR 422.504(d) (ten years).
4. **How long an ambulance agency in Texas has to keep its charts** was looked for and not found. Nothing may be destroyed until a person names a lawyer in the settings.
5. **Laws of other states** about breaches, copies and keeping are not in here. The program says so when someone lives elsewhere.
6. **Records about addiction treatment** (42 CFR Part 2), and a patient who is a child with rights of their own, are not handled.

## Not done

- **Only the phone desk (`calls`) asks it so far**, before a caller hears of a ride. `claims` and `packets` should ask `POST /may` before a record or a claim goes to a plan the patient paid around. `audits` should send a hold for a claim under audit.
- **No part can delete a trip's papers.** A finished lot is a list for a person, and the charts stay in the other parts' databases and backups.
- Letters are printed, not sent. `gateway` could take them.
- Fees are written down, not worked out. The fee schedule that has to be posted from July 19, 2027 is not made.
- Training, contracts with business associates, the notice of privacy practices and complaints are not followed here.

## Choices made

1. When two rules give two days, both are shown and the earlier one leads.
2. Where a rule says only "promptly", the program uses 10 days and says that the day is ours.
3. A limit that must be agreed to cannot be refused here, and only the patient can end it.
4. Two entries are one patient when birth date, first and last name agree and middle names do not speak against it. Twins with one first name stay apart only if a middle name is written.
5. An open request holds all papers of that patient.
6. A child's papers are kept until the age in the settings plus the full years.
7. A breach is written to people only through the agency's own contract. Otherwise the agency writes.
8. What a patient got as a list is kept as it was given, even if a line is added later.
9. Records that `packets` sent without naming a payer go on the patient's list as `unknown`, until a person looks.
10. Nothing that happened can be changed or deleted, not even with the database's own words. A wrong line is struck and stays readable.

## Folders

| Folder | Holds |
| --- | --- |
| `law/` | Days, lists and sources |
| `book/` | What follows from them for a request, a trip or a breach |
| `letters/` | The words of each letter |
| `store/` | PostgreSQL |
| `web/` | The interface and the screen |
| `fake/` | The made-up agencies |
| `door/`, `pass/` | Who gets in. Copies from `packets` and `access` |
