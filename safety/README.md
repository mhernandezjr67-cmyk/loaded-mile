# Safety

Injuries and exposures of an agency's own people: what has to be done by when, and the records that OSHA asks for. Anyone on a crew reports a needle stick, a hurt back or a close call in a few words, and sees at once where to go and what comes next. The managers see every deadline on one clock. The log (form 300), the yearly summary (300A) and the report of each case (301) come out of what was typed once.

All data in this folder is made up. Nobody and nothing in it is real.

## Run it

    DATABASE_URL=postgres://... go run . serve -sample

Then open http://127.0.0.1:8091. The sample is one agency with 12 people and two years of cases. A needle stick is less than two hours old.

| Setting | Meaning |
|---|---|
| `DATABASE_URL` | PostgreSQL. This part uses only the schema `safety` |
| `ADDR` or `-addr` | Where to listen; 127.0.0.1:8091 unless said |
| `DISPATCH_URL`, `LM_DISPATCH_KEY` | The `dispatch` part. Agencies and people come from there, every minute |
| `LM_TIMEZONE` | America/Chicago unless said. For agencies without a time zone of their own |
| `LM_SAFETY_KEY` | The key of the crew program, whose phones report from the road. Without it, and without the shared sign-in, only this computer can ask |
| `LM_ACCESS_KEYS` | The shared sign-in. Without it, only this computer can open the program |

It changes nothing in dispatch. Begin in the setup: who the designated officer is, and where to go after an exposure at any hour.

## Who may do what

| Permission | Allows |
|---|---|
| `dispatch.look`, `dispatch.work` | Report a case, and see what to do next. Nothing of what became of it |
| `people.manage` | Everything else. Cases hold facts about people's health |

## What the rules ask

The decision and each step on the screen name the rule they come from.

| What | When | Rule |
|---|---|---|
| A doctor after a needle, a sharp or a splash | At once. The clock says 2 hours, which is a goal of this program. Medicine against HIV has to begin within 72 hours (CDC) | 29 CFR 1910.1030(f)(3) |
| Test of the other person's blood, when they agree or the law does not ask for that | As soon as possible; 24 hours here | 1910.1030(f)(3)(ii) |
| The hospital says what the patient had | It has 48 hours to answer the designated officer | 42 U.S.C. 300ff-133, 300ff-134 |
| The doctor's written opinion to the person | 15 days after the check | 1910.1030(f)(5) |
| Report a death to OSHA | 8 hours | 29 CFR 1904.39 |
| Report a stay in a hospital, an amputation or the loss of an eye | 24 hours. A crash on a public road is left out | 1904.39 |
| The line on the log, and the report | 7 days | 1904.29 |
| First report to the workers' compensation insurer | 8 days, after more than a day away, an illness or a death | Texas Labor Code 409.005, 28 TAC 120.2 |
| Report of a sharp to the local health authority | 30 days, only cities, counties and districts | 25 TAC 96.401 |
| Sign the summary, hang it up, send it | January 31, February 1 to April 30, March 2 (20 people or more) | 1904.32, 1904.41 |

**On the log** goes a new case that work caused or made worse, when somebody died, lost days, could not do all their work, needed more than first aid, lost consciousness, or a doctor found something serious (1904.7). A sharp with another person's blood on it always goes there (1904.8). While something is missing the program says that nobody has decided, and does not guess.

**Days** are calendar days from the day after it happened, weekends too. A day that is both counts as away. The count stops at 180. Days still to come do not count yet, but the column is right at once.

**Names:** a needle stick, an intimate body part, a sexual assault, a mental illness, HIV, hepatitis and tuberculosis are privacy cases. The log then says so in place of the name (1904.29(b)(6)). What was hurt is still written there, so write nothing in it that tells who it was.

**Cities, counties and districts in Texas** are not under federal OSHA. The log is kept for them all the same, because it shows what hurts people, but no step asks for it. **Ten people or fewer** need no log either, and still report deaths and the worst injuries.

## JSON

IDs are text. Dates are `YYYY-MM-DD`, and none is `""`. Moments are in RFC 3339, and none is `null`. An address below starts with `/api/agencies/{agency_id}` unless it is written in full. A refusal is `{"code": "no_words", "error": "Say in a few words what happened."}` with status 400, 403, 404, 409 or 413. Unknown fields are refused.

