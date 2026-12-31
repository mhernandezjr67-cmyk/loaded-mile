# Deployments

When a hurricane comes, the state of Texas sends ambulances and crews from all over (the Emergency Medical Task Force, EMTF) and pays their agencies back. It asks for a signed log of each person's day, proof of every dollar, and all of it within 60 days. A day without a signed log is not paid.

This part gets the log written on the crews' phones while they are away, also without a signal. It works out what the state pays back, says what is missing while it can still be put right, makes the packet, and follows the money.

**Made-up data only.** It sends nothing: a person sends the packet to the regional office. This is software, not legal advice.

The rules come from the state's own guide: [DSHS Technical Guidance, version 1.0, June 2026](https://www.dshs.texas.gov/sites/default/files/commprep/response/tech_guide_reimbursement_parameters_and_allowable_costs_emtf-sma.pdf). It is reviewed every year. All rates and days are in [`rules/facts.go`](rules/facts.go).

## Run it

```sh
export DEPLOYMENTS_DB=postgres://user@127.0.0.1:5432/deployments   # DATABASE_URL works too
go build -o deployments .
./deployments demo     # two made-up missions in an empty database
./deployments serve    # http://127.0.0.1:8430, and /log?person=CRW-01 for a crew member's phone
```

Alone, it only answers the computer it runs on. With `LM_ACCESS_KEYS` set, it takes the signed pass from `access`:

| | Needs |
|---|---|
| Own days and receipts on the phone (`/log`) | `dispatch.step`, and to be on the mission under one's own sign-in name (`person_id`). It shows no pay and nobody else |
| Everything else | `people.manage`, as it shows what people are paid |

Other programs get in with the key in `LM_DEPLOYMENTS_KEY`.

## The crew's phone

- **On and off duty** with one button, and which vehicle.
- **A line** for what happened, with buttons for the usual ones.
- **The daily look at the vehicle.** Without it the vehicle's hours are not paid.
- **Where they slept, with the room.** Without it the hotel is not paid.
- **Photos of receipts.**
- **Sign the day** when it is over. Whatever is changed in a day afterwards, by anybody, takes the signature away.

Everything but signing works without a signal. It waits on the phone, also when the phone is restarted, and goes in by itself later. Signing needs a signal, because people sign what the office has.

## What it works out

