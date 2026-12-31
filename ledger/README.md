# Ledger: the month for the accountant

Hands each month of an agency's ambulance billing to its accountant or city finance office as journal entries. One file goes straight into QuickBooks Online, and a plain one suits any other program. It reads the joined program's books (`app`) and changes nothing there.

- **Totals only.** No trip, patient or claim is in any file it makes.
- **A closed month never changes.** What the books hear about later goes into the next month under its own journal number, ending in `-LATE`.
- **Nothing is dropped.** Every event lands in exactly one month. Books that do not balance, an account without a name in the map, a skipped month and a changed file all stop it.

This is software, not accounting advice. Let the agency's accountant choose the accounts and the basis.

## Run it

Needs Go 1.26 or newer and the joined program's PostgreSQL database.

    export DATABASE_URL=postgres://owner:password@localhost/app
    go build -o ledger .
    ./ledger close -agency BAY -month 2026-03 -map accounts.json     # close a month and write its files
    ./ledger files -agency BAY -month 2026-03                        # write the same files again
    ./ledger check -agency BAY -month 2026-03 -trial trial.csv       # compare with the accountant's trial balance
    ./ledger list  -agency BAY                                       # closed months, and what waits for the next

| Flag | Default | Meaning |
|---|---|---|
| `-map` | `accounts.json` | Our accounts and the accountant's |
| `-daily` | off | One journal for each day instead of one for the month |
| `-data` | `data` | Where closed months are kept. **Back this folder up** |
| `-out` | `out` | Where the files go |

Close months in order, after they end. If something for the month was saved in the last 10 minutes, it asks you to try again, because a slower save may still be on its way.

The first close takes everything up to its last day. An agency that already has balances in its accounting program should have the accountant enter those first.

## The account map

`examples/accounts.json` is on accrual and `examples/accounts-cash.json` on cash. `name` must be spelled as in the accounting program. Every account must have one.

| Our account | What it holds |
|---|---|
| `owed` | What payers and patients owe |
| `bank` | Money in the bank from payers |
| `card_payments` | Card payments from patients, on their way to the bank |
| `payer_cash_due` | Payments payers announced that are not in the bank yet |
| `collections` | Balances placed with a collection agency |
| `charges` | Charges for trips |
| `contractual` | Discounts agreed with payers or set by law |
| `written_off` | Balances written off |
| `payer_adjustments` | Interest and lump sums |
| `cash_revenue` | On cash only: the other side of all money that moved |

- **`account/kind`** sends one kind of event elsewhere. `written_off/write_off_patient` puts forgiven patient balances under charity care.
- **`customer`** fills the Name column. QuickBooks asks for one on a line that uses a receivable account.
- **On cash,** only `bank` and `card_payments` count, on the day the money moved. Payments a payer has only announced are left out.
- **The basis cannot change** between months.

## Files

For each month, in `-out`:

- **`BAY-2026-03-quickbooks.csv`:** `Journal No.`, `Journal Date` (MM/DD/YYYY), `Account Name`, `Debits`, `Credits`, `Description`, `Name`. In QuickBooks Online: Settings, Import data, Journal Entries. Add the accounts there first, and turn account numbers off while importing.
- **`BAY-2026-03-journal.csv`:** `journal_no`, `date` (YYYY-MM-DD), `account`, `customer`, `debit`, `credit`, `description`.
- **`BAY-2026-03.md`:** a page with each account's opening balance, debits, credits and closing balance, the bank deposits to hold against the bank statement, and late events.

`data/BAY/2026-03.json` is the closed month itself: `agency_id`, `month`, `basis`, `closed_at`, `through_entry`, `events_known`, `lines` (`journal_no`, `date`, `account`, `customer`, `debit_cents`, `credit_cents`, `description`), `balances` (`account`, `opening_cents`, `debit_cents`, `credit_cents`, `closing_cents`; above zero is a debit), `late_debit_cents`, `late_events`, `bank_deposits_cents`, `month_before_sha256` and `sha256`. Each month carries the fingerprint of the one before, so a change or a missing month is noticed. This guards against accidents. Someone who can write to the folder could rebuild all of it.

## Checking the accountant's side

`check` reads a trial balance as CSV with the headings Account, Debit and Credit. It looks only at accounts we post to, and says when a balance looks like a journal that was not posted, was posted twice, or has its sides swapped.

## How it was tested

- **On the real joined program:** three agencies, 1,500 trips played by `app prove`, nine months closed for each. All 24 closing balances matched separate SQL to the cent. On cash, both accounts of one agency matched too.

- **In the tests:** a month worked out by hand, 40 random histories cut into months at random that always end at the same balances, late events, fresh events, vanished events, changed files, and amounts written in odd ways.
- **Not tested:** a real import into QuickBooks. The columns follow Intuit's help page. Try one month in a sample company first.

`go test ./...` runs without a database. To include the database tests: `TEST_DATABASE_URL=postgres://owner@localhost/ledger_test go test ./...`. They drop the schema `app` there, so the name must end in `test`.

## Limits

- A closed month cannot be opened again. Correct it in the next one, as an accountant would.
- Card payments stop at `card_payments`. The books do not record when the card company pays out or what it keeps.
- It makes no estimate of balances that will never be paid. The accountant does that.
- What the billing company charges the agency is in `clients`, not here.

Source: [Intuit, Import journal entries in QuickBooks Online](https://quickbooks.intuit.com/learn-support/en-us/help-article/import-export-data-files/import-journal-entries-quickbooks-online/L4tQBwbs7_US_en_US), read on 2026-12-31.
