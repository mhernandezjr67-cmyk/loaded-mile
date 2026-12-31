# Fleet

Ambulances and what is on them. This part says which vehicles are safe to send, what has to be repaired or serviced and when, which papers are about to end, what each vehicle costs a mile, and what each one should carry, down to the lot and the expiry date.

All data in this folder is made up. Nobody and nothing in it is real.

**Controlled drugs are not here.** They are counted in [`drugs`](../drugs).

## Run it

    DATABASE_URL=postgres://... go run . serve -sample

Then open http://127.0.0.1:8094. The sample is one agency with five vehicles that lived four months: every check, fuel stop, repair, delivery, count and trip went through the program itself.

| Setting | Meaning |
|---|---|
| `DATABASE_URL` | PostgreSQL. This part uses only the schema `fleet` |
| `ADDR` or `-addr` | Where to listen; 127.0.0.1:8094 unless said |
| `DISPATCH_URL`, `LM_DISPATCH_KEY` | The `dispatch` part. Agencies and vehicles come from there |
| `CREW_URL`, `LM_CREW_KEY` | The `crew` part. Daily checks, breakdowns and miles come from there |
| `CHARTING_URL`, `CHARTING_USER`, `CHARTING_PIN` | The `charting` part and its office sign-in. Supplies used come from finished charts. Without the PIN they are not read, and the first page says so |
| `LM_ACCESS_KEYS` | The key file of the shared sign-in (`access`). Without it the program answers this computer only |
| `LM_TIMEZONE` | The agency's time zone; America/Chicago unless said |
| `LM_TRIAL=1` or `-trial` | Tell dispatch nothing |

It works with none of the other parts: vehicles, miles, faults and uses can be typed in.

**When it runs with dispatch, choose a dispatcher under Setup, Warnings.** Dispatch takes a vehicle off the road only on a dispatcher's word. When the person who does it here is no dispatcher, dispatch hears it under the chosen name, with the person's own name in the note. Until one is chosen, the first page says that dispatch was not told.

## How it works

1. **A crew finds something wrong.** The daily check or a breakdown becomes a fault. Ten crews who report the same thing make one line that says ten times. Things such as brakes, tires and stretcher locks make a vehicle unsafe, and the first page opens with it.
2. **The vehicle comes off the road.** Dispatch hears within a moment and gives it no more trips. If dispatch does not answer, it is told later, and its old word does not undo the change. If a dispatcher takes one off on their own board, it shows here.
3. **A job is opened, and a mechanic's name closes it.** Only a named repair, or a person who says how they know that nothing is wrong, closes a fault. A crew that finds it all right later does not. While something unsafe is open, the vehicle cannot go back on the road here. A fault that returns within 30 days of its repair says so.
4. **Service comes by miles, by days, or by whichever is first.** The likely date comes from the miles each vehicle really drives. "The next 12 weeks" puts service and papers of all vehicles on one line of time, so that three things can be done in one visit.
5. **A finished chart uses supplies.** Its medication and procedure codes are matched with the items, and the vehicle's stock goes down, the lot that expires first before the others. A corrected chart gives back or takes more. Nothing about the patient is kept.
6. **Fill up, use by, order.** Each vehicle has a list of what to bring. The order list looks at 90 days of use, what vehicles still wait for, what is on the way, and how long an order takes.

**Odometers.** A reading that goes backward, or that means more miles than a vehicle can drive, is kept and marked, and does not count. A person can insist, for a new odometer.

**The books of supplies** only grow: each delivery, move, use, count and loss is a line that the database refuses to change or delete, and the stock is always their sum. When a chart used something that the books did not have, the use is written down and the place is marked for a count. A chart from before the last count changes nothing, because the count has seen it.

**Bar codes.** Most medical packages carry a GS1 code. With a hand scanner that types like a keyboard, one scan fills in lot and date. The first scan of a new package asks which item it is; after that it is known.

