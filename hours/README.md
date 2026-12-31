# Hours

What each person worked, and what they are owed for it. Crews clock in on their phones, dispatch says who was planned, and this part finds what does not fit while somebody still remembers. It shows who will go over 40 hours before it happens, counts sleep on 24-hour duties by the federal rule, works out each pay period with overtime, and gives the payroll company a file.

It pays nobody, takes no tax off and files nothing. All data in this folder is made up. Nobody and nothing in it is real.

**A lawyer or an accountant who knows wages in your state should look at the setup before anyone is paid from it.** Nobody has yet.

## Run it

    DATABASE_URL=postgres://... go run . serve -sample

Then open http://127.0.0.1:8093. The sample is one agency with 14 people and ten weeks of shifts, forgotten clock-outs included.

| Setting | Meaning |
|---|---|
| `DATABASE_URL` | PostgreSQL. This part uses only the schema `hours` |
| `ADDR` or `-addr` | Where to listen; 127.0.0.1:8093 unless said |
| `DISPATCH_URL`, `LM_DISPATCH_KEY` | The `dispatch` part. Agencies, people and planned shifts come from there |
| `CREW_URL`, `LM_CREW_KEY` | The `crew` part. Clock times and the times of calls come from there |
| `TRAINING_URL`, `LM_TRAINING_KEY` | The `training` part. Who came to which class comes from there |
| `LM_TIMEZONE` | America/Chicago unless said. For agencies that have no time zone of their own; dispatch gives one for each |
| `LM_ACCESS_KEYS` | The shared sign-in. Without it, only this computer can open the program |

It asks the other parts every minute for the days around now, and on each start for the last ten weeks. When one of them is away, the page says so and what it has stays.

## Who may do what

| Permission | Allows |
|---|---|
| `dispatch.look` | See this week, what there is to settle, and the times |
| `dispatch.work` | Also put times right |
| `people.manage` | Also see and change money: pay, people, rates, setup, the record of use |

**Nobody changes their own time, rate, other pay or sleep agreement.** Somebody else has to.

## How it counts

| What | Rule |
|---|---|
| Overtime | Every hour of a workweek after 40, for each workweek by itself (29 CFR 778.103 to 778.105). Ambulance staff who are not firefighters have no longer week |
| The regular rate | All pay of the week for its hours, divided by its hours. With two rates it is the average of both (778.115). Nights, on-call pay and promised bonuses are in it. Leave, gifts and paid back expenses are not |
| What overtime comes to | Every hour is paid at its own rate, and half the regular rate comes on top for each hour after 40. It is worked out exactly and then rounded up to a cent |
| Bonus for several weeks | Shared equally among the weeks it was earned in, and overtime is added to it for each (778.209) |
| A week that runs into the next pay period | Its hours are paid with each period, and its overtime with the one it ends in (778.106) |
| Meals | Nothing is taken off by itself. A person can write down that somebody was fully off duty. Under 30 minutes it counts as work, and the page says so (785.18, 785.19) |
| Sleep on a duty of 24 hours or more | Left out only when it is switched on **and** the person's agreement is on file: at most 8 hours a night, and calls count as work. When calls leave less than 5 hours of sleep, the whole night counts (785.21, 785.22) |
| Sleep on a shorter duty | Always work (785.21) |
| Classes | Time in a class is work, unless it is outside working hours, of their own will, not about the job, and no work is done (785.27). Who came to a class and has no time for it is asked about |
| Rounding | None unless you choose it, and then to the nearest, so it goes both ways (785.48) |
| A clock-in nobody ended | Not paid until a person says when it ended, and the period cannot be approved before that |

In January 2021 the U.S. Department of Labor had a private ambulance service pay $35,492 in back wages after it left sleep out that should have counted.

**State rules are not in here,** such as daily overtime in California. Texas has none beyond the federal rule. The Texas facts that are here are paying hourly staff at least twice a month (Labor Code 61.011) and taking nothing from pay without written consent (61.018).

## What has to be settled

A period cannot be approved while one of these is open.

| `code` | What it says |
|---|---|
| `open` | Nobody clocked out |
| `missed` | Planned, and did not clock in |
| `late_out`, `early_in` | More than an hour off the plan, and no call explains it |
| `overlap` | The same time is in two entries |
| `class` | Came to a class, and has no time for it |
| `phone_news` | The phone sent another time after a person had fixed it |
| `no_rate` | There is no hourly rate for that day |
| `low_wage` | The week comes to less than $7.25 an hour |