| Address | What |
|---|---|
| `GET /healthz` | `{"ok": true, "part": "safety"}` |
| `GET /api/agencies` | The agencies this person may see, with `may_manage`, `zone` and `today` |
| `POST /api/agencies` | `{"agency_id": "AGY-CEDAR", "name": "Cedar Fork EMS (sample)", "timezone": "America/Chicago"}` |
| `GET /api/v1/care?agency_id=AGY-CEDAR` | For the crew program: `{"clinic": "Cedar Sample Hospital, 1 Example Road", "officer": "Morgan Fakewell", "officer_phone": "555-0142"}`, so that phones show it with no signal |
| `POST /api/v1/reports?agency_id=AGY-CEDAR` | For the crew program: a report as below, with the `staff_id` of whoever made it. Answers `{"case_id": "CAS-1"}`. The key is the password of a Basic sign-in |
| `GET /people` | People, the lists of causes and body parts, the clinic and the officer |
| `POST /people` | `{"staff_id": "", "name": "Office Person", "job": "Office"}`. Answers `{"staff_id": "STF-1"}` |
| `POST /reports` | below. The same `report_id` from the same person makes no second case |
| `GET /today` | Everything due, the soonest first, and the open cases |
| `GET /cases?year=2026` | The cases of a year |
| `GET /cases/{id}` | One case, its files and what it said before each change |
| `PUT /cases/{id}` | below |
| `POST /cases/{id}/close` | `{}`. 409 while a step is open, nobody has decided, or they are still off |
| `POST /cases/{id}/reopen` | `{}` |
| `POST /cases/{id}/files?name=opinion.pdf` | The file itself: a PDF, JPEG, PNG or WebP up to 10 MB. Answers `{"file_id": "FIL-1"}` |
| `GET /files/{id}` | The file |
| `POST /steps/{of}/{step}` | below. `of` is a case, or a year for the yearly steps |
| `POST /steps/{of}/{step}/undo` | `{}` |
| `GET /log/{year}` | below. With `?as=csv` the log as a table |
| `PUT /log/{year}` | `{"people": 27, "hours": 48200, "executive": "Robin Sample", "title": "Director", "phone": "555-0100"}` |
| `GET /causes?from=2026-01-01&to=2026-12-31` | Cases, days and close calls by cause and by part of the body |
| `GET /settings` and `PUT /settings` | below |
| `GET /events?before=0` | Who changed what, 200 at a time, newest first |

A report. Only `staff_id`, `kind`, `at` and `happened` are needed. `kind` is `injury`, `sharps`, `splash`, `airborne`, `illness` or `near`.

```json
{"report_id": "7d1c", "staff_id": "CRW-CEDAR-07", "facts": {"kind": "sharps", "at": "2026-12-31T01:35:00-06:00", "blood": true, "care": "none"}, "form": {"where": "In the ambulance", "happened": "The needle slipped after it was taken out", "harm": "Needle stick in the left index finger"}}
```

Its answer:

```json
{"case_id": "CAS-1", "now": [{"title": "Get them to a doctor now", "due_at": "2026-12-31T04:02:00-06:00", "why": "..."}]}
```

A case is changed whole. `version` is the one you read; 409 `changed` when somebody else saved first. `work` and `new_case` are `yes`, `no` or `""` while nobody knows. `care` is `none`, `first_aid`, `medical` or `""`. `type` is `injury`, `skin`, `breathing`, `poisoning`, `hearing`, `other`, or `""` to let the program choose. `cause` and `body` are keys from `GET /people`.

```json
{"staff_id": "CRW-CEDAR-02", "version": 1,
 "facts": {"kind": "injury", "at": "2026-12-23T03:15:00-06:00", "known_at": "2026-12-23T04:05:00-06:00", "work": "yes", "new_case": "yes", "care": "medical", "died_at": null, "hospital_at": null, "lost_at": null, "road_crash": false, "fainted": false, "serious": false, "blood": false, "private": false, "type": "", "seen_on": "", "absences": [{"kind": "away", "from_date": "2026-12-24", "to_date": ""}]},
 "form": {"where": "At a patient's home", "doing": "Lifting a patient from the bathroom floor", "happened": "Felt a sharp pain while standing up", "harm": "Strained lower back", "object": "", "cause": "lift", "body": "back", "trip_id": "", "began_work": "07:00", "job": "EMT", "home_address": "", "birth_date": "", "hired_on": "", "sex": "", "doctor": "", "clinic": "", "emergency_room": false, "notes": "", "sharp": {"device": "", "meant_for": "", "when": "", "guard": "", "gloves": "", "container": "", "vaccinated": "", "trained": ""}}}
```

