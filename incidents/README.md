# Incidents

Complaints, and things that went wrong with a patient, a vehicle or a device: who has to be told by when, what was found out, what changes now, and the answer to whoever complained. Anyone who works in dispatch reports in a few words, with or without their name. Managers, and the reviewers whom the setup names, see the open ones in a list, the most urgent first.

Injuries of the crews themselves belong in `safety`, and lost or shown patient data in `privacy`.

All data in this folder is made up. Nobody and nothing in it is real.

## Run it

    DATABASE_URL=postgres://... go run . serve -sample

Then open http://127.0.0.1:8088. The sample is one agency with 9 people, 4 vehicles and a year of incidents, 4 of them open.

| Setting | Meaning |
|---|---|
| `DATABASE_URL` | PostgreSQL. This part uses only the schema `incidents` |
| `ADDR` or `-addr` | Where to listen; 127.0.0.1:8088 unless said |
| `DISPATCH_URL`, `LM_DISPATCH_KEY` | The `dispatch` part. Agencies, people and vehicles come from there, every minute |
| `LM_TIMEZONE` | America/Chicago unless said. For agencies without a time zone of their own |
| `LM_INCIDENTS_KEY` | The key of the crew program, whose phones report from the road. Without it, and without the shared sign-in, only this computer can ask |
| `LM_ACCESS_KEYS` | The shared sign-in. Without it, only this computer can open the program |

It changes nothing in dispatch. Begin in the setup: who may look into incidents, who signs letters, and the state's statement on where to complain.

## Who may do what

| Permission | Allows |
|---|---|
| `dispatch.look`, `dispatch.work` | Report, and see what to do next. Nothing of what became of it |
| The same, and named as a reviewer in the setup | Open incidents and work on them, such as the medical director |
| `people.manage` | That, the setup and the record of use |

**Nobody looks into their own.** Whoever is listed as having been there cannot open it, whatever they may do otherwise. They see that there is one, its number and its deadlines, and no words of anybody.

**Without a name:** the report then says "Somebody who works here", in the incident and in the record of use. The shared sign-in may still note that somebody was on the page.

## Who has to be told by when

Each step on the screen says why it is there, and whether a law gives its time or the agency's own goal.

| What | When | Rule |
|---|---|---|
| A child may be abused or neglected | Whoever suspects it calls 1-800-252-5400 within 24 hours, themselves | Texas Family Code 261.101(b), since June 2025 |
| Somebody of 65 or more, or with a disability | They call at once. The clock says 1 hour | Texas Human Resources Code 48.051 |
| A crash that hurt or killed somebody | The state's EMS office, 1 business day | 25 TAC 157.11(n)(30) |
| A crash with damage, or with a patient aboard | The same, 5 business days | 157.11(n)(29) |
| Another vehicle takes the place of one | The same, 5 business days | 157.11(f)(1) |
| A device may have had a part in a death | The FDA and the maker, 10 work days, form 3500A | 21 CFR 803.30(a)(1) |
| A device may have had a part in a serious injury | The maker, 10 work days | 803.30(a)(2) |
| A year with such a report | The FDA by January 1, form 3419 | 803.33 |
| Somebody asks where else to complain | The state's statement, in writing. The rule gives no time | 25 TAC 157.11(u)(1) |
| The state wants to know what was found | The day that the state names | 157.11(u)(5) |
| Keep the device as it is; keep recordings; tell the medical director and the insurer | 1 hour to 1 business day, goals of this program | none |
| Say that a complaint has arrived, find out, answer | Goals from the setup: 3 business days, 14 and 30 days unless changed | A system for complaints is asked for, without times (157.11(n)(2)(B)) |

Ambulance services count as device user facilities (21 CFR 803.3). Business days leave out weekends and federal holidays.

An incident can be closed when every step is done or somebody said why it was not needed, the findings are written, and it is said whether it happened as reported. A thank-you needs none of that. What is to be changed becomes a step with a person and a day.

**The quality committee:** the records of an EMS provider's quality committee are confidential in Texas, and records of the regular course of business are not (Health and Safety Code 773.095). Which of the two a page here is, a lawyer has to say. With the box in the setup marked, prints say that they were made for the committee.

## JSON

