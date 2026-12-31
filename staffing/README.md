# Shifts, and where to wait

Two questions, one page:

- **When?** How many ambulances does each hour of the week need, and which shifts give that with the fewest crew hours? This part reads the past trips from [`dispatch`](../dispatch), plans a week of shifts, and says how it would have gone on weeks the plan had not seen, beside the shifts you really had.
- **Where?** [Where should free ambulances wait](#where-to-wait), so that the most emergencies are reached in time?

**Made-up data only. There is no live mode.** It changes nothing: a person enters the shifts in `dispatch`. Read [What it does not know](#what-it-does-not-know) first.

## Try it

Needs Go 1.26 or later. No database.

    go run . serve        # page at http://127.0.0.1:8925, with made-up work. The first start writes data/setup.json
    go run . prove        # 40 made-up cities and 40 towns with a known truth, about a minute
    TEST_DATABASE_URL=postgres://user@127.0.0.1:5432/postgres go test ./...

Without `TEST_DATABASE_URL` the test with the real `dispatch` is **skipped**, and Go still prints `ok`.

| Setting | Meaning |
| --- | --- |
| `DISPATCH_URL`, `LM_DISPATCH_KEY` | Our dispatch and its key. Only on this computer. Without it the work is made up, and the page says so |
| `DATA_DIR` or `-data`, `-addr` | The folder with `setup.json`, and the address |
| `LM_ACCESS_KEYS`, `LM_STAFFING_KEY` | The shared sign-in, and the key for programs. A person needs `dispatch.look` or `dispatch.work` at the agency |

## How it works

1. **The work.** For each finished trip: when it needed an ambulance and for how long. An emergency counts from the call, not from the moment somebody was free, so past shortages do not hide the need. Trips that were called off on the way count too.
2. **The load.** How many ambulances were busy on average in each of the 168 hours. Hours of few weeks are full of chance, so each hour is also seen next to its neighbours and the same hour on other weekdays. How much of that helps is tried on weeks that were left out.
3. **The need.** Erlang's formula gives how many ambulances an hour needs so that few calls find all of them busy.
4. **The shifts.** An integer program finds the fewest paid hours that cover every hour with the shifts you allow. Then it takes kinds of shift away until few enough are left for people to live with.
5. **The promise.** 29 such plans, from tight to generous, meet the real trips one by one: who was free, who waited, who finished late. The cheapest that keeps your promise is the plan. The promise counts for emergencies that find no ambulance free, and for booked rides more than 15 minutes late.
6. **The trial.** The same is done with the older weeks only, and that plan meets the last weeks. So does what you really had, and the best plan with no more hours than you had.

## Does it keep the promise?

`go run . prove`: 40 cities with 150 to 800 trips a week. Each plan was made from 26 weeks and then met a year of new calls ([results/cities.json](results/cities.json)).

| May wait | Waited later, on average | Worst city | Crew hours a week |
| --- | --- | --- | --- |
| 1% | 0.96% | 1.5% | 1,415 |
| 2% | 2% | 3.21% | 1,291 |
| 5% | 4.89% | 5.96% | 1,134 |
| 10% | 9.55% | 11.99% | 1,007 |
| 20% | 18.08% | 21.88% | 879 |

**The same hours at better times:** a manager who puts the same shifts on every day, 7 to 7, by the average of day and night, had 11.4% of the emergencies waiting. The best plan with no more hours had 6.97%. Fewer waited in 40 of 40 cities. The load of an hour was off by 0.23 ambulances.

These cities are made up, and their calls come by chance around a steady pattern. A real place also has storms, holidays and change, so the trial on your own weeks counts for more than this table.

## Where to wait

The answer is a **list for each part of the day**. With one ambulance free it waits at the first place on it. With three free they wait at the first three. So nobody has to look anything up, and when one leaves, at most one other has to move.

1. **How fast one drives** is learned from your own rides with a patient, whose start, end and time are known. Two medians draw the line, so a few wrong times change nothing. With lights a way takes 80% of that; that number is a guess, and it is in the setup.
2. **Places to choose from** are the bases and hospitals in `dispatch`, and the `posts` in the setup, such as a fire station that lets you wait. A patient's home is never one of them.
3. **The list** reaches the most emergencies in time over all numbers of free ambulances, each as often as it happens. In 400 small cases that were also tried in every possible way, 398 lists were the best there is and the worst had 99.5% of it.
4. **The trial** drives the real emergencies and rides of the last weeks with the shifts you really had, second by second where every ambulance is, three times: each back to its base, to the first empty place on the list, and with the others moving up. The list was made from the older weeks only.

In 40 made-up towns, with lists made from 20 weeks and tried on the next 20:

| Free ambulances wait | Emergencies reached within 9 minutes |
| --- | --- |
| At their two bases | 39.61% |
| At the first empty place on the list, and stay there | 55.14%, better in 40 of 40 towns |
| The same, and others move up | 61.19%, better still in 40 of 40, with more driving |

Had the next 20 weeks been known, the list would have reached 55.24% instead of 55.14%. So little is lost by learning from the past. The learned speed was off by 0.39% on average. How large the gain is in a real town depends on where its bases stand today; in these towns they were put down by chance.

The page also shows what `dispatch` wrote down in the same weeks. The nearer that is to "each at its own base", the more the trial can be trusted.

## Setup

`data/setup.json`:

| Field | Meaning |
| --- | --- |
| `dispatch_url` | Our dispatch. Empty: made-up work |
| `agencies` | `agency_id`, `dispatch_id` (left out: the same), `name`, `time_zone`, `fleets` |
| `fleets` | `fleet_id`, `name`, `levels` (`WC`, `BLS`, `ALS`, `CCT`): trips and vehicles of these levels belong to it. A fleet may be a part of another, such as those with a paramedic |
| `shift_starts`, `shift_hours` | The hours of the day at which shifts may start, and how long they may be |
| `different_shifts` | At most so many kinds of shift |
| `at_least` | Ambulances on duty at every hour, whatever the numbers say. A contract with a city often names one |
| `wait_percent` | So many of 100 may wait |
| `ready_minutes` | Paid time of each shift for checks and handing over |
| `crew_hour_cents` | What an hour of one crew costs, all together. 0: no costs are shown |
| `weeks`, `try_weeks` | How many weeks to look at, and how many of these to try the plan on |
| `reach` | For the lists of waiting places. Left out: none for this fleet. `minutes` (from the call; 8:59 is 8.98), `turnout_seconds`, `lights_percent`, and `parts_of_the_day_begin`, such as `[7, 19]` |
| `posts` | At the agency: places to wait besides bases and hospitals, `{"place_id", "name", "lat", "lon"}` |

## Addresses

Everything is JSON. Every address only reads. Mistakes come back as `{"code": "...", "message": "..."}`.

| Address | Output |
| --- | --- |
| `GET /v1/fleets` | `{"agencies": [{"agency_id", "name", "time_zone", "fleets": [the fields above]}], "made_up"}` |
| `GET /v1/plan?agency_id=BAY&fleet_id=AMB` | The plan, see below. `again=yes` reads dispatch again; otherwise an answer is good for an hour. `shift_starts=7,19`, `shift_hours=12`, `different_shifts`, `at_least`, `wait_percent`, `ready_minutes`, `weeks` and `try_weeks` change a rule for this one answer |
| `GET /v1/plan.csv?…` | The shifts as `day,start,end,hours,ambulances` |
| `GET /v1/posts?agency_id=BAY&fleet_id=AMB` | The lists of waiting places, see below. `minutes`, `turnout_seconds`, `lights_percent` and `parts_of_the_day_begin` change a rule for this one answer, and `again=yes` as above |
| `GET /healthz` | `{"ok": true}` |

```json
{"agency_id": "BAY", "fleet_id": "AMB", "rules": {}, "from": "2026-06-28", "to": "2026-12-26", "weeks": 26, "tried_from": "2026-11-01", "tried_weeks": 8,
 "trips": 10947, "trips_without_times": 0, "trips_change_percent": 2, "smoothing": "each hour by itself",
 "hours": [{"busy": 0.82, "need": 4, "plan": 4, "now": 3}],
 "plan": {"wait_percent": 5, "learned_wait_hundredths_percent": 410, "crew_hours_a_week": 994, "paid_hours_a_week": 1040, "fewest_paid_hours_possible": 970, "shifts_a_week": 92, "cost_a_week_cents": 6448000,
          "shifts": [{"start": "05:00", "end": "13:00", "hours": 8, "each_day": [0, 3, 2, 2, 1, 1, 0]}],
          "tried_crew_hours_a_week": 924, "tried": {"emergencies": 2120, "waited": 152, "waited_hundredths_percent": 717, "average_wait_seconds": 660, "longest_wait_seconds": 2940, "booked_rides": 1294, "rides_over_15_minutes_late": 45,
          "never_reached": 0, "crew_hours_a_week": 931, "overtime_hours_a_week": 14, "busy_percent": 41, "cost_a_week_cents": 6024900}},
 "now": {}, "same_hours": {}, "others": [], "read_at": "2026-12-31T08:40:00Z", "made_up": true}
```

```json
{"agency_id": "BAY", "fleet_id": "AMB", "rules": {"minutes": 9, "turnout_seconds": 60, "lights_percent": 80, "parts_of_the_day_begin": [7, 19]}, "from": "2026-06-28", "to": "2026-12-26", "weeks": 26, "tried_from": "2026-11-01", "tried_weeks": 8,
 "emergencies_without_a_place": 0, "speed": {"minutes_to_get_going": 1.0, "minutes_a_mile": 2.4, "rides": 10901},
 "parts": [{"from": 7, "to": 19, "emergencies": 4405, "places": [{"place_id": "FIRE-1", "name": "Fire station 1", "kind": "post", "lat": 31.283, "lon": -98.263, "reached_hundredths_percent": 6123, "free_hundredths_percent": 8711}]}],
 "now": {"emergencies": 2120, "reached": 1127, "reached_hundredths_percent": 5316, "none_free": 339, "half_within_minutes": 8.6, "nine_in_ten_within_minutes": 21.5, "miles_to_wait_a_day": 163.7, "moves_a_day": 0},
 "stay": {}, "move_up": {}, "real": {}, "places_looked_at": [{"place_id", "name", "kind"}], "map": [{"lat": 31.285, "lon": -98.265, "emergencies": 41, "in_reach": true}], "read_at": "2026-12-31T08:40:00Z", "made_up": true}
```

- `reached_hundredths_percent` of a place: of the emergencies of this part of the day, so many are in reach when the ambulances wait at this place and all before it. `free_hundredths_percent`: so much of the time at least so many are free.
- `stay` and `move_up` have the shape of `now`. `real` is what dispatch wrote down, or `null`. `nine_in_ten_within_minutes` is -1 when more than one in ten never got an ambulance.
- `map` has squares of 0.01 degrees. **Squares with fewer than three emergencies are left out**, because they could show somebody's home.
- `hours` has 168 entries from Sunday, midnight to one. `each_day` starts with Sunday.
- `now` is a trial like `tried`, with the shifts that were really there. `same_hours` and `others` have the shape of `plan`. `same_hours` is `null` when no plan has so few hours.
- `fewest_paid_hours_possible` has the same ambulances at every hour, with any number of different shifts.
- From `dispatch` it reads `GET /billing`, `GET /shifts` and `GET /setup?patients=no`. Shifts that were dropped or held for an event are left out.

## What it does not know

- **In the plan of shifts, where ambulances stand.** Each trip takes as long as it took then. More ambulances would often start nearer.
- **In the list of places, the roads.** A way is a straight line with a usual speed. Rivers, highways, rush hours and trains are not in it. Nor is whether a place has a toilet and shade and lets you wait, or how tired crews get from moving.
- **People.** Who can work when, rest between shifts, meal breaks, overtime rules, and how many people you have.
- **Vehicles** that break down, and shifts that are dropped. Plan a little more for them.
- **The future.** Holidays, storms and growth. The page says how the last weeks differ from the ones before.
- **Other crews than were asked for.** A fleet is looked at by itself. A basic crew that is busy cannot be seen in the plan for paramedics.
- When crews waited in the past for a booked ride, only the time they drove is known, not when the ride should have been.

## How it was tested

- The solver against every possible answer in 400 small cases. Its bound says how good each answer is.
- The replay against a second one that looks at every minute by itself: 3,000 random cases, all the same.
- Erlang's formula against textbook numbers and a replay of 300 weeks.
- The estimate against the truth in 20 made-up cities.
- The hour that is skipped in spring, and the one that comes twice in autumn.
- The real `dispatch` with ten weeks of trips that can be counted by hand.
- The trial of the waiting places against a second one that goes second by second: 240 random days, every arrival, move and mile the same.
- The page in a browser at four sizes, light and dark, with a check for screen readers.
- 95 faults put in on purpose. 67 were found at once, and new tests find 22 more. The other 6 change nothing that can be seen: a second check behind a first one, or a number that is exactly on a limit.

## Choices

- A plan may hold at most 6 kinds of shift. That costs about 5% more paid hours than free choice, and people can remember it.
- Weeks run from Sunday to Saturday, and only whole weeks count.
- Fewer than 8 weeks of trips give no plan.
- The crew whose shift ends last gets the next trip, so that few finish late.
- For the shared sign-in: `/` is open, `/v1/fleets`, `/v1/plan` and `/v1/plan.csv` need `dispatch.look`, and this part keeps to the agencies in the pass.
