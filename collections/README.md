# Collections

What happens after a person approves sending a patient's debt to a collection agency. This part checks that the debt may go at all, hands it over in a file, takes it back when it must, reads what the collection agency brought in, checks its part, and looks for the money at the bank.

**Made-up data only.** There is no live mode. Files lie in a folder on this computer and go to nobody by themselves. This is software, not legal advice: a lawyer should look at the rules before any real use.

"Agency" below always means the ambulance agency. The collection agency is the "collector".

## Run it

Needs Go 1.26 and PostgreSQL 16.

    export DATABASE_URL=postgres://user:password@localhost/loadedmile
    go run . serve        # page and JSON interface on http://127.0.0.1:8995
    go run . demo         # the same, with a made-up collector for which a day takes six seconds
    go run . prove        # a made-up world with crashes; needs an empty database
    go run . read -agency AG1 -collector NORTH -file name.csv

| Setting | Meaning |
| --- | --- |
| `DATABASE_URL` | PostgreSQL. Everything stays in the schema `collections` |
| `DATA_DIR` | Folder with `setup.json` and `files/`. Default `data` |
| `PATIENTS_DATABASE_URL` | The database of `patients`. With it, approved bills come here by themselves. It is only read |
| `LM_ACCESS_KEYS` | `data/keys/public.txt` of [`access`](../access/README.md). Then only signed-in people and programs with the key get in |
| `LM_COLLECTIONS_KEY` | The key for programs, 24 letters or more, sent as the password in the address |
| `LM_TRIAL` | Set: no files are put out or taken in |

With the sign-in, `bills.look` reads and `bills.work` decides. "Send it anyway" also needs `log.look`, the right that makes an approver in `patients`.

`setup.json` is written with made-up names at the first start:

```json
{
  "made_up_data": true,
  "bank_url": "http://127.0.0.1:8960",
  "agencies": [{
    "agency_id": "AG1", "name": "Bayou Sample EMS", "address": "100 Sample Street, Houston, TX 77001", "phone": "713-555-0100",
    "days_since_first_statement": 120, "days_since_last_statement": 30, "statements": 3, "smallest_cents": 2500, "years_to_sue": 4,
    "collectors": [{
      "collector_id": "NORTH", "name": "North Sample Recovery", "rate_basis_points": 2500, "remits": "net", "from_cents": 0,
      "bond_until": "2027-12-31", "privacy_agreement_on": "2026-01-01", "contract_until": "", "stopped_because": ""
    }]
  }]
}
```

`remits` is `net` (it keeps its part) or `gross` (it sends all and bills its part). A debt goes to the first collector on the list that may work and takes debts of that size. `bank_url` is the [`gateway`](../gateway/README.md) part and may stay empty.

## What must be right before a debt goes

