# Coding

Reads a finished chart from `charting`, the crew's own words included, and proposes diagnosis codes, level of service, miles and places. Every proposal carries the exact words or fields it rests on. It also checks codes against the official lists for the day of the trip.

It only proposes. It changes no chart, sends nothing and stores nothing. **Made-up data only.**

## For `app` and `claims`: codes no payer accepts

**47 of the 122 impressions a crew can pick in `charting` are headings, not billable codes**, and so are 36 of the 124 symptoms. NEMSIS uses short codes. A claim needs the full one:

| On the chart | On the claim |
|---|---|
| `T07` multiple injuries | `T07.XXXA` |
| `S79.91` hip injury | `S79.912A` when the crew wrote "left", otherwise `S79.919A` and a question |
| `J96.9` respiratory failure | `J96.90` |
| `I21` heart attack | `I21.9` |
| `M54.5` low back pain | `M54.50` |
| `F11` suspected opioid | A person has to choose |

`app/parts/chart.go` copies the chart's code onto the claim, and `claims` checks only its shape (its open point U22). The made-up payers in `world` do not check either, so no score shows it, although 42 of every 100 emergency calls there use such a code. A real clearinghouse refuses them. The fix is one call, [`Exact`](#go) or [`POST /v1/exact`](#post-v1exact). It settles 40 of the 47, some of them only when the chart says which side. The other 7 go to a person with the reason.

## Try it

Needs Go 1.26 or later. No database.

    cd coding
    go run ./cmd/coding propose testdata/chart.json
    echo "Pt c/o L hip pain after a fall. Denies CP." | go run ./cmd/coding read
    go run ./cmd/coding check S79.91 2027-01-05
    go run ./cmd/coding search 2027-01-05 bed sore left heel
    go run ./cmd/coding serve                      # http://127.0.0.1:8096

The service has no sign-in. Keep it on the same computer as the program that asks.

## Rules it keeps

- **Nothing without words behind it.** `narrative[from:to]` is exactly the text shown.
- **A denied, past, suspected or someone else's problem is not coded.** Neither is what dispatch said, or a warning such as "call 911 if chest pain returns". Each is listed in `not_used` with the reason.
- **A crew's guess is not a diagnosis.** "Possible stroke" gives the facial droop and the slurred speech. A break nobody X-rayed is coded as an injury. ICD-10-CM guideline IV.H says so for care outside a hospital.
- **The chart's own impression comes first.** Words make it exact, or show that it does not fit.
- **The level never goes up on words alone.** If the crew wrote about an IV the treatment list does not show, a person is asked and the level stays.
- **Codes are checked for the day of the trip.** The lists change every October 1 and April 1.
- **The book's "never together" rules** are kept, such as weakness with muscle weakness.
- **What it cannot settle it asks**, in neutral words that never say which answer pays more.

## How well it reads

I wrote 190 made-up narratives with an answer for each, in many styles and with spelling mistakes. The last three sets were written **after** the rules and run once before anything was changed because of them. These are those first scores:

| Set | Narratives | Main code right | Main code wrong | No code given | Codes that must not appear, and did |
|---|---|---|---|---|---|
| Second | 60 | 46 | 7 | 7 | 0 of 24 |
| Third | 60 | 42 | 8 | 10 | 2 of 22 |
| Fourth | 40 | 32 | 4 | 4 | 1 of 14 |
| **Together** | **160** | **120 (75%)** | **19 (12%)** | **21 (13%)** | **3 of 60** |

"No code given" includes 14 where asking a person was the right answer. After the fixes the same 160 score 147 right, 3 wrong and 10 with no code, which says little, because the rules had seen them.

**Read these numbers with care.** There was no impression on these charts, only words. On a real chart the crew's own choice comes first and this mostly makes it exact. The same author wrote the rules, the narratives and the answers, and is not a certified coder. Real crews will write things nobody thought of. Before it is used for real claims, a certified ambulance coder should score it on several hundred real charts.