**A recall.** "Find a lot" says where a lot is now and which trips it was booked on. A chart does not say which lot was used, so when a vehicle had two, look at the patients of both.

## The numbers to start with

The usual lists (seven services, 28 supplies) are a place to begin and nothing more. The maker's manual says how often a vehicle needs service. **The supplies are not a state's equipment list.** Check them against your state's rules and your medical director's.

## JSON

Dates are `YYYY-MM-DD`, times are RFC 3339, money is whole cents, miles are tenths of a mile, and gallons are thousandths. IDs are text. A wrong request answers with a status from 400 to 503 and

```json
{"code": "unsafe", "error": "It cannot go back on the road yet. Still open: Tires and wheels."}
```

`error` is written for the person at the screen. A field that is not known is refused. Behind the shared sign-in, looking needs `dispatch.look`, changing needs `dispatch.work` or `people.manage`, and the settings need `people.manage`. All addresses but the first two start with `/api/agencies/{agency_id}`. A change answers `{"ok": true}` or the new ID, unless said.

| Address | What it does |
|---|---|
| `GET /healthz` | `{"ok": true, "part": "fleet"}`; needs no sign-in |
| `GET /api/agencies` | The agencies this person may see: `{"agencies": [{"agency_id", "name", "may_work", "may_manage"}], "user_id", "gated", "today"}` |
| `POST /api/agencies` | `{"agency_id": "AGY-1", "name": "Agency"}`, when dispatch does not bring it |

### Vehicles

| Address | In |
|---|---|
| `GET /today` | Vehicles, open faults, services and papers that are late or soon, open jobs, and a summary of supplies. `unsafe_on_road` lists vehicle IDs. `other_parts` says what is connected and any trouble |
| `GET /vehicles/{id}` | One vehicle with everything about it |
| `POST /vehicles` and `PUT /vehicles/{id}` | `{"name": "Medic 1", "level": "ALS", "call_sign": "Medic 1", "vin": "", "plate": "", "make": "Ford", "model": "F-450", "year": 2024, "note": "", "active": true}`. The name and level of one from dispatch stay as dispatch has them. `call_sign` is what crews write on a chart |
| `POST /vehicles/{id}/reading` | `{"odometer_tenths": 881204, "sure": false}`. 409 `doubt` with `"may_insist": true` when it looks wrong; send it again with `"sure": true` |
| `POST /vehicles/{id}/status` | `{"status": "out_of_service", "note": "Brakes"}` or `{"status": "in_service", "note": ""}`. 409 `unsafe` while something unsafe is open |
| `POST /vehicles/{id}/faults` | `{"what": "Door does not latch", "unsafe": true}` |
| `POST /faults/{id}/none` | `{"note": "How we know"}`: nothing is wrong |
| `POST /vehicles/{id}/services` | `{"service_id": "SRV-1", "on_date": "2026-12-01", "odometer_tenths": 870000}`: it was done |
| `POST /vehicles/{id}/work` | `{"what": "", "shop": "Sample Diesel", "faults": ["FLT-1"], "off_road": true}`. With no `what`, the faults name the job |
| `GET /work` | All jobs, open faults, vehicles and services |
| `POST /work/{id}/finish` | below |
| `POST /work/{id}/cancel` | `{"note": "Why it is not needed"}`. Its faults stay open |

Closing a job:

```json
{"done_on": "2026-12-30", "signed_by": "Pat Example", "odometer_tenths": 881500, "parts_cents": 11250, "labor_cents": 8000, "note": "New pads", "fixed": ["FLT-1"], "services": ["SRV-1"], "back_on_road": true}
```

Faults that are not in `fixed` stay open. The cost of parts and labor goes into the costs by itself.

A vehicle, a fault and a service that is due, as they come back:

```json
{"vehicle_id": "VEH-204", "name": "Cedar 4", "level": "BLS", "in_dispatch": false, "active": true, "call_sign": "Basic 4", "vin": "SMPLE0012SAMP0003", "plate": "SMP 1004", "make": "Chevrolet", "model": "G3500", "year": 2017, "note": "", "status": "out_of_service", "status_note": "In repair: Repair and service", "status_at": "2026-12-28T09:00:00-06:00", "status_by": "FLEET-1", "dispatch_not_told": false, "odometer_tenths": 2200959, "odometer_at": "2026-12-28T18:48:38-06:00"}
```

```json
{"fault_id": "FLT-1", "vehicle_id": "VEH-204", "key": "tires", "label": "Tires and wheels", "note": "Low tread", "unsafe": true, "first_at": "2026-12-28T07:03:31-06:00", "last_at": "2026-12-28T18:48:38-06:00", "times": 2, "reported_by": "CREW-41", "ok_since": null, "status": "open", "work_id": "WRK-1", "closed_at": null, "closed_by": "", "closed_note": "", "again": ""}
```

`status` is `open`, `fixed` or `no_fault`. `again` is the ID of the fault that this one repeats.

```json
{"service_id": "SRV-1", "vehicle_id": "VEH-201", "name": "Engine oil and filter", "state": "soon", "last_on": "2026-11-28", "last_odometer_tenths": 535437, "never": false, "due_odometer_tenths": 585437, "left_tenths": 2063, "due_on": "2027-05-27", "days_left": 147, "expected_on": "2027-01-01"}
```

`state` is `late`, `soon` or `ok`. With `never`, it counts from the day the service was added here.

### Costs

| Address | In |
|---|---|
| `GET /costs?from=2026-10-01&to=2026-12-31` | Each vehicle and all together; `&as=csv` for a spreadsheet |
| `POST /costs` | `{"vehicle_id": "VEH-201", "on_date": "2026-12-30", "kind": "fuel", "cents": 8420, "gallons_thousandths": 24830, "note": ""}`. `kind` is `fuel`, `repair`, `tires`, `insurance` or `other` |
| `POST /costs/{id}/undo` | It was typed wrong. It stays in the list, marked |

```json
{"vehicle_id": "VEH-201", "name": "Cedar 1", "kinds": {"fuel": 531724, "repair": 130745}, "cents": 662469, "miles_tenths": 131733, "per_mile_hundredths": 5029, "mpg_tenths": 84, "days_off_road": 1, "supplies_cents": 570708}
```

`per_mile_hundredths` is in hundredths of a cent: 5029 is 50.29 cents a mile. Supplies are not in `cents`.

### Supplies

A place is a vehicle or a shelf.

| Address | In |
|---|---|
| `GET /supplies` | What each vehicle needs (`need`), what expires (`soon`), what to order (`order`), what is on the way (`coming`), and what charts used that the books did not have (`not_on_books`); `?as=csv` gives the order |
| `GET /places/{id}` | What is there, and what should be |
| `GET /places/{id}/moves` | The newest 200 lines of its books |
| `POST /places/{id}/receive` | `{"item_id": "ITM-1", "lot": "AB12", "expires": "2027-11-30", "n": 12, "note": "", "gtin": "00614141007349"}`. It also fills open orders |
| `POST /places/{id}/restock` | `{"from_place": "PLC-1", "items": {"ITM-1": 3}}`; without `items`, all that is missing. Answers `{"moved": [], "short": [{"place_id", "item_id", "n"}]}` |
| `POST /places/{id}/move` | `{"lot_id": "LOT-1", "to_place": "PLC-2", "n": 2, "why": "", "note": ""}`, or no place and `why`: `used`, `expired`, `damaged` or `recalled` |
| `POST /places/{id}/count` | `{"items": ["ITM-1"], "lines": [{"item_id": "ITM-1", "lot": "AB12", "expires": "2027-11-30", "n": 4}]}`. An item in `items` with no line is gone; one that is not in `items` is left alone. Answers `{"changes": 2}` |
| `POST /places` and `PUT /places/{id}` | `{"name": "Supply room", "active": true}`: a shelf |
| `GET /places/{id}/want` | How many of each item it should have |
| `PUT /places/{id}/want/{item_id}` | `{"want": 0}`, or `null` for the item's own number |
| `POST /orders` | `{"items": {"ITM-1": 14}}`: these were ordered |
| `POST /orders/{id}/close` | It does not come |
| `GET /lots?q=AB12` | Where a lot is, and which trips may have used it |
| `POST /items` and `PUT /items/{id}` | below |

