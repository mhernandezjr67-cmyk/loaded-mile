# Costs

Most ambulance agencies know what a ride brings. Few know what it costs. This part spreads everything an agency spends in a month over the rides that used it, to the cent. Then it says which contracts lose money, how many rides a month it takes to lose nothing, and the lowest price that still covers the cost. **Made-up data only.**

## Run it

Needs Go 1.26 or newer and PostgreSQL 16 or newer.

    export DATABASE_URL=postgres://owner:password@localhost/costs
    go build -o costs-bin ./cmd/costs
    ./costs-bin demo            # three made-up agencies with their last twelve months
    ./costs-bin serve -demo     # http://127.0.0.1:8190, pick a made-up person

| Setting | What it does |
| --- | --- |
| `DATABASE_URL`, `ADDR` | The database (its login needs CREATEROLE), and where it answers; `127.0.0.1:8190` unless set. Only this computer can reach it |
| `LM_COSTS_KEY` | Lets other programs in at `/v1/`. At least 24 letters |
| `LM_ACCESS_KEYS` | The public key file of the `access` sign-in. With it, only requests that carry a pass from there get in |
| `FACILITIES_URL`, `LM_FACILITIES_KEY` | Sends the lowest prices to `facilities` after each approval, until it takes them |
| `DISPATCH_URL` with `LM_DISPATCH_KEY`, `HOURS_URL`, `FLEET_URL` | Where calls, hours on duty, pay, fuel and repairs come from by themselves |
| `APP_DATABASE_URL`, `APP_SETUP` | A login that can read the books of `app`, and its setup file. What was charged and paid comes from there |
| `LM_TRIAL` | When set, nothing is read and nothing is sent |

**Who sees it:** only people with `people.manage` at the agency, because costs show what an agency pays its people. A biller does not.

## How a cost gets to a ride

| Cost | Spread by | Goes away |
| --- | --- | --- |
| `crew_pay` Crews' pay | Hours on duty | With hours on duty |
| `crew_benefits` Crews' payroll taxes and benefits | Hours on duty | With hours on duty |
| `dispatch_pay` Dispatchers | Calls | Never |
| `office_pay` Office and management | Everything else | Never |
| `medical_director` Medical director | Everything else | Never |
| `mechanic_pay` Mechanics | Miles | Never |
| `station` Stations: rent or what they lose in value | Hours on duty | Never |
| `station_running` Stations: power, water, insurance, repairs | Hours on duty | Never |
| `ambulance` Ambulances: lease or what they lose in value | Hours on duty | With hours on duty |
| `ambulance_insurance` Ambulances: insurance, license, registration | Hours on duty | With hours on duty |
| `fuel` Fuel | Miles | With the ride |
| `repairs` Repairs, tires and service | Miles | With the ride |
| `other_vehicles` Other vehicles | Everything else | Never |
| `equipment` Monitors, stretchers, radios | Hours on duty | With hours on duty |
| `medical_supplies` Medical supplies | Rides | With the ride |
| `drugs` Drugs | Rides | With the ride |
| `uniforms` Uniforms, linen, cleaning | Hours on duty | With hours on duty |
| `billing` Billing fee | What was charged | With the ride |
| `training` Training and certificates | Hours on duty | With hours on duty |
| `liability` Liability insurance | Everything else | Never |
| `software` Software and phones | Everything else | Never |
| `other` Everything else | Everything else | Never |

- **By hours on duty:** the hours an ambulance was on calls go to those calls by their minutes. The hours it stood ready go to its calls in equal parts, because each call needs somebody to be ready. A cost for all ambulances is first cut by how long each group was on duty.
- **Calls where nobody was carried** cost money too. The rides of the same contract carry them. Without one, the rides of the same ambulances do.
- **By everything else:** in proportion to what a ride costs already.
- **Bought for years:** an ambulance is written down once, as its price less what it will still sell for, and for how many months. A station shared with a fire department counts with the percent that ambulances use.
- **Nothing is lost:** the program works in millionths of a cent and rounds once, at the end. All rides together cost exactly what was spent.

## Where it comes from

Every 15 minutes, for the last three months or so (`-read-every`). It only reads, and the same news twice changes nothing.