| | How |
|---|---|
| Labor | What the agency pays on any other day: rate, overtime by its own policy, and benefits. Overtime counts hours at home in the same work period, and hours after the way home never add to it |
| Salary | The year's pay divided by 2,080 hours |
| Volunteers | Paramedics and logistics $24.39, advanced EMTs $20.76, EMTs $17.13 an hour. Half more after 40 hours in each 7 days from the call |
| Physicians, NPs, PAs | $200, $100 and $100 an hour, with no overtime and no benefits |
| Backfill at home | Only what overtime adds to the usual pay. [See below](#choices-made-here) |
| Ambulances | BLS $47.92, ALS $54.92, MICU $57.92, AMBUS $63.75 an hour, with fuel and maintenance in it. The hours are those of the people on it, counted once |
| Other vehicles | The FEMA code and rate that a person enters |
| Meals | The Comptroller's flat rate for a day, $68, unless the camp gave all three meals |
| Hotels | The receipt, for the nights with hours and the room in the log. A dearer night than the Comptroller's rate needs a reason |
| Own cars | The Comptroller's rate for that day, 76 cents a mile since July 1, 2026 |
| Damage | Only what the mission caused, and up to the insurance deductible |

Every line that lacks something says what. It goes into no packet until that is there. Tobacco, alcohol, toiletries, extra insurance on a rental, and fuel for the agency's own vehicles are caught.

**It knows no rate that nobody has published.** The mileage rate ends on December 31, 2026 and the rates for meals and hotels on September 30, 2027. After that it asks.

## The packet

A zip with a checklist, the assignment, a workbook with one tab for each kind of cost, each person's signed day as an ICS 214 form, the pay papers, and the receipts. Every amount names its proof.

The state has its own Excel form, the Texas Standard Incident Reimbursement Form. **This part does not fill it in.** The workbook has nearly the same tabs in nearly the same order, so that a person can copy it over.

| Step | Days |
|---|---|
| Packet to the state, by way of the regional office | 60 after the last one is home |
| The state's first look | 30 |
| Corrections | 30 each time, three times at most |
| The state pays the office, and the office the agency | 45 after the approval |

A deployment of more than 21 days may go in parts. What comes too late for a packet goes into a supplement. No line can be in two packets. Each packet stays here as it went out, also those that were corrected later.

It also says when somebody goes out again too early: 24 hours of rest after less than 14 days away, and 48 after 14 to 21 ([strike team guideline, April 2025](https://txemtf.org/wp-content/uploads/2026/03/TX-EMTF_SOG_Ambulance-Strike-Team_V1_2025.04.01.pdf)).

## Choices made here

- **Backfill is claimed as half an hour's pay for each hour of overtime.** The guide speaks of labor costs above regular time and gives no example. If the regional office says that the whole hour is paid, change it under "Pay and address".
- **The page asks for the packet after 30 days, not 60,** because the regional office has to check it first.
- **Nobody's patients are billed until somebody has asked.** The guide does not say whether a ride on a mission may be billed. The page asks until a person has written down who answered what.
- **Logs are signed with the sign-in, not with ink.** The guide does not say who signs or how. Ask the regional office.

## JSON

Money is whole cents, days are `YYYY-MM-DD`, moments are the agency's local time (`2026-08-25T06:30`). Errors are `{"code":"…","error":"…"}`. All below `/v1/agencies/{agency_id}`.

| Address | What it does |
|---|---|
| `GET` (the agency itself) | Settings, and each mission with its stage, money and next step |
| `PUT /settings` | With the `version` that was changed |
| `POST /missions`, `GET`, `PUT /missions/{id}` | `PUT` takes `{"version", "mission"}` |
| `POST /missions/{id}/days/{person_id}` | `{"did": […]}`, below |
| `GET /missions/{id}/days/{person_id}/{day}` | The ICS 214 as PDF |
| `POST`, `PUT`, `DELETE /missions/{id}/receipts` | Also `drives`, `homes`, `backfills`, `stubs` |
| `POST /files` | `{"name", "body"}` with the bytes in base64. PDF, photos, Excel and Word |
| `GET /missions/{id}/draft?from=&until=&kind=` | The packet as it would be now |
| `POST /missions/{id}/packets` | `{"from", "until", "kind", "sent_on", "cents"}`. 409 when it comes to another amount by now |
| `POST /missions/{id}/packets/{number}/news` | `{"on", "what", "cents", "text"}`. `what` is `returned`, `sent_again`, `approved` or `paid` |

For the phone: `GET /v1/my`, `POST /v1/my/{agency_id}/{mission_id}/did` and `…/receipts`. The same `op_id` counts once.

```json mission
{"name": "Hurricane Sample", "sma": "SMA-26-0917", "star": "", "place": "Victoria, TX", "work": "", "office": {"name": "Sample Regional Advisory Council", "email": "emtf@example.org"},
 "from": "2026-08-25T06:00", "until": "2026-09-10T00:00", "sma_file": "", "tasking_file": "", "meal_cents": 0, "lodging_cents": 0, "room_block": false, "patients": "", "patients_told_by": "", "called_off": "",
 "units": [{"unit_id": "Medic 4", "kind": "micu", "make": "Ford", "model": "F-450", "year": 2023, "fema_code": "", "rate_cents": 0, "granted": false}],
 "people": [{"person_id": "CRW-01", "name": "Avery Sample", "role": "paramedic", "pay": "hourly", "hourly_cents": 2650, "salary_cents": 0, "fringe": 2810, "fringe_over": 765, "from": "2026-08-25T07:30", "until": ""}]}
```

`fringe` is in hundredths of a percent: 2810 is 28.1 percent. `kind` is `bls`, `als`, `micu`, `ambus`, `other` or `rental`. `pay` is `hourly`, `salary`, `volunteer` or `clinician`.

```json did
{"did": [{"op_id": "a1", "do": "start", "at": "2026-08-25T07:30", "unit_id": "Medic 4"}, {"op_id": "a2", "do": "check", "day": "2026-08-25", "unit_id": "Medic 4", "ok": true},
 {"op_id": "a3", "do": "note", "at": "2026-08-25T11:40", "text": "Moved a patient to the shelter"}, {"op_id": "a4", "do": "stop", "at": "2026-08-25T19:00"}, {"op_id": "a5", "do": "sleep", "day": "2026-08-25", "text": "Sample Inn", "room": "214"}]}
```

Also `fix` (`from`, `to`, and `id` for one that is there), `drop` (`id`), `meals` (`day`, `yes`), `sign` (`day`, and `of` from the day as it was shown) and `unsign`.

## How it was tested

- **By hand:** one deployment of four days worked out on paper for each kind of pay, to the cent.
- **A second way:** hours, overtime and vehicle hours counted minute by minute for 300 made-up deployments with work periods of 7 to 28 days, over the end of daylight saving time. All the same.
- **The packet read by a stranger:** the test opens the zip and the workbook, adds up every tab, and looks for every proof that is named.
- **The whole way** through the door with passes: sign on the phone, send, get it back, correct, send again, get paid.
- **A phone without a signal** in a real browser: written, restarted, back online, everything in once.

Set `DEPLOYMENTS_TEST_DB` to a database whose name ends in `test`. Its schema `deployments` is dropped. Without it, the tests that need a database are skipped.

## What to know before relying on it

- **No packet from here has been before the state.** Go through the first one with the regional office, line by line.
- **Pay is typed in.** The part `hours` knows rates and hours at home, but gives them to no other program while the sign-in is on.
- **Payroll rounds in its own way.** Amounts here are rounded for each day and can differ from the pay stub by some cents. The state pays what was really paid.
- **Overtime is the agency's policy over 40 hours or a longer work period.** Extra pay for nights and the like, which can raise the overtime rate, is not in it.
- **Only EMTF assignments.** Fire mutual aid (TIFMAS), help between states (EMAC) and FEMA's own ambulance contract have other rules.
