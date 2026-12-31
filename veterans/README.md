# Veterans

The Department of Veterans Affairs (VA) pays for many ambulance trips, but only in certain ways, each with its own conditions and its own last day. This part tells an agency for each trip which of VA's ways fits, what still has to be found out, what has to be sent by when, and whether the veteran may be billed.

The shortest clock is 72 hours: somebody has to tell VA of an emergency by then, or VA can not approve the hospital's care.

It sends nothing. A person calls VA, sends the claim, and writes down here what happened. All data in this folder is made up.

## Run it

```sh
export VETERANS_DB=postgres://user@127.0.0.1:5432/veterans    # DATABASE_URL works too
go build -o veterans .
./veterans demo       # made-up trips of two agencies, in an empty database
./veterans serve      # http://127.0.0.1:8380
```

The tables are made at the start, in a schema named `veterans`. Alone, it only answers the computer it runs on. With `LM_ACCESS_KEYS` set, it takes the signed pass from `access`: `bills.look` to read, `bills.work` to write. Other programs then get in with the key in `LM_VETERANS_KEY`, 24 letters or more, sent as the password.

## VA's five ways to pay

| Way | It takes | Last day for the claim | VA pays | Source |
|---|---|---|---|---|
| `approved` | VA asked for the trip, or approved it before | 180 days after the trip (not confirmed for ambulances) | The charge | VA, Types of Veteran care; 38 U.S.C. 1703D(b) |
| `travel` | A rating of 30 percent, or a service-connected condition, or a VA pension, or an income at or below VA's pension rate. And the trip went to VA, or VA pays the hospital's care | **30 days** after the trip | The charge. From February 16, 2029 no more than Medicare's fee schedule | 38 CFR 70.4(d), 70.10, 70.20(c), 70.30(a)(4); 89 FR 88888 |
| `service` | An emergency from a service-connected condition, or one that made it worse, or any emergency of a veteran totally and permanently disabled by service | 2 years after the trip, or after VA told of a later award | The charge | 38 U.S.C. 1728; 38 CFR 17.120, 17.126 |
| `other` | Any other emergency of a veteran who is enrolled and was treated by VA in the 24 months before. No insurance that covers the trip, and nobody else who owes it | 90 days after the patient left the hospital, died, or the last try with somebody else failed, whichever is latest | 70 percent of Medicare's amount, or the charge if that is less | 38 U.S.C. 1725; 38 CFR 17.1002 to 17.1005 |
| `crisis` | A clinician says it was a suicide crisis. Enrollment is not needed | 180 days after the trip | As `other` | 38 CFR 17.1230 |

Other rules it holds to:

- **72 hours** from the pickup to tell VA of an emergency (38 CFR 17.4020(c)). VA wants to hear it once, and from the hospital if possible, so the program first has the hospital asked. One day before the end it says: tell VA yourself. The text to read out is ready.
- **VA's money is payment in full** for `other` and `crisis`, unless it is sent back within 30 days (38 CFR 17.1005(a)(4), 17.1008, 17.1230).
- **30 days** to answer when VA asks for more. After that the claim counts as given up (38 CFR 17.1004(e)).
- **One year** to ask for a review of a refusal. After a higher-level review or an appeal to the Board there is no second higher-level review.
- **An ambulance can be paid under `other` when VA or another insurance paid the hospital** (38 CFR 17.1003(a)(1)). Deductibles and copayments of another insurance are never paid.

## Who is billed first, and may the veteran be billed

`first` is `va`, `others` or `ask`. When a way other than `other` fits, VA is billed and nobody else. When only `other` is left, the other insurance comes first.

| `may_bill` | When |
|---|---|
| `yes` | The patient is no veteran, nobody has asked and there is other insurance, none of the ways fits, the money went back in time, or a person closed the trip that way |
| `no` | VA may still pay, has the claim, or looks at it again. Also when no insurance pays and nobody has asked whether the patient is a veteran |
| `never` | VA paid |
| `ask` | VA might have paid, and nobody sent a claim in time. That was not the veteran's doing, so a person decides |

That a veteran is not billed while VA may still pay is a choice made here, not a rule of VA.

## What goes in and what comes out