| Code | What stops it | Why |
| --- | --- | --- |
| `not_approved`, `same_person` | Nobody approved it, or the one who asked did | Our rule, as in `patients` |
| `may_not_be_billed`, `not_settled` | The billing rules do not say `bill` | Medicaid and others may never be billed |
| `paused_...`, `pauses_unknown` | Any open pause: a dispute, new insurance, a request for help, a bankruptcy, a death | |
| `bankruptcy`, `discharged` | A filing that the court has not dismissed; a debt the court ended | [12 CFR 1006.30(b)](https://www.law.cornell.edu/cfr/text/12/1006.30); 11 U.S.C. 362(a), 524(a) |
| `died` | The patient died and somebody other than the estate is billed | |
| `child`, `age_unknown` | The patient was under 18 on the day of the trip and is billed directly | |
| `no_name`, `no_address`, `bill_to` | The collector's first letter could not be written or would not arrive | [12 CFR 1006.34(c)(2)](https://www.law.cornell.edu/cfr/text/12/1006.34) |
| `amount`, `itemization` | The amounts do not add up, or the patient was never told this amount | [Texas Finance Code 392.304](https://tcss.legis.texas.gov/resources/FI/htm/FI.392.htm) |
| `itemized_bill` | No bill with each service and its price went out | [Texas Health and Safety Code 185.002(e)](https://statutes.capitol.texas.gov/Docs/HS/htm/HS.185.htm) * |
| `statements` | Too few statements | Our rule |
| `collector` | No collector has a bond, a signed privacy agreement and a contract in force | [Texas Finance Code 392.101, 392.306](https://tcss.legis.texas.gov/resources/FI/htm/FI.392.htm) |
| `too_soon`, `last_statement` | 120 days since the first statement or 30 since the last have not passed | Our rule. These pass by themselves, so nobody is asked |
| `small`, `old`, `billed_late` | Under the smallest amount; over four years old; first billed after the first day of the 11th month | A person may allow these three. [Civil Practice and Remedies Code 146.002](https://statutes.capitol.texas.gov/Docs/CP/htm/CP.146.htm), 16.004 |

\* That law speaks of a "facility". I could not settle whether an ambulance service is one, so the program asks for the itemized bill always.

Everything is checked again at the moment the file is made. The database itself refuses to put out a debt that was not cleared.

## What happens then

- **New debts** go once a day, with the first file. Payments to us, smaller amounts and recalls go within a minute.
- **A debt may never grow** while it is with a collector. If more is owed, it comes back, and the patient first gets a statement.
- **Coming back.** From the moment of a recall the debt belongs to billing again. If the collector has not said within 7 days that it stopped, a person is asked to call. Money that still arrives counts for the patient, and more than 5 days later a person is told.
- **Death, bankruptcy or insurance** that the collector hears of brings the debt back at once.
- **A dispute** waits for a person. "The bill is right" sends the collector our answer. "The bill is wrong" brings it back. So does no answer within the 30 days of Texas Finance Code 392.202.
- **Paid twice**, here and there: a person is asked to give the rest back.
- **Their part** is checked on every payment, and what they say they sent is checked against the lines and against the bank.
- **Credit reports.** Every line says `credit_reporting: no`, and no setting changes that.

## Files

Tables with commas, the first line names the columns, the last line is `END` with the number of lines and the sum of `amount_cents`. A file is used whole or not at all. They lie in `files/{agency_id}/{collector_id}/`: ours in `to_them`, theirs in `from_them` until they are moved to `read` or `refused`. The page can take and give files too.

**To the collector:** `type, file_no, account_ref, date, creditor, creditor_address, creditor_phone, bill_to, first_name, last_name, address1, address2, city, state, zip, phone, language, date_of_service, itemization_date, itemization_cents, interest_cents, fees_cents, payments_since_cents, credits_since_cents, balance_cents, disputed, credit_reporting, amount_cents, reason, words, lines`

| `type` | Meaning |
| --- | --- |
| `PLACE` | Collect this. The columns up to `credit_reporting` hold what the collector's first letter must say |
| `PAID_DIRECT` | The patient paid us `amount_cents` (below zero: that payment came undone). `balance_cents` is left |
| `ADJUST` | The debt changed by `amount_cents` |
| `RECALL` | Stop. `reason` says why |
| `ANSWER` | Our answer to a dispute, in `words` |

No date of birth, trip number, diagnosis or kind of care goes out.

**From the collector:** `type, file_no, account_ref, date, payment_ref, amount_cents, fee_cents, reason, words, lines, net_cents, trace`

| `type` | Meaning |
| --- | --- |
| `GOT`, `REFUSED` | They have it; they do not take it |
| `PAYMENT` | `payment_ref` is their number for it, `fee_cents` their part |
| `REVERSAL` | The payment with that number came undone. Both amounts are below zero |
| `DISPUTE`, `DIED`, `BANKRUPT`, `INSURANCE` | What the patient or the family said |
| `RETURN`, `RECALLED` | They give up; they stopped as asked |
| `END` | Also the sum of `fee_cents`, the money sent (`net_cents`) and its `trace` at the bank |

Files may come twice, late or in the wrong order. A lost one is noticed by its number.

## JSON interface

Money is whole cents, dates are `YYYY-MM-DD`. A refusal is `{"code": "...", "message": "..."}` with a status of 400 or more.

### In: `POST /v1/placements`

Not needed with `PATIENTS_DATABASE_URL`. The same `message_id` again changes nothing. A new message about a debt that has not gone yet replaces the old facts.

```json
{
  "message_id": "place-1", "agency_id": "AG1", "trip_id": "T1", "claim_id": "C1", "collector_id": "",
  "asked_by": "Biller One", "approved_by": "Owner Two", "approved_on": "2026-06-01",
  "date_of_service": "2026-01-01", "action": "bill", "bill_to": "patient", "paused": [],
  "debtor": {"first_name": "Rosa", "last_name": "Ejemplo", "date_of_birth": "1968-03-14", "address1": "10 Example Street", "address2": "", "city": "Pecan", "state": "TX", "zip": "75000", "phone": "", "language": "es"},
  "statements": ["2026-02-01", "2026-03-01", "2026-04-01", "2026-05-01"], "itemized_bill_on": "2026-02-01",
  "bankruptcy_on": "", "bankruptcy_end": "", "died_on": "",
  "amounts": {"charge_cents": 150000, "insurance_paid_cents": 90000, "adjustment_cents": 10000, "patient_paid_cents": 0, "owed_cents": 50000},
  "last_statement_cents": 50000, "paid_since_cents": 0, "credits_since_cents": 0
}
```

`action` and `paused` (`[{"reason": "dispute", "since": "2026-05-20"}]`) are those of `patients`. `bankruptcy_end` is empty, `dismissed` or `discharged`.

### In: `POST /v1/news`

```json
{"message_id": "news-1", "agency_id": "AG1", "trip_id": "T1", "type": "paid", "date": "2026-06-10", "amount_cents": 5000, "reason": "", "by": "billing"}
```

`type` is `paid`, `paid_back` (that payment came undone), `adjusted` (below zero: less is owed) or `recall` (with a `reason`). News about a debt that came back already is taken and changes nothing.

### Out: an account

Both calls above answer with it. `GET /v1/accounts?agency_id=AG1&status=&trip_id=` lists them, newest first, up to 500. `GET /v1/accounts/{account_ref}?agency_id=AG1` adds `request`, `steps` and `entries`.

```json
{
  "account_ref": "LMVJBZD8B2U7", "agency_id": "AG1", "trip_id": "T1", "round": 1, "claim_id": "C1", "collector_id": "NORTH",
  "status": "placed", "outcome": "", "reasons": [], "allowed_by": "", "placed_on": "2026-06-02", "accepted_on": "2026-06-03", "stopped_on": "", "stop_reason": "", "closed_on": "",
  "disputed_on": "", "dispute": "", "name": "Rosa Ejemplo", "owed_cents": 50000, "with_them_cents": 45000, "placed_cents": 50000, "collected_cents": 0
}
```

`status` is `held`, `ready`, `placed`, `stopping` or `closed`. `outcome` is `paid`, `recalled`, `returned`, `refused` or `withdrawn`. Each of `reasons` is `{"code", "text", "law", "a_person_may_allow_it", "passes_by_itself"}`.

### Out: `GET /v1/events?agency_id=AG1`

News for billing, oldest first, until `POST /v1/events/{event_id}/ack`. Skip an `event_id` you had before.

```json
{"events": [{"event_id": "col_17", "type": "collected.posted", "agency_id": "AG1", "trip_id": "T1", "claim_id": "C1", "account_ref": "LMVJBZD8B2U7", "collector_id": "NORTH",
  "date": "2026-06-20", "amount_cents": 5000, "fee_cents": 1250, "payment_ref": "P000123", "was_with_us": false}]}
```

| `type` | Book it as |
| --- | --- |
| `placement.sent` | `amount_cents` moves from the patient to the collector |
| `placement.held` | Nothing. `reasons` says why |
| `collected.posted`, `collected.reversed` | The patient's debt changes by `amount_cents`; `fee_cents` of it is a cost. With `was_with_us` it comes off what the patient owes us, otherwise off what is with the collector |
| `account.stopped`, `account.returned`, `account.refused`, `account.paid`, `account.left` | `amount_cents` moves back from the collector to the patient. Below zero: the patient gets that much back |
| `death.reported`, `bankruptcy.reported` | Nothing. `date` and `detail` fit `POST /v1/notices` of `patients` |
| `insurance.reported`, `dispute.reported`, `dispute.answered` | Nothing. `detail` holds the words |

### For people

| Call | Body or answer |
| --- | --- |
| `POST /v1/accounts/{account_ref}/decide` | `{"agency_id", "by", "action", "note", "collector_id"}`. `action`: `allow`, `collector`, `recall`, `bill_is_right`, `bill_is_wrong` |
| `GET /v1/questions?agency_id=` | `{"questions": [{"question_id", "kind", "subject", "text", "due_on", "opened_at"}]}` |
| `POST /v1/questions/{question_id}/close` | `{"agency_id", "by", "note"}`. Not for held debts and disputes: those need a decision |
| `GET /v1/summary?agency_id=` | For each collector: debts and money there, collected, their part, the part by contract, sent to and seen at the bank |
| `GET /v1/files?agency_id=` | `{"from_them": [...], "to_them": [...]}` |
| `GET /v1/files/{collector_id}/{file_no}?agency_id=` | One of our files |
| `POST /v1/files?agency_id=&collector_id=` | A file from the collector as the body, its name in the header `X-File-Name` |
| `GET /v1/agencies`, `GET /healthz` | |

## What is not connected yet

These need a change in a part that is not mine:

1. **`patients` and `app` do not hear what was collected.** The news waits in `GET /v1/events`. `patients` has no way to take a payment that somebody else collected, so its balance stays as it was. `app` would book the events as in the table above.
2. **`app` books `collections.placed` when the approver says yes.** A debt that is held here has not gone anywhere yet; `placement.sent` is the moment it does.
3. **`gateway` hands a collector's deposit to `app` as money from a payer.** Until `app` knows the trace numbers here, name the collector under `not_from_payers`; this part then cannot see the deposit either, so leave `bank_url` empty.
4. **`access` and `ops`** do not know this part. It keeps to their rules (`serve`, `migrate`, `-addr`, `DATA_DIR`, `/healthz`, the signed pass), so it needs an entry there and nothing else.

## Test it

    TEST_DATABASE_URL=postgres://owner:password@localhost/postgres go test -race ./...

Without that setting the tests that need a database are skipped.

**The proof.** A made-up billing side, bank and three collectors work for a year of days. Each keeps its own list and shares no code with the books. Files are cut short, come twice, late and in the wrong order; the collectors keep too much, list payments twice and send other people's payments; answers get lost; the program is stopped in the middle of its work. At the end every debt is compared. Reports are in [`results/`](results).

| World | Debts asked for | May never go | Went out | Collected | Crashes | Comparisons | Wrong |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 5,840 | 1,413 | 4,426 | $1,201,723.65 | 54 | 31,357 | 0 |
| 2 | 5,840 | 1,487 | 4,351 | $1,174,266.90 | 49 | 31,410 | 0 |
| 3 | 5,840 | 1,490 | 4,349 | $1,170,161.79 | 67 | 31,396 | 0 |

How often patients pay in it was chosen for the test and says nothing about real life.

**Killed for real.** Six senders gave the real program 9,000 debts and their payments at once while it was killed with `kill -9` 69 times. Every one of the 9,000 sums was right.

**A year of bills.** With `PATIENTS_DATABASE_URL` on the finished year of `app`, all 464 bills that an approver had sent to collections arrived, for $85,842.19, the same sum as in `patients`. All 464 went out once their waiting days had passed.

**Broken on purpose.** 37 faults were put into the code one at a time. The tests caught 30, and 6 more after tests were added. The last one changes nothing: it is a second guard behind another.

What the proof found, now fixed: a payment that came undone in a file read before the payment itself was lost; a wrong alarm about money when files came in the wrong order; and the link to `patients` stopped for good on the second day.

## Choices made

- 120 days, 30 days, three statements and $25 are defaults in `setup.json`, not law.
- A collector gets the itemization from the last statement, one of the dates that 12 CFR 1006.34(b)(3) allows, with no interest and no fees.
- Nothing is reported to credit bureaus.
- A difference of one cent in the collector's part is rounding.
- A second payment line with a number that came before is never counted, even with another amount. A person is asked.
- Debts of hospital-owned services, and of other states, are checked by the same rules. Rules that only they have are not built in.
