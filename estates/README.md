# Estates

When a patient dies or goes bankrupt, the letters and calls have to stop the same day. The debt does not always end with that: there may be an estate or a court case, a claim to file there, and a last day after which nothing can be done. This part keeps those matters: who may still be asked, which claim has to be filed where and by when, what silence means, what came, and what is written off.

It sends nothing and asks no court. A person files the claim and writes down here what happened. All data in this folder is made up.

## Run it

```sh
export ESTATES_DB=postgres://user@127.0.0.1:5432/estates    # DATABASE_URL works too
go build -o estates .
./estates demo       # made-up matters of two agencies, in an empty database
./estates serve      # http://127.0.0.1:8390
```

The tables are made at the start, in a schema named `estates`. Alone, it only answers the computer it runs on. With `LM_ACCESS_KEYS` set, it takes the signed pass from `access`: `bills.look` to read, `bills.work` to write. Other programs then get in with the key in `LM_ESTATES_KEY`, 24 letters or more, sent as the password.

## After a death, in Texas

| Rule | What happens here | Source |
|---|---|---|
| The family does not owe the debt | Nobody may be asked until an estate has a representative, and then only the representative, by mail. The letter to learn who that is asks nobody to pay and does not speak of a debt | [CFPB](https://www.consumerfinance.gov/ask-cfpb/am-i-responsible-for-debts-of-a-deceased-relative-en-1467/) |
| An estate can be opened up to four years after the death | It asks for a look at the county's probate records 30, 90 and 180 days after the death, then once a year. For small amounts twice only | Estates Code 301.002 |
| After the representative's notice to creditors, a claim has to be there before the 121st day | The last day is the 120th day after the notice came | 308.054, 355.060, 403.055 |
| A claim has to be sworn to | The affidavit is ready to sign before a notary | 355.004, 355.005, 403.056 |
| Dependent administration: 30 days of silence are a rejection, and a rejected claim is lost unless somebody sues within 90 days | Both days are counted. The task says that a lawyer is needed | 355.051 to 355.064 |
| Independent administration: silence means nothing, and the claim does not stop the four years | It asks for a signed answer after 60 days, and warns 180 days before the time to sue ends | 403.057 to 403.059 |
| Death stops the four years for up to 12 months | Four years from the trip, and one more when the patient died before that | Civil Practice and Remedies Code 16.004, 16.062 |
| Up to $15,000 of the last illness is paid first, with the funeral | Trips of the last 30 days before the death are taken for that, until a person says otherwise. Money that comes is given to them first | 355.102 |
| Small estate affidavit, or a will filed only for property | Nobody is there to take a claim. A lawyer decides | 205.001, 205.007, chapter 257 |

A patient who lived in another state is for a lawyer there. The program says so and counts nothing.

## After a bankruptcy, in every state

| Rule | What happens here | Source |
|---|---|---|
| The filing stops every letter, call and collector for older debts. Insurance may still be billed | `no` for trips up to and on the day of the filing | 11 U.S.C. 362 |
| A claim has to be filed within 70 days after the filing in chapters 7, 12 and 13; 90 when others forced a chapter 7; 180 for a city, county or district | Counted. The day printed in the court's notice always wins | Bankruptcy Rule 3002(c) |
| A case changed into another chapter begins the days again | Counted from the change | Rules 3002(c), 1019 |
| Chapter 7 with nothing to share out: no claim | It asks what the court's notice says, then waits. If money is found later, the court's new notice gives the day | Rules 2002(e), 3002(c)(5) |
| Chapter 11: the court sets the day | It asks for it | Rule 3003(c) |
| Heard of it too late | The court can give up to 60 days more. A lawyer is asked for | Rule 3002(c)(7) |
| No birth dates, account numbers or health details in the claim | What goes into Official Form 410 is ready, box by box, with trip number, day and amount only | Rule 9037 |
| A discharge ends the older debts for good | `never` | 11 U.S.C. 524, 727 |
| A dismissal brings them back | `yes` | 11 U.S.C. 349 |
| Trips after the filing are new debts | `yes` in chapter 7. In 11, 12 and 13 `ask`: a lawyer first. When a case was changed into chapter 7, trips up to that day count as older | 11 U.S.C. 348(d) |

Every last day that falls on a weekend is shown as the Friday before. Courts often allow the Monday after; the Friday is safe everywhere.

## What goes in and what comes out

Money is whole cents. Dates are `YYYY-MM-DD`. Unknown fields are refused. A refusal is `{"code":"…","error":"…"}` with 400, 403, 404 or 409. Every address starts with `/v1/agencies/{agency_id}`.

| Address | What it does |
|---|---|
| `POST /matters` | Tells of a death or a bankruptcy. Told twice, by two people or parts, it is one matter: `new` says whether it was. Gives the matter |
| `GET /matters?find=&kind=&closed=yes&limit=` | Finds by last name, patient or matter |
| `GET /matters/{matter_id}` | One matter with everything: facts, debts, events, what to do, and the texts `claim` and `letter` |
| `PUT /matters/{matter_id}` | `{"version":3,"estate":{…}}` or `"bankruptcy"`: what is known now. `version` is the one it was read with |
| `POST /matters/{matter_id}/events` | One thing that was done or came. With `event_id`, sending it twice makes it once |
| `POST /matters/{matter_id}/events/{event_id}/back` | Takes an entry back. It stays to be seen, struck out |
| `PUT /patients/{patient_id}/debts` | `{"debts":[…]}`: all the patient owes now. A debt left out counts as settled |
| `GET /patients/{patient_id}` | What may be done about each debt, over all matters of the patient |
| `GET /news?after=0` | Lines in order, one whenever something changes for a trip. Ask again with the last `seq` |
| `PUT /settings` | `{"name":"…","address":"…","phone":"…","government":false,"small_cents":15000}` |
| `GET` (the agency itself) | What there is to do, the first last day first, and the sums |

`GET /v1/me` says who is asking and for which agencies. `GET /healthz` says whether the database answers.

A death:

```json estate
{"kind": "estate", "patient_id": "P-1001", "last_name": "Quintero", "first_name": "Inez",
 "estate": {"died_on": "2026-03-10", "proof": "hospital", "county": "Harris", "state": "TX", "found": "open", "case_number": "PR-4711", "court": "Probate Court of Harris County",
  "administration": "independent", "letters_on": "2026-04-06", "notice_on": "2026-04-20", "representative": "Dale Quintero", "representative_address": "10 Quail Ave, Elmer, TX 77001",
  "lawyer": "", "lawyer_address": "", "closed_on": ""},
 "debts": [{"trip_id": "BAY-26-00012", "claim_id": "CLM-1001", "day": "2026-03-09", "charge_cents": 150000, "balance_cents": 41250, "insurance": "done", "last_illness": ""}]}
```

For a death, only `died_on` and `state` are needed at first; for a bankruptcy, `filed_on`. `chapter` is 0 and `case_number` empty until somebody knows them. `proof` is `certificate`, `hospital`, `family`, `obituary` or `other`. `found` is what the court has: empty, `none`, `open`, `small` (affidavit), `muniment` or `closed`. `balance_cents` is what the patient owes; `insurance` is `open` until every insurer has answered.

A bankruptcy:

```json bankruptcy
{"kind": "bankruptcy", "patient_id": "P-1001", "last_name": "Quintero", "first_name": "Inez",
 "bankruptcy": {"chapter": 13, "involuntary": false, "filed_on": "2026-03-02", "learned_on": "2026-03-10", "case_number": "26-30001", "court": "Southern District of Texas", "assets": "", "bar_on": "",
  "converted_on": "", "listed": "yes", "trustee": "", "lawyer": "", "lawyer_address": "", "discharged_on": "", "dismissed_on": ""},
 "debts": [{"trip_id": "BAY-26-00012", "day": "2026-01-09", "charge_cents": 150000, "balance_cents": 41250, "insurance": "done"}]}
```

An event. `kind` is `looked`, `claim`, `allowed`, `rejected`, `sued`, `paid` or `close`:

```json event
{"event_id": "check-1204", "kind": "paid", "on": "2026-07-01", "cents": 30000, "text": "Check 1204 from the estate"}
```

`claim` takes `cents` and `how`: `representative` or `court`. `close` takes `why`: `paid`, `nothing`, `small`, `barred`, `discharged`, `dismissed`, `lawyer` or `mistake`. After `mistake` the patient owes as before.

A line of news:

```json news
{"seq": 7, "patient_id": "P-1001", "trip_id": "BAY-26-00012", "may_bill": "never", "why": "Everything that will come has come.", "paid_cents": 30000, "write_off_cents": 11250, "at": "2026-09-01T15:00:00Z"}
```

| `may_bill` | Meaning |
|---|---|
| `yes` | As any other debt |
| `estate` | Only the estate's representative, by mail |
| `ask` | A lawyer first |
| `no` | Nobody may be asked now |
| `never` | Never again. `write_off_cents` is what is left |

With several matters of one patient the strictest answer counts.

## How it was tested

- Every last day in the tables has a test, among them the 120 days after a notice, the 30 and 90 days of a dependent administration, conversions, and the 180 days of a county.
- **An office that does everything on the very last day**, and never before, worked 3,000 made-up matters. The test counts the courts' days on its own. No claim came too late, and no task was late on the day it first showed up.
- 20,000 made-up payments were shared out over the debts of an estate: always to the cent, never more than a debt, and the last illness first.
- Forty programs telling of ten deaths at once made ten matters. The race checker is clean.
- The letter to the family was searched for the words ambulance, owe, debt and claim, and for amounts.

Run the tests with `ESTATES_TEST_DB` naming an empty database.

## What to know before relying on it

- **It is not legal advice.** A Texas probate lawyer and a bankruptcy lawyer should read the two tables before real use. The same person wrote the rules and their tests.
- **"Last illness" has no number of days** in the law. The 30 days are a choice made here, and only a proposal.
- **The four years** run here from the day of the trip, which is the earliest day anybody could argue for.
- **It does not look anything up.** Probate records are searched by hand, county by county, and bankruptcies in PACER.
- **A bill in the Texas legislature** (House Bill 532, filed for the 2027 session) would let creditors answer a notice with a form that comes with it. Nothing here depends on it.
- **Chapter 13 and trips after the filing**, debts of a husband or wife, people who signed for somebody else, and claims against an insurer in the estate are for a lawyer.
- **Medicaid's own claim** against an estate comes before ordinary debts (class 7), and this part can not see it.

## What other parts could do with it

- **`patients`**: when it hears of a death or a bankruptcy, tell `POST /matters` with the debts, and read `GET /news` for what may happen next.
- **`collections`**: `DIED` and `BANKRUPT` from a collector are the same news. While `may_bill` is not `yes`, nothing goes out.
- **`mailroom`**: notices to creditors, court notices and discharges are legal letters. The day a notice came is `notice_on`.
- **`hospital`**: a death in a hospital message is `died_on` with the proof `hospital`.
- **`payments`** or **`app`**: post `write_off_cents` when `never` comes, and the money that came to the trips named.
- **`veterans`**: a death in the hospital also moves a last day there.
- **`access`**: `gate.json` here has the door.
