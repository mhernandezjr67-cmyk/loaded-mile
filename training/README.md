# Training

Who holds which certificate, card and class, until when, and who may not work because one is missing or has ended. This part looks at the shifts that dispatch has planned and names those that somebody may not work. It counts hours of continuing education for the state, runs classes with a sign-in sheet, and keeps a scan of every card.

It matters for billing too: Medicare pays only when two people on board meet the state's rules. A paramedic whose certificate ended last week can cost every trip since.

All data in this folder is made up. Nobody and nothing in it is real.

## Run it

    DATABASE_URL=postgres://... go run . serve -sample

Then open http://127.0.0.1:8092. The sample is one agency with 14 people and three years of classes. One certificate has ended.

| Setting | Meaning |
|---|---|
| `DATABASE_URL` | PostgreSQL. This part uses only the schema `training` |
| `ADDR` or `-addr` | Where to listen; 127.0.0.1:8092 unless said |
| `DISPATCH_URL`, `LM_DISPATCH_KEY` | The `dispatch` part. Agencies, crews and shifts come from there, every minute |
| `LM_TRAINING_KEY` | Lets another program ask who came to a class |
| `LM_TIMEZONE` | America/Chicago unless said. For agencies without a time zone of their own |
| `LM_ACCESS_KEYS` | The shared sign-in. Without it, only this computer can open the program |

**It changes nothing in dispatch.** Dispatch has a last day for each certificate of its own, and plans by that. When the two differ, the person's page says so.

## Begin

Paste the spreadsheet you have, or take the last days from dispatch. **Nobody is stopped for a kind of card before the first one of that kind is on file,** so an empty list does not stop everybody.

## Who may do what

| Permission | Allows |
|---|---|
| `dispatch.look`, `dispatch.work` | See who may work, and why not, except where the reason is about somebody's health |
| `people.manage` | See and change everything |

Nobody puts a card or class hours on their own file, looks up their own certificate or changes their own level. Somebody else has to, also after a class.

## What is asked, and why

A starting list for Texas. The agency and its medical director say which of these they use and which stop work. Only the state's certificate always does.

| Kind | Counts for | Why |
|---|---|---|
| State EMS certificate | 4 years | Whose certificate has ended may not work as one (25 TAC 157.34(a)). Somebody looks it up before the first shift (157.33). Medicare: 42 CFR 410.41(b) |
| Cleared by the medical director | 1 year, a choice | Crews work under a physician's delegation |
| Driver's license, CPR, ACLS, PALS, emergency driving | The day on the card, or 2 years | The agency's choice |
| Bloodborne pathogens class | 1 year | Before the first work with a risk of blood, and every year (29 CFR 1910.1030(g)(2)) |
| Hepatitis B vaccine offered | For good | Within 10 working days. Who says no signs that (1910.1030(f)(2)) |
| N95 mask fit test | 1 year | Before the first use, and every year (29 CFR 1910.134(f)(2)) |
| Hazardous materials awareness | 1 year | With a yearly refresher (29 CFR 1910.120(q)) |
| Patient privacy | 1 year, a choice | 45 CFR 164.530(b) |
| Test on the state's EMS rules | One for each renewal | Asked by the Texas Department of State Health Services |
| National Registry | 2 years | One of the ways to renew |

