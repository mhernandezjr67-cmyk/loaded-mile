# Accidents

After a car crash, a fall or an injury at work, somebody else's insurance may have to pay for the ambulance. This part finds out who, asks for what is missing, says what may be billed now and what has to wait, and looks after the liens and the offers until the money is in. Each decision shows the law beside it. **Made-up data only. Nothing is mailed, filed or billed.**

This is software, not legal advice. Have a Texas lawyer read the rules and the lien papers before any real use.

## Run it

Needs Go 1.26 or newer and PostgreSQL 16 or newer.

    export DATABASE_URL=postgres://owner:password@localhost/accidents
    go build ./cmd/accidents
    ./accidents migrate         # build or update the tables; the login needs CREATEROLE
    ./accidents demo            # two made-up agencies, half a year of accidents up to today; takes about a minute
    ./accidents serve -demo     # http://127.0.0.1:8140, pick a made-up person

Run `./accidents` alone to see every command. It answers only on this computer and works as the limited database role `accidents_app`.

| Setting | What it does |
| --- | --- |
| `DATABASE_URL` | The database |
| `ADDR` or `-addr` | Where it answers; `127.0.0.1:8140` unless set |
| `LM_ACCIDENTS_KEY` | Lets the `agencies` part start an agency here with `PUT /v1/agencies/ID`, or correct its name, address, phone number, time zone and lien form. At least 24 letters; without it that address stays shut |
| `LM_ACCESS_KEYS` | The public key file of the `access` sign-in. With it, only requests that carry a pass from there get in |
| `-demo` | Lets you pick a made-up person. It does nothing when `LM_ACCESS_KEYS` is set |
| `LM_TRIAL` | When set, `serve` shows pages and does no daily work |

Without `LM_ACCESS_KEYS` or `-demo`, the pages stay shut and only the JSON interface works.

## Test it

    TEST_DATABASE_URL=postgres://owner:password@localhost/accidents_test go test -race ./...
    ./accidents serve -demo & node test/pages.js http://127.0.0.1:8140
    DATABASE_URL=postgres://owner:password@localhost/empty_test ./accidents prove -dir /tmp/proof

1. **Tests** wipe that database, so its name must end in "test". Without `TEST_DATABASE_URL` the database tests are skipped, or fail when `CI` is set.
2. **Pages** opens every page as three people at desktop and phone width. Needs Node with Playwright.
3. **Proof** plays a made-up town against the real program over HTTP. The town reacts: insurers pay, refuse or stay silent, patients answer the first, second or third letter or never, a county clerk records liens, a lawyer offers less. Each of its 36 stories says beforehand which bills must go out, in which order, who pays and where it ends. The town shares no rule with the program. Messages come twice and out of date, and the program is killed at random.

### Results on December 31, 2026

- **Largest proof:** 8 agencies and 12 months of accidents, played for two and a half years: 3,456 trips in the 34 stories there were then, 16,057 decisions, 7,394 letters. 8,880 messages, of which 2,189 were repeats or old. The program was killed 207 times. Every bill went to the right payer in the right order, 1,632 liens were filed and 1,536 ended, and every cent matched.
- **The rules alone:** 65 cases written by hand, and 1.45 million combinations of facts that must never bill an injured worker or a Medicaid patient, never ask two payers for the same money, and never wait without an end.
- **Any order:** 60 random sets of trips, sent once together and once in pieces and mixed up, gave the same result.
- **Found this way and fixed:** a Medicare patient got a first bill after its last legal day; a new lien was drafted right after Medicare was chosen; a question that came up late was never asked in a letter.
- **Can the checks fail?** Twenty rules were broken on purpose, one at a time. The tests caught all twenty. The town alone caught 17; it was blind to nine at first, and got sharper eyes and two more stories. The three it still misses change nothing it can see from outside.
- **Pages:** 168 page views with no error, nothing wider than the screen, and a label on every field. 2,984 requests with broken text, huge numbers and impossible dates gave no server error.

## Who pays, and in which order

A missing fact is never guessed. We write to the patient, and a page asks a person.