A case comes back with these as well. `number` is its place on the log of its year, or `null`. `record` is `yes`, `no` or `ask`; `column` is `death`, `away`, `limited` or `other`.

```json
{"case_id": "CAS-2", "name": "Casey Placeholder", "number": 8, "happened_on": "2026-12-23", "by": "HR-1", "at": "2026-12-23T04:05:00-06:00", "closed": false, "decision": {"record": "yes", "why": "They could not work (1904.7(b)(3)).", "column": "away", "type": "injury", "days_away": 8, "days_limited": 0, "capped": false, "private": false}, "steps": [{"step": "insurer", "title": "Send the first report to the insurer", "due_at": "2027-01-01T23:59:00-06:00", "to_the_hour": false, "why": "...", "done_at": null, "needed": true, "note": "", "by": ""}]}
```

A step that was done, or that nobody needed. Without `done_at` it is now.

```json
{"done_at": "2026-12-31T03:10:00-06:00", "needed": false, "note": "The patient said no"}
```

`GET /log/{year}`. Rates are in tenths: 332 is 33.2 cases for every 100 people who work full time, which is 200,000 hours.

```json
{"year": 2026, "rows": [{"case_id": "CAS-1", "number": 7, "name": "Privacy case", "job": "PARAMEDIC", "happened_on": "2026-12-31", "where": "In the ambulance", "harm": "Needle stick in the left index finger, IV needle", "struck": false, "decision": {"record": "yes", "why": "...", "column": "other", "type": "injury", "days_away": 0, "days_limited": 0, "capped": false, "private": true}}], "totals": {"death": 0, "away": 5, "limited": 1, "other": 2, "days_away": 53, "days_limited": 120, "injury": 8, "skin": 0, "breathing": 0, "poisoning": 0, "hearing": 0, "all_other": 0}, "people": 27, "hours": 48200, "executive": "Robin Sample", "title": "Director", "phone": "555-0100", "rate_all_tenths": 332, "rate_lost_tenths": 249, "steps": [], "undecided": 1, "asked": true}
```

Settings. `PUT` sends `version` and `settings`.

```json
{"version": 1, "settings": {"public": false, "small": false, "insured": true, "officer": "Morgan Fakewell", "officer_phone": "555-0142", "clinic": "Cedar Sample Hospital, 1 Example Road", "insurer": "Sample Mutual", "address": "100 Station Road, Cedar Sample, TX"}, "dispatch": true}
```

## Tests

    TEST_DATABASE_URL=postgres://.../safety_test go test ./...      # drops the schema "safety" there first
    node --test test/model.test.mjs
    SAFETY=... DATABASE_URL=<empty database> node test/e2e.mjs

- **The log, added up twice:** 300 random cases on top of the sample, by the program and by one SQL question. The same numbers came out for both years.
- **Every screen in a browser:** Chromium and WebKit, at desktop and phone size, light and dark, with axe looking for accessibility faults. The first answer to a report gets lost on the way, and the second try makes no second case.
- **With the real `dispatch` program:** its agencies and people arrived.
- **With the real `crew` program:** a report of each of the six kinds came from a phone, once each.

The SQL question found a real mistake, now fixed: days still to come were counted already.

**Not tested:** a real case, OSHA's website, an insurer's form. No lawyer, doctor or safety officer has looked at any of it.

## Choices

- **It sends nothing.** OSHA is called at 1-800-321-6742 or told on its website, and the insurer gets form DWC-1. A person says here that it was done.
- The pages hold what forms 300, 300A and 301 ask, and are not OSHA's own drawings. The rules allow an equal form (1904.29(b)(4)).
- A case keeps its number on the log for good. When it turns out not to belong there, its line is crossed out.
- Every earlier state of a case is kept, and nothing can be deleted. The rules ask for five years (1904.33).
- A doctor's full findings after an exposure stay with the doctor. Only the written opinion belongs here.
- Average people and hours of the year are typed by a person.
- Somebody who had it happen, and anyone who speaks for them, may ask for the log and their own report (1904.35). A manager prints it.
- Dates and duties are those of federal law and Texas. Another state may ask for more.

## Folders

| Folder | What it does |
|---|---|
| `law` | The rules: the log, the days, the steps and their deadlines; no database |
| `sample` | The made-up agency |
| `server`, `web` | The program and its screens |

The sign-in and the serving of files come from `state`, which this part imports. [gate.json](gate.json) is its door in `access`; a test compares it with the code.
