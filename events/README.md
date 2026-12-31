# Events

An ambulance that stands by at a ball game, a rodeo or a concert. This part keeps the request, says how many ambulances the place's rules ask for, prices it, prints the quote for the host to sign, holds the ambulances in [`dispatch`](../dispatch) so that nobody sends them elsewhere, and makes the invoice from the hours that were really worked.

**Made-up data only. There is no live mode.** It sends nothing: a person sends the papers. Read [Not done and not verified](#not-done-and-not-verified) first.

## Try it

Needs Go 1.26 or later and PostgreSQL 16 or later.

    export DATABASE_URL=postgres://user@127.0.0.1:5432/an_empty_database
    go run . demo                 # page at http://127.0.0.1:8935, with five made-up events
    go run . serve                # an empty one. The first start writes data/setup.json
    TEST_DATABASE_URL=postgres://user@127.0.0.1:5432/postgres go test ./...

Without `TEST_DATABASE_URL` the tests that need a database are **skipped**, and Go still prints `ok`.

## How it works

1. **Ask.** What, where, when, for how many people, and who pays.
2. **Quote.** A PDF with the prices and terms of today, and room for signatures. It never changes. A new price list changes no quote.
3. **Agree.** A person writes down who signed, when, and where the signed paper is. The program never fills in a signature. If the request changes afterwards, the host has to agree again.
4. **Hold.** Dispatch gets a shift that stands by at the event. Its plan gives that ambulance no other rides. For an emergency a dispatcher can still take it, last and with a warning. If dispatch drops the shift, such as for a sick crew, the page says so within a minute.
5. **Hours.** When each one came and went, and when it had to leave for an emergency.
6. **Invoice.** Worked out from the agreement and the hours. It never changes. A wrong one is taken back whole by a credit, and the next invoice gets the next number. Numbers have no gaps.
7. **Money.** Payments, deposits, what is overdue and what has to be given back.

The page shows for each event what a person has to do next, and by when.

## What it costs

- Time counts from arrival to release, in steps (`step_minutes`). A begun step counts.
- Under `least_minutes`, that much is charged.
- **Time away for an emergency is not charged,** also when that brings it under the least hours.
- A cancelled event is free until `free_cancel_hours` before the start of each row. After that the host owes the least hours (`least`), the whole price (`all`) or nothing (`none`). When the agency cancels, the host owes nothing. What the host signed counts, not a later change that nobody signed.
- Every row is rounded by itself to the cent.

`data/setup.json` (the first start writes a made-up one):

| Field | Meaning |
| --- | --- |
| `prices` | `price_id`, `name`, `per` (`hour`, `day` or `once`), `cents`, `nonprofit_cents`, `least_minutes`, and `ambulance`: it needs a vehicle and a crew |
| `terms` | `step_minutes`, `free_cancel_hours`, `late_cancel_charge`, `pay_within_days`, `deposit_percent`, `notice_days`, `quote_valid_days`, and `words` that are printed on every quote |
| `guides` | A place's rule: `place`, `one_for_each` (people), `from_people`, `source` |
| `dispatch_url`, `dispatch_id` | Our own dispatch, and what it calls the agency. `DISPATCH_URL` is used when it is empty |

## JSON

IDs are text. Money is whole cents. Moments are RFC 3339, days `YYYY-MM-DD`. A refusal is `{"code", "message"}`. Unknown fields are refused.

| Call | Out |
| --- | --- |
| `GET /v1/agencies` | Prices, terms and guides of each agency, and what you may do there |
| `GET /v1/events?agency_id=&all=yes` | `{"events": [Event]}`, the next one first. Without `all`: only what still needs something |
| `GET /v1/events/{event_id}?agency_id=` | Event, with `history` |
| `POST /v1/orders` | Everything a person does, below. Gives the Event as it is then |
| `GET /v1/papers/{number}?agency_id=` | A quote, an invoice or a credit as it was made (PDF) |
| `GET /v1/dispatch?agency_id=` | `staff` and `vehicles` to choose from |

An order is `{"message_id", "agency_id", "event_id", "by", "do", …}`. The same `message_id` counts once.

| `do` | Needs |
| --- | --- |
| `ask` (without `event_id`), `change` | `facts`: `{"name", "where", "guide", "people", "notes", "host": {"name", "contact", "phone", "email", "address", "nonprofit"}, "posts": [{"post_id": "A", "price_id": "ALS", "count": 2, "start", "end"}]}` |
| `quote` | nothing |
| `agree` | `agreed`: `{"quote", "who", "on", "proof"}`, and `why` when the quote had run out |
| `decline` | `why` |
| `hold` | `unit` such as `A/1`, `hold`: `{"vehicle_id", "crew": [], "dispatcher", "start", "end"}`. Without times: those of the row |
| `let_go` | `unit`, `why`, `hold`: `{"dispatcher"}` |
| `worked` | `unit`, `worked`: `{"arrived", "released", "away": [{"from", "to", "why"}], "note"}` |
| `cancel` | `cancelled`: `{"by": "host" or "agency", "at", "why"}` |
| `invoice` | `why`: a line for the host, may be empty |
| `credit` | `why` |
| `pay` | `payment`: `{"cents", "on", "how"}`. Money given back is below zero |

```json
{"event_id": "EV-AR3DIRSOIZ", "agency_id": "BAY", "stage": "agreed", "owed_cents": 0, "offer": "", "firm": true, "guide_needs": 2, "ambulances": 1,
 "todo": [{"kind": "too_few", "text": "The rule of Fayette County asks for 2 ambulances for 6000 people. At the thinnest moment it has 1.", "by": "2026-12-26", "late": true}], "state": {}}
```

`stage` is `asked`, `quoted`, `agreed`, `over`, `billed`, `paid`, `cancelled` or `declined`. `kind` in `todo`: `quote`, `agree`, `deposit`, `too_few`, `hold`, `gone`, `times`, `let_go`, `hours`, `bill`, `overdue` or `give_back`.

Alone, it answers everyone on this computer. Behind [`access`](../access), set `LM_ACCESS_KEYS`: `dispatch.look` or `bills.look` to see, `dispatch.work` to plan, `bills.work` for invoices and money. Programs may look with `LM_EVENTS_KEY`. `LM_DISPATCH_KEY` is shown to dispatch. `access/gate/parts.json` does not list this part yet.

## How it was tested

- **The money a second way:** 10,000 random events are worked out again by counting every single minute somebody was there. All the same.
- **With the real `dispatch`,** in the tests and in a browser: held, dropped for a sick crew, given back, held again. When this program dies right after dispatch said yes, the next try takes the same shift over and does not hold a second ambulance. When saving fails, the ambulance is given back.
- **48 presses for 12 invoices at once,** with the program dying again and again: twelve invoices, numbers 1 to 12.
- **Every event made again** from what people did, and the same.
- **Do the tests notice?** 37 faults put in on purpose: 36 are caught, eight of them only after more tests. The last one only makes the program ask dispatch about shifts that are over.
- **The page** in Chromium, from a computer in New York time: the hours stay those of the agency. An accessibility checker (axe) found nothing. At 320 pixels nothing sticks out.

## Where the terms come from

Modeled on what Texas cities publish: [Kerrville's agreement](https://kerrvilletx.gov/DocumentCenter/View/31211/EMS-Dedicated-Standby-Agreement?bidId=) (time from arrival to release, least hours, 24 hours to cancel, no charge for an emergency elsewhere, 30 days to pay), [Fort Worth's request form](https://fortworthtexas.gov/departments/fire/services/ems-standby) and [Fayette County's mass gathering rules](https://newtools.cira.state.tx.us/upload/page/10820/docs/Mass%20Gathering%20Permit%20Rules%20and%20Regulations.pdf) (one ambulance for every 5,000 people). They were read through summaries. All prices in the sample are invented.

## Choices made

1. An ambulance is held only after the host agreed.
2. "Too few ambulances" is shown and does not stop anything. The place's own office decides.
3. Care and transport of a patient at an event are billed the usual way, never on the host's invoice.
4. One invoice for each event. What was paid stays with the event, also when an invoice is taken back.
5. A late cancellation that the agency lets go gets an invoice and a credit, so that the books show it.

## Not done and not verified

- **A lawyer has to read the quote before anyone signs it.** It says nothing about liability or insurance.
- **No sales tax.** Whether standing by is taxed is a question for an accountant. [`salestax`](../salestax) does not cover it.
- **No free or cheap rides as part of a deal.** What a host may be promised about patients' bills is regulated. The program has no field for it.
- **Not in the books of [`ledger`](../ledger).** The invoices can be read here with a program key.
- Crew pay for events belongs to [`hours`](../hours), which can see these shifts in dispatch by `held_for`.
- The guides must be entered by a person who read the rule of the place. Only one is in the sample.