**On the made-up year of [`world`](../world)**, 18,599 finished charts with a truth to compare: places 18,599 right with the agency's list of homes; main diagnosis 18,222 right, 377 left to a person, none wrong; level and miles, nothing wrong. The first run there found two mistakes of mine, now fixed: a ride home from dialysis got the letter for the scene of an accident (`world/BUGS.md` 75), and a chart with a blank crew level was taken as a crew with no paramedic. World's charts are simpler than real ones, so this shows that the parts fit together and not how well it reads a real crew.

Other tests: every code in the word list and every choice on the chart is checked against the official lists, random text cannot break it, and a chart takes about 4 thousandths of a second.

## Inputs and outputs

### POST /v1/propose

`chart` is the chart as `GET /api/v1/agencies/{agency_id}/trips/{trip_id}` gives it in `charting`. `agency` holds chart codes. A treatment on neither list goes to a person, because each state decides what is advanced care.

`places` are the ones the agency goes to again and again, each with its letter on a claim: `D` tests or treatment, `E` a home that looks after people, `G` a dialysis unit in a hospital, `H` hospital, `I` a place to change ambulances, `J` a dialysis center of its own, `N` skilled nursing facility, `P` doctor's office, `R` private home, `X` a stop at a doctor's office. A chart says only "nursing home", so without this list the same home is asked about on every ride. Capital letters, commas and "The" make no difference in a name. When the list and the chart cannot both be right, a person is asked.

```json
{
  "chart": {"agency_id": "AGY-CEDAR", "trip_id": "TRP-ABCDEFGHJKLM", "service_date": "2027-01-05", "narrative": {"text": "Pt c/o L hip pain after a fall. L leg shortened and rotated. Denies CP."}},
  "agency": {"als_procedures": ["268400002"], "bls_procedures": ["371907003"], "als_calls": ["2301021"], "places": [{"name": "Heron Lake Rehab", "letter": "N"}]}
}
```

The answer, for a chart that also has the call, the miles and the places:

```json
{
  "agency_id": "AGY-CEDAR", "trip_id": "TRP-ABCDEFGHJKLM", "service_date": "2027-01-05",
  "ready": false,
  "diagnoses": [
    {"code": "S79.912A", "title": "Unspecified injury of left hip, initial encounter", "main": true, "settled": true, "why": "the crew's words say so",
     "evidence": [{"where": "narrative/text", "words": "L hip pain", "from": 7, "to": 17}, {"where": "narrative/text", "words": "L leg shortened and rotated", "from": 32, "to": 59}]},
    {"code": "W19.XXXA", "title": "Unspecified fall, initial encounter", "main": false, "settled": true, "why": "how it happened, for use beside the injury", "evidence": [{"where": "narrative/text", "words": "after a fall", "from": 18, "to": 30}]}
  ],
  "also_true": [],
  "level": {"hcpcs": "A0429", "name": "Basic life support, emergency", "title": "Ambulance service, basic life support, emergency transport (bls-emergency)", "settled": true, "why": ["an emergency, and the chart lists no advanced care"], "evidence": [{"where": "trip/service_type", "words": "Emergency Response (Primary Response Area)"}]},
  "miles": {"tenths": 64, "settled": true, "why": "from the chart: odometer", "evidence": [{"where": "loaded_miles", "words": "6.4"}]},
  "places": {"origin": "R", "destination": "H", "modifier": "RH", "settled": true, "evidence": []},
  "need": [{"fact": "cannot_walk", "evidence": []}],
  "questions": [{"about": "places", "question": "Is \"Ridgeline Care\" a skilled nursing facility or a home that only looks after people?", "evidence": []}],
  "not_used": [{"words": "CP", "use": "denied", "from": 68, "to": 70}]
}
```

- `ready` is true when there is a diagnosis and no question is open.
- `also_true` holds lasting conditions that were not why the ambulance came.
- `level`, `miles` and `places` are null when nobody was carried.
- `about` is `diagnosis`, `level`, `miles`, `places` or `need`. A diagnosis question can have `choices` of `code` and `title`.
- `use` is `denied`, `history`, `only_possible`, `someone_else`, `dispatch`, `advice`, `list`, or `not_together:` with the book's words.
- `fact` is one of `cannot_walk`, `cannot_sit`, `cannot_get_up`, `bed_confined_in_words`, `moved_by_stretcher`, `sheet_moved`, `restrained`, `needs_oxygen`, `needs_monitor`, `isolation`, `spine_held`, `suction`.

