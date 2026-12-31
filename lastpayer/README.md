# Who else can pay

A patient without insurance often pays nothing, and the ride is lost. But somebody else may have to pay, or may do it when asked in time. This part looks at every such ride, says who that is and why, and shows **the last day** for each. People ask, call and write. The part never sends anything.

Made-up data only. Nothing here was checked by a lawyer or a billing expert. That has to happen before real use.

## Who is asked

| `source` | Who | Last day |
|---|---|---|
| `custody` | The county, for people in its jail or under its guard. The state for its prisons. For somebody only under arrest by a city's police it is not settled, so both are asked. | none is known to us |
| `emergency_detention` | The one named in the agreement with the police, when an officer had somebody taken to a mental health facility. Without an agreement, the county. | none is known to us |
| `medicaid` | Texas Medicaid, when the patient applies after the ride. | see below |
| `county` | The county's program for people without money, or the hospital district. | a call within 72 hours of learning the patient's county, and a letter by the 5th working day |
| `crime_victims` | The state's fund for victims of a crime. The victim applies, then we send the bill. | 3 years for both |

**Medicaid, and the change on January 1, 2027.** An application made in 2026 reaches back three months before its own month. One made from January 1, 2027 reaches back two. So for rides in September and October 2026 the last day is December 31, 2026. For a ride from November 2026 on, it is the end of the second month after the ride.

Texas Medicaid takes children, pregnant women, people of 65 or older or with a disability, and some who care for a child. Income counts too, and this part does not ask for it: whoever may fit should apply. It does not ask or keep anybody's immigration status.

**The chart only makes somebody ask.** Words such as "jail", "stab wound" or "suicidal" in the chart open a question. They never decide anything.

**Hold the patient's bill.** While somebody else may pay, `hold` is true. No other part obeys that yet: `GET /v1/work` lists these rides.

## Run it

```
LM_TEST=1 go run . serve -data ~/lastpayer
```

Open http://127.0.0.1:9005. `ops` starts it with everything else.

| Setting | What |
|---|---|
| `DATA_DIR` or `-data` | A private folder. Everything is in `entries.jsonl`, and nothing in it is ever changed. |
| `APP_DATABASE_URL`, `APP_SETUP` | The books of the joined program, read only. Without them, rides come only by `POST /v1/rides`. |
| `-every` | How often the books are read. 10 minutes when it is left out. |
| `LM_ACCESS_KEYS`, `LM_LASTPAYER_KEY` | The shared sign-in, and the key for other programs. People need `bills.look` to read and `bills.work` to change. |

From the books come finished rides with a patient, without any insurance, on which something is still owed. When insurance is found or the bill is paid, the ride leaves the list by itself.

Checked with real books: while `app prove` ran 600 made-up trips, the list was read four times and compared with a count in plain SQL. It showed the uninsured rides still unpaid, and not those whose insurance was still being looked up. The books of a finished run are read by the tests with `LASTPAYER_TEST_APP` and `LASTPAYER_TEST_SETUP`.

## For other programs

Money is whole cents, dates are YYYY-MM-DD, IDs are text.

`POST /v1/rides` takes `{"rides": [...]}` and answers `{"news": 1}`, the number that was new or changed. One wrong ride refuses the whole list. The same list can be sent every day. Send a ride again with `settled` when nobody has to look any more.

`GET /v1/work` answers `{"today": "...", "due": [...], "hold": [...]}`. `due` are rides with something to do or to ask, the nearest last day first. `hold` are rides whose patient should get no bill now.

Errors are `{"code": "...", "message": "..."}`: `bad_json` (400), `programs_only` (403), `refused` (422), `not_saved` (503).

A ride:

| Field | What |
|---|---|
| `agency_id`, `trip_id` | needed |
| `patient_id` | shows more rides of the same patient |
| `patient_name`, `birth_date`, `phone`, `home_city` | from the chart |
| `service_date` | needed |
| `charge_cents` | the whole bill |
| `emergency` | true for an emergency |
| `from`, `reason` | the kind of place and the complaint, in the chart's words |
| `died` | the patient died |
| `settled` | insurance was found, or nothing is owed any more |

`GET /v1/work` adds:

| Field | What |
|---|---|
| `next` | `do`, `ask`, `wait` or `nothing` |
| `last_day` | the nearest last day |
| `hold` | somebody else may still pay |
| `closed` | why a person closed it |
| `facts` | what people found out. Something nobody knows is left out: `pregnant`, `disabled`, `cares_for_child`, `cannot_pay`, `custody` (`none`, `county_jail`, `city_police`, `state_prison`, `federal`), `emergency_detention`, `detention_agreement`, `crime` (`none`, `assault`, `drunk_driver`, `hit_and_run`, `other`), `reported_to_police`, `county`, `county_known_on` |
| `options` | one for each source: `source`, `state`, `why`, `do`, `last_day`, and `ask` with the facts somebody has to find out |
| `steps` | what people did: `source`, `kind`, `date`, `cents` (what it pays), `note` |

`state` is `do`, `ask`, `wait`, `granted`, `refused`, `late`, `unlikely` (no sign of it) or `no` (does not fit). `kind` is `applied`, `phoned`, `written`, `billed`, `granted` or `refused`.

## Where the rules come from

- Medicaid months: Public Law 119-21, section 71112. The form for months before the application is H1113 of the Texas Health and Human Services Commission.
- Prisoners: Code of Criminal Procedure, article 104.002. For people under arrest who are not in the county's jail yet, the Attorney General's opinions do not settle every case.
- Emergency detention: Health and Safety Code 571.018 (costs, and $50 for a ride inside the county) and 573.005 (the agreement).
- County care: Health and Safety Code, chapter 61. Call and letter: 61.032. Ambulances are left to each county: 61.0285.
- Crime victims: Code of Criminal Procedure, chapter 56B. Payment in full: 56B.104. After all others: 56B.462.

## Choices

- Working days count holidays as working days, so the day shown is never too late.
- The day shown for the call to the county is the second day, because the 72 hours end by the hour.
- 45 days without an answer make a ride come back to the top, 90 for the crime victims' fund. These are our numbers, not the law's.
- What a person finds out counts for one ride. Other rides of the same patient are shown with it.
- When nobody wrote down the county within 30 days of the ride, the county is not asked for any more. It comes back when somebody writes it down.
- A ride older than three years is not read from the books.