| From | What | How it is used |
| --- | --- | --- |
| `dispatch` | Shifts | Hours on duty. A group is BLS, ALS, specialty care or wheelchair vans, by the vehicle. A shift held for an event is a group of its own |
| `dispatch` | Trips | Minutes from leaving to being free, miles from the odometer or else the estimate, and the level by what was ordered. A trip that was called off while an ambulance was on its way is a call where nobody was carried. One called off before that cost nothing |
| `app` | The books | Charged, paid and open for each trip, and who pays first. A trip that is not billed yet counts as open |
| `facilities` | Trips a facility pays | The facility is the contract. Needs `LM_FACILITIES_KEY`; without it there are no contracts |
| `hours` | Approved pay periods | Crews' pay. A period in two months is cut by its days. While a period of the month is not approved, the page asks |
| `fleet` | Fuel, repairs, tires, insurance, supplies used | One sum a month for all vehicles |

The rest is typed or comes in a file: payroll taxes and benefits, what ambulances lose in value, stations, the office. When a part does not answer, what it said before stays, and the page says so.

## What it answers

| It says | When |
| --- | --- |
| Loses money | A settled ride brings less than it adds by itself (what goes away with the ride) |
| Helps, below its share | It brings more than that, and less than its full cost. Without it the agency is worse off, unless an ambulance can go off duty |
| Carries its share | It brings its full cost or more |
| Too few to say | Under 10 settled rides |