These are only pointed out: `little_sleep`, `sleep_broken`, `no_agreement`, `not_24`, `short_meal`, `little_rest` (less than 8 hours between long duties), `long_duty` (more than 16 hours of work in one) and `paid_too_much`.

## After a period is approved

It stays as it was approved, together with the setup of that day.

- A time or a rate that changes later puts the difference on the next pay, as a line of its own.
- When too much was approved, nothing is taken off. The page says how much, and a person decides.
- **A new setup counts from the first day that is not approved.** It never changes what is approved. If the start of the workweek moves, the days between belong to both weeks, so nobody gets less overtime than either way of counting gives (778.302).
- The oldest period is approved first.

## JSON

IDs are text. Money is whole cents. Dates are `YYYY-MM-DD`, and times have their offset. Lengths of time are whole minutes. An address below starts with `/api/agencies/{agency_id}` unless it is written in full.

A refusal is `{"code": "blocked", "error": "There are still 2 things to settle first."}` with status 400 (something in it is wrong), 403, 404 or 409 (something else has to happen first, or changed since). Unknown fields are refused.

### Agencies

| Address | In |
|---|---|
| `GET /healthz` | `{"ok": true, "part": "hours"}` |
| `GET /api/agencies` | below |
| `POST /api/agencies` | `{"agency_id": "AGY-CEDAR", "name": "Cedar Fork EMS (sample)", "timezone": "America/Chicago"}`. With dispatch running, agencies come by themselves |

```json
{"agencies": [{"agency_id": "AGY-CEDAR", "name": "Cedar Fork EMS (sample)", "may_work": true, "may_manage": true, "zone": "America/Chicago", "today": "2026-12-31"}], "gated": false, "user_id": "HR-1"}
```

### This week

| Address | Out |
|---|---|
| `GET /week?day=2026-12-31` | Everyone's workweek with that day in it, the most hours over 40 first; this week without `day` |

```json
{"start_date": "2026-12-27", "end_date": "2027-01-02", "past": false, "over_minutes": 3733, "overtime_cents": 62841, "people": [{"staff_id": "CRW-CEDAR-04", "name": "Finley Draft", "exempt": false, "done_minutes": 2620, "planned_minutes": 1297, "over_minutes": 1517, "next": "Sat 7:00 AM", "on_duty": true, "overtime_cents": 22071, "notes": []}]}
```

`overtime_cents` is what overtime adds to the usual pay. It is there only for those with `people.manage`.

### Times

| Address | In |
|---|---|
| `GET /fix` | Everything since the last approval that has to be settled |
| `GET /time?from=2026-12-24&to=2026-12-31&staff_id=CRW-CEDAR-03` | Times on duty; everyone's without `staff_id` |
| `POST /duties` | A new one, below. Answers `{"duty_id": "DTY-1"}` |
| `PUT /duties/{id}` | The same without `staff_id` and `shift_id` |
| `GET /duties/{id}/changes` | `{"changes": [{"at", "who", "why", "before", "after"}]}`, the newest first |
| `POST /duties/{id}/remove` | `{"why": "Entered twice"}`: it does not count. It stays in the record |
| `POST /duties/{id}/okay` | `{"code": "late_out"}`: right as it is. Also `early_in` and `phone_news` |
| `POST /shifts/{id}/not-worked` | `{"staff_id": "CRW-CEDAR-08"}`: they did not come |
| `POST /classes/{id}/not-work` | `{"staff_id": "CRW-CEDAR-08", "why": "A cooking class, on their own"}`: class time that is not paid |

```json
{"staff_id": "CRW-CEDAR-03", "shift_id": "", "kind": "training", "from": "2026-12-20T08:00:00-06:00", "to": "2026-12-20T12:30:00-06:00", "long": false, "off": [{"from": "2026-12-20T10:00:00-06:00", "to": "2026-12-20T10:45:00-06:00"}], "why": "Sign-in sheet"}
```

`long` says that it was planned as a duty of 24 hours, when no planned shift says so. A time as it comes back:

