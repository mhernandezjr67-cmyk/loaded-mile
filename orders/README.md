# orders: facilities order rides online, and the certification is signed before the ride

Nursing homes, hospitals and dialysis centers order planned rides on a page instead of by phone. The page asks how the patient is, says what the answers lead to, writes the certification from the same answers, and gets it signed before the ambulance leaves. The ride goes to `dispatch`, and the page shows where it stands.

Why: most planned rides need a signed certification before Medicare is billed. When nobody asks for it at the order, somebody has to chase it for weeks after the ride.

**Test system. Made-up data only.** It answers only on this computer and sends no mail by itself.

## Run it

    createdb orders
    export DATABASE_URL=postgres://localhost/orders
    cd orders
    go run ./cmd/orders demo          # one agency, three facilities. It prints made-up logins
    go run ./cmd/orders serve -demo   # http://127.0.0.1:8200, the office is at /office
    go run ./cmd/orders code KEY      # the six digits an authenticator app would show

With `-demo` and no `DISPATCH_URL` a stand-in plays `dispatch`: rides are booked and drive by the clock. It forgets its rides when the program ends.

| Setting | |
|---|---|
| `DATABASE_URL` | PostgreSQL 13 or newer |
| `DISPATCH_URL`, `LM_DISPATCH_KEY` | where `dispatch` is, and its key when it has one |
| `SITE_URL` | the address facilities and physicians open. It stands in the links. With `https://` the cookie is marked secure |
| `LM_ACCESS_KEYS` | the public key file of the shared sign-in, for the office |
| `LM_ORDERS_KEY` | at least 24 letters, for other programs. Without it their addresses stay shut |

## Who does what

| Who | How they come in | What they do |
|---|---|---|
| Staff of a facility | own login: email, password, six-digit code | order, change a draft, cancel, see where the ambulance is |
| Staff with letters behind the name (RN, LPN, NP, PA, CNS, SW, CM, DP, MD, DO) | the same | also sign, where the rule lets them |
| Whoever leads at a facility | the same | also add people and shut logins |
| The patient's physician | a link by mail, good for 7 days and one answer | read, sign, or say what is not right |
| The office | the shared sign-in (`access`) | see what is not booked, not signed or switched, take in signed paper, write down calls and letters, set facilities up |

A facility sees only its own patients and orders. An agency's data is kept apart by the database itself.

## What the page asks, and what follows

Three questions (sits in a wheelchair, gets up alone, walks), a list of needs, and the condition in the person's own words.

| Answers | The page says | Level |
|---|---|---|
| Can sit, needs nothing | a wheelchair van is enough, and Medicare pays for neither | `WC` |
| Needs a heart monitor or a running IV | an ambulance with a paramedic | `ALS` |
| Needs a ventilator or a medicine pump | an ambulance with a nurse | `CCT` |
| Everything else that fits together | an ambulance | `BLS` |
| "Not sure", or answers that contradict each other | what has to be settled first. It cannot be ordered | |

It also says when Medicare probably does not pay: a doctor's office, a patient who stays in the hospital, or needs that by themselves do not rule out another way to ride (infection, stiff limbs, pain).

**It does not coach.** Before the questions are answered nothing says which answer leads to an ambulance. Every set of answers is kept. When somebody sees "wheelchair van", goes back and changes the answers until it says "ambulance", the office sees that order in its own list. The certification says who answered, on which day, and only what they answered. It never says "bed-confined" when nobody did.

## Which signature a ride needs

| Ride | Who signs | When |
|---|---|---|
| The patient rides again and again: 3 or more round trips in 10 days, or at least one a week for 3 weeks | only the attending physician | before the ride. Good for 60 days |
| Any other planned ride of a patient under a physician's care | the physician. If that cannot be had, one of the others who works for the facility or the physician, knows the condition first hand and says why the physician cannot | before the ride is best, 48 hours after it at the latest |
| The patient lives at home and is not under a physician's direct care | nobody | |
| Wheelchair van | nobody | |

- All orders of a patient count together. When a third order makes the rides repeat, the ones before it need the physician too, and their certifications are written again.
- A physician who signs in the middle of a series covers the rest of it. The page lists the days that are not covered.
- A certification that is still good, for the same places and the same answers, covers the next order without a new signature.
- What was signed cannot be changed. A fingerprint covers the words, the name and the time.
- Missing signatures are asked for the day before the ride, and 20 hours, 44 hours, 5, 9 and 15 days after it. On day 9 the office is told to send certified mail, because Medicare takes the receipt as proof. After 21 days the tries are complete and go out as a message.
- For rides that repeat nothing is asked for once all are over, because a later signature does not count. A paper that was signed in time still does.