```json
{"name": "Normal saline, 1,000 mL", "unit": "bag", "codes": ["313002"], "dated": true, "want_vehicle": 4, "want_shelf": 24, "least_shelf": 8, "cents": 295, "active": true, "gtins": ["00614141007349"]}
```

`codes` are the RxNorm or SNOMED codes on a chart that mean one was used. A code and a bar code belong to one item only.

### Setup

| Address | In |
|---|---|
| `GET /setup` | Services, items, places, papers, vehicles, settings and dispatchers |
| `POST /services` and `PUT /services/{id}` | `{"name": "Engine oil", "every_miles": 5000, "every_days": 180, "warn_miles": 500, "warn_days": 14, "vehicles": [], "active": true}`. No vehicles means all |
| `POST /papers` and `PUT /papers/{id}` | `{"vehicle_id": "VEH-201", "what": "Registration", "number": "", "ends": "2027-05-15", "warn_days": 30, "active": true}`. No vehicle means the whole agency |
| `PUT /settings` | `{"version": 0, "settings": {"lead_days": 7, "expire_warn": 60, "paper_warn": 30, "again_days": 30, "tell_as": "DSP-1"}}`. 409 `changed` when somebody else saved first |
| `POST /usual` | `{"services": true, "items": true}`: add the starting lists where there is nothing yet |
| `GET /events?before=0` | Who changed what, 200 at a time, newest first |

## Tests

    TEST_DATABASE_URL=postgres://.../fleet_test go test ./...      # drops the schema "fleet" there first
    node --test test/model.test.mjs
    FLEET=... DATABASE_URL=<empty database> node test/e2e.mjs

- **Four months in a few seconds:** 2,300 trips, 1,100 checks, 60 jobs, 15 orders, slipped fingers on the odometer and corrected charts, across a clock change. Then the books are added up from nothing: the stock is the sum of its moves, each trip's use is what its chart says, nothing left a place before it came, no unsafe vehicle stayed on the road, and repairs cost what the jobs say.
- **The other parts:** small servers play dispatch, crew and charting, with a dispatch that is down, refuses, or changes its mind. It was also run with the real ones: a check from the real crew program made a fault, dispatch heard and said both ways, and a real NEMSIS chart used up supplies. That found one mistake, now fixed: dispatch takes a change only from a dispatcher.
- **Ten people take the last five** of something at the same moment, and five get one.
- **Every screen in a browser:** Chromium and WebKit, at desktop and phone size, light and dark, with axe looking for accessibility faults. The program is stopped while somebody types, and nothing is lost.

**Not tested:** a real vehicle, mechanic, scanner or phone. No one has checked the starting lists against any state's rules.

## Choices

- A crew's "all right" does not close a fault. It is shown beside it.
- Any use on a chart is one item. A chart does not say that two bags were opened and one was dropped, so count now and then.
- A procedure with three tries used three.
- Something that serves many patients, such as a bottle of aspirin, has no code and goes down only when somebody says so.
- A starting stock that is already past its date is refused at the door, but one that expires on the vehicle stays in the books until somebody takes it off.
- Days off the road are counted from when the status changed, also when it was only for a wash.

## Folders

| Folder | What it does |
|---|---|
| `plan` | Due dates, odometer doubts, which lot goes first, how many to order; no database |
| `sample` | The made-up agency |
| `server`, `web` | The program and its screens |

Reading NEMSIS charts and the sign-in come from `state` and `quality`, which this part imports.