| Order | Who | When | What has to wait | Source |
| --- | --- | --- | --- | --- |
| 1 | Workers' compensation | The patient was working, and the employer has it. Bill within 95 days. The carrier has 45 days to answer | The patient is never billed. The patient's own coverage waits; Medicare may pay for now after 120 days of silence | [Labor Code 408.027](https://texas.public.law/statutes/tex._labor_code_section_408.027), [413.042](https://texas.public.law/statutes/tex._labor_code_section_413.042), [42 CFR 411.45](https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-B/part-411/subpart-C) |
| 2 | The car's own insurance: injury protection (PIP) or medical payments | A car crash. Whose fault it was does not matter. Every Texas policy has PIP unless the owner refused it in writing | Others wait 60 days, a health plan 45, Texas Medicaid 110, Medicare 120. The insurer owes a penalty after 30 | [Insurance Code 1952.152](https://law.justia.com/codes/texas/insurance-code/title-10/subtitle-c/chapter-1952/subchapter-d/section-1952-152), [1952.157](https://texas.public.law/statutes/tex._ins._code_section_1952.157) |
| 3 | A health plan that pays us directly, Medicare Advantage, VA or TRICARE | Always, whoever was at fault. The plan collects from the other side itself | Our claim against the other side, and any lien | [Property Code 55.004(g)](https://texas.public.law/statutes/tex._prop._code_section_55.004) |
| 3 | The other side, with a **Medicare** patient | Somebody else is at fault and their insurer or the patient's lawyer is known | Medicare waits 120 days after the trip. Then a person chooses: bill Medicare and drop the claim and the lien, or keep them and never bill Medicare | [42 CFR 411.50](https://www.law.cornell.edu/cfr/text/42/411.50), [MSP Manual 2, 40.2](https://www.cms.gov/files/document/r12436msp.pdf) |
| 3 | The other side, with a **Texas Medicaid** patient | Only when their insurer agreed in writing to pay. Otherwise Medicaid is billed within 95 days, and the state is told about the other insurance | Medicaid waits 110 days. The patient is never billed | [1 TAC 354.2322](https://regulations.justia.com/states/texas/title-1/part-15/chapter-354/subchapter-j/division-3/section-354-2322), [354.1003](https://www.law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-354-1003) |
| 3 | The other side, with **no coverage** | Somebody else is at fault and their insurer or the patient's lawyer is known | The patient | [Property Code, chapter 55](https://texas.public.law/statutes/tex._prop._code_section_55.002) |
| 4 | The patient | Nobody else pays. A first bill has to go out by the first day of the 11th month after the trip, also while we wait for a settlement. A patient's lawyer may get it instead | | [CPRC 146.002](https://texas.public.law/statutes/tex._civ._practice_and_remedies_code_section_146.002) |

More rules:

- **Medicare and Medicaid, or a plan and Medicaid:** Medicare or the plan is billed as usual. What it leaves over goes to Texas Medicaid and never to the patient, even when Medicaid pays nothing. For most of these patients that is federal law ([Social Security Act 1902(n)(3)(B), CMS MLN7936176](https://www.cms.gov/files/document/mln7936176-prohibition-billing-qualified-medicare-beneficiaries.pdf)). A few could be billed, but nothing here says who, so nobody is.
- **Two years after the accident** the patient can no longer sue, or two years after turning 18. A person is then asked whether a lawsuit was filed. [CPRC 16.003](https://texas.public.law/statutes/tex._civ._practice_and_remedies_code_section_16.003)
- **Hurt on purpose:** nobody is insured for that, so there is no claim and no lien. The page points to the state's fund for victims of crime.
- **Private charts:** when the codes show that the patient did it, nobody writes, no accident is opened, and the page says only that no accident is on file.
- **A crash report** with names is not something an ambulance service may simply ask for. [Transportation Code 550.065](https://texas.public.law/statutes/tex._transp._code_section_550.065) names who may, and ambulances are not on the list. So we ask the patient, or their lawyer.

Where a trip can stand: `ask`, `comp`, `no_fault`, `liability`, `choice`, `health`, `patient`, `person`, `done`, `none`.

## The lien

A Texas ambulance service can hold on to a part of what the other side pays the patient. The program drafts a lien as soon as the law gives one, and drops the draft when it no longer does.

| Rule | |
| --- | --- |
| Who | Somebody else was careless, care began within 72 hours of the accident, and the county has no more than 800,000 people in the 2020 census. That leaves out Harris, Dallas, Tarrant, Bexar, Travis, Collin, Denton, Hidalgo, El Paso and Fort Bend |
| How much | What is still owed, never over $1,000, for all rides of one patient after one accident together |
| Not when | Workers' compensation pays, a health plan pays us directly, the patient's own coverage has or gets the bill, or the patient was paid already |

| Step | Who does it | What the program watches |
| --- | --- | --- |
| Sign the notice | Someone who may approve | It needs the patient's name and address. From here on its words cannot change |
| The clerk records it | Someone writes down the day and number | It only counts when the clerk has it before the patient is paid |
| Tell the patient | A letter goes out by itself | By the 5th business day after we hear from the clerk. We count holidays as business days, so we are never late. Not needed when the patient signed the agency's form with the lien paragraph in bold 14 point type |
| End it | Someone who may approve signs, and the clerk records it | To do as soon as nothing is owed, or before Medicare is billed |

## Questions, letters and offers

- **Questions** go to the patient, or to the patient's lawyer, on day 0, 14 and 30. After 45 days we go on without an answer. We stop earlier when only 20 days are left to bill the patient's own coverage. A letter never says what is wrong with the patient.
- **A new question** that no letter has asked gets letters and 45 days of its own.
- **Every 60 days** the other side's insurer or the lawyer is asked how the claim stands.
- **An offer** for less than what is owed needs a second person, and the database enforces that. When the agreed money is in, the rest is let go, or the patient owes it. Medicare and Medicaid patients never owe the rest.

## JSON in

Every request needs `Authorization: Bearer KEY`. Make a key with `accidents add-key`.

`POST /v1/feed` takes trips that are new or changed, and letters that were mailed. Send every trip, also those that are no accident: the answer tells billing to go ahead. Sending the same `message_id` again is harmless. An older `version` changes nothing.

<!-- feed -->
```json
{
  "message_id": "trips-0001",
  "agency_id": "BAY",
  "trips": [
    {
      "trip_id": "TRP-1001",
      "version": 1,
      "patient_id": "PAT-77",
      "patient": "Jane Sample",
      "address": "5 Elm St, Tyler, TX 75701",
      "birth_date": "1980-05-05",
      "signed_lien_form": false,
      "clues": { "codes": ["S13.4XXA", "V43.52XA", "Y99.8"], "call": "traffic_accident" },
      "accident": {
        "auto": { "has": "no" },
        "fault": "other",
        "other_name": "Dana Driver",
        "liable": { "has": "yes", "name": "Other Side Mutual", "claim_number": "OS-5512", "address": "PO Box 9, Austin, TX" }
      },
      "bill": {
        "service_date": "2026-03-08",
        "service_time": "14:10",
        "state": "TX",
        "county": "Smith",
        "charge_cents": 184250,
        "open_cents": 184250,
        "health": { "kind": "medicare", "name": "Medicare" },
        "bills": []
      }
    }
  ],
  "mailed": []
}
```

The answer:

<!-- taken -->
```json
{ "trips": 1, "mailed": 0, "states": { "liability": 1 } }
```

A refusal has a code for programs and a sentence for people:

<!-- problem -->
```json
{ "code": "bad_bill", "message": "trips[0].bill: health.kind is not known." }
```

| Field | Values |
| --- | --- |
| `clues.codes` | ICD-10 codes of the chart. V, W, X and Y codes say how it happened, Y92 where, and Y99 whether at work |
| `clues.call` | `traffic_accident`, `fall`, `assault`, `animal_bite`, `industrial_accident`, `struck_by_object`, `burn`, `injury`, `sick_person`, `transfer`, `other` |
| `accident.happened`, `at_work`, `suit` | `yes`, `no`, or empty |
| `accident.kind` | `vehicle`, `fall`, `assault`, `animal`, `product`, `other` |
| `accident.place` | `own_home`, `other_home`, `business`, `street`, `health_facility`, `work`, `school`, `other` |
| `accident.role` | `driver`, `passenger`, `on_foot_or_bike` |
| `accident.fault` | `other`, `self`, `nobody`, `unknown` |
| `accident.comp`, `auto`, `liable`, `attorney` | `has` is `yes`, `no`, `unknown` or empty. Also `name`, `claim_number`, `address`, `phone`. On `auto`: `pip` and `medpay`, `yes` or `no`; `pip` is `no` only when it was refused in writing. On `liable`: `accepted`, when they agreed in writing to pay |
| `accident.date`, `time`, `settled_on` | The day and time it happened, and the day the patient was paid. Without a date, a first ride counts as the day of the accident |
| `bill.health.kind` | `medicare`, `medicare_and_medicaid`, `medicare_advantage`, `medicaid`, `commercial`, `federal`, `none` |
| `bill.health.medicaid` | `true` when the patient has Medicaid beside a plan, such as Medicare Advantage. A patient with Medicaid never gets a bill |
| `bill.health.assigned` | The patient signed the benefits of a `commercial` plan over to us |
| `bill.health.filing_days` | The plan's own limit. 0 means 95 days for a plan, and 365 for VA, TRICARE and Medicare Advantage |
| `bill.bills[]` | Bills sent so far. `kind`: `workers_comp`, `auto_no_fault`, `liability`, `health`, `patient`. `status`: `sent`, `paid`, `denied`, `withdrawn`. `on` is the day it was sent, `answered_on` the day of the answer, `paid_cents` what came in. `reason` of a denial: `not_work`, `no_coverage`, `used_up`, `other` |

`mailed` takes `{"letter_id": "...", "on": "2026-03-23"}` for each letter that went out. The lien's own deadline depends on it.

`POST /v1/decide` answers for one case and stores nothing. Send `today`, `accident`, `trips` (each like `bill` above) and `case`.

<!-- ask -->
```json
{
  "today": "2026-07-10",
  "accident": { "happened": "yes", "date": "2026-03-08", "kind": "vehicle", "at_work": "no", "auto": { "has": "no" }, "fault": "other", "liable": { "has": "yes", "name": "Other Side Mutual" } },
  "trips": [{ "service_date": "2026-03-08", "state": "TX", "county": "Smith", "charge_cents": 184250, "open_cents": 184250, "health": { "kind": "medicare", "name": "Medicare" }, "bills": [{ "kind": "liability", "status": "sent", "on": "2026-03-12" }] }],
  "case": { "choice": "medicare" }
}
```

<!-- answer -->
```json
{
  "lien": {
    "allowed": false,
    "amount_cents": 0,
    "county": "",
    "why": [
      "The patient's own coverage gets the bill now, so there is no claim against the other side."
    ],
    "ask": [],
    "laws": [
      {
        "cite": "Texas Property Code 55.002",
        "link": "https://texas.public.law/statutes/tex._prop._code_section_55.002"
      },
      {
        "cite": "Texas Property Code 55.003",
        "link": "https://texas.public.law/statutes/tex._prop._code_section_55.003"
      },
      {
        "cite": "Texas Property Code 55.004",
        "link": "https://texas.public.law/statutes/tex._prop._code_section_55.004"
      },
      {
        "cite": "Texas Property Code 55.005",
        "link": "https://texas.public.law/statutes/tex._prop._code_section_55.005"
      }
    ]
  },
  "trips": [
    {
      "state": "health",
      "say": "Bill Medicare by March 8, 2027.",
      "next": [
        {
          "kind": "health",
          "name": "Medicare",
          "claim_number": "",
          "by": "2027-03-08",
          "why": "No other insurance is known that would pay within 120 days."
        }
      ],
      "hold": [
        {
          "kind": "patient",
          "until": "",
          "why": "Medicare comes first.",
          "law": {
            "cite": "Medicare Secondary Payer Manual, chapter 2, 40.2",
            "link": "https://www.cms.gov/files/document/r12436msp.pdf"
          }
        },
        {
          "kind": "liability",
          "until": "",
          "why": "Drop the claim against the other side before Medicare is billed.",
          "law": {
            "cite": "Medicare Secondary Payer Manual, chapter 2, 40.2",
            "link": "https://www.cms.gov/files/document/r12436msp.pdf"
          }
        }
      ],
      "questions": [],
      "clock": [
        {
          "what": "Last day to bill Medicare",
          "by": "2027-03-08",
          "law": {
            "cite": "42 CFR 424.44",
            "link": "https://www.law.cornell.edu/cfr/text/42/424.44"
          }
        }
      ],
      "laws": [
        {
          "cite": "Texas Insurance Code 1952.152",
          "link": "https://law.justia.com/codes/texas/insurance-code/title-10/subtitle-c/chapter-1952/subchapter-d/section-1952-152"
        },
        {
          "cite": "Texas Insurance Code 1952.155",
          "link": "https://texas.public.law/statutes/tex._ins._code_section_1952.155"
        },
        {
          "cite": "42 CFR 411.50",
          "link": "https://www.law.cornell.edu/cfr/text/42/411.50"
        },
        {
          "cite": "Medicare Secondary Payer Manual, chapter 2, 40.2",
          "link": "https://www.cms.gov/files/document/r12436msp.pdf"
        }
      ],
      "notes": [],
      "tell_medicaid": false,
      "end_lien": false
    }
  ]
}
```

## JSON out

`GET /v1/events?limit=100` lists what nobody has taken yet, oldest first. `POST /v1/events/EVENT_ID/ack` takes one off the list; doing it twice is harmless.

<!-- events -->
```json
{
  "events": [
    {
      "at": "2026-03-10T15:00:00Z",
      "body": {
        "case_id": "acc_12ab",
        "hold": [
          {
            "kind": "health",
            "law": {
              "cite": "42 CFR 411.50",
              "link": "https://www.law.cornell.edu/cfr/text/42/411.50"
            },
            "until": "2026-07-06",
            "why": "The other side's insurance gets 120 days first."
          },
          {
            "kind": "patient",
            "law": {
              "cite": "Medicare Secondary Payer Manual, chapter 2, 40.2",
              "link": "https://www.cms.gov/files/document/r12436msp.pdf"
            },
            "until": "",
            "why": "A Medicare patient may not get this bill while we have a claim against the other side."
          }
        ],
        "next": [
          {
            "by": "",
            "claim_number": "OS-5512",
            "kind": "liability",
            "name": "Other Side Mutual",
            "why": "Somebody else caused the accident, so their insurance owes the damages."
          }
        ],
        "number": 1,
        "say": "Our claim is with Other Side Mutual. Medicare may be billed after July 6, 2026, and then this claim has to be dropped.",
        "state": "liability",
        "tell_medicaid": false,
        "trip_id": "TRP-1001"
      },
      "event_id": "pays-TRP-1001-1",
      "type": "who_pays"
    }
  ]
}
```

| `type` | What it means | Who needs it |
| --- | --- | --- |
| `who_pays` | The decision about one trip changed. `next` lists bills to send now. `hold` lists payers that must not be billed: until a day, or with an empty `until` not before a newer decision. `number` counts up for each trip; only the highest counts. `state` `none` means bill it like any other trip | The part that sends claims and patient bills |
| `letter` | A letter to mail. `kind` is `questions`, `status` or `lien_patient`. Report it back in `mailed` | The part that mails |
| `settlement` | An offer was accepted. `trips` says how much is for each trip | The books |
| `write_off` | The agreed money came, and the rest is let go. `trips` gives the amount for each trip | The books |

## What other parts would have to do

I changed nothing outside this folder. To connect it:

- **`app`**: send each trip to `/v1/feed` when it is coded or its books change, hold claims and patient bills until `who_pays` arrives, and post `settlement` and `write_off`.
- **`claims`**: builds the claim to workers' compensation and to auto insurers already. It needs the insurer's name and claim number from `next`.
- **`patients`, `mailroom`**: mail the letters, report them in `mailed`, and turn a patient's reply into answers. There is no JSON address for answers yet; people type them in on the page.
- **`access`**: copy [gate.json](gate.json) into `access/gate/parts.json`. This part asks for `bills.look`, and `bills.work` to answer and write things down. Signing liens and approving offers takes `bills.work` and `people.manage` together.

## Choices I made

- One accident is one patient and one day. A later ride for an old injury waits for the day of the accident and then joins it, so the order in which trips arrive does not matter.
- When the auto insurance stays silent, a patient without coverage is not billed for 60 days, and a health plan not for 45. The law sets no such wait; it only makes the insurer pay a penalty after 30 days.
- Nobody but a person gives up Medicare or the claim. The program reminds, and does not choose, even when Medicare's year runs out.
- A first bill goes to the patient 45 days before the last legal day while we still wait for a settlement.
- A signed lien that is no longer allowed is not dropped by the program, because the paper may be on its way to the clerk.

## Limits

- Texas only. Other states' liens and auto laws are not here, and a trip outside Texas gets no lien.
- Not here: medical payments coverage of a homeowner or a shop, federal workers and railroad workers, claims against a city or the state (which need a notice within months), and the affidavit of cost a lawyer may ask for.
- The counties come from the 2020 census and are written into the code. They change with the next census.
- The wording of the lien papers follows what the law lists. County clerks may want their own form, a notary or a fee, and that was not checked.
- Not tried: real patients, real insurers, a real clerk, and `app` sending trips here.