- **Only settled rides** are compared with their cost. Rides that wait for money are counted beside them.
- **The lowest price** is a price a ride for each level and one price a mile. Charged together, they bring back at least what the rides of each level cost. `facilities` checks contracts against it.
- **Try out a price:** what a contract would bring and add in a month, how many more hours on duty it takes, and the lowest price that loses nothing. It counts no more calls an hour than the agency's busiest month had.
- **A price below cost** to a place that also sends Medicare patients can look like paying for them ([OIG opinion 99-02](https://oig.hhs.gov/compliance/advisory-opinions/99-02)). The page says so. That is a question for a lawyer.

## A month

1. Trips and hours on duty come in by themselves. Costs come from other parts, from a CSV file, or are typed.
2. When the month is over, the page asks about what looks wrong: a cost that every agency has or that most months before had, an amount more than twice or less than half the usual, ambulances on calls for longer than they were on duty, calls without time or miles.
3. A person adds what is missing, or says why it is right. Then somebody approves the month.
4. The answers rest on the approved months of the last twelve. When a cost, a trip's time or its miles change later, the month says so and has to be approved again. Money that comes in later changes no cost.

A cost is never changed or deleted. It is taken back with a reason, stays in the list, and can be counted again.

The file's first row names the columns `month`, `kind`, `amount`, and if you like `ambulances`, `months`, `share`, `note`. Either every row is taken in or none.

## JSON

`Authorization: Bearer KEY`. Money is in whole cents, dates are `YYYY-MM-DD`, months `YYYY-MM`, miles in tenths. An unknown field is refused. Up to 1,000 at a time. The highest `version` of each ID wins, in whatever order they come, so sending something twice is harmless.

| Call | What it does |
| --- | --- |
| `PUT /v1/agencies/ID` | Starts an agency, or corrects it: `agency_id`, `name`, `timezone`, `owner` (`for_profit`, `nonprofit`, `government` or empty). `GET` reads it |
| `POST /v1/agencies/ID/trips` | Every call an ambulance went to |
| `POST /v1/agencies/ID/duties` | Every time an ambulance was on duty, on the day it began |
| `POST /v1/agencies/ID/costs` | Costs from another part, which `source` names. One that a person took back stays so |
| `GET /v1/agencies/ID/months/2026-11?rides=1` | One month: `state`, sums, ambulances, questions, and with `rides=1` the cost of every ride |
| `GET /v1/agencies/ID/year?to=2026-11` | The twelve months: `contracts`, `payers`, `levels`, `ambulances`, `break_even` |
| `GET /v1/agencies/ID/prices` | The lowest prices, from approved months only. 409 without one |
| `POST /v1/agencies/ID/offer` | Tries out a price |

<!-- trips -->
```json
{"trips": [{"trip_id": "T-1", "version": 3, "service_date": "2026-11-02", "pool": "planned", "level": "A0428", "minutes": 74, "miles_tenths": 112, "empty_miles_tenths": 60, "payer": "Medicare", "contract": "Oak Hospital", "charge_cents": 98000, "paid_cents": 31250, "open_cents": 0, "gone": false}]}
```

`pool` is any name for a group of ambulances that work alike, the same in `duties`. `level` is `A0428`, `A0429`, `A0426`, `A0427`, `A0433`, `A0434`, `A0130` (a wheelchair van), or empty when nobody was carried. `minutes` run from the call until the ambulance is free. `gone` takes a trip out again.

<!-- duties -->
```json
{"duties": [{"duty_id": "D-1", "version": 1, "date": "2026-11-02", "pool": "planned", "minutes": 600, "gone": false}]}
```

<!-- costs -->
```json
{"source": "ledger", "costs": [{"cost_id": "2026-11-fuel", "version": 1, "kind": "fuel", "pool": "", "cents": 412050, "month": "2026-11", "months": 1, "share_bps": 10000, "note": "", "gone": false}]}
```

`kind` is one from the table above (its short name), or money that is not for a ride: `in_city` (city, county or district), `in_members` (memberships), `in_grants` (grants and gifts), `in_events` (standing by at events), `in_state` (state programs), `in_other` (other income).

<!-- offer -->
```json
{"rides_a_month": 40, "level": "A0428", "pool": "planned", "miles_tenths": 90, "empty_tenths": 60, "minutes": 70, "base_cents": 14500, "mile_cents": 500}
```

The answers take one more line each. `POST` of trips, duties or costs gives `{"taken": 1, "old": 0}`. A problem gives `{"code", "message"}`.

## Test it

    TEST_DATABASE_URL=postgres://owner:password@localhost/costs_test go test -race ./...     # LONG=1 for five times as many random months
    DATABASE_URL=.../costs_test ./costs-bin prove -dir /tmp/costs -agencies 8 -size 150 -kill-every 350ms
    ./costs-bin serve -demo & node test/pages.js http://127.0.0.1:8190

They wipe that database, so its name must end in "test".

### Results on December 31, 2026

- **Twice the same rules:** [check/slow.go](check/slow.go) says the rules again, in fractions and one call at a time. In 220,780 rides of 10,000 random months, none was further than 0.98 cents from it, and every month added up exactly.
- **Largest proof:** 8 agencies and 12 months, 109,660 calls, $56,322,125.43. The town forgets costs, types a zero too many, takes the wrong line back, and corrects trips after the approval. 4,518 messages, of which 1,643 were repeated or old. The program was killed 110 times. Every month added up to the cent, every contract got the right verdict, and `facilities` (a stand-in that refuses every third time) had the newest prices.
- **Mistakes on purpose:** 20 small mistakes were put into the code, one at a time. The tests catch all 20, and the made-up town alone 8. At first the tests missed 4, and got what was missing.
- **With the real parts:** `dispatch` played October and a part of November 2026 for its two sample agencies, and `hours` and `fleet` ran with their own samples. A separate script added up what the three say: 1,998 rides, minutes, miles, hours on duty and money were the same here, but for one cent of a pay period cut at the end of a month. The money of 1,456 trips that `app prove` left behind fits `app`'s books trip by trip.
- **Pages:** 164 page views at two sizes without an error, down to 320 pixels wide, and a label on every field.
- **Odd input:** 969 requests with broken text, huge numbers and impossible dates, without a server error.

## Choices I made

- One person approves a month. Nothing is paid because of it.
- The billing fee is spread by what was charged, not by what was paid, because that is known at once and does not change.
- A price is only worked out for months with rides and costs. Without an approved month the page shows numbers and says that they are not approved. `facilities` gets none.
- The comparison with other agencies is [MedPAC's](https://www.medpac.gov/document/june-2026-report-to-the-congress-medicare-and-the-health-care-delivery-system/) average cost of a ride by kind of owner, for 2022 and 2023 in dollars of 2022.

## Medicare's data collection

From 2020 to 2024 Medicare picked agencies that had to report their costs for a year, and one that did not could lose 10% of its Medicare ambulance payments for a year ([42 CFR 414.610(c)(9)](https://www.law.cornell.edu/cfr/text/42/414.610)). Nobody is picked now. Medicare [wrote](https://www.cms.gov/ambulance-news-announcements) that it will take this up again in the rules for 2028. The page "The costs in Medicare's groups" adds the costs up the way that form was cut. **It is not the form**, which also asked for hours of each kind of worker, volunteers and square feet.

## What other parts should know

- **`access`:** [gate.json](gate.json) is ready to be copied into `access/gate/parts.json`.
- **`hours` and `fleet`** have no key for programs. With the sign-in on (`LM_ACCESS_KEYS`) they answer nobody but people, so this part cannot read them then, and says so. They need a `programKey` like `dispatch` has one.
- **`dispatch`** counts no miles without a patient, so fuel is spread by miles with one.

## Limits

- It is not bookkeeping, and no accountant has looked at it.
- "More hours on duty" assumes calls spread out as they did in the busiest month. Calls that come all at once need more.
- Which cost goes away when is the table above, the same for every agency.
- The time a crew needs after a call counts only when it is in `minutes`.
- The level is the one that was ordered, not the one that was billed. The two can differ after coding.
- Reading `app` and `dispatch` of one running system at the same time was tried only with `ops up`, where there are few trips.
