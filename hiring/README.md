# Hiring

From an application to the first shift alone, and the last day of somebody who leaves. It says what has to be looked up, signed and reported by when, who should not be going out yet, whom dispatch has on a shift before the first day or after the last one, and how long the papers have to be kept.

Certificates and classes stay in `training`, the monthly look at the exclusion list in `compliance`, shifts in `dispatch` and `roster`, pay in `hours`.

All data in this folder is made up. Nobody in it is real.

## Run it

    DATABASE_URL=postgres://... go run . serve -sample

Then open http://127.0.0.1:8087. The sample is one agency with two years of applications, about 70 people, and three openings.

| Setting | Meaning |
|---|---|
| `DATABASE_URL` | PostgreSQL. This part uses only the schema `hiring` |
| `ADDR` or `-addr` | Where to listen; 127.0.0.1:8087 unless said |
| `DISPATCH_URL`, `LM_DISPATCH_KEY` | The `dispatch` part. It is asked every minute who works there, and who is on which shift in the next 60 days |
| `LM_TIMEZONE` | America/Chicago unless said. For agencies without a time zone of their own |
| `LM_ACCESS_KEYS` | The shared sign-in. Without it, only this computer can open the program |

It changes nothing in dispatch. Begin in the setup: the agency's own goals, and steps of its own such as the uniform. Then add who works here already, under "They worked here before this program did"; nothing is asked about how they began.

**Who may see it:** only `people.manage`. The pages hold what people wrote about themselves. Somebody who may only dispatch gets nothing, not even a name.

## What the rules ask

Each step on the screen says why it is there, and whether a law asks for it or the agency.

| What | When | Rule |
|---|---|---|
| State certificate, looked up | Before the first day | Nobody works at a level that they do not hold |
| Exclusion list of the inspector general | Before the first day, then every month | Special Advisory Bulletin of May 8, 2013. Advice, with fines behind it |
| Written permission for a background check, on a page of its own | Before the check is ordered | 15 U.S.C. 1681b(b)(2) |
| The report and their rights, before a no because of it | Some days before; five business days here | 15 U.S.C. 1681b(b)(3) |
| A second notice after that no | With the decision | 15 U.S.C. 1681m(a) |
| Form W-4 | The first day | 26 U.S.C. 3402(f)(2)(A) |
| Form I-9, first part | The first day | 8 CFR 274a.2(b)(1)(i) |
| Form I-9, second part | Three business days after it. The first day for less than three days of work | 274a.2(b)(1)(ii), (iii) |
| Notice about workers' compensation | When hired | Texas Labor Code 406.005, 28 TAC 110.101 |
| New hire report to the state | 20 days | 1 TAC 55.303, 42 U.S.C. 653a |
| Class about blood | Before the first work near it | 29 CFR 1910.1030(g)(2) |
| Hepatitis B vaccine offered | 10 working days | 1910.1030(f)(2) |
| Mask fitted | Before its first use | 1910.134(e), (f) |
| Privacy rules taught | A reasonable time; a week here | 45 CFR 164.530(b)(2) |
| Sign-ins ended | The last day | 45 CFR 164.308(a)(3)(ii)(C) |
| Last pay | Let go: 6 days. Left by themselves: the next payday. Public bodies: their own rules | Texas Labor Code 61.014, 61.003 |
| End of child support from pay | 7 days | Texas Family Code 158.211 |
| Health plan told | 30 days, with 20 people or more | 29 U.S.C. 1166(a)(2) |

**How long papers are kept:** an application one year after the decision, two for a city, a county or a district (29 CFR 1602.14, 1602.31). Of somebody who worked here, three years after the first day or one after the last, whichever is later (8 CFR 274a.2(b)(2)). Then a button erases the page: name, notes, scans and every earlier state. The job and the days stay for the numbers. Before that the database itself refuses to delete them. Pay records are not here, and may have to be kept longer.

Business days leave out weekends and federal holidays.

## JSON

IDs are text. Days are `YYYY-MM-DD`, and none is `""` (`null` for `closed_on`). Moments are in RFC 3339. An address below starts with `/api/agencies/{agency_id}` unless it is written in full. A refusal is `{"code": "no_words", "error": "The note is empty."}` with status 400, 403, 404, 409 or 413. Unknown fields are refused. There is no money in this part: an offer is words.

| Address | What |
|---|---|
| `GET /healthz` | `{"ok": true, "part": "hiring"}` |
| `GET /api/agencies` | The agencies this person may see, with `zone` and `today` |
| `POST /api/agencies` | `{"agency_id": "AGY-CEDAR", "name": "Cedar Fork EMS (sample)", "timezone": "America/Chicago"}` |
| `GET /people` | `people` (below), `openings`, the lists `jobs` and `parts`, and `trouble`: why dispatch does not answer |
| `GET /due` | `due`: every open step of the next seven days with `person_id` and `name`. `wrong`: how many things cannot be right |
| `POST /people` | below. Answers `{"person_id": "PER-1"}` |
| `GET /people/{id}` | `person`, `notes`, `files`, `openings`, and what the page said `before` each change |
| `PUT /people/{id}` | below |
| `POST /people/{id}/notes` | `{"words": "Six years in a 911 center."}`. Answers `{"note_id": "NOT-1"}` |
| `POST /people/{id}/files?name=license.pdf` | The file itself: a PDF, JPEG, PNG or WebP up to 10 MB. Answers `{"file_id": "FIL-1"}` |
| `GET /files/{id}` | The file |
| `POST /people/{id}/steps/{step}` | below |
| `POST /people/{id}/steps/{step}/undo` | `{}` |
| `POST /people/{id}/erase` | `{}`. 409 `too_soon` while the papers have to be kept |
| `POST /openings` | below. Without `opening_id` it is a new one. Answers `{"opening_id": "OPN-1"}` |
| `GET /numbers?from=2025-01-01&to=2026-12-31` | below |
| `GET /settings` and `PUT /settings` | below |
| `GET /events?before=0` | Who changed what, 200 at a time, newest first |

