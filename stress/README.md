# Stress

Attacks the other parts the way real life does: damaged files, broken requests, the same click twice, one agency asking for another's patients, and far more work than usual. It only reads the other folders. **Made-up data only.**

What it found is in [FINDINGS.md](FINDINGS.md). The chat that built `ops` looks after this folder. TAKEN.

## Run it

Needs Go 1.26 or newer. All but the first need everything running first, on Linux:

    cd ops && go run . up          # in one window
    cd stress                      # in another

| Command | What it does |
| --- | --- |
| `go run . readers -for 1m` | Feeds damaged files and messages to every reader, one minute each |
| `go run . doors` | Sends broken requests to every address of every running part. Add `-closed` when `ops` runs with `LM_SIGNIN=on`: then anything that answers a stranger counts as a fault |
| `go run . walls` | Fills one agency with work, then asks for all of it as another agency and as a stranger |
| `go run . insiders -data ../ops/.run` | With `LM_SIGNIN=on`: signs in as seven made-up people with different jobs. Those who work for one agency ask every part for what the owner saw at the others, and someone who may only look tries to change everything |
| `go run . agree` | Asks 14 parts the same questions about rules that several of them work out by themselves: last days, prices, miles, the shape of numbers. Shows where two answers differ. No server is needed; it takes ten seconds. The questions are in `agree.go`, and how each part is asked is in `agree/` |
| `go run . starts` | Starts a second copy of every running program when something is wrong: its address is taken, there is no database, or it is told to stop while it is getting ready. Finds programs that hang instead of ending. Linux only, two minutes |
| `go run . twins` | Sends the same request 16 times in the same instant |
| `go run . load -for 30s` | Pours in charts, phones and dispatch boards, and measures what the computer needs |
| `go run . years -data ../ops/.run` | Copies old work until the largest table of each part has 200,000 rows, then times every page again. It fills that data folder with copies, so use one made for this |
| `go run . soak -for 6h -data ../ops/.run` | Hours of ordinary work, to find memory, open files or disk that only ever grow |
| `node words.js -data ../ops/.run` | Puts words that try to become code into every name, note and address, then opens the pages in a real browser. It spoils that data folder |

`-only core,claims` limits it to some parts. `-seed 7` tries other damage; the same seed always tries the same. Files that caused a fault go to `out/`. Exit code 1 means something was found.

## How readers are tested

`harness/` holds a small test for each part. The program copies the part to a temporary folder, puts the test inside the copy and runs it there. So it can reach internal code, and the part's own folder never changes.

Damage starts from a good file and is kept small, so it gets past the first check: a line lost or sent twice, two lines swapped, a date a month off, an amount below zero, a field gone, a file cut short. Every reader must then:

- never crash, and never take more than 10 seconds;
- give the same answer to the same file;
- keep its own rules. Payments must balance to the cent and post nothing twice. A ready claim must add up. The order of trips must not decide what is billed. A compliance log must still open and still prove it was not changed.

Saying no to a damaged file is always fine.

## How doors are tested

Addresses come from each part's code and README, and the README's own examples are the first thing sent. IDs in the answers are used in later requests, so the attack goes deeper than the sign-in. It looks for server errors, lost connections, answers that show code or database words, data shown without a sign-in, pages another website could read or use, and callers who never finish and are never cut off.

## What it does not show

- It is not a security test by an outside expert. One is still needed before real patients.
- Browser code is not attacked here. Each part tests its own pages.
- The numbers from `load` come from one small computer with everything on it, the test itself included.
