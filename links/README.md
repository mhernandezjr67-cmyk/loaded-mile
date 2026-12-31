# Links

`app` runs the trips, the claims and the patients' bills. Four parts beside it know things it needs, and need things it knows: [veterans](../veterans), [hospital](../hospital), [estates](../estates) and [members](../members). This part carries the facts between them, so that nobody types a trip twice, and lists what only a person can put right.

It reads the books of `app` with a login that can change nothing. It never changes a bill, a claim or a pause there. All data in this folder is made up.

## What goes where

| From | To | What |
|---|---|---|
| `app` | `veterans` | Every trip with a patient, up to two years back: places, times, charge, the other insurers and what they said |
| `app` | `hospital` | Trips of the last 90 days to or from a hospital that is set up there. It is found by its name |
| `app` | `members` | Every open patient bill, and again each week while it stays open, as a fee can come late. An agency without a program is left out |
| `app` | `estates` | A death in the crew's care, a death or a bankruptcy that patient billing noted, and from then on everything that person owes |
| `hospital` | `veterans` | The day the patient left. VA's last days run from it |
| `hospital` | `estates` | A death in the hospital, with everything that person owes |

What a person wrote in one of these parts is never written over. When the hospital corrects a day, the day is corrected, unless a person had changed it.

## What a person is told

| Kind | When | What to do |
|---|---|---|
| `stop_bill` | The patient is being billed, but VA may still pay, or the patient died or is bankrupt | Pause the bill |
| `tell_death` | The hospital says that the patient died, and patient billing does not know | Tell patient billing the same day |
| `not_dead` | The hospital took that back | Call the hospital |
| `write_off` | A court or a last day has ended the debt, and the balance still stands | Have the write-off approved |
| `membership` | A membership pays the patient's share | Take it off the bill |
| `va_first` | VA pays first by law, and another insurer still has the claim | Put VA first |
| `insurance` | The hospital has an insurance on file that billing does not | Add it |
| `tell_estate` | An estate has a representative | Send the letters there |

A line goes away by itself once it is put right. Somebody can also set it aside with a reason. It comes back when what it says changes.

## Run it

```sh
export LINKS_DB=postgres://user@127.0.0.1:5432/links          # its own database; DATABASE_URL works too
export APP_DATABASE_URL=postgres://reader@127.0.0.1:5432/app  # a login that can only read
export APP_SETUP=/path/to/app/setup.json
export VETERANS_URL=http://127.0.0.1:8380 HOSPITAL_URL=http://127.0.0.1:8360 ESTATES_URL=http://127.0.0.1:8390 MEMBERS_URL=http://127.0.0.1:8350
go build -o links .
./links serve        # http://127.0.0.1:8400, looks for changes every minute
./links once         # one look, then stop
```

A part that is not named is left out. A part that is connected later gets everything from the beginning. `ops` sets all of this by itself.

With `LM_ACCESS_KEYS` set, the page takes the signed pass from `access`: `bills.look` to read, `bills.work` to set a line aside. The parts are then asked with `LM_VETERANS_KEY`, `LM_HOSPITAL_KEY`, `LM_ESTATES_KEY` and `LM_MEMBERS_KEY`. Other programs get in here with `LM_LINKS_KEY`.

## How it carries

- Each minute it compares a short mark of every trip with the one it saw last, and opens only the trips that changed. What a part already has is not sent again.
- **A part that does not answer** holds up nobody else. Its trips come again each minute until it takes them.
- **A trip that a part does not take** is listed with the reason, and the others go through. It is tried again when the trip changes, and once a day.
- News is read by its number, so nothing is missed after a stop. Stopping it dead at any point only makes it repeat something, and every part takes the same message twice without harm.
- Two copies can run. One works and the other waits.

## Addresses

All below `/v1/agencies/{agency_id}`. Errors are `{"code":"…","error":"…"}`.

| Address | What it does |
|---|---|
| `GET` (the agency itself) | How each part is doing, how many lines wait by kind, what was not taken |
| `GET /found?kind=&aside=&limit=100` | The lines, the weightiest kind and the most money first. `aside=yes` gives those set aside |
| `GET /trips/{trip_id}` | One trip: its lines, what each part said last, when each part last took it |
| `POST /trips/{trip_id}/found/{kind}/aside` | `{"why":"Agreed with the clinic"}` |
| `POST /trips/{trip_id}/found/{kind}/back` | `{}` puts it on the list again |

`GET /v1/me` says who is asking and for which agencies. `GET /healthz` says whether the database answers.

One line of the list:

```json found
{"trip_id": "BAY-26-00012", "kind": "stop_bill", "title": "A bill should stop", "text": "The patient is being billed $265.32, but: VA has the claim.",
 "do": "Pause the bill in patient billing, and look at the trip under Veterans.", "cents": 26532, "opened_at": "2026-12-31T18:00:00Z"}
```

## How it was tested

- **With the real parts and real books.** `app prove` ran 500 made-up trips of three agencies and was held half way, with 403 trips begun. This part carried them to the four running programs in one second. 89 hospital messages were then sent: 8 of them had an insurance that billing did not know for a trip still open, and 5 told of a death of a patient with an open bill. It listed those 13 and nothing else, and took 73 discharge days and 33 deaths over.
- **While `app` worked.** The season then ran on to its end with this part looking every three seconds. All 500 trips had arrived, nothing was refused, and one more look at the end found nothing left to carry.
- **Every kind of line** has tests for when it has to be there and when it must not.
- **With four small stand-in parts:** a part that is away, a wrong key, a refused trip among good ones, a part connected later, corrected days, a death taken back, a membership program that starts later.
- **Size:** 20,000 trips took 10 seconds at the first look, and 0.02 seconds when nothing had changed.

Run the tests with `LINKS_TEST_DB` naming an empty database. With `LINKS_TEST_APP` and `LINKS_TEST_SETUP` naming the books of a finished `app prove`, those are read too.

## What to know before relying on it

- **It tells people, and does not act in `app`.** Pausing a bill, a write-off and a new insurance are decisions of patient billing, which has its own rules for them.
- **It is up to a minute behind**, and longer while a part is away. The page says so.
- **Hospitals are matched by name.** Spaces, points and capital letters do not matter, another word does. A hospital that is set up under another name than in the charts gets no trips.
- **A case number or a chapter** is read from the note that patient billing wrote. When it is not there, `estates` asks for it.
- **`members` is asked with the whole balance as coinsurance**, because the bill does not say which part is a deductible. What insurance does not cover at all is told apart.
- **What it keeps of patients:** trip numbers, `app`'s own code for the person, and what the parts said, which can hold an insurance number and the day of a death. No names, birth dates or addresses.
