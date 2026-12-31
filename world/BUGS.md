# What the world found in the other folders

Found on 2026-12-30 at commit `4e7d521`. Nothing outside `world/` was changed. Counts are from the full year of 100,000 trips unless a line says otherwise.

To see one trip from start to end:

    cd world/feed
    go run . -explain BRC-26-009598                  # a trip of the 100,000-trip year
    go run . -trips 20000 -explain HBR-26-000169     # a trip of the 20,000-trip year (a different set of trips)

## Broken right now

**73. The joined program can spin for ever on one trip.** (With the query put right in a scratch copy, the same two weeks end: 94.98% collected. 56, 59, 68, 71 and 74 are what is missing.) `nudge` in `app/join/intake.go` looks for answers that `core` stopped waiting for. It takes the newest filing that is `accepted`, `crossed_over` or `answered`. When the second payer is the silent one, its filing is still `at_payer`, so the query picks the first payer's old answer and tells `core` again. `core` already has it, the question stays open, and `nudge` counts it as work done. So the loop never rests: it uses a whole processor, asks the database without a pause, and `/v1/idle` never catches up. Seen on trip `GLD-26-003240` (first payer answered March 31, Texas Medicaid silent since April 5), 2 of 2 runs of `HBR` and `GLD`. Taking the answer only when it belongs to the claim `core` waits for cures it. To see it: `cd world/feed && go run . -parts joined -joined HBR,GLD -joined-days 14 -keep`; it stops moving on May 21.

## What is fixed

Each was played again after the fix. "Seen" means the world no longer finds it in a full year.