IDs are text. Dates are `YYYY-MM-DD`, and none is `""`. Moments are in RFC 3339, and none is `null`. An address below starts with `/api/agencies/{agency_id}` unless it is written in full. A refusal is `{"code": "no_words", "error": "Say in a few words what happened."}` with status 400, 403, 404, 409 or 413. Unknown fields are refused. There is no money in this part.

| Address | What |
|---|---|
| `GET /healthz` | `{"ok": true, "part": "incidents"}` |
| `GET /api/agencies` | The agencies this person may see, with `may_manage`, `may_review`, `zone` and `today` |
| `POST /api/agencies` | `{"agency_id": "AGY-CEDAR", "name": "Cedar Fork EMS (sample)", "timezone": "America/Chicago"}` |
| `POST /api/v1/reports?agency_id=AGY-CEDAR` | For the crew program: a report as below, with the `staff_id` of whoever made it. Answers `{"case_id": "INC-1"}`. The key is the password of a Basic sign-in |
| `GET /lists` | People, vehicles and every list to choose from, each as `{"key": "talk", "name": "People did not understand each other"}`: `staff`, `vehicles`, `kinds`, `harm`, `roles`, `outcomes`, `causes`; and `hotline` |
| `POST /reports` | below. The same `report_id` from the same person makes no second one |
| `GET /today` | `due`: every open step, the soonest first. `open`: the open incidents. `trouble`: why dispatch does not answer |
| `GET /cases?year=2026` | The incidents of a year |
| `GET /cases/{id}` | One, with `files`, `settings` and what it said `before` each change |
| `PUT /cases/{id}` | below |
| `POST /cases/{id}/close` | `{}`. 409 while a step is open or nothing is found |
| `POST /cases/{id}/reopen` | `{}` |
| `POST /cases/{id}/files?name=letter.pdf` | The file itself: a PDF, JPEG, PNG or WebP up to 10 MB. Answers `{"file_id": "FIL-1"}` |
| `GET /files/{id}` | The file |
| `POST /steps/{of}/{step}` | below. `of` is an incident, or a year for the FDA's yearly report |
| `POST /steps/{of}/{step}/undo` | `{}` |
| `GET /trends?from=2026-01-01&to=2026-12-31` | below |
| `POST /people` | `{"staff_id": "", "name": "Office Person", "job": "Office"}`. Answers `{"staff_id": "STF-1"}` |
| `GET /settings` and `PUT /settings` | below |
| `GET /events?before=0` | Who changed what, 200 at a time, newest first |

A report. Only `kind`, `at` and `happened` are needed. `kind` is `complaint`, `patient`, `device`, `vehicle`, `abuse`, `property`, `other` or `praise`. For `abuse`, `victim` is `child` or `adult`.

```json
{"report_id": "7d1c", "unnamed": false, "facts": {"kind": "complaint", "at": "2026-12-30T14:10:00-06:00", "wants_answer": true}, "form": {"happened": "The driver played loud music", "vehicle_id": "VEH-203", "staff_ids": ["CRW-CEDAR-05"], "from": {"role": "family", "name": "Jordan Sampleson", "contact": "555-0142"}}}
```

Its answer. `now` holds the steps that count by the hour.

```json
{"case_id": "INC-1", "number": 30, "now": [{"title": "Take the device out of use, and keep it as it is", "due_at": "2026-12-30T15:10:00-06:00", "why": "..."}]}
```

An incident is changed whole. `version` is the one you read; 409 `changed` when somebody else saved first. `harm` is `none`, `minor`, `serious`, `death` or `""` while nobody knows. `outcome` is `yes`, `partly`, `no`, `unknown` or `""`. An action without `action_id` gets one.

```json
{"version": 1,
 "facts": {"kind": "complaint", "at": "2026-12-30T14:10:00-06:00", "known_at": "2026-12-30T15:00:00-06:00", "harm": "none", "device": false, "injured": false, "damaged": false, "replaced_at": null, "victim": "", "suspected_at": null, "wants_answer": true, "wants_statement": false, "state_by": ""},
 "form": {"happened": "The driver played loud music", "where": "", "trip_id": "", "patient_name": "", "vehicle_id": "VEH-203", "staff_ids": ["CRW-CEDAR-05"], "device": {"name": "", "maker": "", "model": "", "serial": ""}, "from": {"role": "family", "name": "Jordan Sampleson", "contact": "555-0142"}},
 "review": {"findings": "The radio was on. Both say so.", "outcome": "yes", "causes": ["manner"], "actions": [{"action_id": "", "what": "No radio with a patient aboard", "who": "Robin Sample", "by_date": "2027-01-15"}], "answer": "Dear Jordan Sampleson, ..."}}
```

