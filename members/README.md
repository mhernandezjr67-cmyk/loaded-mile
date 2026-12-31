# Members

Many ambulance services sell memberships. A household pays a yearly fee, and when one of them rides, the agency takes what the insurance leaves over as paid. This part runs such a program: what has to be in order before one may be sold, who is a member on the day of a ride, and what the patient still owes.

It sends nothing and bills nobody. All data in this folder is made up.

## Run it

```sh
export MEMBERS_DB=postgres://user@127.0.0.1:5432/members    # DATABASE_URL works too
go build -o members .
./members demo       # a made-up program with 260 households, in an empty database
./members serve      # http://127.0.0.1:8350
```

The tables are made at the start, in a schema named `members`. Alone, it only answers the computer it runs on. With `LM_ACCESS_KEYS` set, it takes the signed pass from `access`: `bills.look` to read, `bills.work` to write. Other programs then get in with the key in `LM_MEMBERS_KEY`, 24 letters or more, sent as the password.

## The rules it holds to

From Texas, 25 Tex. Admin. Code 157.11(m) and Health and Safety Code 773.011:

| Rule | What happens here |
|---|---|
| The state approves the program before anything is advertised, offered or paid | Nothing can be sold until the day is written down |
| The county judge permits sales in a county, the mayor in a town | Each area needs its own permission |
| Where another agency answers 911, it and the state get written notice 30 days before enrollment | The area stays closed without it |
| The state gets the contract, and copies of all advertising 30 days before enrollment | Sales stop until then |
| A bond covers all the money taken in; a government may insure itself | A sale that would pass the bond is refused, also when many people sell at once. Fees promised and not yet paid count |
| A membership runs for one year at most, and who joins late pays no more than the share that is left | The fee is worked out by the day and rounded down |
| People with Medicaid may not be offered a membership | The household must be asked. If a member turns up with Medicaid, a person is told |
| After enrollment the state gets each member's name, address, day and fee; every year the total; the program is looked over every year | Reminders, and the list as CSV |

