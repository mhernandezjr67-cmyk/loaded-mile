# Together

Runs the real programs of this repository at the same time, connected to each other, and checks that they fit. **Made-up data only. It answers only on this computer, and every outside connection is a stand-in.**

TAKEN by the chat that built `app`. Everything stays in this folder. What does not fit is written in [FOUND.md](FOUND.md) for the chats that own the parts.

## Look around

    cd together
    go run . show

After about five minutes it prints one address, http://127.0.0.1:8090. That page links to every screen and gives the sign-ins: the company's page, the biller's desk, dispatch, the crew's tablet, a patient's bill, the rounds, the mailroom, and the agencies' own pages. A month of trips has been played, and the last three days of work are still waiting. Press Ctrl+C to stop. Everything it made is deleted then.

## Prove it

    go run . prove -dir /tmp/run -patched -trips 1000 -kill-every 6s -chaos 0.001

| Setting | Meaning |
| --- | --- |
| `-trips`, `-days`, `-seed` | How many trips, over how many days, and which ones |
| `-kill-every` | About how often one of the programs is killed. Left out: never |
| `-chaos` | `app`'s own chance of dying at each of its worst moments |
| `-patched` | Uses a copy of the code with our proposals in `patches/`. One that the owner has already taken is left out by itself |
| `-help-with` | The facts that somebody still has to carry by hand, below |

`go test ./...` plays 60 trips with programs dying. The shared checks run it on every push, so a change in one part that stops another is noticed.

Needs Go 1.26 or newer, Git and PostgreSQL 16 or newer. With Tesseract and Poppler, papers go through the real mailroom. Without them they skip it, and the run says so.

## What is real

| Part | What it does here |
| --- | --- |
| `app` | In the middle, with `core`, `claims`, `compliance`, `payments`, `patients`, `charting` and `dispatch` inside it |
| `gateway` | Reads the bank's files (BAI2) and sends every letter by fax or mail |
| `coverage` | Asks the payers in the real 270 form and reads their 271. Asks plans to approve rides (278) |
| `mailroom` | Reads scanned pictures of the signed forms: crooked, grey and specked, with no text in them |
| `clients` | Asks the agencies for papers, takes them in on its own pages, reads `app`'s books and closes each month |

| `collections` | Follows the patients' accounts inside `app` and puts out files for a made-up collection agency, which reads them and says it has them |
| `approvals` | Lists the rides booked in `dispatch` that a private plan has to approve, asks the plan through `coverage` when a person says so, and writes the number into `dispatch`. Here the crew waits for that before it drives |
| `paperpay` | One payer (Harbor Union Plan) sends no files here. Its notices come on paper, and a clerk types each into `paperpay`, which writes the file the payer did not send. `app` reads that one |
| `rounds` | Goes round `enroll`, `coding`, `owed` and `series` by the clock, all four running as programs too. One agency is shut out of Medicare for six days, so there is something to find |
| `reports`, `ledger` | Read the finished books |

## What is made up

Patients, crews, payers, the bank, the clearinghouse, the fax and mail service, and the people at their desks. They come from `app/world`. A payer that answers a coverage question is the same one that later decides the claim, so a wrong answer anywhere ends as a wrong claim.

## What it checks

Everything `app prove` checks, and between the parts:

- Every deposit the bank booked is in `gateway` and in `app`, to the cent.
- The agencies' monthly statements add up to `app`'s books, to the cent, and each month begins where the last one ended.
- `reports` works out its numbers a second way on these books, and `ledger` closes every month and ends where the books end, account by account.
- `rounds` names exactly the trips Medicare will not pay for, worked out a second way from the books.
- Every debt an approver sent to collections is with `collections`, for the amount in the books.
- Every booked ride that a plan has to approve was on the list of `approvals`, the plan was asked once, and `dispatch` has each number once.
- Every notice of the payer that sends only paper was typed in and balanced to its check.
- Every letter reached its reader, once.
- The mailroom tied no paper to a wrong trip.
- No patient with insurance was billed before the insurance was.
- The payers understood every question.

### Results on December 31, 2026

1,000 trips over 40 days, played until the last one closed (223 days in 10.6 minutes), with the three proposals that `patches/` held that night applied. The programs died 156 times: `app` 84, `clients` 26, `gateway` 24, `coverage` 22.

- All 1,000 trips closed, and all 27 checks passed. $1,463,844.80 billed, $0.00 left unexplained.
- 799 bank lines in 373 files, 162 letters, 2,949 coverage questions, 78 rides a plan had to approve, 31 scanned papers.
- The agencies sent 29 of the papers in on their own pages. The mailroom sent 12 on by itself, a clerk decided the other 19, and none was tied to a wrong trip.
- 622 trips closed without `app` asking anybody anything, monthly compliance checks aside. The clerk at `coverage`'s desk had 128 calls on top of that, and 241 to nursing homes.

Without the first two proposals, 26 of the trips stay open for ever and no month can be closed.

## What people still carry by hand

No part does these yet. `-help-with` does them, by name, and counts them.

| Name | What is missing |
| --- | --- |
| `ask_for_a_card` | When the crew wrote down no card and the patient is under 65, nobody asks for one, and an insured patient is billed the whole charge (FOUND 17) |
| `second_card` | A Medicare supplement shows only on the patient's second card, and nobody asks for it unless something else is wrong (FOUND 10) |
| `signature_form` | The mailroom has no such kind of paper, so it cannot reach `app` (FOUND 5) |
| `authorization` | Medicare's and Texas Medicaid's approvals come from the kidney center or hospital. Nothing takes them in yet |

A clerk also asks plans to approve rides that a crew charted and nobody booked, because `approvals` cannot see those, and answers `app`'s work list with what patients and nursing homes say on the telephone.

## Limits

- Tried on Linux only. It uses nothing that Windows lacks and compiles for it, and nobody has run it there.
- The made-up collection agency brings nothing in, because `app` cannot book that yet (`collections/README.md`, "What is not connected yet").
- One computer, three agencies, made-up payers that follow the published forms. No real payer, bank or fax service has answered any of this.
- `access`, `facilities`, `crew`, `packets` and the newest folders are not connected here yet. The made-up season has no trip that a facility owes.
- The sign-in at `app`'s own pages is a stand-in.
- Billing, legal and security experts must review the whole before any real use.
