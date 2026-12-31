# Quality

The clinical side of an ambulance agency: is the care good, and does it get better? This part reads every finished chart, works out the 21 national EMS quality measures, picks the charts a person should review, carries what was learned back to the crew, and gives the medical director a report each month.

It is kept apart from billing on purpose. Texas law makes the records of an EMS quality committee confidential (Health and Safety Code 773.095). So this part has its own list of people, its own sign-in and its own tables, and a billing sign-in opens nothing here.

All data in this folder is made up. Nobody in it is real.

## Run it

    DATABASE_URL=postgres://... go run . serve -sample

Then open http://127.0.0.1:8097. The sample is one agency with 13 months of charts and reviews. Everyone's PIN is 246810:

| User ID | Part |
|---|---|
| MD-1 | Medical director: everything |
| QA-1 | Reviewer |
| BAY-105 | Reviewer who also rides, so cannot review their own calls |
| BAY-101, BAY-109 | Crew: messages about their own calls |

For real use, name the first medical director, who adds everyone else on the People page:

    QUALITY_PIN=... DATABASE_URL=... go run . person BAY MD-7 director "Dr. Name"

| Setting | Meaning |
|---|---|
| `DATABASE_URL` | PostgreSQL. This part uses only the schema `quality` |
| `ADDR` or `-addr` | Where to listen; 127.0.0.1:8097 unless said |
| `CHARTING_URL`, `CHARTING_USER`, `CHARTING_PIN` | The `charting` part and its office sign-in. Finished charts come in by themselves |
| `LM_ACCESS_KEYS` | The key file of the shared sign-in (`access`). Without it the program answers this computer only |
| `LM_TIMEZONE` | The agency's time zone; America/Chicago unless said |

Other commands: `quality read AGENCY FILE...` reads NEMSIS 3.5 files from any charting software, and `quality measures FILE...` shows how the charts in a file do and keeps nothing.

## How it works

1. **A chart comes in.** From `charting`, or from a NEMSIS file of any other software. Before anything is kept, the patient's name, address, phone, birth date, Social Security number, payer, pictures and signatures are taken out, also where the crew typed them into the narrative. Age, sex and home county stay. Names of other people in the narrative stay, because nothing in the file says that they are names.
2. **The measures are worked out**, each with the reason in words.
3. **Reasons to review are looked for**: 18 kinds, such as cardiac arrest, a breathing tube, a patient left at home with a reading far from normal, or a child who got medication. The director switches each on or off and sets the share to pick. Charts that miss chosen measures come too, a share by chance, and enough by chance that each crew member has some reviews every month.
4. **A person reviews.** They take a chart, so no two people do the same one. Nobody can review a call they were on. The questions are the director's. A No needs words. "Something to learn" cannot be chosen until the crew was told or a task was made. Only the medical director can finish with "a concern".
5. **The crew hears.** They see the message, the chart and their own numbers, and can answer. They do not see the reviewer's name, the answers, or anybody else's numbers.
6. **The report** shows each measure with its range, 13 months and the goal.

**Nothing says more than the numbers do.** Each percent has its 95 percent range (Wilson). "Lower than usual" appears only when it is not chance: the month lies beyond three standard deviations of the twelve before it (worked out exactly, not by a rule of thumb), or eight months in a row lie on one side. A crew member's line has a mark only by the same test. In 20,000 simulated years with nothing going on, 0.3 percent gave a false mark, and a fall of 28 points was seen in 84 percent.

**What is kept for good:** every version of a chart, every note, and who looked at which chart. The database refuses to change or delete the versions and the record of use.

## The measures

From the National EMS Quality Alliance (NEMSQA): Stroke-01, Hypoglycemia-01, Seizure-02, Asthma-01, Respiratory-01 and -02, Syncope-01, TBI-01, Trauma-01, -03, -04, -08 and -14, Pediatrics-03b, Airway-01, -05 and -18, Safety-01, -02 and -04, and TTR-01. `measure/measures.go` says for each who counts and what they should get.