Sources: [42 CFR 410.40](https://www.ecfr.gov/current/title-42/section-410.40), [CMS, Provider Compliance Tips: Ambulance Services](https://www.cms.gov/training-education/medicare-learning-networkr-mln/compliance/medicare-provider-compliance-tips/ambulance-services), [Medicare Program Integrity Manual, chapter 3](https://www.cms.gov/files/document/r12633pi.pdf) (electronic signatures, 3.3.2.4). The regulation itself could not be opened when this was written. The rules here are from the CMS page and its transmittals.

## With dispatch

Every 10 seconds, for each agency with a dispatcher's staff ID in its settings:

1. Places and insurers are read (every 10 minutes).
2. New orders are booked with `POST /trips`. The caller's name starts with `Online order 1001,`. A ride that repeats goes out as its first ride and a repeat from the second day on, whose reason ends in `(online order 1001)`.
3. Before a booking is tried again, dispatch is asked for that number. So a lost answer never books twice.
4. Cancelled orders are cancelled there. A ride that is under way is driven to its end.
5. The state of each ride is read, and when the ambulance will be there.
6. Signed certifications are filed with `POST /pcs`.

When dispatch says no, cancels a ride by itself, or cannot be reached for some minutes, whoever ordered gets a mail with the number to call. After the time of the pickup nothing is booked anymore.

## For other programs

All with `Authorization: Bearer LM_ORDERS_KEY`. Errors are `{"code": "...", "message": "..."}`.

`PUT /v1/agencies/{agency_id}` starts or corrects an agency. `GET` on the same address answers the same shape. `dispatch_id`, `dispatcher` and `notice_minutes` stay as they are when they are left out.

```json
{"agency_id": "AAA", "name": "Bluebonnet Sample EMS", "timezone": "America/Chicago", "phone": "555-0100", "dispatch_id": "AGY-CEDAR", "dispatcher": "DSP-CEDAR-01", "notice_minutes": 60}
```

`GET /v1/events?limit=100` gives messages nobody took yet, the oldest first. `POST /v1/agencies/{agency_id}/events/{event_id}/ack` takes one off the list. The same message can come twice, always with the same `event_id`.

```json
{"events": [{"event_id": "signed-CRT-XXXX", "agency_id": "AAA", "type": "statement_signed", "at": "2026-12-31T09:00:00-06:00", "body": {"statement_id": "CRT-XXXX"}}]}
```

| `type` | `body` |
|---|---|
| `mail` | `to`, `subject`, `text`. Names no patient. Can hold a physician's link, so the text is dropped from the database once it is taken |
| `statement_signed` | `statement_id`, `order_id`, `trip_ids`, `pcs_id`, `words`, `oath`, `signer`, `signed_at`, `how` (`login`, `link`, `paper`), `late` (empty when in time), `good_until`, `fingerprint`, `physician_only`. It comes once dispatch has it |
| `statement_missing` | `statement_id`, `order_id`, `trip_ids`, `had_to_be_before`, `tries` (`n`, `at`, `how`, `whom`, `by`, `note`), `certified_mail` |
| `certified_letter` | `statement_id`, `order_id`, `facility_id`, `text` |

`GET /healthz` needs no key: `{"ok": true, "part": "orders", "mode": "test", "last_round_at": "..."}`. `last_round_at` is the last round with dispatch in which nothing went wrong.

## Tests

    TEST_DATABASE_URL=postgres://localhost/orders_test go test ./...
    REAL_PARTS_ADMIN_URL=postgres://localhost/postgres go test ./real        # with the real dispatch of this repository
    go run ./cmd/orders prove -dir /tmp/orders-proof -agencies 3 -days 40    # an empty database whose name ends in "test"
    node test/pages.js http://127.0.0.1:8200 logins.txt                      # every page at 1280 and 320 pixels

`prove` runs the real program for some months in a made-up world. People order, sign, refuse, cancel, forget and try what they may not. Dispatch loses answers. The program is killed at random. At the end every ride in dispatch and every certification is compared with what the people did.

## Choices

- **The link is the proof of who the physician is**, together with the typed name. It goes only to the address the facility wrote down. Before real use somebody has to call the physician's office once and check that address.
- A repeat is at most eight weeks long, so that one signature can cover it.
- Rides sooner than the agency's notice (60 minutes unless changed), and every emergency, are phone calls.
- An order cannot be changed once it is placed. It is cancelled and ordered again, so that a signature always fits what is driven.
- Two facilities that order for the same person have two patients here. Dispatch may have to join them.
- When dispatch files a certification and its answer is lost, it can be filed there twice. That changes nothing for the ride.

## Before real use

- A lawyer has to look at the electronic signature, and at giving facilities a free tool: something of value for whoever sends patients can be a kickback. The page only takes orders and paperwork, and that has to stay so.
- Mail has to be sent by a service with a HIPAA agreement. Nothing here sends it.
- The advice is a summary of Medicare's rules. Medicaid and other plans differ. The agency decides what it sends, and a certification alone never proves that Medicare pays.
