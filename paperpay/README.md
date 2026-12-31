# Payments that come on paper

Car insurers, workers' compensation and small plans pay by check, with a notice on paper. `mailroom` reads who paid and how much, and stops there. Here a person types in what the notice says about each trip. The program finds the trip, checks that every cent adds up to the check, and writes the payment file (835) that an electronic payer would have sent. From there on it is a payment like any other.

Made-up data only. There is no live mode.

## Run it

Needs Go 1.26 or newer and the joined program's database.

    APP_DATABASE_URL=postgres://… APP_SETUP=../app/data/setup.json go run . serve     # then open http://127.0.0.1:8998

| Setting | Meaning |
| --- | --- |
| `APP_DATABASE_URL` | The joined program's database. It is only read |
| `APP_SETUP` | Its `setup.json`: agencies, payers and the payers' numbers for payment files |
| `MAILROOM_URL` | Where scans of notices wait. May be left out |
| `DATA_DIR`, `-data` | Where `notices.json` and `files/` are kept |
| `LM_ACCESS_KEYS`, `LM_PAPERPAY_KEY` | The shared sign-in, and the key for other programs. People need `bills.look` to read and `bills.work` to change |

When something is missing it still opens and says what. `ops` starts it by the file `ops.json` here, and `access` lets people in by `gate.json`.

## How it works

1. **Start.** With a scan from the mailroom, or from nothing: who paid whom, the check number, the date and the total. The same number of the same payer cannot be entered twice.
2. **Trips.** Find each by name, claim number (ours or the payer's), member number or day. Only claims this payer has from this agency are shown, with the lines as they were billed.
3. **Amounts.** For each line: what was paid, and why the rest was not. A button puts the rest above the plan's price. When the notice has only sums for the trip, they are laid over the lines by what each one cost, to the cent.
4. **It has to add up.** Each line: paid and not paid together are the charge. The notice: all trips, interest and money kept back together are the check. Until then it cannot be finished, and the page says what is open.
5. **Finish.** The payment file is written, once. After that nothing on the notice changes.
6. **Put right.** When something was typed wrong, a new notice takes all of the old one back and starts with a copy of it. The check stays the same, so both have to add up to the same money.
7. **To the bank.** Checks that go in together get one deposit slip. The bank shows one sum, and the slip says which checks it was.

What the mailroom read is shown beside the form and is never used by itself: a machine reads paper wrong now and then, and a person says yes to each amount.

## JSON interface

Amounts are whole cents, dates `YYYY-MM-DD`. Errors are `{"code", "message", "problems"}`: 403 not allowed, 404 no such thing, 409 somebody was faster, 422 something is missing or does not add up, 503 try again.

| Call | In | Out |
| --- | --- | --- |
| `GET /v1/scans` | | Notices the mailroom has read and nobody has started |
| `GET /v1/claims?agency_id=BAY&payer_id=UNI&q=sample+2026-05-01` | | `{"claims": [Claim]}`, up to 50. Every word has to fit |
| `GET /v1/notices`, `GET /v1/notices/{notice_id}` | | All; or one, with its `claims`, `entered_cents` and the `problems` that keep it open |
| `POST /v1/notices` | `{"by": "Dana Whitlow", "notice": Notice}`, the top is enough | The notice |
| `PUT /v1/notices/{notice_id}` | The whole notice, with the `version` it had | The notice |
| `POST /v1/notices/{notice_id}/finish`, `/cancel` or `/fix` | `{"by", "version"}` | The notice; for `fix` the new one |
| `GET /v1/files?agency_id=BAY` | | `{"files": [{"file_name", "agency_id", "notice_id", "made_on"}]}`, the oldest first |
| `GET /v1/files/{file_name}` | | The 835 |
| `GET /v1/deposits?agency_id=BAY` | | `{"deposits": [{"deposit_id", "agency_id", "date", "amount_cents", "traces"}]}`, as `payments` takes them |
| `POST /v1/deposits` | `{"by", "agency_id", "date", "notice_ids"}` | The deposit |

```json
{"agency_id": "BAY", "payer_id": "UNI", "kind": "check", "number": "5501", "date": "2026-06-10", "total_cents": 84483,
 "trips": [{"claim_id": "LM5VURV97Z4RS9", "payer_claim_number": "ICN77", "lines": [
   {"line_id": "LM5VURV97Z4RS9-1", "paid_cents": 64400, "not_paid": [{"why": "contract", "amount_cents": 34500}, {"why": "coinsurance", "amount_cents": 16100}]},
   {"line_id": "LM5VURV97Z4RS9-2", "paid_cents": 19958, "not_paid": [{"why": "code", "code": "CO-253", "amount_cents": 15682}]}]}],
 "others": [{"kind": "interest", "amount_cents": 125}]}
```

`kind` is `check`, `transfer` or `no_money`. `why` is `contract`, `deductible`, `coinsurance`, `copay`, `other_insurance`, `not_covered`, `not_covered_patient`, `no_approval`, `not_needed`, `too_late`, `no_cover_that_day`, `not_theirs`, `benefit_used_up`, `twice`, `facts_missing`, or `code` with one of the national codes. In `others`, `kept_back` and `given_back` name the older claim the payer kept money back for, or returns it for. On the page the payer's own number for that claim will do. `taken_back` on a trip means that the payer takes an earlier answer back; the amounts stay above zero.

## Tests

`go test ./...` gives the files to the real `payments` part, which has never heard of paper: every line posts, and two checks in one deposit balance to the cent. A mix-up of two trips is put right the same way. 3,000 made-up notices with random sums are laid over their lines and read back. Twenty people enter one check and finish one notice at once. The disk refuses in the middle. The question to `app`'s books runs against `app`'s own tables; that one needs PostgreSQL 16 or newer.

`together` plays a whole season in which one payer sends nothing but paper.

## Limits

- **`app` does not fetch the files yet.** It takes payment files from the clearinghouse only. It could ask `GET /v1/files` here and read each new one the same way (`together/FOUND.md` 23). Until then somebody puts them into the clearinghouse's folder.
- **`gateway` does not know the slips yet.** `payments` takes a deposit with several check numbers (`traces`), and `GET /v1/deposits` gives them.
- **Only claims in `app`.** A lien or a claim that lives in `accidents` is not found here.
- The payer's own words for a reason are not kept, only the reason a person picked. Which national code a plan means by its own code is for that person to know.
- The file is for our own programs. A few parts of it that only a bank or a clearinghouse needs are left out.
