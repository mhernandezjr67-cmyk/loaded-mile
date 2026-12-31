# What the world found in the other folders

Found on 2026-12-30 at commit `4e7d521`. Nothing outside `world/` was changed. Counts are from the full year of 100,000 trips unless a line says otherwise.

To see one trip from start to end:

    cd world/feed
    go run . -explain BRC-26-009598                  # a trip of the 100,000-trip year
    go run . -trips 20000 -explain HBR-26-000169     # a trip of the 20,000-trip year (a different set of trips)

## Fix first: money or compliance

| # | Folder | What happens | Evidence |
| --- | --- | --- | --- |
| 1 | `payments` | **Books show money that was taken back.** A second payer's takeback comes under that payer's own claim number. It is not matched to the claim (`no_claim`), so the claim stays `done` with money it no longer has | `HBR-26-000870`, 20,000 trips: Texas Medicaid took back $147.17, and the books still show $428.58 where $281.41 was paid. In the full year the books and the payers differ on 327 claims, by $48,111.69, for this and other reasons |
| 2 | `payments` | **It proposes refunding a payer that is owed nothing.** After #1, the corrected payment looks like a second payment | `HBR-26-000169`, 20,000 trips: a $94.43 refund to the supplement plan, "paid the same service twice" |
| 3 | `payments` | **A denial after a takeback is lost.** The first payer pays, a second payer pays, then the first takes its money back and denies. The claim goes to `done` and the lost money is booked as `contractual_cents`. There is no denial to work and no appeal. Only the list of takebacks shows it | `BRC-26-009598`: Medicare's $647.72 gone. `BRC-26-010071`: $1,383.49 gone |
| 4 | `claims`, `payments` | **They disagree about `claim_id`.** `claims` makes a new one for each payer. The `payments` README says the number on the payment file is our `claim_id`, and it has nowhere to put a second one. It has to guess from patient, date and amount | 274 `several_claims` and 54 `no_claim`. $37,789.16 unposted on the last day |
| 5 | `payments` | **It gives up on a wrong "no authorization" denial.** For any planned trip denied with code 197 it proposes a write-off, even when the payer needs no authorization. No input can say "not needed" | `GLD-26-002262`, 20,000 trips: $1,518.00 written off. 50 trips and $20,585.53 not won back in the full year, not all from this |
| 6 | `claims` | **Dialysis rides go out on an expired physician certification** when the payer is a Medicare Advantage plan. The 60-day limit is only checked for Original Medicare, even when the plan's contract says it wants the certification and the trip is marked repetitive (`isRepetitive` in `engine/rules.go`) | 55 claims, such as `GLD-26-007360`, signed 62 days before. 43 of those patients were also billed. Whether each plan uses the 60 days needs a billing specialist |
| 7 | `core` | **ALS 2 is billed as ALS 1** when it was earned by a procedure, such as a manual shock or intubation. Only medication doses are looked at | 7 of 970 claims, such as `HBR-26-004104`: $1,070 billed for $1,550 |
| 8 | `core` | **Medicare is billed for all the miles when a nearer hospital could have helped.** `nearest_appropriate: false` is ignored. That is billing too much | 5 of 970 claims, such as `HBR-26-004557` |
| 9 | `core` | **Any signature passes as a physician certification.** Who signed is not checked | `HBR-26-004443`: signed by someone who may not |
| 10 | `core` | **ALS trips are billed as BLS for any agency added with `add-agency`.** It always writes the same two skills, "IV access" and "Cardiac monitor", and no command changes them. Names in the `claims` format (`iv_access`) do not match | In a first run 259 of 839 claims had too low a level. The score uses a list put in by hand |
| 11 | `mailroom` | **Fixed since, in `4c4c5e4`.** The same 150 papers now give 43 of 43 right dates. Before: **the reply date on some denial letters was wrong, and the letter is sent on as clear.** "Date of this notice" is not known as a label, so the date of service is taken as the letter's date. The date comes out too early, and for an old trip it would already be past | 15 of 43 reply dates. Letter dated 12/20/2026, 90 days: it says 2027-02-27 and should say 2027-03-20 |