They were compared, chart by chart, with [nemsqar](https://cran.r-project.org/package=nemsqar) 1.3.0, a program in R that others wrote from the same specifications. `tools/compare` does it again:

    go run ./tools/compare make /tmp/cmp 8000 11
    Rscript tools/compare/nemsqar.R /tmp/cmp
    go run ./tools/compare look /tmp/cmp

On 24,000 random charts with all 21 measures, the two agree or differ for a reason that the tool names for each chart. The same check found one mistake here (the airway confirmation was looked for in the wrong place), which is fixed. Where this part differs on purpose:

| Measure | Here | nemsqar 1.3.0 |
|---|---|---|
| Hypoglycemia-01 | Giving food counts, as the national list says | Has the list and does not use it. Also takes oxygen therapy (57485005) for glucose (4850), because it looks for a code anywhere in the text |
| Asthma-01 | From age 2 | Every age |
| Respiratory-01 | Asthma as J45 counts, which is NEMSIS's own code now | Only J45.901 |
| Respiratory-02 | Newborns under a day are left out | Left out of the children only, not of the whole |
| Trauma-04, Trauma-14 | A child's pressure is a danger sign when it is **below** 70 plus twice the age. Under 110 is one at 65 or older. The codes added for the 2021 triage guide count | Has the child's sign the wrong way round, works out the one for 65 and does not use it, and does not know the new codes |
| Pediatrics-03b | A cream or gas is an exception only when no weight is on the chart | Always |
| Airway-01, Airway-05 | A patient with no age is not taken for a newborn | Left out |
| Airway-18 | A chart with no airway confirmation part is judged by its end-tidal CO2 | Not met |
| Safety-04 | Every child restraint code counts; all procedures are looked at; a child who was not transported does not count | Only "car seat"; only the first procedure; has a slip in one code (3903019) |

End-tidal CO2 sent in kPa or percent is turned into mmHg first.

The measures are only as good as the charts. The report names, for each measure, the fields it looks at that no chart has filled in.

## JSON

Shared rules: `agency_id` and `trip_id` are text. Dates are YYYY-MM-DD. There is no money and no claim here. Every address starts with `/api/agencies/{agency_id}` unless it is shown in full. An error is `{"code": "taken", "error": "Somebody else is reviewing this chart."}` with a matching status.

### Signing in

`POST /api/sign-in`

```json
{"agency_id": "BAY", "user_id": "QA-1", "pin": "246810"}
```

answers with the person and sets a cookie for 12 hours. Five tries a minute for each user ID. `POST /api/sign-out` ends it. Behind the shared sign-in there is no PIN here: the user ID in the pass has to be on this part's list of people.

`GET /api/me`

```json
{"gated": false, "signed_in": true, "agencies": [{"agency_id": "BAY", "name": "Bayline EMS", "may_start": false,
  "person": {"person_id": "P-69FF2C6F0CE675A449", "agency_id": "BAY", "user_id": "QA-1", "name": "Sam Placeholder", "role": "reviewer", "crew_id": "", "active": true}}]}
```

`role` is `director`, `reviewer` or `crew`. `may_start` is true for somebody with `people.manage` in the shared sign-in while the agency has no medical director here: `POST /start` with `{"user_id": "MD-7", "name": "Dr. Name"}` makes the first one.

### Reviews (director and reviewers)

`GET /reviews?status=waiting&reason=&crew=&q=&from=0`: `status` is `waiting`, `mine`, `open`, `director`, `done` or `news` (the crew answered). 50 at a time.

```json
{"more": false, "counts": {"waiting": 9, "open": 0, "director": 0, "done": 723, "mine": 0, "news": 2, "late": 0},
 "reviews": [{"trip_id": "261226-2476", "run_number": "261226-2476", "service_date": "2026-12-26", "unit": "Medic 2", "about": "Hypoglycemia, age 55 years, female", "crew": ["BAY-101", "BAY-102"],
   "status": "waiting", "reasons": [{"code": "refusal", "detail": "Blood sugar 54 and coma score 11; a medication was given"}], "first": true, "due": "2027-01-02", "late": false,
   "person_id": null, "outcome": "", "done_at": null, "news": false, "changed": false}]}
```

| Address | Sends | Does |
|---|---|---|
| `POST /reviews/next` | | Takes the one that comes first: `{"trip_id": "..."}` |
| `GET /reviews/{trip_id}` | | Everything about one, below |
| `POST /reviews/{trip_id}/open`, `/put-back` | | Takes it, or gives it back |
| `PUT /reviews/{trip_id}/answers` | `{"edits": 0, "answers": [{"id": "timing", "text": "Was the treatment given soon enough?", "answer": "no", "note": "9 minutes"}]}` | Keeps the answers. `answer` is `yes`, `no`, `na` or blank. `edits` is the number last seen; if another screen saved since, 409 with the newest |
| `POST /reviews/{trip_id}/notes` | `{"kind": "crew", "body": "..."}` | `crew`: a message to the crew. `team`: only for reviewers |
| `POST /reviews/{trip_id}/send-up` | `{"note": "..."}` | To the medical director |
| `POST /reviews/{trip_id}/finish` | `{"outcome": "learn", "note": ""}` | `good`, `learn`, `concern` (director) or `not_needed` (with a note) |
| `POST /charts/{trip_id}/review` | `{"why": "..."}` | Puts any chart in the queue |

One review has the fields of the list and:

```json
{"mine": true, "own": false, "answers": [], "edits": 0, "sent_up_by": "", "done_by": "",
 "notes": [{"note_id": 7, "at": "2026-12-28T15:02:00Z", "by": "Sam Placeholder", "kind": "crew", "body": "..."}],
 "tasks": [], "questions": [{"id": "timing", "text": "Was the treatment given soon enough?"}],
 "measures": [{"id": "Stroke-01", "met": true, "group": "adult", "why": "A stroke scale is on the chart."}],
 "changes": ["Medication Administered: added Epinephrine"],
 "story": {"age": "76 years", "sex": "male", "times": [{"at": "2026-12-27T07:10:00-06:00", "kind": "time", "text": "On the scene"}],
   "vitals": [{"at": "2026-12-27T07:30:00-06:00", "before": false, "sbp": 112, "dbp": 66, "hr": 99, "rr": 9, "spo2": 94, "etco2": 39, "glucose": null, "gcs": 3, "pain": null}],
   "events": [{"at": "2026-12-27T07:13:00-06:00", "kind": "medication", "text": "Epinephrine 0.1 mg/ml (Epi 1:10,000) 1 mg, Intraosseous (IO)"}]},
 "chart": {"sections": [{"name": "eScene", "title": "Scene", "rows": [{"field": "eScene.06", "label": "Number of Patients at Scene", "value": "Single"}],
   "groups": [{"title": "Vital signs", "time": "2026-12-27T07:30:00-06:00", "rows": []}], "blank": ["Race"]}]}}
```

`own` is true when this person was on the call. `changes` is what changed in the chart since it was looked at.

### Charts, files, follow-up

- `GET /charts?q=&crew=&from=0`: `{"charts": [{"trip_id", "run_number", "service_date", "about", "crew", "unit", "review"}], "more": false}`.
- `POST /files`, with a NEMSIS 3.5 file of care reports as the body, up to 200 MB: `{"new": 12, "changed": 0, "same": 3, "reviews": 4}`. A report with the same number is a new version of that chart.
- `GET /tasks`: `{"tasks": [{"task_id", "trip_id", "run_number", "crew_id", "what", "due", "late", "made_by", "done_at", "done_by", "note"}]}`. `POST /tasks` with `{"trip_id": "", "crew_id": "BAY-101", "what": "...", "due": "2027-01-10"}`. `POST /tasks/{task_id}/done` with `{"note": "..."}`.

### The report

`GET /months` lists the months with charts. `GET /report?month=2026-12` gives:

```json
{"agency": "Bayline EMS", "month": "2026-12", "months": ["2025-12", "...", "2026-12"], "charts": [182, 173],
 "measures": [{"id": "Stroke-01", "title": "Stroke patients checked with a stroke scale", "asks": "...", "unit": "charts", "met": 13, "of": 14, "low": 0.685, "high": 0.987, "signal": "", "goal": 95,
   "months": [{"met": 6, "of": 9}], "usual": {"met": 87, "of": 103}, "adult": {"met": 13, "of": 14}, "child": {"met": 0, "of": 0}, "missing": ["Provider's Secondary Impressions"]}],
 "reviews": {"made": 52, "done": 43, "outcomes": {"good": 34, "learn": 9}, "answered_no": [{"text": "...", "no": 4, "of": 39}], "days": 1.1, "letters": 13},
 "reasons": {"stroke": 14}, "open_tasks": 2, "late_tasks": 0}
```

`signal` is `up`, `down` or blank. `&as=csv` gives a table with `measure,title,month,met,of,percent,range_low,range_high,goal`. It names no patient and no crew member.

`GET /measures/{id}?month=2026-12`: `missed` lists the month's charts that did not meet it. For the medical director, `crew` lists 12 months for each crew member: `{"crew_id", "name", "met", "of", "low", "high", "signal"}`.

### The crew

`GET /mine`: `{"letters": [{"trip_id", "run_number", "service_date", "about", "new", "notes"}], "tasks": [], "numbers": [{"id", "title", "met", "of", "low", "high", "all": {}}]}`. `GET /mine/{trip_id}` gives one call with `notes`, `story` and `chart`. `POST /mine/{trip_id}/reply` with `{"body": "..."}`. A call with no message to its crew cannot be opened.

### Setup (director)

- `GET /settings` (reviewers too) and `PUT /settings` with `{"version": 3, "settings": {"rules": {"arrest": {"on": true, "share": 100, "first": true}}, "missed": ["Stroke-01"], "random": 3, "least": 2, "days": 14, "first_days": 7, "questions": [{"id": "timing", "text": "..."}], "goals": {"Stroke-01": 95}}}`.
- `GET /people`; `POST /people` and `PUT /people/{person_id}` with `{"user_id": "QA-2", "name": "...", "role": "reviewer", "crew_id": "", "active": true, "pin": "..."}`.
- `GET /events?before=&trip_id=`: who did what and who looked at which chart.

`GET /healthz` needs no sign-in: `{"ok": true, "part": "quality"}`.

## Tests

    TEST_DATABASE_URL=postgres://.../quality_test go test ./...      # drops the schema "quality" there first
    node --test test/model.test.mjs
    QUALITY=... CHARTING=... DATABASE_URL=<empty database> node test/e2e.mjs

- **Measures:** one plain example of each, met and not met; the comparison above; 2,000 random charts written to NEMSIS and read back the same.
- **Identity:** NEMSIS's own full test files and random charts: no name, address, phone, birth date or number of the patient is left, and the server test searches every table for the name.
- **Numbers:** the ranges and chances agree with R to nine places. The report agrees with a second count by hand over 700 charts and 13 months.
- **People:** every address against every role, another agency, no sign-in, and a manager of the shared sign-in. Three people taking 30 charts at once get each once.
- **Every screen in a browser:** Chromium and WebKit, at desktop and phone size, light and dark, with axe looking for accessibility faults. The program is stopped while somebody types, and nothing is lost.
- **Size:** with 104,000 charts and 30,000 reviews, the report takes 0.4 seconds, one measure 0.2, and the queue 0.04.

**Not tested:** real charts, a real medical director or crew, a real phone. No clinician has looked at the reasons, the questions or the marks on the strip. NEMSQA has not certified anything here.

## Choices

- The 21 measures are the 2021 set that nemsqar also has. The newer airway set of 2024 (Airway-20 to -24) and California's own measures are not here.
- Any chart counts for the month of its call, also when it is finished or corrected later. So an old month's report can still change a little.
- A crew shares each result, because a chart does not say which of the two should have done what.
- Marks on the strip (such as a pulse over 125) are for grown patients only. A child's normal readings change with age.
- The first "usual" needs 6 months and 30 charts. Until then the report says that there is too little to tell.
- A sign-in lasts 12 hours. On the crew's screen a reviewer is "Quality reviewer", not a name.
- The reasons and questions a new agency starts with are a starting point. The medical director decides.

## Folders

| Folder | What it does |
|---|---|
| `measure` | Reads the facts from a chart; the measures; the reasons to review |
| `stats` | Ranges and signals |
| `chart` | Takes out who the patient is; the chart in words; the call in order of time |
| `sample` | Made-up charts, likely ones and wild ones |
| `server`, `web` | The program and its screens |
| `tools/compare` | The comparison with nemsqar |

The NEMSIS dictionary, the reading of files and the reading from `charting` come from the `state` folder, which this part imports.