Money is whole cents. Dates are `YYYY-MM-DD`, times are RFC 3339 with their zone. Unknown fields are refused. A refusal is `{"code":"…","error":"…"}` with 400, 403, 404 or 409. Every address starts with `/v1/agencies/{agency_id}`.

| Address | What it does |
|---|---|
| `POST /trips` | `{"trips":[…]}`, 1 to 500 trips. Gives `may_bill`, `why`, `first`, `first_why` and `stage` for each. The same trip again changes nothing; an older `version` is ignored |
| `GET /trips?stage=&find=&limit=` | Finds by last name or number |
| `GET /trips/{trip_id}` | A trip with everything: facts, events, the ways, what to do, the papers, and the two texts `notice` and `statement` |
| `PUT /patients/{patient_id}` | What is known of the person at VA. Counts for all of the person's trips |
| `PUT /trips/{trip_id}/stay` | What is known of the hospital's side |
| `POST /trips/{trip_id}/events` | One thing that happened with VA. With `event_id`, sending it twice makes it once |
| `POST /trips/{trip_id}/events/{event_id}/back` | Takes an entry back. It stays to be seen, struck out |
| `GET /news?after=0` | Lines in order, one whenever `may_bill`, `first` or `stage` of a trip changes. Ask again with the last `seq` |
| `GET` (the agency itself) | What there is to do, the first last day first; what VA may still pay and what it paid |

`GET /v1/me` says who is asking and for which agencies, and gives the words for the codes. `GET /healthz` says whether the database answers.

A trip. Send every trip, also those of patients who are no veterans or whom nobody asked:

```json trip
{"trip_id": "BAY-26-00012", "version": 3, "patient_id": "P-1001", "last_name": "Quintero", "first_name": "Inez", "birth_date": "1950-03-14", "sex": "F", "died_on": "",
 "veteran": "yes", "va_number": "1012345678V123456", "picked_up_at": "2026-03-10T22:30:00-05:00",
 "from": {"name": "", "kind": "home", "street": "10 Quail Ave", "city": "Elmer", "state": "TX", "zip": "77001"},
 "to": {"name": "Bayshore Hospital", "kind": "hospital", "npi": "1234567893", "phone": "281-555-0140", "street": "1 Bay Rd", "city": "Elmer", "state": "TX", "zip": "77002"},
 "emergency": true, "reason": "Chest pain", "requested_by": "Her daughter, by 911", "why_not_va": "The nearest VA hospital is 48 miles away",
 "injury": "", "crisis": false, "report": true, "charge_cents": 120000, "medicare_cents": 60000,
 "payers": [{"name": "Medicare", "kind": "medicare", "state": "open", "paid_cents": 0, "refused_why": ""}],
 "approval": null}
```

| Field | Values |
|---|---|
| `veteran` | `yes`, `no`, or empty when nobody asked |
| `va_number` | VA's own number, 10 digits, a V and 6 digits. A Social Security number is refused; it belongs on the claim, not here |
| `kind` of a place | `va`, `hospital`, `home`, `nursing`, `scene`, `other` |
| `crisis` | The chart speaks of a suicide crisis. A clinician still has to say so |
| `injury` | `work`, `auto`, `other`, or empty |
| `medicare_cents` | What Medicare's fee schedule gives for the trip, for the amount to expect |
| `payers` | `kind`: `medicare`, `medicaid`, `plan`, `workers`, `auto`; `va` is taken as "a veteran". `state`: `open`, `paid`, `refused`. `refused_why`: `not_covered`, `our_mistake` (late, no approval asked), `other` |
| `approval` | `{"number":"…","from":"…","to":"…"}` for a trip VA approved before |

The person at VA. An empty text and `null` mean that nobody knows:

```json veteran
{"veteran": "yes", "enrolled": "yes", "seen_on": "2025-12-01", "rating": 40, "permanent": "no", "pension": "no", "low_income": "no", "award_on": "", "va_number": ""}
```

The hospital's side. `va_decision` is what VA said to the hospital's own bill: `approved` (told in time), `service`, `other` or `refused`:

```json stay
{"service_connected": "no", "crisis": "", "hospital_told": "yes", "told_at": "2026-03-11T09:00:00-05:00", "told_number": "N-10", "va_decision": "approved", "others_paid": "no", "left_on": "2026-03-12", "others_done": ""}
```