```json
{"duty_id": "DTY-1", "staff_id": "CRW-CEDAR-03", "shift_id": "SHF-L067", "vehicle": "Cedar 1", "kind": "", "from": "2026-12-24T06:52:00-06:00", "to": "2026-12-25T07:00:00-06:00", "phone_from": "2026-12-24T06:52:00-06:00", "phone_to": "2026-12-25T07:00:00-06:00", "planned_from": "2026-12-24T07:00:00-06:00", "planned_to": "2026-12-25T07:00:00-06:00", "fixed": false, "long": false, "forgot": false, "phone_news": false, "off": [], "okayed": [], "not_counted": [{"from": "2026-12-24T22:00:00-06:00", "to": "2026-12-24T22:57:00-06:00"}], "work_minutes": 1093, "sleep_minutes": 355, "notes": [{"code": "sleep_broken", "blocking": false, "staff_id": "CRW-CEDAR-03", "duty_id": "DTY-1", "shift_id": "SHF-L067", "words": "On the night of December 24, 2 h 5 min of calls were counted as work."}]}
```

`GET /time` gives `{"from", "to", "duties": [], "issues": [], "names": {}, "kinds": []}`. An issue looks like a note, with `blocking` true. `GET /fix` gives `duties` by their ID, and `shifts` with the plan of those who did not come, and the classes that nobody wrote down.

### Pay

| Address | In |
|---|---|
| `GET /periods` | `{"periods": [{"start_date", "end_date", "approved_by", "cents", "ended"}]}`, the newest first |
| `GET /periods/{day}` | The period with that day in it, below. `?as=csv` gives the file for the payroll company, once it is approved |
| `POST /periods/{day}/approve` | `{"cents": 2684521}`: the sum that the person saw. 409 `changed` when it is another by now, `blocked`, `older` or `not_over` |
| `GET /others?from=2026-12-06&to=2026-12-19` | Other pay, and its kinds |
| `POST /others` | below |
| `POST /others/{id}/undo` | It is taken back, and stays in the list, marked |
| `GET /staff-hours?from=2026-11-22&to=2026-12-05` | Each person's hours and pay in the approved periods that lie in those days, for other parts |

```json
{"start_date": "2026-12-06", "end_date": "2026-12-19", "approved": null, "ended": true, "blocked": 0, "minutes": 72039, "overtime_minutes": 11287, "cents": 2684521, "slips": [{"staff_id": "CRW-CEDAR-12", "name": "Avery Sample", "payroll_id": "1012", "exempt": false, "minutes": 6084, "overtime_minutes": 1284, "sleep_minutes": 0, "cents": 274241, "weeks": [{"start_date": "2026-12-06", "minutes": 2985, "overtime_minutes": 585, "regular_rate_hundredths": 244429, "overtime_later": false, "days": [{"date": "2026-12-07", "minutes": 725}]}], "lines": [{"code": "regular", "kind": "On the ambulance", "minutes": 6084, "rate_cents": 2420, "cents": 245388, "why": ""}], "issues": []}]}
```

`regular_rate_hundredths` is in hundredths of a cent: 244429 is $24.4429. `approved` is `{"start_date", "end_date", "approved_by", "approved_at", "slips": null}` once somebody approved it. `code` of a line is `regular`, `extra`, `overtime`, `bonus_overtime`, `correction` or a kind of other pay. An `overtime` line holds only the half on top.

`GET /staff-hours` has no names: `{"agency_id", "from", "to", "periods": 1, "staff": [{"staff_id": "CRW-CEDAR-01", "minutes": 5276, "wages_cents": 232154}]}`.

```json
{"staff_id": "CRW-CEDAR-01", "kind": "bonus", "on_date": "2026-12-22", "minutes": 0, "cents": 15000, "from_date": "2026-11-24", "to_date": "2026-12-21", "note": "Four weeks without a missed shift"}
```

`kind` is `leave` or `holiday` (give `minutes`), or `bonus`, `on_call`, `gift`, `expense` or `deduction` (give `cents`). Only a bonus has `from_date` and `to_date`. A deduction needs a note that says when the person agreed in writing.

The file has one row for each line of each slip: `Period start, Period end, Payroll ID, Staff ID, Name, Pay code, Description, Hours, Rate, Amount`, with hours in hundredths. **The overtime rows are the half on top.** Payroll programs that want the first 40 hours and the rest at one and a half have to be told so, or overtime is paid twice.

