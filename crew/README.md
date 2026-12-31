# Crew

The phone app for ambulance crews, and one desk page where a dispatcher sees what crews report. It works on top of `dispatch` through its JSON interface, and opens charts in `charting`.

**Made-up data only. Texts and push messages are in test mode:** they are written to a table, and this program has no code that can send one. Read [Before real crews](#before-real-crews).

## Try it

Needs Go 1.26 or later and PostgreSQL 16 or later. Start `dispatch` with its sample data first, then:

    cd crew
    export DATABASE_URL=postgres://...        # its own tables go in the schema "crew"
    go run . -sample -dispatch http://127.0.0.1:8090 -charting http://127.0.0.1:8080

- Crew app: http://127.0.0.1:8095, staff ID `CRW-CEDAR-01`, PIN `246810`
- Crew desk: http://127.0.0.1:8095/desk, staff ID `DSP-CEDAR-1`, same PIN

`-sample` lets every made-up person in with that PIN. Without it, each person needs one: `echo 583920 | crew setpin CRW-CEDAR-01`.

| Setting | What it is |
|---|---|
| `DATABASE_URL` | PostgreSQL |
| `-addr`, or `ADDR` | Where to listen, `127.0.0.1:8095` |
| `-dispatch`, or `DISPATCH_URL` | Address of `dispatch`, `http://127.0.0.1:8090` |
| `LM_DISPATCH_KEY` | The same long random text `dispatch` has, once `dispatch` stands behind the shared sign-in |
| `-charting`, or `CHARTING_URL` | Address of `charting`. Without it, no chart button |
| `-protocols`, or `PROTOCOLS_URL` | Address of [`protocols`](../protocols). Without it, no book on the phones |
| `LM_PROTOCOLS_KEY` | The same long random text `protocols` has |
| `-safety`, or `SAFETY_URL`, with `LM_SAFETY_KEY` | [`safety`](../safety) takes reports of injuries and exposures from the phones |
| `-incidents`, or `INCIDENTS_URL`, with `LM_INCIDENTS_KEY` | [`incidents`](../incidents) takes reports of what else went wrong |
| `-every` | How often to ask dispatch for news, `4s` |
| `-tls-cert`, `-tls-key` | HTTPS. **Real phones need it**: without HTTPS a browser gives no location, no camera and no offline copy |
| `-access`, `LM_ACCESS_KEY` | The shared sign-in part and the key from `access service-key crew` |
| `-sample` | Made-up people with one PIN |
| `LM_TRIAL=1` | A trial on a copy of the data. Nothing is passed on to `dispatch` |

`GET /healthz` answers 200 when the database works. `ops` needs no settings for this part. To try it there with made-up people, add `"crew": {"processes": [{"package": ".", "args": ["-addr", "{addr}"], "localArgs": ["-sample"], "health": "/healthz"}]}` to its `parts.json`.

## What a crew sees

- **Now:** the shift, then the trip: stops, directions, patient needs, arrival time, and one large button for the next step: Driving, Arrived, Patient loaded, At drop-off, Clear.
- **A press can be taken back for 6 seconds.** It is saved on the phone at once, so a dead battery does not lose it.
- **Odometer** at Patient loaded and At drop-off, with big number keys. A reading that goes backwards or jumps is questioned. "It really says this" sends it, and the desk sees the doubt.
- **The chart** for the trip is one touch away from the moment Driving is pressed.
- **Protocols:** the medical director's book, on the phone with its PDFs, so it opens with no signal. Any word finds a page. Steps for a higher level than the reader's are paler. What somebody still has to read stands on top, and their confirmation goes back to `protocols` with the time they gave it. A version that begins next week changes on that day by itself, also on a phone that has been without a signal since.
- **Reports:** a needle stick, a hurt back, a crash, a complaint, a worry about a child. The phone says at once what comes first, such as where to go after a needle, whom to call, or that they call the state themselves, also with no signal. The report goes to `safety` or `incidents`. Those can leave the name out: then vehicle, trip and partner are left out too, and nothing in the two programs leads from one to the other except the time.
- **Emergency** is held for 2 seconds. It goes out before anything else and is tried every 2 seconds. After a minute with no answer, or with no signal, the phone says to call 911 or use the radio.
- **An emergency trip** fills the screen of every phone on the unit, with a siren, until someone touches Got it.
- Clock in and out, a 15-point vehicle check with photos, breakdowns, sick calls, open shifts, and messages.

What a dispatcher sees on the desk: emergencies with a siren until someone takes them, everything waiting for a decision, who is clocked in, where each unit is and when it gets there, and messages. **Yes** on a breakdown, a sick call or an open shift makes the change in dispatch under that dispatcher's name.

## Rules it keeps

- **No step is lost or repeated.** Every entry has its own ID, is on the phone's disk before the button changes, and stays there until the server has it. The server keeps every entry exactly as sent, and its table refuses changes and deletes. Before each step goes to dispatch, the server asks dispatch where the trip is.
- **In order.** A phone sends its entries in the order they were made. Only an emergency jumps the line.
- **Two phones on one trip:** the first to report a step counts. The desk is told when the times differ by more than 5 minutes or the readings differ.
- **Wrong clocks.** The phone learns how wrong its clock is each time it reaches the server, and corrects entries made before it knew.
- **Never typing while moving.** Above 5 miles an hour the keyboard and number keys go away. "At drop-off" waits for a stop. "Patient loaded" can go without a reading. A partner can touch "I am not driving".
- **Location only while clocked in.** The phone stops looking when the person clocks out, the server throws away anything outside the shift, and positions are deleted after 7 days.
- **Patient details** are never in a text or a notification. They are covered after 2 minutes without a touch, need the PIN after a restart or 30 minutes away, show from one hour before the shift, and leave the phone when the trip is clear. Directions carry only a position, never a name.
- **Who saw what:** each person who was shown a trip's patient details is written down before the answer goes out, and passed to `access`.
- **When `safety` or `incidents` is away**, reports wait here and go out later. A report that they do not take is told to the desk, without its words.
- **When `protocols` is away**, phones keep the book they have, and this server keeps the confirmations.
- **When `dispatch` is away**, phones keep the last trips and this server keeps the steps until it is back.

## Inputs and outputs

IDs are text. Dates are `YYYY-MM-DD`. Times carry an offset. Odometer readings are whole tenths of a mile, so `451339` is 45,133.9 miles. Every call but `hello` and `sign-in` needs `Authorization: Bearer <token>`. Errors look like this, with 400, 401, 403, 404, 409, 413, 429, 502 or 503:

```json
{"error": {"code": "wait", "message": "Too many tries. Wait one minute."}}
```

### GET /api/v1/hello

```json
{"app": "loaded-mile-crew", "sample": true, "server_time": "2027-03-01T15:00:00Z"}
```

### POST /api/v1/sign-in

```json
{"staff_id": "CRW-CEDAR-01", "pin": "246810", "phone_id": "0b9f0c0e-6a55-4d0e-9d39-0d8f7a9f3c11"}
```

```json
{"token": "k3v...", "user": {"agency_id": "AGY-CEDAR", "staff_id": "CRW-CEDAR-01", "name": "Emery Testwood", "role": "crew", "cert": "EMT"}, "server_time": "2027-03-01T15:00:00Z"}
```

`role` is `crew` or `dispatcher`. Five tries a minute for each person. A session ends after 30 days without use. `POST /api/v1/sign-out` ends it.

### POST /api/v1/sync (crew)

The only call a phone needs. It may send the same entries any number of times.

```json
{
  "phone_id": "0b9f0c0e-6a55-4d0e-9d39-0d8f7a9f3c11",
  "shift_id": "SHF-000012",
  "actions": [
    {"action_id": "5f0c...", "n": 41, "kind": "step", "at": "2027-03-01T15:04:10Z", "phone_at": "2027-03-01T17:31:02Z",
     "body": {"trip_id": "TRP-ABCDEFGHJKLM", "shift_id": "SHF-000012", "step": "transporting", "odometer_tenths": 451339, "odometer_note": ""}}
  ],
  "positions": [{"at": "2027-03-01T15:04:00Z", "lat": 31.45, "lon": -98.2, "speed_mph": 34}]
}
```

```json
{
  "server_time": "2027-03-01T15:04:11Z",
  "results": [{"action_id": "5f0c...", "state": "taken"}],
  "day": {
    "me": {"agency_id": "AGY-CEDAR", "staff_id": "CRW-CEDAR-01", "name": "Emery Testwood", "role": "crew", "cert": "EMT"},
    "agency": {"agency_id": "AGY-CEDAR", "name": "Cedar Fork EMS (sample)", "timezone": "America/Chicago"},
    "dispatch_ok": true,
    "shift": {"shift_id": "SHF-000012", "vehicle_id": "VEH-CEDAR-03", "vehicle_name": "Basic-3", "vehicle_out": false, "dropped": false, "start_at": "2027-03-01T09:00:00-06:00", "end_at": "2027-03-01T21:00:00-06:00",
      "partners": [{"staff_id": "CRW-CEDAR-02", "name": "Marlow Placeholt", "cert": "EMT"}], "odometer_tenths": 451339, "in_at": "2027-03-01T08:58:00-06:00", "out_at": null, "checked_by": "Emery Testwood"},
    "trips": [{"trip_id": "TRP-ABCDEFGHJKLM", "emergency": false, "must_answer": false, "level": "BLS", "pickup_at": "2027-03-01T10:15:00-06:00", "appointment_at": "2027-03-01T11:15:00-06:00", "will_call": false,
      "patient_name": "Finley Samplin", "weight_lb": 204, "reason": "Dialysis three times a week", "needs": "Bed-confined",
      "pickup": {"name": "Residence 7", "lat": 31.41, "lon": -98.22}, "dropoff": {"name": "Riverbend Kidney Center", "lat": 31.47, "lon": -98.17},
      "miles_estimated_tenths": 72, "status": "on_scene", "late_minutes": 0, "arrive_at": "2027-03-01T09:25:00-06:00",
      "steps": [{"trip_id": "TRP-ABCDEFGHJKLM", "shift_id": "SHF-000012", "step": "enroute", "at": "2027-03-01T09:00:00-06:00", "staff_id": "CRW-CEDAR-01", "odometer_tenths": null, "state": "sent", "detail": "", "sent_at": "2027-03-01T09:00:07-06:00"}], "hidden": false}],
    "next_shifts": [], "open_shifts": [{"shift_id": "SHF-000044", "vehicle_name": "Van-6", "level": "WC", "service_date": "2027-03-04", "start_at": "2027-03-04T05:00:00-06:00", "end_at": "2027-03-04T17:00:00-06:00", "with": [], "asked": "waiting"}],
    "messages": [{"message_id": 7, "staff_id": "CRW-CEDAR-01", "from_name": "Indigo Placeholt", "at": "2027-03-01T09:01:00-06:00", "text": "Use the east entrance", "read_at": null}],
    "emergency": null, "partner_emergency": null,
    "notices": [], "check_items": [{"key": "tires", "label": "Tires and wheels", "must": true}],
    "chart_url": "https://charting.example", "book": "9f2c41d07a5e33b1", "answer_within_seconds": 60,
    "report_to": ["safety", "incidents"], "care": {"clinic": "Cedar Sample Hospital, 1 Example Road", "officer": "Morgan Fakewell", "officer_phone": "555-0142"}
  }
}
```

`state` of a result is `taken`, `already` or `refused`. A refused entry is kept too, and the desk sees it with the reason. Up to 500 actions and 5,000 positions a call.

| `kind` | `body` |
|---|---|
| `step` | `trip_id`, `shift_id`, `step` (`enroute`, `on_scene`, `transporting`, `arrived`, `completed`), `odometer_tenths` or null, `odometer_note` (empty, `unreadable`, `moving`, `checked`) |
| `clock_in`, `clock_out` | `shift_id` |
| `got_it` | `trip_id`, `shift_id`: an emergency trip was seen |
| `check` | `shift_id`, `vehicle_id`, `odometer_tenths`, `items` of `{"key", "state", "note"}` with `state` `ok`, `problem` or `not_fitted`, `photo_ids` |
| `breakdown` | `shift_id`, `trip_id`, `what`, `can_drive`, `patient_aboard`, `odometer_tenths`, `lat`, `lon`, `photo_ids` |
| `sick`, `shift_request` | `shift_id` |
| `message` | `text`, up to 1,000 characters |
| `read` | `up_to`: the last `message_id` seen |
| `emergency` | `shift_id`, `trip_id`, `lat`, `lon`. Its `action_id` becomes the `emergency_id` |
| `emergency_over` | `emergency_id` |
| `read_page` | `version_id`, `answers`: a page of the protocols was read. `answers` are the numbers of the answers chosen, from 0 |
| `report` | `part`: `safety` or `incidents`. `kind`, `happened`, `where`, `happened_at`. `staff_id`: to whom it happened, the reporter or their partner (`safety`). `blood` for `sharps`, `victim` (`child`, `adult`) for `abuse`, `injured` and `damaged` for `vehicle`, `unnamed`, `shift_id`, `trip_id`. The words are erased here once the other part has them, and the list of entries never holds them |

### PUT /api/v1/photos/{photo_id} (crew)

The body is a JPEG, up to 8 MB. The phone makes it smaller first, which also drops the place and time hidden in the file. Answers `{"ok": true}`. A dispatcher of the same agency reads it with `GET`.

### GET /api/v1/book (crew)

A phone asks for it when `book` in its day is not the `tag` it has. `tag` changes with every new version and every day. `version` counts now; `next` is signed and counts from a later day. `read_by` is empty when this person need not read it.

```json
{"tag": "9f2c41d07a5e33b1", "day": "2027-03-01", "pages": [{"doc_id": "DOC-1", "kind": "protocol", "section": "3.1", "title": "Chest pain", "levels": ["emt"], "last_day": "", "version": {"version_id": "VER-1", "number": 2, "text": "1. Rest.", "questions": [{"ask": "Oxygen for everybody?", "options": ["Yes", "Only when the level is low"], "right": 1}], "from_date": "2027-02-20", "change": "Less oxygen", "must_read": true, "signed_name": "Dr. Robin Fakewell", "file": ""}, "next": null, "read_at": null, "read_by": "2027-03-14"}]}
```

404 `no_book` without a `protocols` part, 503 `book_away` while it does not answer. `GET /api/v1/book/files/{version_id}` gives the PDF of a version.

### GET /api/v1/desk (dispatcher)

```json
{
  "me": {"agency_id": "AGY-CEDAR", "staff_id": "DSP-CEDAR-1", "name": "Indigo Placeholt", "role": "dispatcher"},
  "agency": {"agency_id": "AGY-CEDAR", "name": "Cedar Fork EMS (sample)", "timezone": "America/Chicago"},
  "now": "2027-03-01T15:05:00Z", "dispatch_ok": true, "dispatch_at": "2027-03-01T15:04:58Z",
  "emergencies": [{"emergency_id": "9a1e...", "staff_id": "CRW-CEDAR-01", "name": "Emery Testwood", "shift_id": "SHF-000012", "vehicle_name": "Basic-3", "at": "2027-03-01T15:04:40Z", "received_at": "2027-03-01T15:04:41Z", "lat": 31.45, "lon": -98.2, "acked_by": "", "acked_at": null, "ended_at": null, "unanswered": false}],
  "items": [{"item_id": 12, "agency_id": "AGY-CEDAR", "kind": "breakdown", "urgent": true, "staff_id": "CRW-CEDAR-01", "shift_id": "SHF-000012", "vehicle_id": "VEH-CEDAR-03", "trip_id": "", "message": "Basic-3 has broken down: Flat tire.", "detail": {"what": "Flat tire", "can_drive": false}, "opened_at": "2027-03-01T15:03:00Z", "closed_at": null, "closed_by": null, "decision": null, "note": null}],
  "units": [{"shift_id": "SHF-000012", "vehicle_name": "Basic-3", "start_at": "2027-03-01T09:00:00-06:00", "end_at": "2027-03-01T21:00:00-06:00", "checked": true, "crew": [{"staff_id": "CRW-CEDAR-01", "name": "Emery Testwood", "cert": "EMT", "in_at": "2027-03-01T14:58:00Z", "out_at": null}], "live": null, "doing": "Driving, Residence 7"}],
  "threads": [{"staff_id": "CRW-CEDAR-01", "name": "Emery Testwood", "unread": 0, "messages": []}],
  "test_texts": [{"to_name": "Emery Testwood", "at": "2027-03-01T15:01:00Z", "text": "New message from dispatch. Open the crew app."}]
}
```

`kind` of an item: `breakdown`, `sick`, `shift_request`, `check`, `step` (dispatch does not have a step), `two_times`, `odometer`, `unanswered`, `clock`, `not_accepted`.

| Dispatcher call | Body | What it does |
|---|---|---|
| `POST /api/v1/desk/emergencies/{emergency_id}/answer` | none | "I have it". 409 if someone else was first |
| `POST /api/v1/desk/items/{item_id}` | `{"yes": true, "note": ""}` | Decides. 409 with dispatch's reason if dispatch says no, 502 if dispatch is away. Then nothing changed |
| `POST /api/v1/desk/messages` | `{"staff_id": "CRW-CEDAR-01", "text": "Use the east entrance"}` | Writes to one crew member |
| `POST /api/v1/desk/messages/read` | `{"staff_id": "CRW-CEDAR-01"}` | Marks their messages read |

### For other parts (dispatcher)

`GET /api/v1/trips/{trip_id}/times` gives **the time each step really happened** and the crew's own readings. Dispatch's times are when it heard of a step, which is later after a lost signal.

```json
{"agency_id": "AGY-CEDAR", "trip_id": "TRP-ABCDEFGHJKLM", "steps": [{"trip_id": "TRP-ABCDEFGHJKLM", "shift_id": "SHF-000012", "step": "transporting", "at": "2027-03-01T09:24:10-06:00", "staff_id": "CRW-CEDAR-01", "odometer_tenths": 451339, "state": "sent", "detail": "", "sent_at": "2027-03-01T11:02:44-06:00"}]}
```

`GET /api/v1/vehicle-log?after=0` is for a program such as `fleet`, not a person. It needs the key in `LM_CREW_KEY`, sent as the password of HTTP Basic sign-in. Without that setting nobody gets it, except with `-sample`, where everybody is made up. It gives finished checks and breakdowns, 500 at a time, and each vehicle's newest odometer reading:

```json
{"notes": [{"seq": 41, "note_id": "5b0e...", "kind": "check", "agency_id": "AGY-CEDAR", "vehicle_id": "VEH-CEDAR-03", "staff_id": "CRW-CEDAR-01", "at": "2027-03-01T08:59:00-06:00", "odometer_tenths": 451339,
   "items": [{"key": "tires", "label": "Tires and wheels", "must": true, "state": "problem", "note": "Bald, left front"}], "what": "", "can_drive": false, "photo_ids": []}],
 "odometers": [{"agency_id": "AGY-CEDAR", "vehicle_id": "VEH-CEDAR-03", "odometer_tenths": 451339, "at": "2027-03-01T08:59:00-06:00"}]}
```

`GET /api/v1/time-log?from=2027-03-01T00:00:00-06:00&to=2027-03-15T00:00:00-06:00` is for a program such as `hours`, with the same key. It gives everyone's clock on every shift in that time, up to 62 days, and when each crew was busy with a trip: from the moment they were told to their last step.

```json
{"clocks": [{"agency_id": "AGY-CEDAR", "staff_id": "CRW-CEDAR-01", "shift_id": "SHF-000012", "in_at": "2027-03-01T08:58:00-06:00", "out_at": null}],
 "calls": [{"agency_id": "AGY-CEDAR", "shift_id": "SHF-000012", "trip_id": "TRP-ABCDEFGHJKLM", "from_at": "2027-03-01T09:02:10-06:00", "to_at": "2027-03-01T10:31:00-06:00"}]}
```

`GET /api/v1/live` gives positions and arrival times. The estimate is dispatch's own formula from where the vehicle really is, times how this agency's last 60 loaded drives compared with it.

```json
{"agency_id": "AGY-CEDAR", "units": [{"shift_id": "SHF-000012", "vehicle_name": "Basic-3", "at": "2027-03-01T15:04:00Z", "lat": 31.45, "lon": -98.2, "speed_mph": 34, "trip_id": "TRP-ABCDEFGHJKLM", "heading_to": "dropoff", "arrive_at": "2027-03-01T15:25:00Z", "late_minutes": 0}]}
```

`GET /api/v1/hours?from=2027-03-01&to=2027-03-14` gives time worked, for payroll.

```json
{"agency_id": "AGY-CEDAR", "from": "2027-03-01", "to": "2027-03-14", "hours": [{"staff_id": "CRW-CEDAR-01", "name": "Emery Testwood", "shift_id": "SHF-000012", "in_at": "2027-03-01T08:58:00-06:00", "out_at": "2027-03-01T21:04:00-06:00", "minutes": 726}]}
```

## Tests

    TEST_DATABASE_URL=postgres://.../crew_test go test ./...        # drops the schema "crew" there first
    cd sim && go build -o sim . && DATABASE_URL=<empty database> node phones.mjs 30 1 report.json
    cd test && SIM=../sim/sim DATABASE_URL=<empty database> node e2e.mjs

- **Go tests:** 24, on a real PostgreSQL.
- **30 days:** `sim/` runs the real dispatch part and this server on a made-up clock. Every crew member has a phone running the real `web/phone.js`. The simulator takes people through their shifts, takes signals away, empties batteries, changes clocks by hand and switches dispatch off. After the last day every press is compared with what this server and dispatch have.

  | | |
  |---|---|
  | Days, phones, presses | 25, 66, 9,943 |
  | Trips finished by crews | 2,050 |
  | Requests, and those lost on the way | 161,923 and 243,430 |
  | Answers lost on the way back | 10,601 |
  | Dead batteries, and those with unsent entries | 494 and 20 |
  | Clocks changed by hand | 91 |
  | Steps that dispatch took, and refused | 6,006 and 177. All of the refused were on trips that had been cancelled or given to another unit, and a dispatcher was told of each |
  | Presses lost, doubled or out of order | 0 |
  | Largest error in a time | 1 second |

  The simulator counted 2 server errors. Both were its own made-up dispatcher, who pressed "ready" on a return trip that was cancelled in the same minute; dispatch said no, as it should.

  **No run reached 30 days in one piece.** The first was ended by a real fault, now fixed: a dispatcher was signed out after 30 days, also while they were working. The second was stopped by a time limit after day 28 with nothing lost in 2,260 trips. The table is the third. An earlier run of 7 days lost nothing either.
- **With the real `safety` and `incidents` programs:** a phone reported each of the 14 kinds, and each arrived once in the right one. The one without a name had no name there.
- **Every screen in a browser:** 146 checks at 390 by 844 and 320 by 568, light and dark, in Chromium. The same test runs in WebKit, Safari's engine, without the restart with no signal.

**Not tested:** a real iPhone or Android phone, a real dead battery, a real drive, and real people.

## Changes wanted in `dispatch`

Nothing outside `crew/` was changed. These would make both parts better:

1. **Take the time of a step** (`at`) with `POST /trips/{id}/status`. Now dispatch stamps its own time, so steps sent after a lost signal all look late.
2. **Take an odometer reading later.** A crew that could not read it, or was moving, has no way to add it.
3. **Give an address and a position for every place**, scene calls included. `/setup` leaves scene places out, so those trips have no directions.
4. **Use live positions** from `GET /api/v1/live` when it looks for the nearest unit.
5. **Refuse a crew change for a shift that is over.** `POST /shifts/{id}/crew` answers 500 with "range lower bound must be less than or equal to range upper bound". The desk now stops that itself.

For `charting`: this app opens `/#trip=TRP-...` in the browser. The person signs in there with their charting PIN.

## Choices made

- A web app, not one from a store. It installs from the browser. The price: the phone must keep it open to ring.
- Crews sign in with a PIN, as in `charting`, because phones must open with no signal. With `-access`, someone removed there is out here within a minute. If `access` does not answer, a crew that is signed in keeps working.
- Dispatch gets one step at a time and decides. If it moved the trip to another unit meanwhile, the crew's step is kept here and a dispatcher is told.
- The crew member's own phone does not sound the siren when they call an emergency, because that could put them in danger. Their partner's phone and the desk do.
- The desk is a page here, so `dispatch` did not have to change.
- Directions open Google Maps with a position only.

## Before real crews

1. **The phone must be open to ring.** A closed web app cannot sound an alarm, and real push messages are not built. Keep the radio as the first way to reach a crew.
2. **On an iPhone the silent switch can mute the siren.** Test with "Test the alarm sound" at the start of a shift.
3. **A phone's own lock and encryption are the real protection** of what is stored on it. Require them.
4. An entry made after someone changed the phone's clock by hand, followed by a dead battery with no signal in between, can keep a wrong time.
5. If someone is removed in `access` while entries wait on their phone, those entries stay there until they are let in again.
6. A real text or push service, a contract with it about patient data, and a security test by an outside firm.
7. A lawyer should read the location and time clock rules for each state. Hours here are what the crew pressed, not a payroll decision.