From the federal side (OIG Advisory Opinion 03-11 and the OIG's guidance for ambulance suppliers, 68 FR 14245): the fees, taken together, have to come near what the members would have paid in deductibles, coinsurance and copays. Otherwise the membership can be seen as a hidden waiver of what Medicare patients must pay, which is a kickback. This part works that out for all members and for those with Medicare, from the rides so far.

## What a membership takes off a ride

| Case | Answer |
|---|---|
| A member, fee paid in full before the day of the ride, every insurer has answered, ride was needed | The deductible, coinsurance and copay are taken off. What no insurance covers is still owed |
| An insurer has not answered | `wait`. The insurance always comes first |
| Nobody insures the member | The percentage in the terms is taken off the whole bill |
| Not medically necessary, not that kind of ride, fee not paid, another day, rides used up | The patient is billed |
| Same name with another birth date, nobody said whether the ride was needed, or the patient has Medicaid | A person has to look |

## What goes in and what comes out

Money is whole cents. Dates are `YYYY-MM-DD`. Unknown fields are refused. A refusal is `{"code":"…","error":"…"}` with 400, 403, 404 or 409. Every address starts with `/v1/agencies/{agency_id}`.

| Address | What it does |
|---|---|
| `POST /trips` | Asks what a membership does for a ride, and keeps the answer. Asked again with other facts, the new answer counts |
| `POST /trips/look` | The same, and keeps nothing |
| `POST /memberships` | Sells a membership. With `membership_id`, sending it twice makes it once |
| `GET /memberships?find=&period_id=&limit=` | Finds by name, address or number |
| `GET /memberships/{membership_id}` | One household, with its money |
| `POST /memberships/{membership_id}/payments` | `{"payment_id":"…","paid_on":"…","cents":6500,"how":"Check 1204"}`; below zero for money given back |
| `POST /memberships/{membership_id}/leave` | `{"on":"…","why":"…"}` ends it; with `person_id`, one person leaves |
| `GET /renewals?days=60` | Households whose year ends soon and who have not joined again |
| `GET /periods/{period_id}/list?as=csv` | The list for the state. People who never paid are not on it |
| `PUT /program` | `{"version":3,"program":{…}}`. The year, prices and terms stay as they are once somebody bought them |
| `GET` (the agency itself) | The program, what is not in order, the money against the bond, the federal test, and each year's total |

`GET /v1/me` says who is asking and for which agencies, and `GET /healthz` whether the database answers.

A ride:

```json trip
{"trip_id": "BAY-26-00012", "claim_id": "CLM-1001", "patient_name": "Stroud, Ada", "patient_dob": "1950-03-04", "trip_date": "2027-03-01", "emergency": true,
 "payer": "medicare", "insurance_decided": true, "medically_necessary": "yes",
 "deductible_cents": 0, "coinsurance_cents": 9000, "copay_cents": 0, "not_covered_cents": 1200, "charge_cents": 100000}
```

`payer` is `medicare`, `medicaid`, `other` or `none`. `medically_necessary` is `yes`, `no` or `unknown`. `charge_cents` counts only when nobody insures the patient.

The answer:

```json answer
{"outcome": "waive", "code": "share", "waive_cents": 9000, "owe_cents": 1200, "membership_id": "M-1001", "person_id": "M-1001-1", "period_id": "2027", "medicare": true,
 "why": "The fee stands in the place of the deductible, the coinsurance and the copay. What the insurance does not cover at all is still owed."}
```

`outcome` is `waive`, `bill`, `wait` or `person`. `code` says why: `share`, `nothing_left`, `uninsured`, `insurance_first`, `not_a_member`, `not_that_day`, `fee_not_paid`, `kind_not_covered`, `not_needed`, `trips_used`, `not_insured`, `birth_date`, `need_unknown`, `medicaid`.

A new membership:

```json membership
{"period_id": "2027", "area_id": "RIDGE", "kind": "household", "address": "104 Elm St, Ridge, TX 77002", "phone": "555-0104", "no_medicaid": true, "enrolled_on": "2027-01-10",
 "people": [{"name": "Stroud, Ada", "dob": "1950-03-04", "medicare": true}, {"name": "Stroud, Milo", "dob": "1985-06-07"}]}
```

## How it was tested

- Every rule in the tables above has a test on the day it starts and the day before, among them the 30 days, the year from a leap day, and the day of the ride against the day of the payment.
- The fee is never above the fair share, checked for every day of a year at four prices.
- The federal test was given 2,000 made-up households that ride at a known rate. It came within 12 percent of the true cost, and warned when the fee was below it and not when it was above.
- Twelve people selling at once could not pass the bond.
- The door refuses broken JSON, zero bytes, other sites and other agencies' people. A name that a spreadsheet would run as a formula is made harmless in the CSV.

Run the tests with `MEMBERS_TEST_DB` naming an empty database.

## What to know before relying on it

- **It is not legal advice.** Have a health care lawyer read the contract, the fee and the first year's test.
- **"Come near" has no number.** The OIG gives none. This part warns when the fees are below what members would have paid, and does not say how far above is fine.
- **How a household's fee is split** for the Medicare test is a choice made here: evenly between its people.
- **Rides of the last 60 days** are left out of the pace, as insurers may not have answered. Early in a year there is no answer yet.
- **Only Texas.** Other states ask for other things, and some treat memberships as insurance.
- **No rule sets refunds** for people who leave early. What the contract says is for a person to follow; the payment can be written down below zero. A membership whose fee went back no longer counts as paid.
- **Air ambulance memberships** follow other rules and are not covered.

## What other parts could do with it

- **`access`**: the gate needs `members` in its list of parts, with `bills.look` and `bills.work`.
- **`payments` and `app`**: ask `POST /trips` when a claim's last insurer has answered and before the patient gets a statement, and post `waive_cents` as an adjustment. `wait` and `person` mean no statement yet.
- **`collections`**: ask before a debt goes out. A member's share is not a debt.
- **`coverage`**: when it finds Medicaid for a member, ask again; the answer will be `person`.
- **`clients`**: fees are the agency's money, and belong in its month-end report.
