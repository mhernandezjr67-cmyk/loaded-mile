# Sales tax

Texas taxes some of what a billing company does for an ambulance agency, and leaves the rest alone. This part knows which is which, works out the tax for each invoice, says which agencies owe none and what paper proves it, and prepares the return for the Comptroller.

**Made-up data only.** It files nothing and sends nothing. **This is software, not tax advice.** Have an accountant look at your contracts before you rely on it.

## What Texas taxes

| Work | | Why |
| --- | --- | --- |
| `coding`, `eligibility`, `claim_filing` | Not taxed | Billing work before a claim is first sent is left out of taxable insurance services ([Tax Code 151.0039](https://statutes.capitol.texas.gov/Docs/TX/htm/TX.151.htm#151.0039), since 2022) |
| `status_checks` | Not taxed | A small part of sending the first claim ([ruling 201807025L](https://ezel.ai/tax-rulings/tx/201807025l-taxable-and-nontaxable-services-lump-sum-charge-5-rule-allocation)) |
| `resubmission`, `appeals`, `payer_disputes` | Taxed | Work on a claim after it was sent. A ruling of 2018 says so about a medical billing company's appeals, and [one of 2026](https://comptroller.texas.gov/taxes/tax-policy-news/2026-october.php) about disputes |
| `patient_bills` | Not taxed | Collecting accounts that are not late ([34 TAC 3.354](https://www.law.cornell.edu/regulations/texas/34-Tex-Admin-Code-SS-3-354)) |
| `collections` | Taxed | Collecting late debts, on the share the company keeps |
| `software` | 80 percent is taxed | Data processing |
| `enrollment`, `advice` | Not taxed | Not on the state's list |
| `prior_approval`, `payment_posting`, `reports` | **Not clear** | No law or ruling we found settles it. Taxed to be careful until the company writes down what its accountant decided |

**One price for everything.** Most contracts charge one percentage for all of it. If more than 5 percent of that price pays for taxed work, the state presumes **all of it is taxed**, unless the books show the parts, by cost or by usual prices ([34 TAC 3.355(i)](https://www.law.cornell.edu/regulations/texas/34-Tex-Admin-Code-SS-3-355)). On a $20,000 invoice of which a quarter is appeals, that paper is worth $1,237.50.

**Who owes none.** Cities, counties, hospital districts and emergency services districts. A nonprofit or a volunteer fire department only once the Comptroller has exempted it. A [volunteer ambulance service](https://comptroller.texas.gov/taxes/publications/96-122.php) does not count as a fire department. In each case a paper has to be on file.

## Start it

```
export SALESTAX_DB=postgres://user@127.0.0.1:5432/salestax
go build -o salestax . && ./salestax demo && ./salestax serve
```

The screen is at http://127.0.0.1:8370. `DATABASE_URL` and `ADDR` work too. With `LM_ACCESS_KEYS` set, everybody comes through the shared sign-in. The books belong to the billing company, so they open only for people with `bills.look` or `bills.work` for **every** agency. Other programs then get in with the key in `LM_SALESTAX_KEY`, 24 letters or more, sent as the password.

## JSON

Money is whole cents, dates are `YYYY-MM-DD`, rates and shares are hundredths of a percent (825 is 8.25 percent). An unknown field is refused. An error is `{"code": "...", "error": "..."}`.

### `PUT /v1/company`

```json company
{"version": 0, "company": {
  "name": "Example Ambulance Billing", "permit": "12345678901", "accounts": "accrual", "files": "monthly", "prepays": false,
  "local": [{"from": "2027-01-01", "places": [
    {"code": "2101017", "name": "Houston", "rate_hundredths": 100}, {"code": "3101990", "name": "Houston MTA", "rate_hundredths": 100}]}],
  "choices": [{"work_id": "payment_posting", "how": "free", "by": "A. Accountant", "on": "2027-01-05", "why": "Letter of advice 12"}]
}}
```

- **`accounts`**: `accrual`, tax is owed when an invoice goes out, or `cash`, when it is paid.
- **`files`**: `monthly`, `quarterly` or `yearly`, as the Comptroller said. The program warns when the tax is too large for it.
- **`local`**: what is added where your office is, 2 percent at most, from a day on. Codes and rates are on the [Comptroller's list](https://comptroller.texas.gov/taxes/sales/city.php). An empty list means nothing is added there.
- **`choices`**: `free`, `taxed` or `data`, for unclear work only.
- **`version`**: the one you changed, 0 for a new one. The same goes for customers.

### `PUT /v1/customers/{agency_id}`

```json customer
{"version": 0, "customer": {
  "name": "Bayline EMS", "kind": "private", "outside_hundredths": 0,
  "proof": {"what": "certificate", "on": "2027-01-04", "document_id": "D-14", "until": ""},
  "deals": [{"from": "2027-01-01", "basis": "cost", "support": "Cost study, March", "shares": [
    {"work_id": "coding", "hundredths": 3000}, {"work_id": "claim_filing", "hundredths": 4500}, {"work_id": "appeals", "hundredths": 2500}]}]
}}
```

- **`kind`**: `private`, `government`, `nonprofit`, `volunteer_fire`, or `outside` (works in another state only).
- **`proof.what`**: `certificate`, `purchase_order` or `comptroller_letter`.
- **`deals`**: what the single price pays for. `basis` is `cost` or `price`. `support` names the paper that shows it; without one all of the price is taxed.
- **`outside_hundredths`**: the part of the agency's work outside Texas, with its certificate.

### `POST /v1/invoices` and `POST /v1/try`

`try` works out the tax and keeps nothing. Ask it before an invoice goes out, then send the same to `invoices`.

```json invoice
{"invoice_id": "INV-1031", "agency_id": "BAY", "on": "2027-01-31", "credits_invoice_id": "", "lines": [
  {"line_id": "1", "text": "Billing, 6 percent of collections", "cents": 2000000, "work_id": ""},
  {"line_id": "2", "text": "Late accounts, share kept", "cents": 30000, "work_id": "collections"}]}
```

`work_id` is what the line pays for, or empty for the single price of the deal. The answer:

```json bill
{"invoice": {"invoice_id": "INV-1031", "agency_id": "BAY", "on": "2027-01-31", "lines": []},
 "parts": [{"line_id": "1", "work_id": "appeals", "cents": 500000, "taxed_cents": 500000, "why": "..."}],
 "total_cents": 2030000, "taxed_cents": 530000, "state_tax_cents": 33125,
 "local_tax": [{"code": "2101017", "name": "Houston", "rate_hundredths": 100, "cents": 5300}, {"code": "3101990", "name": "Houston MTA", "rate_hundredths": 100, "cents": 5300}],
 "tax_cents": 43725, "due_cents": 2073725, "rate_hundredths": 825, "exempt": "",
 "ask": [], "statement": "Texas sales tax, 8.25 percent of $5,300.00: $437.25"}
```

Print `statement` on the invoice. `ask` is what a person has to settle or fetch. The same invoice sent twice is kept once. What was worked out never changes: a mistake is put right with a credit, which has negative `cents`, names the invoice in `credits_invoice_id`, and gives the tax back in the same measure.

### `POST /v1/invoices/{invoice_id}/payments`

```json payment
{"payment_id": "P-88", "what": "paid", "on": "2027-02-10", "cents": 2073725}
```

`what`: `paid`, `refunded`, or `bad_debt` for money that will never come. With `accrual` the tax of a bad debt comes back in that month's return.

### Returns

`GET /v1/returns` lists them, and `GET /v1/returns/2027-01` (or `2027-Q1`, `2027`) gives one with every invoice in it: the figures for the form, 0.5 percent off for being on time, 1.25 percent more for paying ahead, or what being late costs. Due is the 20th, or the next working day.

```json filed
{"on": "2027-02-18", "confirmation": "012345678", "tax_cents": 43725}
```

`POST /v1/returns/2027-01/filed` writes down that a person filed it. `tax_cents` is what that person saw; if the books changed meanwhile it is refused. When something changes **after** filing, the return shows `changed` and by how much.

Also: `GET /v1/works`, `GET /v1/customers`, `GET /v1/invoices?agency_id=&limit=`, `GET /v1/invoices/{invoice_id}`, `GET /healthz`.

## Choices made without asking

- Unclear work is taxed until somebody decides. Tax that should have been charged is the company's own debt; tax charged by mistake can be given back.
- Local tax goes by the billing company's office, which is where such an order is received. A company without an office in Texas, or with several, needs an accountant for the local part.
- The tax is worked out once on the whole invoice. The state's part is what the local parts leave, so the customer pays exactly the rate shown.
- Up to 5 percent of taxed work in one price: nothing is taxed.

## Limits

- **Texas only.** Interest on late tax, franchise tax, and tax on things the company buys are not worked out.
- Local use tax, owed when your own local rate is below 2 percent and you also do business where the agency is, is not worked out.
- The 2018 and 2026 rulings bind the state only toward the companies that asked. They show how it thinks.
- Read from the state's pages on 2026-12-31. Rules change; nothing here watches for that.

## For the other parts

- **`clients`** says "Sales tax is not calculated". Before a draft invoice is approved, it can ask `POST /v1/try` and show `statement` and `ask`. On approval it sends `POST /v1/invoices`, and each payment to `/payments`.
- **`access`**: a place for `salestax` in its list. **`ops`**: [ops.json](ops.json) says how to start it; port 8370 when alone.

## Tests

`SALESTAX_TEST_DB=postgres://... go test -p 1 ./...` empties that database. 3,000 made-up invoices are given back and paid in random pieces, and the pieces always add up to the invoice, to the cent.