| # | Folder | State |
| --- | --- | --- |
| 1, 2, 3, 4 | `payments` | Seen. No trip billed that nobody owes for (55 before), no patient billed too much (43 before), no money left unposted ($37,789.16 before) |
| 5 | `payments` | Seen, with the contract's `authorization_for_non_emergency` given |
| 6, 16, 17, 18, 21, 23, 24, 25 | `claims` | Seen. A year of `claims` and `payments` took 16 minutes. It takes under 4 now |
| 7, 8, 9, 10, 19, 28 | `core` | Seen. 0 of 1,023 claims wrong (13 of 970 before), 62 trips stop for a person (117 before) |
| 11, 29 | `mailroom` | Seen |
| 12 | `claims` | Seen, once `pays_without_transport` is entered for each plan |
| 13 | `claims` | Seen for whole days with `join_texas_days`. 54 is what is left |
| 14, 15 | `payments` | Seen, with `areas` in the contract. "Paid above contract" fell from 1,807 to 1 in a 20,000-trip year |
| 20 | `charting` | Seen. 0 of 92,296 good charts get a needless question (3,493 before) |
| 22 | `payments` | Not seen again |
| 26 | `rulebook` | Seen. No price is a cent apart any more |
| 27 | `rulebook` | Open. It needs an answer from TMHP |
| 30 to 47 | `app` | See [The joined program](#the-joined-program-app) |
| 51 | `payments` | Seen, since `4fe165b`. (The world's office had never sent the refunds it approved, so it could not tell. It does now, and the books match on all 18,090 claims.) |
| 48, 49, 50 | `coverage` | Seen. 309 of 4,000 patients need a person (1,048 before), and all 4,000 come out right |
| 61 | `claims` | Seen, since `039529d`. All 38 late rides of a 20,000-trip year join the claim of their day, and the books still match |
| 67, 69 | `claims` | Seen, since `f82d290`, with `name_on_form` and the contract's `shared_ride`. Trips filed by hand in a 20,000-trip year: 156, now 16 |
| 62, 63, 64, 65 | `gateway` | Seen, since `623c60c`. 21 questions instead of 179, all needed, also in two other worlds (seeds 2 and 3) |
| 71 | `claims` | Its half is seen: with `symptoms` on the trip, 389 fewer questions in 20,000 trips. `app` still has to hand the symptoms over |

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

## The joined program (`app`)

Found on the evening of 2026-12-30 by playing part of this world through `app`: crews' charts in at one end, money out at the other, with a careful made-up office answering every question. Two agencies, 30 days of trips, 1,588 trips, `app` as of `77a53cb`. It collected **90.7%** of what it should have. Its books matched the payers to the cent on every trip.

To play it: `cd world/feed && go run . -parts joined -joined CDR,LNC -joined-days 30`.

| # | What happens | Evidence |
| --- | --- | --- |
| 32 | **One trip can stop every payment of an agency.** `money.go` hands `payments` a signature paper dated `SignedDate`. A crew member's signature has `crew_statement_date` instead, so the date is empty and `payments.Run` refuses the whole input. `readInbox` stops at the first error and tries the same file for ever, so no later payment or reply is read either, and `/v1/idle` never catches up | `LNC-26-001306`: a person entered the crew's signature through `fix`. The log then repeats `document LNC-26-001306-signature-3: date "" is not YYYY-MM-DD`. The world now adds a date to get past it |
| 33 | **A payment file with line breaks is put aside and nobody is told.** `isPayment` looks for `~ST*835*`. Many payers end each segment with `~` and a new line. The file goes to `unsorted` as "It names no agency we know", which no question and no screen shows. The only sign is a deposit nobody can explain | 20 of 20 files put aside in a two-day run with wrapped files. The world now takes the line breaks out |
| 34 | **A trip a crew member signed for cannot be billed.** `TranslateChart` skips a signature by a crew member (`4512001`, `4512003`), so `core` asks for a form that does not exist. Answering `paper` with `signature` moves `core` on, but tells `claims` nothing, and the claim is refused each time | 80 trips, $44,887.92, the largest single loss. `CDR-26-002200`, `CDR-26-002272` |
| 35 | **When a claim core made is refused for a missing fact, nobody can give the fact.** The question `claim_rejected` offers `insurance`, `resend` and `close`. `books` questions have `fix`, this one does not | 135 trips closed this way, 34, 36, 38 and 46 among them |
| 36 | **A wife may not sign for her husband.** `relations` in `parts/chart.go` holds 9 of the chart's 26 choices. It has `4514049` (uncle) where `4514051` (wife) was probably meant. Wife, sister, brother, aunt, grandparent and other relative all count as "not someone who may sign", though 42 CFR 424.36(b) allows a relative who arranges the patient's care | 21 trips, $12,602.04. `CDR-26-002333` |
| 37 | **The reason a patient could not sign is on the chart and is not read.** The chart holds it as the status on the patient's own line, such as `4515013`, not signed because of mental state. `app` reads only the free notes of the other signature, which `charting` never asks for | 86 charts had to be corrected by the crew first |
| 38 | **Texas Medicaid as second payer on a planned trip is a dead end.** `claims` no longer asks for a Texas Medicaid authorization once the first payer covered the trip (16 below is fixed), but `compliance` still stops the claim for it | 20 trips, `CDR-26-002427` |
| 39 | **A claim cannot be sent again after its chart changed.** `compliance` compares with the chart it first saw and wants each change labelled. `app` never passes it any (`changes`), so a crew's correction or a person's `fix` blocks every later replacement | `CDR-26-002334`: "The chart is not the one checked on 2026-03-06. No labelled change explains: call, care, origin, ..." |
| 40 | **A child on a parent's plan is refused by the plan.** `Cover` has no policy holder, so the claim names the child as the insured. The only way out is to type the whole payer list as JSON into `fix` | 26 trips refused with A7:505, `CDR-26-002221` |
| 41 | **Every car insurance and work injury claim needs a person.** `claims` must know whether the policy covers this injury, and `Cover` cannot say | 82 of 82 trips |
| 42 | **Every ride home needs a person.** The chart says "closest facility". For a home, `claims` wants a reason, and no chart choice for one is translated | 145 of 145 trips |
| 43 | **Critical care is billed as ALS and nobody is asked.** The chart's highest level of care (`transport.care_level`, `4232009`) is not read | 9 of 9 trips billed A0426 instead of A0434, $556.90 less each for `LNC-26-001262` |
| 44 | **Short payments by most plans go unseen.** A contract in the setup can only be a percent of the charge. One with a price for each code cannot be entered, so there is nothing to compare with | 11 trips, about $1,430. `CDR-26-002270`: Gulf Meridian paid $750.36 of $864.74 |
| 45 | **`core` uses its own filing limits, not the payer's in the setup.** Car insurance gets 95 days where the setup says 365. `file_anyway` helps, but the day shown is wrong | `CDR-26-003018` |
| 46 | **Two real trips on one day cannot be confirmed** once `claims` refuses the second. `core` asks and is told "separate", and that never reaches `claims` | `LNC-26-001143`, `CDR-26-002402` |
| 47 | **A wrong answer looks like a broken database.** Billing a child without naming a parent gives 503, "The database did not answer. Try again." The real message, "Name the parent or guardian to bill", is only in the log | `CDR-26-002335` |

## Coverage

Found on 2026-12-30 by letting this world's payers answer the `coverage` part's own 270 questions: 4,000 patients of the 20,000-trip year. It never said "nobody" about a patient a payer covers, never gave a wrong number, and took no damaged answer for a real one.

To play it: `cd world/feed && go run . -trips 20000 -parts coverage`.

| # | What happens | Evidence |
| --- | --- | --- |
| 48 | **Most Medicare Advantage patients need a person.** They show the plan's card. The plan answers "covered", and Medicare is still asked because the patient is over 65. Medicare answers only with its own number, which is not on that card, so the check ends as `number_needed`. When a Medicare Advantage plan says it covers the patient that day, it pays in Medicare's place, and the only thing left to learn from Medicare is hospice | 843 of 4,000 patients with a card copied right. `HBR-26-000007` |
| 49 | **A birth date one payer corrects is not used for the next.** The chart had a wrong birth date. Medicare found the patient by number and gave the right date. Medicaid was still asked with the wrong one, said "not found", and the check called itself complete. Medicare had even said the patient is a Qualified Medicare Beneficiary, so Medicaid had to be there | 2 patients. `GLD-26-001032`: Texas Medicaid missed |
| 50 | **A plan that says "inactive, ended on 2026-01-15" is called unclear.** `EB*6**30` with `DTP*347` (plan end) before the trip gives "the answer does not say whether the policy was active", and a person is asked | 2 patients. `HBR-26-001584` |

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

## Found later on 2026-12-30

By running other seeds and by using what the parts can do since the first list. 56 to 60 are from two agencies nobody had tried yet: `cd world/feed && go run . -parts joined -seed 7 -joined BRC,PRR -joined-days 14`. It collected 98.65%.

| # | Folder | What happens | Evidence |
| --- | --- | --- | --- |
| 51 | `payments` | **It asks for a refund the payer has already taken.** A payer pays a claim twice, then takes the second payment back by itself: a `WO` line at the end of a later payment file, with our claim number in it. The claim still shows the extra money (`payer_credit_cents`, `refund_review`), and a refund waits for approval. Approving it pays the money back twice | `go run . -seed 2 -trips 20000 -explain BRC-26-000337`: $556.45, `PLB*…*WO:MC000000530R LMVRIPDKPMKJXA*556.45`. 2 trips of the full year, such as `HBR-26-013834` |
| 52 | `claims` | **Fixed since, in `66ae045`.** **A second claim to Texas Medicaid gets fewer miles than the first payer was billed.** A Medicare Advantage plan was billed all the miles. A nearer hospital could have helped, so Medicaid's claim is cut to the nearer one, no longer adds up with the plan's answer, and is held. The rule for Medicare (23) needs to hold for every first payer | `go run . -trips 20000 -explain HBR-26-001898`: "add up to $225.00, but the charge is $99.00" |
| 53 | `payments`, `claims` | **`claims` half fixed since, in `5f828de`.** **A claim that went to a plan that had ended has no way on.** `payments` finds the right plan and makes a corrected claim with `first_payer` changed. `claims` says "a new claim. Use send", which gives it a new number that `payments` does not know | 20 trips of 20,000, `HBR-26-001584`, typed by hand |
| 54 | `claims` | **Fixed since, in `5f828de` (`add-trips`).** **Two Texas Medicaid trips of one day, the second found after the first was billed, are still done by hand.** `join_texas_days` settles the rest | 41 trips of 20,000, `HBR-26-003930` |
| 56 | `app` | **Two Texas Medicaid rides of one day whose charts come in together are both lost.** (Sending again does not help: `compliance` was told the held claim had gone out, so it stops every new try with "was already sent. Sending it again bills twice".) Dialysis there and back is the usual case. `claims` holds both, each because of the other. `compliance` had been told they were sent when they went into the line, so it now says "already sent, sending it again bills twice" and refuses every try, though neither ever left. `join_texas_days` is the cure for the first half. For the second, tell `compliance` only when the file has gone | 7 trips of 1,342, $1,852.72, all given up. `BRC-26-002054` with `BRC-26-002067` |
| 57 | `app` | **It mails an appeal for a claim it never sent.** After a person gives up on a claim that never left, `payments` sees a denial and an appeal goes out for the whole charge | The same 7. `PRR-26-004038`: `appeal.mailed`, $579.40, no `claim.sent` |
| 58 | `app` | **It asks a person to correct trips that need nothing.** A payment that matches no claim is held against every trip of that patient. One that has not been billed yet gives "The payments part cannot use this trip's record: claim … has no lines", and that becomes a question | 60 questions about 25 trips. `BRC-26-001785` |
| 59 | `app` | **A Texas Medicaid ride found after the other ride of that day was billed is closed unpaid.** `claims` can add it now (`add-trips`), and `app` offers nobody the button | 14 trips of 1,342. `BRC-26-001785` |
| 60 | `app` | **A blank crew level bills the lower level and nobody is asked.** The paramedic's level is missing on the chart. The setup's `crew` list has it | `PRR-26-003959`: A0429 billed for A0427, $85.44 less |
| 68 | `app` | **A claim that has to go on paper has no way out.** Since `0c64814`, `claims` holds what Medicare did not pass on to Texas Medicaid and says "Print it (claims print)". `app` shows that as a refused claim with "fix", "resend" and "give up", and has no print button, so a person can only give the trip up. `claims` marks these trips `paper_only`. It also asks on the day Medicare's answer comes, although the same words say that Medicare passes the claim on by itself within about 45 days. In 221 trips of 1,711 (`HBR` and `GLD`, two weeks) a person was asked and had nothing to do. For 200 of them Texas Medicaid then paid by itself, and the closed trip was opened again. Wait the 45 days first, then offer to print | 124 of 1,588 trips in a month of `CDR` and `LNC`. The money lost is small ($912.47 in all), because Texas Medicaid owes nothing on most. `CDR-26-002201` |
| 72 | `app`, `dispatch` | **Two agencies cannot list the same hospital under the same `place_id`.** The program then does not start at all: `dispatch setup for GLD: ERROR: duplicate key value violates unique constraint "places_pkey"`. Agencies in one city share hospitals, and nothing in the README says the numbers must differ between agencies | `HBR` and `GLD` together |
| 74 | `app` | **Four of the crews' most common choices go out as diagnosis codes no payer takes.** The chart's short code is only a heading in the code book (`T07`, `S79.91`, `J96.9`, `S49.9`, and `I21` and `S79` among the symptoms). The world's clearinghouse now refuses these, as a real one does. A person who knows the code book has to answer each one, and one who does not gives the trip up. `coding.Exact` turns every one of them into the full code. It gave no wrong code on 18,613 charts, so one call would end this | 351 of 1,711 trips in two weeks of `HBR` and `GLD`. The made-up person answers each with the right code |
| 77 | `app` | **When a patient dies before the ambulance can load, the trip is closed as "nobody transported" and never billed.** Medicare pays the basic rate for it, with the letters `QL` (Claims Processing Manual, chapter 15, 30.2.4). The chart says it: final acuity `4219009`, dead with resuscitation efforts, and the crew's words. `claims` bills it when it gets `death_date`. `app` never sends one, so a death on the way is not told to `patients` either | 2 of 1,711 trips, $909.48. `HBR-26-004527` |
| 79 | `app` | **Most people on Texas Medicaid are in a health plan, and `app` has no word for that.** Its setup refuses `texas_medicaid_plan`, so such a plan is billed like any other company: without `ET`, which makes the ride a planned one that nobody approved, and with questions about terms the state has already set. `claims` and `coverage` both do this right: 1,800 such trips of 20,000 went through without a mistake, and `coverage` found the plan behind the state's answer every time | Every emergency of such a patient is denied (197). `LNC-26-001051` |
| 61 | `claims`, `payments` | **Adding a ride found late can stop the payments of the whole agency.** `add-trips` puts the rides in the order of the day. When the late ride was the first one, the lines get new numbers: `…-1` was the return trip and is now the way there. Payments already posted point at the old lines, so `payments` refuses its whole input: "posting … needs claim … line …-1, which the input no longer has". When the late ride came later in the day it works: 17 tried, 15 already paid were replaced, and the books matched to the cent. Keeping the numbers of lines already sent, and numbering new ones after them, cures it | 21 of 38 late rides in a 20,000-trip year. `HBR-26-003930` |
| 62 | `gateway` | **A tax payment is taken for a payer taking money back.** Any money out whose text holds "RETURN" counts as a take-back. So `941 TAX RETURN PAYMENT` and `RETURNED ITEM FEE` open a question that tells a person: "Take the money off by hand in the billing program". Doing so would be wrong. Banks write `REVERSAL` for a payment taken back, and a returned item that was a payer's carries its amount and number | 112 of 179 questions in a made-up year of six agencies. Everything else was right: 5,066 of 5,066 payments, 32 of 32 take-backs, 21 of 21 damaged files refused |
| 63 | `gateway` | **A spreadsheet that says in or out in a column of its own turns withdrawals into deposits.** Some banks write every amount without a sign and put `CREDIT` or `DEBIT` beside it. The setup has no field for that column. With `amount_column` alone, `FUEL, DEBIT, 100.00` is passed on as a payer's $100.00, and nobody is told. Take the column's name in the setup, and refuse a file that has such a column when the setup does not name it | `Posting Date,Description,Debit/Credit,Amount` |
| 64 | `gateway` | **Two common kinds of bank spreadsheet cannot be read at all.** Both are refused with "wrong number of fields": one that starts with lines about the balance before the column names, and one whose rows end in one comma more than the first line | `Details,Posting Date,Description,Amount,Type,Balance,Check or Slip #`, then rows ending `,,` |
| 65 | `gateway` | The payment number is lost when the bank cuts the text right after it (`TRN*1*8260302001~`), or when it holds `_`, `/` or `#`, which the payment file allows. The money still arrives, under a name starting `BANK-`, and a person has to match it | |
| 67 | `claims` | **An agency with a long name can never send a claim on paper.** Box 33 has room for 29 characters, `CEDAR BAYOU SAMPLE FIRE AND EMS` has 31, and there is no way to enter a shorter one, so a person fills in the whole form. Take a name for the form in the `-office` file, as the payer has it on record. The city line in box 32 has the same trouble with a nine-digit ZIP code: `FREDERICKSBURG TX 786241234` is one too long. Five digits would fit | 17 of 197 paper claims in a 20,000-trip year: every one of agency `CDR`, and `LNC-26-000301` |
| 69 | `claims` | **Two people from one crash in the same ambulance: a claim to any private, auto or Medicare Advantage payer is stuck for good.** It holds with "How this payer wants that billed was not confirmed". There is no question on the screen and no field in the contract that would answer it, so every one is typed by hand. Auto insurance pays first for most people hurt in a crash, so this is most shared rides. Ask it once for each payer, as `pays_without_transport` is asked | 124 of 164 shared rides in a 20,000-trip year. `HBR-26-000589` |
| 70 | `payments` | **It appeals Medicare's right payment for a shared ride.** With two on board, Medicare pays each 75% of the base rate and half the miles (42 CFR 414.610(c)(6)), and Texas Medicaid 80% and a share of the miles. The claim says so with `GM`. `payments` expects the full rate, calls the rest an underpayment and asks for an appeal, which Medicare will refuse. `rulebook` has both rules (`medicare.rates.multiple`, `texas_medicaid.rates.multiple`) | `HBR-26-000738`: Medicare rightly allowed 75%, and the appeal asks for $152.54 more |
| 71 | `claims`, `app` | **Texas Medicaid's emergency code is now the second most common question.** With `want_emergency_codes` on, 938 trips of 20,000 stop until a person picks one of the 198 codes. In about a third of them the crew had already charted a symptom that is on the list, such as `R06.02` for trouble breathing or `R50.9` for fever. The symptom never reaches `claims`, because a claims trip has room only for diagnoses. Hand it over, take it when it is on the list, and ask only about the rest. The switch is still off in `app`, so there every such claim is denied: 34 trips and $11,555.55 in two weeks of `HBR` and `GLD`, all written off | `BRC-26-000076` |
| 78 | `compliance` | **Its own reader refuses the trips `claims` takes today.** `claims` has 33 fields that `compliance` does not know, such as `npi` on a hospital, `other_patients`, `symptoms` and `emergency_condition_code`, and one unknown field stops the whole input. Its README says to send the trips as they are. Skip what it does not use, or list it | `json: unknown field "npi"`, on every ride to a hospital |
| 80 | `core` | An emergency on Texas Medicaid that passed a nearer hospital is billed for all the miles. The state pays them only to the nearer one, as `claims` knows. It matters only when `core` bills without `claims` | 1 claim of 423 in the 20,000-trip year |
| 75 | `coding` | **A ride home from dialysis gets the letter for the scene of an accident, and is called settled.** The chart's pickup place for a dialysis unit is `Y92.538`, "other outpatient place". `coding` has no letter for it, so it takes `S`, and `SR` and `SN` go on the claim where `JR` and `JN` belong. Medicare's rules for dialysis rides hang on that letter. Ask, or take the place from the ride there that morning | 1,302 of 18,613 charts, all of them rides back. `HBR-26-000009` |
| 76 | `coding` | It asks on every single ride whether the same nursing home is a skilled one. The agency knows once and for all: `app` has a list of places for that. With that list, 1,359 of 1,677 questions on good charts would go away | |
| 81 | `migrate` | **It leaves out the ending of every trip, the date of every payment and every birth date, and tells nobody.** A heading it does not know (`Result`, `Posted`, `From Whom`, `D.O.B.`, `Cust First`) is marked `unused` and is not in `ask`. A person who answers everything it asks can go live: 0 problems that stop the move, and the proof is green. The next step then hands refused and cancelled calls to `core` as trips to bill: 105 of the 126 in that file for one agency. When a sheet has no column for a fact that matters (how a trip ended, date and source of a payment, first name, birth date), ask, and name the columns nobody recognized | `go run . -parts migrate -trips 5000 -keep`, folder `work-hurried`. 11 of 62 columns |
| 82 | `migrate` | When a person says two records with different spellings are the same one, the record with more trips gives the name. A typing mistake can win, and the insurer refuses the name. Ask which spelling is on the insurance card | 6 people of 1,718, `QIUNTERO` for `QUINTERO` |
| 83 | `migrate` | **A question about dates goes away if nobody answers it.** Say that a column holds dates, and if every date in it could be read both ways (3/2/26, 6/9/26) the next `plan` or `practice` asks: "could be month-first or day-first". The one after that calls the layout approved, with a guess and the person's name on it. `Plan` keeps its guess in `date_order`, and next time reads it as something the person said. Keep asking until `date_order` has an answer, and ask in `approve` already | Three patients with a column `Expired On` holding 3/2/26, 6/9/26 and 7/10/26: `approve`, then `plan` twice. `waiting`, then `approved` |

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
| 30 | `app` | **Fixed since.** Its own test fails on GitHub at `092116f`: `TestSeason` in `app/prove` gets a 404 for trip `NLM/TRP-IUX2G4NBLT3D`. The two runs before it that finished failed too |
| 31 | - | Nothing turns a finished chart from `charting` into the trip that `claims` and `core` read. The world makes both itself |
| 66 | `learning` | It takes one trip for each claim, and says "claim … appears twice" to anything else. `claims` now bills two or three Texas Medicaid rides of one day on one claim. The world gives the second ride a claim number of its own to get past it. 778 claims in 100,000 trips |

## No fault found

- **`facilities`**: asked who owes for 17,040 rides. It found all 5 that a nursing home owes for, named no facility wrongly, and left nothing to a person.
- **`migrate`**, when a person gives every column its meaning: six agencies' old books, with headings the program had never seen. Every trip, claim and payment right, what is owed the same to the cent, nobody mixed up with a twin or a parent of the same name, no Social Security number written down, every patient's balance handed over and none of a protected patient. See 81 for the person who only answers what is asked.
- **`series`**: 9,104 standing rides of 50 dialysis patients. Every one judged right, with the right approval number, and all 37 patients whose doctor's statement was running out were listed.
- **`patients`**: 10,002 balances, all billed right. None of 2,761 protected patients was billed.
- **`dispatch`**: 487 calls, none missing, no wrong miles, every missing paper listed.
- **`workspace`**: 100,000 trips and 45,004 items. Every search, change and question came out right.
- **`compliance`**: held all 684 false claims and let all 3,194 true ones through.
- **`learning`**: found all 642 places where money was lost, with nothing false. It gives no denial warnings now, and says why: most denials here are random mistakes by payers, which nobody could predict.
- **`ops`**: started, backed up, restored and stopped everything.