## Work it gives people that it could avoid

| # | Folder | What happens | Evidence |
| --- | --- | --- | --- |
| 12 | `claims` | Every refusal and cancelled call goes to a person when the payer is not Medicare | 4,248 trips |
| 13 | `claims` | Two kinds of Texas Medicaid trip can never be sent: planned hospital-to-hospital transfers, and two trips on one day. The README lists both as unconfirmed rules. They need an answer from TMHP and a claim that can hold several trips | 2,512 and 917 trips, all filed by hand |
| 14 | `payments` | Every rural payment looks too high. A contract holds one price for a mile, and Medicare pays more for the first 17 rural miles | Most of 8,853 `paid_above_contract` |
| 15 | `payments` | Claims that only wait for a deposit say `person_review` | 5,695 claims |
| 16 | `claims` | It asks for a Texas Medicaid authorization when Medicaid only pays second, after a Medicare Advantage plan. This may be right for some. It needs checking with TMHP | Up to 908 trips, such as `HBR-26-000477` |
| 17 | `claims` | A claim file that vanished cannot be sent again. `release -not-received` is there for this, but refuses because the claim is `sent`, not waiting for a person | 191 claims in 18 lost files |
| 18 | `claims` | A person cannot answer "yes, there were two trips" or "bill the miles to the nearer hospital". The hold comes back each time | 71 and 61 trips |
| 19 | `core` | A crew signature for a patient who could not sign is not accepted, because it has no `authorizes_billing`. In the `claims` format it never does. Core waits seven days, then asks a person | Most of the 51 trips that stopped for a signature, out of 1,000 |
| 20 | `charting` | It asks "Did anyone sign for the patient?" when a crew member did, or when the patient died | 3,493 good charts |
| 21 | `payments` | It makes corrected claims that `claims` has no way to send | 117 typed by hand |

## Smaller things

| # | Folder | What happens |
| --- | --- | --- |
| 22 | `payments` | It bills the second payer while it still disputes the first payment. When the first payer then pays more, the second has paid too much and nothing says so. `PRR-26-001594`, 20,000 trips: Texas Medicaid $32.80 over |
| 23 | `claims` | From 100 miles Medicare is billed whole miles. The next payer's claim then does not add up and is held. 6 claims |
| 24 | `claims` | It writes its whole state file again for every reply, so it slows down as claims add up. When measured, this was about half of all running time. The world splits the state into ten-day files to finish |
| 25 | `claims` | A certification signer who only shares a crew member's name is refused. 1 trip, `CDR-26-010235` |
| 26 | `rulebook`, `payments` | They differ by one cent on some dialysis miles, because one rounds twice. 1,828 prices |
| 27 | `rulebook` | It will not price most Texas Medicaid trips, because the rule for parts of a mile is not confirmed. `claims` bills tenths all the same. The two should agree. 8,619 trips |
| 28 | `core` | Trip authorizations of kind `medicare_rsnat` and `plan`, which the `claims` format uses, do not match core's kinds, so it asks the payer again |
| 29 | `mailroom` | **Fixed since, in `4c4c5e4`.** It had no README |
| 30 | `app` | Its own test fails on GitHub at `092116f`: `TestSeason` in `app/prove` gets a 404 for trip `NLM/TRP-IUX2G4NBLT3D`. The two runs before it that finished failed too |
| 31 | - | Nothing turns a finished chart from `charting` into the trip that `claims` and `core` read. The world makes both itself |

## No fault found

- **`patients`**: 10,002 balances, all billed right. None of 2,761 protected patients was billed.
- **`dispatch`**: 487 calls, none missing, no wrong miles, every missing paper listed.
- **`workspace`**: 100,000 trips and 45,004 items. Every search, change and question came out right.
- **`compliance`**: held all 684 false claims and let all 3,194 true ones through.
- **`learning`**: found all 642 places where money was lost, with nothing false. Few of its denial warnings are right (7.4%), but most denials here are random mistakes by payers, which nobody could predict.
- **`ops`**: started, backed up, restored and stopped everything.