An event. `kind` is `told` (with the time), `claim`, `asked`, `answered`, `paid`, `refused`, `refunded`, `review` or `stop`. For `paid`, `cents` is what VA has paid in all, and `way` one of the five:

```json event
{"event_id": "remit-771", "kind": "paid", "on": "2026-04-20", "cents": 120000, "way": "travel", "number": "EFT 771", "text": ""}
```

`refused` takes `why`: `papers`, `late`, `no_hospital`, `not_enrolled`, `travel`, `no_emergency`, `va_near`, `other_cover` or `other`. `review` takes `review`: `supplemental`, `higher` or `board`. `stop` closes the trip: `why` in words, and `"bill": true` if the veteran may be billed.

A line of news:

```json news
{"seq": 12, "trip_id": "BAY-26-00012", "stage": "paid", "may_bill": "never", "why": "VA paid. The veteran is not billed for the rest.", "first": "va", "first_why": "VA's travel benefit: VA pays, and the others do not.", "at": "2026-04-20T14:00:00Z"}
```

`stage` is `none`, `unasked`, `find`, `open`, `wait`, `refused`, `review`, `paid` or `finished`.

## How it was tested

- Every last day has a test on the day itself and the day after; the 72 hours to the minute, also when the time is written in another zone.
- **6,000 made-up trips** (`fake/year_test.go`): an office does only what the program asks, a few days late as offices are, and a made-up VA decides. That VA was written from the rules a second time and shares no code with this part. VA could have paid 2,579 of the trips, $2,943,597. It paid $2,927,617, or 99.5 percent. What was lost: 15 trips whose 72 hours ran out on a weekend while the office was closed. No veteran was billed while VA would still have paid.
- That play found four faults in the program before it was finished, among them a last day counted too early and a question that was never asked. The same person wrote the program, the office and VA, so real VA decisions will surprise it.
- In the same play, 306 more insured trips worth $414,323 were of veterans nobody had asked about. The program can not know them. It counts them and shows a list.
- 40 programs sending at once neither lose nor repeat a line of news. The race checker is clean.
- 40,000 trips: the first page takes 0.3 seconds with 10,000 open trips, everything else less than 0.05.

Run the tests with `VETERANS_TEST_DB` naming an empty database.

## What to know before relying on it

- **It is not legal advice.** Have a billing compliance person read the table of ways.
- **VA's own papers do not agree on `service`.** The rule names ambulances (38 CFR 17.120), and some VA pages say such trips are paid. VA's fact sheet 20-44 of 2022 says they are held against the travel benefit's conditions. This part shows both ways, and the claim goes out within 30 days in any case.
- **The 180 days for approved trips** come from a law about care. Nobody confirmed that they hold for ambulances.
- **The 72 hours** run here from the pickup. The rule says from the beginning of the treatment, which is later, so this is the careful way.
- **Whether a VA hospital was near enough** is asked for as a text for the claim, and not judged.
- **Amounts are only an expectation.** They need `medicare_cents`. Local VA contracts can say otherwise.
- **Care for veterans under a contract** (Community Care Network, Veterans Care Agreement) follows that contract, also for disputes.
- **Weekends:** the 72 hours do not stop for them. Somebody has to look at the list on Saturday and Sunday.
- **Addresses and phone numbers of VA** are as of December 2026.

## What other parts could do with it

- **`app` or `core`**: send every trip to `POST /trips` when it is ready for billing, better on the same day because of the 72 hours. Send it again when a payer answers.
- **`claims`**: it holds a trip with VA and another payer until somebody says who comes first. `first` answers that, and `first_why` fits `payer_order_proof`.
- **`patients`** and **`collections`**: read `GET /news`, and send no bill while `may_bill` is `no`, `never` or `ask`.
- **`hospital`**: the day a patient left the hospital is `left_on`.
- **`payments`**: a payment from VA is an event `paid`, a refusal an event `refused`.
- **`mailroom`**: VA's letters are denials and requests for papers.
- **`access`**: `gate.json` here has the door.
- **`estates`**: a patient who died is for that part, once VA has answered.