It comes back with these as well. `rule` says that a law gives the time.

```json
{"case_id": "INC-1", "number": 30, "happened_on": "2026-12-30", "version": 2, "by": "HR-1", "at": "2026-12-30T15:00:00-06:00", "closed": false, "steps": [{"step": "answer", "title": "Answer whoever complained", "due_at": "2027-01-29T23:59:00-06:00", "to_the_hour": false, "rule": false, "why": "...", "who": "", "done_at": null, "needed": true, "note": "", "by": ""}]}
```

A step that was done, or that nobody needed. Without `done_at` it is now.

```json
{"done_at": "2026-12-31T09:00:00-06:00", "needed": false, "note": "Told them on the phone"}
```

`GET /trends`. `harmed` counts serious harm and deaths. `middle_days` is how long half of the answers took. A complaint counts as answered in time by the goal that the setup has now. `causes` and `vehicles` look like `kinds`.

```json
{"from": "2026-01-01", "to": "2026-12-31", "cases": 29, "months": [{"month": "2026-01", "count": 3, "praise": 0}], "kinds": [{"key": "device", "name": "A device failed, or may have harmed somebody", "count": 6, "harmed": 1}], "causes": [], "vehicles": [], "answered": 8, "answered_in_time": 6, "middle_days": 30}
```

Settings. `PUT` sends `version` and `settings`.

```json
{"version": 1, "settings": {"thank_days": 3, "answer_days": 30, "review_days": 14, "reviewers": [{"user_id": "MD-1", "name": "Dr. Robin Fakewell"}], "statement": "...", "signs": "Robin Sample, Director", "address": "100 Station Road, Cedar Sample, TX", "committee": true}, "dispatch": true}
```

## Tests

    TEST_DATABASE_URL=postgres://.../incidents_test go test ./...      # drops the schema "incidents" there first
    node --test test/model.test.mjs
    INCIDENTS=... DATABASE_URL=<empty database> node test/e2e.mjs

- **Counted twice:** 200 random incidents on top of the sample, by the program and by SQL. The same numbers for kinds, harm, causes, vehicles and months.
- **Who may see what:** somebody who may only report, a reviewer, a manager, and a manager who was part of it, at every address.
- **Every screen in a browser:** Chromium and WebKit, at desktop and phone size, light and dark, with axe looking for accessibility faults. The first answer to a report gets lost on the way, and the second try makes no second incident.
- **With the real `dispatch` program:** 27 people and 6 vehicles of one sample agency arrived, 45 and 10 of the other. `ops test incidents` passes.
- **With the real `crew` program:** a report of each of the eight kinds came from a phone, once each. The one without a name had none.
- **Behind the real sign-in**, in a scratch copy of `access`: it opens, says how many steps wait, and answers nobody who goes around the gate.

**Not tested:** a real complaint, the state's or the FDA's forms and websites. No lawyer, medical director or insurer has looked at any of it.

## Choices

- **It sends nothing.** People call the state, the FDA and the insurer, and say here that it was done.
- **It writes no findings and no letters.** A letter begins with the name and ends with who signs, and a person writes what is between.
- Steps follow the facts. When harm turns out to be serious, the steps for it appear, and their times count from when the agency heard of it.
- Every earlier state is kept, and nothing can be deleted.
- Where no law gives a time, the program says so instead of making one up as a duty.
- The rules are those of Texas and the federal ones. Another state has its own.

## Folders

| Folder | What it does |
|---|---|
| `law` | Which steps, and their deadlines; no database |
| `sample` | The made-up agency |
| `server`, `web` | The program and its screens |

The sign-in and the serving of files come from `state`, which this part imports. [gate.json](gate.json) is its door in `access`; a test compares it with the code.
