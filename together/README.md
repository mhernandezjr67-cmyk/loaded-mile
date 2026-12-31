# Together

Runs the real programs of this repository at the same time, connected to each other, and checks that they fit. **Made-up data only. It answers only on this computer, and every outside connection is a stand-in.**

TAKEN by the chat that built `app`. Everything stays in this folder. What does not fit is written in [FOUND.md](FOUND.md) for the chats that own the parts.

## Look around

    cd together
    go run . show

After about five minutes it prints one address, http://127.0.0.1:8090. That page links to every screen and gives the sign-ins: the company's page, the biller's desk, dispatch, the crew's tablet, a patient's bill, the mailroom, and the agencies' own pages. A month of trips has been played, and the last three days of work are still waiting. Press Ctrl+C to stop. Everything it made is deleted then.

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

## What is made up

Patients, crews, payers, the bank, the clearinghouse, the fax and mail service, and the people at their desks. They come from `app/world`. A payer that answers a coverage question is the same one that later decides the claim, so a wrong answer anywhere ends as a wrong claim.

## What it checks

Everything `app prove` checks, and between the parts:

- Every deposit the bank booked is in `gateway` and in `app`, to the cent.
- The agencies' monthly statements add up to `app`'s books, to the cent, and each month begins where the last one ended.
- Every letter reached its reader, once.
- The mailroom tied no paper to a wrong trip.
- The payers understood every question.

## What people still carry by hand

No part does these yet. `-help-with` does them, by name, and counts them.

| Name | What is missing |
| --- | --- |
| `second_card` | `app` sends one insurance card to `coverage`, not all of them (FOUND 10) |
| `signature_form` | The mailroom has no such kind of paper, so it cannot reach `app` (FOUND 5) |
| `authorization` | Medicare's and Texas Medicaid's approvals come from the kidney center or hospital. Nothing takes them in yet |

A clerk also does by hand what `app`'s work list cannot take: reading a patient's right card to `coverage`, ruling that an insurance does not exist, and asking a plan to approve a ride (FOUND 7 and 9).

## Limits

- One computer, three agencies, made-up payers that follow the published forms. No real payer, bank or fax service has answered any of this.
- `access`, `facilities`, `crew`, `packets` and the newer folders are not connected here yet.
- The sign-in at `app`'s own pages is a stand-in.
- Billing, legal and security experts must review the whole before any real use.
