# Controlled drugs

The log of an ambulance agency's controlled drugs, such as fentanyl, ketamine and midazolam. It follows every container from the supplier to the safe, the ambulance and the patient or the drain, and says at once when one is missing, who had it last, and what does not fit. The DEA's [rule for ambulance agencies](https://www.federalregister.gov/documents/2026/02/05/2026-02288/registering-emergency-medical-services-agencies-under-the-protecting-patient-access-to-emergency), in force since March 9, 2026, asks for these records.

**Made-up data only.** There is no live mode, and nothing is reported to the DEA from here. This is software, not legal advice.

## Run it

Needs Go 1.26 and PostgreSQL 16.

    export DATABASE_URL=postgres://user:password@localhost/loadedmile
    go run . serve      # page and JSON interface on http://127.0.0.1:8955
    go run . demo       # the same with three made-up weeks; needs an empty database
    go run . prove      # a made-up agency with crashes; needs an empty database

| Setting | Meaning |
| --- | --- |
| `DATABASE_URL` | PostgreSQL. Everything stays in the schema `drugs` |
| `DATA_DIR` | Folder with `setup.json`. Default `data`. The first start writes a made-up one |
| `DRUGS_CHARTING_USER`, `DRUGS_CHARTING_PIN` | A billing sign-in of [`charting`](../charting/README.md), whose address is `charting_url` in the setup. Its sample is `BILL-1` with `135791` |
| `LM_ACCESS_KEYS`, `LM_DRUGS_KEY` | The keys of [`access`](../access/README.md), and the key for other programs (24 letters or more) |
| `LM_TRIAL` | Shown on the page. Nothing leaves this part anyway |

With the sign-in, `trips.look` reads and `trips.work` writes down counts, doses, waste, moves and what a hospital gave after a call. `people.manage` receives from suppliers, sends away, takes out wrong records, settles questions and sees the lists for an inspector. A person's `access_user_id` in the setup ties the sign-in to the name in the log: whoever signed in is who did it, whatever the message says.

## How it works

**The log is only added to.** A mistake is taken out by another record that says why, and both stay.

**Nothing is decided when a record comes in.** Ambulances work where there is no signal, so records come late and in the wrong order. Each time, the whole story of the container is told again from the beginning, in the order things happened. A count that misses a vial asks a question; when the phone finds a signal and the dose from an hour before arrives, the question is answered and closes by itself.

**Every container has its own number**, on its label. Counts name what was found, not how many.

| Question | When |
| --- | --- |
| `missing` | A count did not find it. Says who had it last, the next working day for the written notice to the DEA, and the 45th day for Form 106 ([21 CFR 1301.76](https://www.ecfr.gov/current/title-21/chapter-II/part-1301/subject-group-ECFRa7ff8142033a7a2/section-1301.76)). Holidays are not known here |
| `left_over` | Opened more than 12 hours ago, and nobody wrote down what became of the rest |
| `moved`, `never_received`, `received_twice`, `after_end`, `too_much`, `found_again` | The records of a container do not fit together |
| `no_witness`, `own_witness` | Waste that nobody else watched |
| `no_order`, `may_not_give`, `no_patient`, `two_patients`, `expired_given` | A dose without a standing or verbal order, by somebody who may not give it, without a trip, for two trips, or after its last day |
| `chart_only`, `log_only`, `differs`, `chart_unclear`, `other_person`, `no_chart` | The crew's chart and the log do not say the same drug, amount and person. 0.075 mg and 75 mcg are the same. No finished chart after three days |
| `station_too_early` | Drugs came to a station before the 30th day after the DEA was told about it (1301.20(b)) |
| `told_late` | A hospital's restock at a station, or a move between stations, was heard of after more than 72 hours (1304.27(c)) |
| `not_counted`, `expired`, `expires_soon`, `registration`, `inventory`, `closed_place` | A place not counted within `count_every_hours`; dates that end; the first inventory, and the next within two years ([1304.11](https://www.law.cornell.edu/cfr/text/21/1304.11)) |

`missing`, `left_over`, `never_received` and `too_much` cannot be closed with a note. They need a record: a count that finds it, a dose, a waste, a finding, or the record that was wrong.

**For an inspector.** One PDF or a table for each list, with every fact the rule names: doses and waste (1304.27(a)), received (b)(1), sent away (b)(2) and (4), moved between our places (b)(3), thefts and losses, and records taken out. The inventory is made from the counts of a day and refuses while a place that holds something was not counted that day.

## Setup

```json
{
  "made_up_data": true,
  "charting_url": "http://127.0.0.1:8090",
  "agencies": [{
    "agency_id": "AG1", "charting_id": "", "name": "Bayou Sample EMS", "time_zone": "America/Chicago", "count_every_hours": 24,
    "places": [
      {"place_id": "SAFE", "name": "Main safe", "kind": "registered", "address": "100 Sample Street, Houston, TX 77001", "dea_number": "MB1234563", "registration_until": "2029-02-28"},
      {"place_id": "ST2", "name": "Station 2", "kind": "station", "base": "SAFE", "address": "200 Sample Street, Houston, TX 77002", "dea_told_on": "2026-04-01"},
      {"place_id": "M1", "name": "Medic 1", "kind": "vehicle", "base": "ST2"}
    ],
    "people": [{"person_id": "BAY-101", "access_user_id": "", "name": "Jude Okafor", "title": "Paramedic", "may_give": true, "until": ""}],
    "items": [{"item_id": "FENT", "name": "Fentanyl citrate", "form": "50 mcg/mL, 2 mL vial", "schedule": "II", "holds": "100", "unit": "mcg", "rxnorm": "4337"}],
    "standing_orders": [{"item_id": "FENT", "by": "Dr. Ines Sample", "from": "2026-01-01", "until": ""}]
  }]
}
```

`person_id` is the `user_id` in charting. `rxnorm` is the code of the drug in a chart. An empty `charting_id` is the same as `agency_id`.

## JSON interface

Dates are `YYYY-MM-DD`, moments RFC 3339. Amounts are text in the item's unit with up to three decimals, such as `"62.5"`. A refusal is `{"code": "...", "message": "..."}` with a status of 400 or more.

### In: `POST /v1/records`

```json
{
  "message_id": "phone-7-000123", "agency_id": "AG1", "type": "give", "at": "2026-06-10T14:05:00-05:00", "by": "BAY-101",
  "place_id": "M1", "trip_id": "T1", "vials": [{"vial_id": "V00042", "amount": "75"}]
}
```

The same `message_id` with the same content again changes nothing, so a phone may send it until it hears an answer.

| `type` | Fields beside the first five |
| --- | --- |
| `receive` | `place_id`; `vials` with `item_id`, `lot`, `expires_on`; `outside`: `{"kind": "supplier" or "hospital", "name", "address", "dea_number", "person", "invoice"}` |
| `move` | `place_id`, `to_place_id`, `vials`, `handed_to` (who took them; empty: the same person) |
| `count` | `place_id`, `vials`: every one that was found, or none; `witness` |
| `give` | `place_id`, `trip_id`, `vials` with `amount`; `verbal_order_by`, empty when the standing order covers it |
| `waste` | `place_id`, `vials` with `amount`, `manner`, `witness` (a `person_id`, or a name such as a nurse's), `reason` |
| `send` | `place_id`, `vials`, `outside` (`kind` may be `destroyer`; `person` is the name and title of who took them), `manner`, `reason` |
| `finding` | `vials`, `finding` (`theft`, `loss`, `error`), `reason`, `dea_told_on`, `form_106_on`: what became of a missing one |
| `void` | `of`: the `message_id` of the record that is wrong; `reason` |

Answer: `questions` are those open now about these containers and, after a count, about those the place should hold.

```json
{"message_id": "phone-7-000123", "seen_before": false, "questions": [{"question_id": 8, "kind": "missing", "subject": "V00042|missing:c1", "vial_id": "V00042", "text": "...", "happened_at": "2026-06-10T21:05:00Z", "due_on": "2026-06-11", "opened_at": "2026-06-10T21:06:10Z"}]}
```

### Out

| Call | Answer |
| --- | --- |
| `GET /v1/stock?agency_id=` | `{"stock": [{"place_id", "item_id", "containers", "open_containers", "next_expires_on", "counted_at", "vials"}]}` |
| `GET /v1/vials/{vial_id}?agency_id=` | One container: `status` (`stock`, `open`, `used`, `gone`, `missing`, `lost`, `unknown`), `place_id`, `left`, `given`, `wasted`, `not_found_at` and all its `records` |
| `GET /v1/questions?agency_id=` | `{"questions": [...]}` as above |
| `POST /v1/questions/{question_id}/close` | In: `{"agency_id", "by", "note"}` |
| `GET /v1/inspection?agency_id=&place_id=&from=&to=&format=` | `place_id` is a registered place; its stations and vehicles are in it. `format` is `pdf`, `csv` with `table=` (`doses`, `received`, `moved`, `sent`, `missing`, `taken_out`), or empty for JSON |
| `GET /v1/inventories?agency_id=`, `GET /v1/inventories/{date}/document?agency_id=` | All inventories; one as PDF |
| `POST /v1/inventories` | In: `{"agency_id", "date", "hour": "opening" or "closing", "by"}` |
| `GET /v1/people?agency_id=&from=&to=` | For each person: containers used, the part of them given to patients, waste without a witness, containers missing after they had them last. Numbers, not accusations: who works most nights gives most doses |
| `GET /v1/agencies`, `GET /healthz` | |

## Test it

    TEST_DATABASE_URL=postgres://owner:password@localhost/postgres go test -race ./...

Without that setting the tests that need a database are skipped.

**The proof.** A made-up agency with a safe and five ambulances works for a year. It knows where each container really is. People steal, forget to write down a dose, waste without a witness, chart another amount and put a vial in a pocket. About one record in seven comes hours late, some come twice, and the program is stopped in the middle of its work. In the end the place, the state and what is left of every container, and exactly the right questions about each container and each trip, must be the truth. Reports are in [`results/`](results).

| World | Records | Came hours late | Containers | Vanished, all found out | Questions that later records answered | Crashes | Comparisons | Wrong |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 13,195 | 1,948 | 3,800 | 64 | 1,800 | 66 | 18,808 | 0 |
| 2 | 13,080 | 1,947 | 3,800 | 59 | 1,665 | 73 | 18,813 | 0 |
| 3 | 12,982 | 1,979 | 3,700 | 55 | 1,988 | 67 | 18,355 | 0 |

**Broken on purpose.** 31 faults were put into the code one at a time. The tests caught 20 at once and 8 more after tests were added. The other three change nothing that can be seen: they only make it read more than it needs.

**With the real `charting`.** A test makes charts with charting's own code. The program also signed in to the running `charting` with its sample charts and read them; no sample chart holds a controlled drug.

## Not connected yet

- **`crew`** could send doses, waste and counts from the crew's phone. The records are made for that: they may come late, twice and in any order.
- **`access` and `ops`** do not know this part. It keeps to their rules (`serve`, `migrate`, `-addr`, `DATA_DIR`, `/healthz`, the signed pass) and needs an entry there. A right of its own, such as `drugs.manage`, would be better than `people.manage`.

## Choices made

- 12 hours for the rest of an opened container, a count every 24 hours and three days for a chart are ours, not law. So is the witness for waste: the rule names a witness only "if applicable".
- A record that cannot be true still goes into the log and becomes a question. Only what no person could mean is refused, because a phone that waited hours for a signal cannot ask its owner any more.
- A `finding` does not judge whether a loss is "significant". A person does, and the question gives the days for the case that it is.
- Whether Texas asks for more than the DEA was not looked into.
- Form 222, Form 106 and the DEA's own sites are not filled in from here.