A person is sent whole. For a new one only `name` and `job` are needed; `version` is left out. After that it is the one you read; 409 `changed` when somebody else saved first. `job` is `paramedic`, `aemt`, `emt`, `driver`, `dispatcher`, `nurse`, `office` or `other`. `end` is `not_hired` or `declined` for somebody who never began, with `ended_on`. `left_how` is `quit` or `let_go`. `bad_on` is the day of the first notice about a background report.

```json
{"version": 2, "name": "Quinn Exampleby", "opening_id": "OPN-1",
 "facts": {"job": "emt", "applied_on": "2026-11-26", "talked_on": "2026-12-03", "offered_on": "2026-12-11", "start_on": "2026-12-30", "worked_before": false, "short": false, "bad_on": "", "end": "", "ended_on": "", "left_on": "", "left_how": "", "next_payday": "", "withholding": false, "health_plan": false},
 "form": {"phone": "555-0158", "email": "quinn.exampleby@example.com", "source": "The college's job fair", "staff_id": "", "offer": "Full time, days.", "reason": "", "trainer": "Jules Exampleton"}}
```

It comes back with these as well. `stage` is `applied`, `talking`, `offered`, `starting`, `here`, `left` or `ended`. A step's `part` is `before`, `first` or `leaving`; `rule` says that a law asks for it, `stops` that nobody should go out before it is done. `due_on` is `""` while the day it counts from is not set.

```json
{"person_id": "PER-1", "stage": "here", "by": "HR-1", "at": "2026-11-26T10:00:00-06:00", "erased_at": null, "keep_until": "", "keep_why": "", "wrong": ["The first day has begun, and this is still open: Test that their mask fits."],
 "steps": [{"step": "i9_2", "part": "first", "title": "See their papers and fill in the second part of form I-9", "due_on": "2027-01-05", "rule": true, "stops": false, "why": "...", "done_on": "", "needed": true, "note": "", "by": ""}]}
```

A step that was done, or that nobody needed. Without `done_on` it is today.

```json
{"done_on": "2026-12-31", "needed": false, "note": "They have the vaccine from their last job"}
```

An opening.

```json
{"opening_id": "", "title": "Paramedics for the night shift", "job": "paramedic", "wanted": 2, "words": "Twelve hours, 19:00 to 07:00.", "since": "2026-11-01", "closed_on": null}
```

`GET /numbers`. `applied`, `offered` and `declined` count people who applied in this time, `began` and `left` those who did so in it. The two middle numbers are `null` while there is nobody to count.

```json
{"from": "2025-01-01", "to": "2026-12-31", "jobs": [{"key": "emt", "name": "EMT", "applied": 27, "offered": 13, "began": 8, "declined": 4, "left": 0}], "began": 31, "middle_days_to_begin": 32, "middle_days_stayed": 299, "a_year_ago": 16, "stayed_a_year": 10}
```

Settings. `PUT` sends `version` and `settings`. `days` of a step of your own count from the application, the first day or the last day. A new step gets `since`: nobody who began earlier is asked for it.

```json
{"version": 1, "settings": {"answer_days": 7, "alone_days": 60, "talk_days": 30, "background": true, "driving": true, "public": false, "twenty": true, "own": [{"own_id": "OWN-1", "title": "Order the uniform and the badge", "part": "first", "days": 0, "stops": false, "field": true, "since": "2026-12-31"}]}, "dispatch": true, "parts": []}
```

## Tests

    TEST_DATABASE_URL=postgres://.../hiring_test go test ./...      # drops the schema "hiring" there first
    node --test test/model.test.mjs
    HIRING=... DATABASE_URL=<empty database> node test/e2e.mjs

- **Counted twice:** the numbers of two sample years, by the program and by SQL. The same.
- **Erasing:** nothing of the name, the notes, the scans or earlier states is left in any table, and the database refuses to delete papers that still have to be kept.
- **Every screen in a browser:** Chromium and WebKit, at desktop and phone size, light and dark, with axe looking for accessibility faults.
- **With the real `dispatch` program:** the 27 and 45 people of its two sample agencies arrived, with 75 and 150 shifts to come. `ops test hiring` passes.

**Not tested:** a real application or a real form. No lawyer and nobody from an office for personnel has looked at any of it.

## Choices

- **It sends nothing and fills in no government form.** People do that, and say here that it was done.
- **It does not judge anybody.** No points, no ranking and no advice whom to hire.
- No Social Security number, birth date or medical result has a place here. The pages ask not to write about age, family, faith, health or where somebody comes from.
- There is no form for the public to apply with. Somebody types or scans what came in.
- Questions about health may only come after an offer (42 U.S.C. 12112(d)); the page says so at that step.
- The rules are those of Texas and the federal ones. Another state, or a city such as Austin, may ask for more.
- Backups still have an erased page until they are written over.

## Folders

| Folder | What it does |
|---|---|
| `law` | Which steps, their days, and how long papers are kept; no database |
| `sample` | The made-up agency |
| `server`, `web` | The program and its screens |

The sign-in and the serving of files come from `state`, which this part imports. [gate.json](gate.json) is its door in `access`; a test compares it with the code.