**Continuing education** follows [the state's table](https://dshs.texas.gov/dshs-ems-trauma-systems/ems-personnel-certification-licensure/continuing-education-ems-trauma/ce-hour-content-area) for four years:

| Area | ECA | EMT | Advanced EMT | Paramedic |
|---|---|---|---|---|
| Preparatory, airway, trauma, special considerations, pediatric: each | 3 | 6 | 9 | 12 |
| Patient assessment | 2 | 4 | 6 | 8 |
| Medical | 9 | 18 | 27 | 36 |
| Clinically related operations | 1 | 2 | 3 | 4 |
| Any of them | 9 | 18 | 27 | 36 |
| In all | 36 | 72 | 108 | 144 |

50 minutes make an hour. Teaching students counts only toward the last line but one. The same class counts twice in the four years, and not a third time (157.38(f)). The rule says "repeated more than once", and this is how it is read here; ask the state if it matters to somebody.

**Renewing** begins four months before the last day. The page says what is left: the hours, a National Registry card, a course or an exam, and the test on the state's rules. After the last day a renewal costs more and needs a check of skills. After a year there is none.

## JSON

IDs are text. Dates are `YYYY-MM-DD`, and none is `""`. An address below starts with `/api/agencies/{agency_id}` unless it is written in full. A refusal is `{"code": "no_date", "error": "Give the day it was issued."}` with status 400, 403, 404, 409 or 413. Unknown fields are refused.

| Address | In |
|---|---|
| `GET /healthz` | `{"ok": true, "part": "training"}` |
| `GET /api/agencies` | The agencies this person may see, with `may_manage`, `zone` and `today` |
| `POST /api/agencies` | `{"agency_id": "AGY-CEDAR", "name": "Cedar Fork EMS (sample)", "timezone": "America/Chicago"}` |
| `GET /today` | Everyone who works here, how they stand with each kind, shifts in the next 21 days that somebody may not work, classes |
| `GET /people/{id}` | One person: papers, class hours, what is left before the renewal |
| `POST /people` and `PUT /people/{id}` | below |
| `POST /people/{id}/papers` | below. Answers `{"paper_id": "PAP-1"}` |
| `POST /papers/{id}/checked` | `{}`: somebody looked it up today with those who gave it |
| `POST /papers/{id}/undo` | `{"why": "Another person's"}`. It stays in the list, marked |
| `POST /people/{id}/credits` | below. Answers `{"credit_id": "CRD-1"}` |
| `POST /credits/{id}/undo` | `{"why": "Wrong day"}` |
| `POST /files/{of}?name=card.pdf` | The file itself, for a paper, class hours or a class: a PDF, JPEG, PNG or WebP up to 10 MB. Answers `{"file_id": "FIL-1"}` |
| `GET /files/{id}` | The file |
| `GET /classes` | The newest 500 |
| `POST /classes` and `PUT /classes/{id}` | below |
| `POST /classes/{id}/hold` | `{"came": ["CRW-CEDAR-02"]}`. Everyone in it gets the papers and hours. Sent again, only the difference changes. Answers `{"papers": 2, "credits": 1}` |
| `POST /classes/{id}/cancel` | `{}` |
| `GET /gaps?from=2026-10-01&to=2026-12-31` | Shifts in those days of people who may not have worked, by what is on file now |
| `GET /current?day=2026-12-31` | For programs: who may work on a day |
| `GET /api/v1/attended?from=2026-12-01&to=2026-12-31` | For the `hours` part, which looks whether class time was paid. With a key in `LM_TRAINING_KEY`, sent as the password of HTTP Basic sign-in. Without one, only this computer can ask |
| `GET /staff-list` | Everyone's state certificates in the words of [`compliance`](../compliance), for its `staff_load` |
| `POST /import` | `{"text": "Name\tPaper\tNumber\tIssued\tEnds\n...", "apply": false}`. Tabs, commas or semicolons. Without `apply` it only says what would happen. Answers `{"rows": [], "good": 3, "applied": false}` |
| `POST /from-dispatch` | `{}`. Answers `{"papers": 12}` |
| `POST /kinds` and `PUT /kinds/{id}` | below |
| `GET /events?before=0` | Who changed what, 200 at a time, newest first |

A person. `level` is `driver`, `eca`, `emt`, `aemt` or `paramedic`. `way` to renew is `education`, `registry`, `course` or `exam`; `way_done` is the day a course or an exam was passed.

```json
{"staff_id": "CRW-CEDAR-05", "name": "Harper Trial", "level": "paramedic", "hired_on": "2020-09-19", "birth_date": "", "active": true, "email": "", "note": "", "way": "education", "way_done": ""}
```

A paper. With no last day, the kind says how long it counts. With no first day, nobody knows it, and the paper counts for every day before the last. `level` is only for the state's certificate.

```json
{"kind_id": "state", "number": "SMP100348", "from_date": "2023-04-06", "to_date": "2027-04-05", "level": "paramedic", "declined": false, "checked_on": "2026-11-21", "note": ""}
```

Class hours. `area` is `preparatory`, `airway`, `assessment`, `trauma`, `medical`, `special`, `operations`, `pediatric` or `additional`. `minutes` are on the clock.

```json
{"title": "Stroke scales", "on_date": "2026-12-30", "area": "medical", "minutes": 100, "approval": "TX-SMP-600"}
```

A class. `lasts` is in minutes, breaks included. `version` is the one you read. 409 `changed` when somebody else saved first.

```json
{"title": "Yearly class", "on_date": "2027-01-08", "starts": "18:30", "lasts": 120, "place": "Station 1", "teacher": "Sam Trainer", "approval": "TX-SMP-600", "kinds": ["bloodborne", "hazmat"], "areas": {"preparatory": 100}, "invited": ["CRW-CEDAR-02"], "note": "", "version": 0}
```

`GET /api/v1/attended`:

```json
{"classes": [{"agency_id": "AGY-CEDAR", "class_id": "CLS-1", "title": "Yearly class", "from_at": "2027-01-08T18:30:00-06:00", "to_at": "2027-01-08T20:30:00-06:00", "came": ["CRW-CEDAR-02"]}]}
```

A kind. `months` 0 means for good or until the day on the card, `grace` is the days a new person has, `warn` the days before the end that it is pointed out, and `private` hides it from everyone but managers.

```json
{"name": "Water rescue", "levels": ["emt", "aemt", "paramedic"], "months": 36, "grace": 0, "warn": 30, "stops": false, "private": false, "decline": false, "check": false, "why": "", "active": true}
```

How a person stands with a kind. `state` is `ok`, `soon`, `ended`, `missing`, `low` (for a lower level), `due` (a new person still has time), `unchecked` (nobody looked it up) or `declined`. `stops` is true when it keeps them from working that day.

```json
{"kind_id": "state", "state": "ended", "to_date": "2026-12-28", "days_left": -3, "stops": true, "paper_id": "PAP-1"}
```

`GET /current`. `why` holds kinds, and `other` for one about health:

```json
{"agency_id": "AGY-CEDAR", "day": "2026-12-31", "staff": [{"staff_id": "CRW-CEDAR-04", "level": "emt", "may_work": false, "why": ["state"]}]}
```

`GET /gaps`, and the `shifts` of `GET /today`:

```json
{"from": "2026-10-01", "to": "2026-12-31", "shifts": [{"shift_id": "SHF-L068", "staff_id": "CRW-CEDAR-04", "name": "Finley Draft", "service_date": "2026-12-29", "start_at": "2026-12-29T07:00:00-06:00", "end_at": "2026-12-30T07:00:00-06:00", "vehicle": "Cedar 1", "why": ["State EMS certificate"]}]}
```

## Tests

    TEST_DATABASE_URL=postgres://.../training_test go test ./...      # drops the schema "training" there first
    node --test test/model.test.mjs
    TRAINING=... DATABASE_URL=<empty database> node test/e2e.mjs

- **The state's hours** add up to its own totals for every level, and 20,000 random mixes are done exactly when every area and the whole are full.
- **Who may not work, found twice:** 300 random cards on top of the sample, then every shift of twelve weeks judged by the program and by one SQL question. The same shifts came out.
- **A shift over midnight** needs the card on both days.
- **Every screen in a browser:** Chromium and WebKit, at desktop and phone size, light and dark, with axe looking for accessibility faults. The program is stopped while somebody types, and nothing is lost.

The browser test found one real mistake, now fixed: a card typed in with only its last day counted from that same day, so every earlier shift looked wrong.

**Not tested:** a real agency's list, a real renewal with the state. Nobody has checked the starting list with a lawyer or a medical director.

## Choices

- **It never looks a certificate up by itself.** The state has a public page for that, and a person says that they used it.
- Hours that the state would refuse, such as those without its approval, are not found here. The approval number is kept for an audit. The state wants proof kept for five years; nothing is ever deleted here.
- A renewal counts from the day on the new card. A day between two cards is a gap, and is shown as one.
- National Registry hours are not counted. Its own website does that.
- `GET /gaps` judges by the level a person has now, not the one they had then.

## Folders

| Folder | What it does |
|---|---|
| `need` | The rules: who needs what, what has ended, hours, renewals; no database |
| `sample` | The made-up agency |
| `server`, `web` | The program and its screens |

The sign-in and the serving of files come from `state`, which this part imports. [gate.json](gate.json) is its door in `access`; a test compares it with the code.