### People and setup

| Address | In |
|---|---|
| `GET /people` | Everyone, with their rates |
| `POST /people` and `PUT /people/{id}` | below |
| `POST /people/{id}/rates` | `{"kind": "ambulance", "from_date": "2027-01-01", "cents": 2450}`: cents an hour from that day on |
| `GET /settings` | The setup, its version, and how it stands with the other parts |
| `PUT /settings` | `{"version": 1, "settings": {}}` with everything in it. 409 `changed` when somebody else saved first |
| `GET /events?before=0` | Who changed what, 200 at a time, newest first |

```json
{"staff_id": "OFF-CEDAR-01", "name": "Robin Sample", "active": true, "exempt": false, "agreed_on": null, "agreed_until": null, "kind": "office", "payroll_id": "1013", "note": ""}
```

`exempt` means no overtime because of the job. A person decides that, never the program. Paramedics and EMTs are not exempt (541.3(b)).

```json
{"version": 1, "settings": {"week_day": 0, "week_start": 0, "round": 1, "period": "two_weeks", "period_first": "2026-01-04", "sleep": true, "sleep_from": 1320, "sleep_to": 360, "sleep_one_piece": false, "after_call": 30, "extras": [{"name": "Nights", "cents": 125, "from": 1140, "to": 420, "weekdays": []}], "kinds": [{"key": "ambulance", "name": "On the ambulance"}], "long_duty": 960, "rest": 480, "open_after": 120, "late_out": 60}, "other_kinds": [], "other_parts": {"dispatch": true, "dispatch_at": "2026-12-31T02:22:33-06:00", "crew": true, "crew_at": "2026-12-31T02:22:33-06:00", "training": true, "trouble": ""}}
```

Times of day are minutes after midnight. `week_day` 0 is Sunday. `period` is `week`, `two_weeks`, `half_month` or `month`. No `weekdays` means every day.

## Tests

    TEST_DATABASE_URL=postgres://.../hours_test go test ./...      # drops the schema "hours" there first
    node --test test/model.test.mjs
    HOURS=... DATABASE_URL=<empty database> node test/e2e.mjs

- **The official examples.** The worked examples in 29 CFR 778.110 and one each from the Texas Workforce Commission and the University of Tennessee come out to the cent.
- **Ten weeks, counted twice.** The made-up agency is worked out again minute by minute by a second method written only for the test. Minutes agree exactly, and money within 6 cents a slip, which is rounding.
- **No minute is lost or paid twice.** 25 agencies change the length of their pay period and the start of their workweek at random for five months. Every minute is on exactly one slip, and no approved period changes. This test found three mistakes, all fixed.
- **The other parts.** It was run with the real dispatch and crew programs: people clocked in on the crew program, and their times came through to the minute.
- **Every screen in a browser.** Chromium and WebKit, at desktop and phone size, light and dark, with axe looking for accessibility faults. The program is stopped while somebody types, and nothing is lost.

**Not tested:** a real payroll company's import, a real agency's pay, any state's own rules.

## Choices

- What the phone said is kept beside every change, with who changed it and why.
- A forgotten clock-out is shown up to the planned end, and is not paid until somebody settles it.
- Sleep after a call starts again 30 minutes after the call ends. That is a guess at paperwork and cleaning, and can be changed.
- The 5 hours of sleep do not have to be in one piece, unless the setup says so. The regulation does not say, and agencies' agreements differ.
- A 24-hour duty may come out up to 15 minutes short on the clock and still count as one.
- Slips show no tax and no pay after tax, because this program does not know them.
- Fatigue is only pointed out. Nothing here stops anybody from working.

## Records

Federal rules ask to keep pay records for 3 years and time cards for 2 (516.5, 516.6). This program deletes none of them. It does not hold everything that has to be on file (516.2): home address, birth date of those under 19, sex and occupation, and the day of payment are the payroll company's.

## Folders

| Folder | What it does |
|---|---|
| `pay` | The rules: what counts, the regular rate, overtime; no database |
| `sample` | The made-up agency |
| `server`, `web` | The program and its screens |

The sign-in and the serving of files come from `state`, which this part imports. [gate.json](gate.json) is its door in `access`; a test compares it with the code.