### POST /v1/exact

Turns a chart choice into a code a payer accepts that day. `side` is `left`, `right` or empty.

```json
{"day": "2027-01-05", "code": "M25.55", "side": "left"}
```

```json
{"code": "M25.552", "why": "the side comes from the crew's words", "settled": true}
```

`settled` false means a person should look. `code` can then be empty.

### POST /v1/check

Up to 1,000 diagnosis, HCPCS or ZIP codes, and any two that may not stand together.

```json
{"day": "2027-01-05", "codes": ["I21", "R53.1", "M62.81"]}
```

```json
{
  "answers": [
    {"code": "I21", "day": "2027-01-05", "known": true, "valid": false, "why": "I21 is a heading, and a claim needs one of the codes under it",
     "row": {"code": "I21", "title": "Acute myocardial infarction", "from": "2023-10-01", "to": "", "billable": false},
     "more": [{"code": "I21.9", "title": "Acute myocardial infarction, unspecified", "from": "2023-10-01", "to": "", "billable": true}]}
  ],
  "never_together": [{"a": "R53.1", "b": "M62.81", "words": "under R53.1 the book excludes: muscle weakness (generalized) (M62.81)"}]
}
```

`known` false means the day is outside the lists. A ZIP code's row also has `state` and `area` (`urban`, `rural`, `super_rural`).

### GET /v1/search?day=2027-01-05&words=hip+fracture

Everyday words first, then the official index. Up to 25.

```json
{"codes": [{"code": "S72.009A", "title": "Fracture of unspecified part of neck of unspecified femur, initial encounter for closed fracture", "from": "2023-10-01", "to": "", "billable": true, "matched": "hip fracture"}]}
```

Errors are `{"error": {"code": "...", "message": "..."}}` with 400, 404, 413 or 422. `GET /healthz` answers `{"ok": true, "part": "coding"}`.

### Go

```go
p, err := coding.Propose(chartJSON, coding.Agency{...})
code, why, settled := coding.Exact("S79.91", "2027-01-05", coding.Details{Side: "left"})
a := codes.Diagnosis("I21", "2027-01-05") // a.Valid, a.Why, a.More
```

## The official lists

| List | Days covered | From |
|---|---|---|
| ICD-10-CM, 98,405 codes, with the notes and the alphabetic index | 2023-10-01 to 2027-09-30 | CMS and CDC, eight editions through April 1, 2027 |
| HCPCS level II, 9,318 codes and modifiers | 2024-01-01 to 2027-03-31 | CMS quarterly files |
| ZIP codes with Medicare's rural marks, 42,957 | 2023 to 2027 | CMS yearly files |

`go run ./cmd/build-tables -in DIR` builds them again. The top of `cmd/build-tables/main.go` says how to lay out the files. **They need a new edition every quarter.** After the last day covered, answers say `known: false` and nothing is guessed. The notes and the index come from the newest edition only.

## Choices made

- Several codes that differ only by detail nobody wrote down become the "unspecified" code when the book has one.
- With a side nobody named, the "unspecified side" code is given and a person is asked. Some payers refuse such codes.
- Poisoning with no word about intent is proposed as accidental, as guideline I.C.19.e says, and always goes to a person.
- Paralysis of the right side counts as the side used most, and the left as not, as guideline I.C.6.a says.
- On an emergency, an old condition is never the main code. If nothing else is written, a person is asked.
- Burns, pregnancy, poisoning, choking, gunshot and stab wounds always go to a person. Their codes need facts a narrative rarely settles.
- A nursing home on the chart gets no letter, because it can be a skilled nursing facility (`N`) or a home that only looks after people (`E`).

## Not built

Other languages than English, handwriting, codes for procedures, a screen (the questions are meant for `workspace`), and learning from a coder's corrections.
