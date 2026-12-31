# State reporting

Keeps an ambulance agency's own data, and sends it with every finished chart to the states the agency reports to. It works by itself. A person fills in the agency's data and the state's sign-in once, and is called when a state refuses something.

**Made-up data only.** Nothing here has ever talked to a real state. The program is **not NEMSIS certified**; what that takes is in [`charting/CERTIFICATION.md`](../charting/CERTIFICATION.md). This folder covers its items 1 (agency data) and 8 (sending), and, for agency data, items 3 (checks), 5 (state setup file) and 6 (a state's own fields).

## Try it

Needs Go 1.26, PostgreSQL 14 or newer, and Python 3 for the official check.

    cd state
    tools/fetch_nemsis.sh                      # the public NEMSIS files, one exact version
    pip install lxml saxonche                  # what the official check runs on
    go build -o state .
    DATABASE_URL=postgres://localhost/state ./state serve -sample

Open <http://127.0.0.1:8098>. `-sample` adds a made-up agency and a made-up state on port 8099. To see charts travel, start [`charting`](../charting) with `-sample-charts` and add `-charting http://127.0.0.1:8090` and `CHARTING_PIN=135791`.

| Command or option | What it does |
|---|---|
| `serve -addr 127.0.0.1:8098` | the program and its screens |
| `-charting URL`, `-charting-user BILL-1` | where finished charts come from. The PIN goes in `CHARTING_PIN` |
| `-dispatch URL` | fills in vehicles and people, and finds runs with no chart. `LM_DISPATCH_KEY` when it is behind the shared sign-in |
| `-settle 10m` | how long after the last change agency data is sent, so that typing does not send ten versions |
| `-home-only` | sends only to addresses on this computer. `LM_TRIAL=1` and `-sample` do the same |
| `-rules EMSDataSet=texas.sch` | adds a state's own rule file to the official check |
| `pretend` | only the made-up state |
| `check FILE...` | checks NEMSIS files of all three kinds |
| `agency ID NAME` | adds an agency by hand. Agencies known to charting and dispatch come by themselves |

`DATABASE_URL`, `ADDR`, `DATA_DIR`, `CHARTING_URL`, `CHARTING_USER`, `DISPATCH_URL` and `LM_NEMSIS_TOOLS` can be set instead of the options. With `LM_ACCESS_KEYS` the program believes only the pass of [`access`](../access). Without it, it answers this computer only.

**Back up `state.key` in the data folder, apart from the database.** It opens the states' passwords. Without it they have to be typed in again. `LM_STATE_KEY` (32 bytes as base64) can take its place.

## What it does

**Agency data.** All 157 fields of the NEMSIS agency file (DEMDataSet 3.5.1). 142 have a box on a page, 3 are written by the program (its name and version), 9 come from the state's setup file and 3 hold the answers to the state's own questions. The short form shows what every state needs, what this state asks for and what is filled in; "Show every field" shows the rest. A mistake is told beside its box. Every saved version is kept, with who, when and what changed.

**Sending.** Every half minute it asks charting what is finished or corrected, and sends it.

- The agency's own data goes first. Charts wait until the state has accepted it.
- A corrected chart goes again by itself, with the same UUID, so that it takes the place of the old one. If nothing the state gets has changed, it stays home.
- Each file is checked before it leaves. One with an error is held and the screen says why.
- A chart whose agency number differs from the agency's own data is held: the state would file it under someone else.
- **Lost answers.** If the answer is lost, the file may have arrived. It is sent again, and a state that has it says so (code -11).
- **A wrong password is tried once.** Then everything for that state stops until a person looks, because trying on would lock the account.
- When a state is down, it waits 30 seconds, then longer each time, up to 15 minutes.
- An older version never goes out after a newer one.
- The first page shows the days a state still allows, one column a day, with what is there, on the way and waiting for a person.
- Months with no runs are listed until a person marks them as reported. The program cannot report them: Texas takes that on its web page.

**What a person still does.** Fills in the agency's data, types in the sign-in, corrects refused charts in charting, reports empty months.

## Texas

Read on 2026-12-30. Check again before going live.

- Charts are due within 90 days of the call ([25 TAC §103.5](https://www.law.cornell.edu/regulations/texas/25-Tex-Admin-Code-SS-103-5)). A month with no runs has to be reported too.
- The [state's web service guide](https://www.dshs.texas.gov/sites/default/files/injury/EMST-Registries/PDF/DSHS-EMSTR-Webservices-TechGuide-3-5-Jan2024.pdf) (January 2024) wants the six-digit DSHS ID as the organization, a token as additional information, and shows version `3.5.0`. Our files are 3.5.1. **Ask DSHS which version its service takes today.**
- The web service account has to be tied to each agency by a business associate agreement that DSHS reviews.
- The guide speaks of Texas's own chart fields. Charting does not have them yet, so Texas may refuse its charts.

## JSON

IDs are text named `agency_id` and `trip_id`. This part has no `claim_id` and handles no money. Dates are `YYYY-MM-DD`, times are RFC 3339. Unknown fields are refused. Errors are `{"code": "...", "error": "words for a person"}`.

With the shared sign-in, reading needs `trips.look`, working `trips.work` or `people.manage`, and changing where to send `people.manage`. The agency's data holds employees' personal details, so even reading it needs the right to work.

Addresses below start with `/api/agencies/{agency_id}`, except the first three.

| Address | Needs | Gives |
|---|---|---|
| `GET /healthz` | nothing | `{"ok": true, "part": "state", "official_check": true}` |
| `GET /api/agencies` | read | `{"agencies": [{"agency_id", "name", "version", "may": {"work", "manage"}}], "you", "official_check", "charting", "dispatch"}` |
| `GET /api/dictionary`, `GET /api/cities?q=galv&state=48` | read | every field with its limits, codes, counties; `{"cities": [{"code", "name", "state", "counties"}]}` |
| `GET /overview` | read | [Overview](#overview) |
| `GET /missing` | read | `{"connected": true, "runs": [{"trip_id", "service_date", "status", "enroute_at", "vehicle_name"}], "more": 0}`: runs in dispatch in the last 90 days with no finished chart |
| `GET /sends?status=&kind=&subject=&place_id=&before=` | read | `{"sends": [Send], "more": false}`, newest first, 100 at a time. `before` is a `send_id` |
| `GET /sends/{send_id}` | read | `{"send": Send, "requests": [{"at", "what", "code", "result", "ms"}]}` |
| `POST /sends/{send_id}/again` | work | the same, back in line. 409 `not_now` when the state has it or a newer version exists |
| `GET /record` | work | [Agency data](#agency-data) |
| `PUT /record` | work | in: `{"version": 3, "record": {}, "note": ""}`. 409 `changed` with the newer `version` and `record` when someone else saved |
| `POST /record/check` | work | in: `{"record": {}}`, out: `{"problems": [Problem]}`. Saves nothing |
| `GET /record/file` | work | the DEMDataSet XML file |
| `POST /record/import` | work | in: a DEMDataSet XML file. Out: `{"agencies": [{"name", "agency_number", "record", "problems"}], "left_out": []}`. Saves nothing |
| `GET /record/fill` | work | people, vehicles, stations, facilities and call signs that charting and dispatch know and the record does not. Saves nothing |
| `GET /record/history`, `GET /record/versions/{version}` | work | `{"versions": [{"version", "at", "by", "note", "changes": ["EMS Agency Name: B, was A"]}]}` |
| `GET /places` | read | `{"places": [Place], "home_only": false}` |
| `POST /places`, `PUT /places/{place_id}` | manage | in and out: [Place](#place) |
| `POST /places/{place_id}/try` | manage | `{"ok": true, "code": 51, "said": "The service answered.", "limit_kb": 20480}`. Sends nothing about a patient |
| `POST /places/{place_id}/resume` | work | Place |
| `PUT /places/{place_id}/empty-months/2026-11` | work | in: `{"note": ""}` |
| `GET /setup`, `POST /setup` | read, manage | what the state asks for. In: its StateDataSet XML file |
| `GET /events` | work | who changed what about sending |

### Agency data

```json
{
  "agency_id": "BAY", "name": "Bayline EMS", "version": 1, "changed_at": "2026-12-30T23:19:44-06:00", "changed_by": "msalinas",
  "record": {
    "dAgency": {
      "dAgency.01": "TX-000101", "dAgency.02": "000101", "dAgency.04": "48",
      "dAgency.AgencyServiceGroup": [{"@UUID": "0c1c…", "dAgency.05": "48", "dAgency.06": ["48201", "48167"], "dAgency.07": [{"@NV": "7701003"}]}]
    },
    "dContact": {"dContact.ContactInfoGroup": [{"dContact.10": [{"value": "281-555-0101", "@PhoneNumberType": "9913009"}]}]}
  },
  "problems": [{"path": "dAgency/dAgency.AgencyServiceGroup[1]/dAgency.06[2]", "field": "dAgency.06", "title": "EMS Agency Service Area County(ies)", "rule": "nemSch_d006", "level": "error", "message": "Harris County is not in AL."}]
}
```

- Names are NEMSIS's own. A part that may repeat is a list. A value is text, or an object when it carries more: `value`, attributes with `@` in front, or `@NV` for why there is no answer (`7701001` not applicable, `7701003` not recorded, `7701005` not reporting).
- `rule` is `structure`, a national rule, or `ours`. Only `error` stops a file.
- A required answer left blank goes out as *not recorded*. The Fire Department ID goes out as *not applicable* for an agency that is not a fire department.
- Groups keep their `@UUID`. One that comes back without it gets its old one when its content or name is the same.

### Place

```json
{
  "place_id": "PLC-3F9A1C22B7D0", "agency_id": "BAY", "state": "48", "name": "Texas EMS registry", "url": "https://state.example.gov/nemsis",
  "username": "WS_SAMPLE", "has_password": true, "organization": "000101", "has_additional_info": false, "schema_version": "3.5.1",
  "active": true, "send_charts": true, "send_agency_data": true, "from_date": "2027-01-01", "days_allowed": 90, "report_empty_months": true,
  "stopped": "", "trouble": "", "trouble_since": null, "rest_until": null, "limit_kb": 20480, "last_ok": "2026-12-30T23:19:44-06:00"
}
```

In: the same without the parts the program writes (`place_id`, `agency_id`, `has_…`, and from `stopped` on), with `password` and `additional_info`. Leave them out to keep what there is. A new address needs the password again. Anything but HTTPS is refused, except to this computer.

### Send

```json
{
  "send_id": 12, "place_id": "PLC-3F9A1C22B7D0", "agency_id": "BAY", "kind": "chart", "subject": "261228-SMPLA1", "version": 26, "service_date": "2026-12-28",
  "status": "refused", "code": -14, "said": "Refused: it breaks a rule.", "receipt": "PS00000012",
  "messages": [{"level": "error", "rule": "nemSch_e007", "text": "When Procedure has a Pertinent Negative, it should have a value.", "fields": ["eProcedures.03"], "location": "/EMSDataSet[1]/…"}],
  "more_messages": 0, "bytes": 18230, "checked": "structure and national rules", "tries": 1,
  "next_at": "2026-12-30T23:20:00-06:00", "made_at": "2026-12-30T23:19:44-06:00", "sent_at": "2026-12-30T23:19:44-06:00", "done_at": "2026-12-30T23:19:45-06:00"
}
```

`kind` is `chart` or `agency`; `subject` is the `trip_id` or `agency_id`; `version` is charting's `last_seq` or the agency data's version. A state's messages can hold details of a patient, so treat them like a chart.

| `status` | Meaning |
|---|---|
| `waiting`, `sending` | in line, or its answer was lost and it goes again |
| `pending` | the state has it and is still working; it is asked again later |
| `accepted`, `already` | the state has it |
| `partly` | the state kept part of it; a person looks |
| `refused`, `too_big` | the state will not take it as it is |
| `held` | not sent, because it breaks a rule |
| `lost` | the state twice said it does not know what became of it |
| `replaced` | a newer version took its place |

### Overview

```json
{
  "agency_id": "BAY", "name": "Bayline EMS", "today": "2026-12-30", "home_only": false,
  "agency_data": {"version": 1, "changed_at": "2026-12-30T23:19:44-06:00", "errors": 0, "warnings": 0},
  "places": [{"place_id": "PLC-3F9A1C22B7D0", "counts": {"accepted": 212, "pending": 3}, "agency_known": true, "months_without_runs": ["2026-11"], "days": [{"date": "2026-12-28", "there": 4, "going": 0, "stuck": 1}]}],
  "attention": [], "charting": {"connected": true, "read_at": "2026-12-30T23:19:56-06:00", "error": ""},
  "due": [{"trip_id": "261002-K7QF2MJ", "run_number": "26-101", "service_date": "2026-10-02", "place_id": "PLC-3F9A1C22B7D0", "days_left": 1, "status": "refused", "why": "Refused: it breaks a rule.", "send_id": 9}]
}
```

Each place also has everything in [Place](#place). `attention` holds Sends that need a person. `due` holds charts with 14 days or less left, and finished charts that charting says are not settled (`not_ready`).

### What it reads from other parts

From charting: `sign-in`, `trips?status=finished&after_seq=`, `trips/{trip_id}/nemsis`. From dispatch: `GET /api/agencies`, `/setup`, `/billing`. It changes nothing in either.

## Tested

    go test ./...                                              # needs TEST_DATABASE_URL for server/
    NEMSIS_REQUIRED=1 go test ./...                            # fails instead of skipping without the official files
    node --test test/model.test.mjs
    DATABASE_URL=... node test/e2e.mjs                         # needs Playwright; BROWSER=webkit for Safari's engine

- **The checks agree with the official ones.** All 345 official sample and test files give the same result here and in the official check: structure for all three kinds, and each of the 17 national agency rules. So do 1,500 files broken at random on every run. One known difference: a picture with letters that are not base64 is refused here, and the official check's library lets it pass.
- **Nothing is lost on the way through JSON.** 42 official agency records go in and come out with the same content.
- **The messages fit the official definition.** 34 messages, both directions, pass the schema in the NEMSIS WSDL.
- **Bad weeks.** Six runs of 400 rounds each with lost requests, lost answers, a busy or forgetful state, charting away, corrections all the while and this program killed in the middle of sending. At the end the state held the newest copy of every chart and of the agency's data, every time.
- **Screens.** 73 checks each in Chromium and WebKit, with the real charting part: all 142 boxes, mistakes, two people at once, a file from another program, a wrong password, phone size and dark. axe finds no accessibility faults in Chromium or WebKit.
- **Size.** With 100,000 charts the first page takes 0.4 seconds, and looking for work 0.1.

**Not tested:** a real state's service, the NEMSIS center's own test server, a file from another vendor's program, and a person who fills in this data for a living.

## Choices made

- **Charts are not copied here.** Only a fingerprint, the state's messages and the trip's number and date are kept. The file is made again from charting when it is sent.
- **The agency's data is kept as JSON with NEMSIS's names**, so a new NEMSIS version is new data, not new code. `tools/gen_dict.py` makes it from the public schemas.
- **National rules for charts run in the official Python check**, because there are hundreds. Without Python the structure is still checked here, and the screen says so for each file.
- **State files are always 3.5.1.** `schema_version` changes only the number in the message.
- **A state's own questions are answered once for the agency**, not for each vehicle or facility.
- **A state's wishes never stop a file**, because the state's own service decides that.
- **Two states at once** work: each gets its own copy, line and deadline.

## For the other parts

- `access`: this part takes the pass under the name `state`. It is not in `gate/parts.json` yet.
- `charting`: its agencies file and this folder both hold the agency's ID and number. When they differ, charts are held here.
- `ops`: needs `CHARTING_URL`, `CHARTING_PIN` and, if there is one, `DISPATCH_URL`. Its data folder holds `state.key`.
