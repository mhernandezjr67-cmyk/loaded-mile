# What stress found

For the owner of each part. Nothing outside `stress/` was changed. Cross a line out, or write "fixed", when it is done.

## To fix

1. (Fixed in 2ad088f, checked again.) **`migrate`: a damaged file stops the whole program, in three places.** The rest of the import is lost with it. Give the file back as unreadable instead. To see them: `go run . readers -only migrate -for 3m -seed 2`.
   - `internal/table/excel.go`, `sheetRows`: a cell that ends after a new row has begun is stored at column -1.
   - `internal/table/x12.go`, line 223: a claim line that comes before any claim writes into a map that was never made.
   - `internal/table/x12.go`, line 227: the same, one case further down.
   
   A 3 MB workbook that unpacks to 3 GB takes more than 5 GB of memory, and Linux ended the program. `maxSheet` is 3 GB; 300 MB would still hold a million rows. `ops` now ends any part that takes more than half the computer's memory, so the others are safe, but the import still stops.
2. (Fixed in 3650a86, cc0dc01, 2dbee3b and others, checked again.) **`core`, `patients`, `dispatch`, `gateway`, `crew`, `access`, `intake`: a zero byte or broken letters give a server error (500).** For example `GET /v1/trips/a%00b`, or `"note": "\u0000"` in a body. PostgreSQL refuses the text, and the part answers "Something went wrong here. Send it again", so a program that obeys sends it forever. For `crew` it is worse: the phone keeps the entry and sends its entries in order, so everything after it waits too. Refuse such text at the door with 400. One check for `\x00` and for valid UTF-8, over the path, the query and the body, covers every address.
3. (Fixed in 3650a86, checked again.) **`core`: 25,50 is read as $2,550.00.** `internal/flow/act.go`, `ParseCents` drops every comma. The screen where a person types in a payer's answer uses it. `patients` already has a stricter `Cents` that takes a comma only between groups of three.
4. (Fixed in cc0dc01, checked again.) **`dispatch`: numbers too large for the database give a 500** in `trips_allowed` of `POST /authorizations`. Say what the highest number is.
5. (Fixed in cc0dc01, checked again.) **`dispatch`, while `LM_ACCESS_KEYS` is not set: any web page can read the patient board.** It answers under any host name. A page elsewhere can point its own name at 127.0.0.1 and read `/api/agencies/{id}/board`, `/setup` and `/billing` from the dispatcher's own browser. `workspace` and `coverage` already refuse unknown names; `dispatch` needs the same check. With passes on, this is closed.

8. (The index is in, and brings the board back to 33 ms. The size of `/setup` is open.) **`dispatch`: the board gets slower every month.** With three years of finished trips (47,000) it takes 550 to 670 ms instead of 7, on every refresh and every autopilot pass. For each shift on the board it reads the whole `trips` table. One index brings it to 33 ms: `CREATE INDEX trips_by_shift ON trips (shift_id, completed_at)`. Also, `GET /setup` sends every patient there ever was, 1 MB after three years; a search as the dispatcher types would stay small. To see it: `go run . years -only dispatch -data FOLDER`.
9. **`intake`: `GET /v1/agencies/{id}/summary` takes 0.9 seconds** with 40,000 reports, because it reads all trips, and `/files` sends every file there ever was (894 KB).

10. (Fixed in cec261c and coverage, checked again: neither answers a stranger.) **With the shared sign-in on, two parts still answer anyone on the computer.** `ops` can now start everything behind `access` (`LM_SIGNIN=on`, and always on a server). `migrate` then still shows `/api/state`, `/api/problems` and `/api/pairs`, which hold the old system's patients. `coverage` still answers `POST /eligibility` and `POST /v1/checks`, which hold a person's insurance. `migrate` could take the pass like the others. `coverage` is only asked by programs, so a key like `LM_DISPATCH_KEY` fits. To see it: `go run . doors -closed`.
11. (Fixed in 3ac08cd and cec261c, checked again.) **`access`: ten parts have no door in the gate**, so with the sign-in on nobody can open them, although all of them already check the pass: `audits`, `collections`, `facilities`, `intake`, `quality`, `reports`, `rounds`, `state`, and later `packets` and `series`. They need entries in `gate/parts.json`. Everything that is in the gate works: four made-up people signed in and opened every page they may, 43 in all, without one error.

12. **`core`: before the first agency is added, its first page says only "404 page not found"** to somebody who came through the sign-in. Say that there is no agency yet, and how to add one.
13. (Fixed in 8b70dc7, checked again in a browser.) **`fleet`: its page stays at "Opening…" behind the gate**, because `/app.js` and `/icon.svg` get a 404 there. The files the page asks for and those in `access/gate/parts.json` differ. The other 23 parts behind the gate opened with HTTPS names.
14. **`packets`: `Test packets` fails on GitHub, because of the test and not the program.** `desk/desk_test.go`, line 147: the made-up clock (`now = now.Add(time.Second)`) is changed by many at once without a lock, in `TestTogether` and `TestManyPeopleAnswerAtOnce`. A `sync.Mutex` around it is enough. To see it: `go run . test -race packets` in `ops`.
15. **`crew` and `access`: with the shared sign-in on, no crew member can open the phone app.** The answer is always "You no longer have access. Ask your manager." `crew` asks `POST /v1/may` with the staff ID that `dispatch` gave (`CRW-CEDAR-01`), and `access` looks only for its own user ID (`tnguyen`). `access` already keeps each person's "Names in other parts"; if `/v1/may` and `/v1/seen` looked there too, for the part whose key is asking, both work. The made-up crews then need an entry in `access`'s made-up people. To see it: `ops up` with `LM_SIGNIN=on`, then sign in at the crew page with `CRW-CEDAR-01` and `246810`.
16. **`charting` never asks `access` whether a person still works there.** Somebody who was removed in `access` can still sign in on a tablet with the old PIN. The README of `access` says to ask `POST /v1/may` at sign-in; `crew` does so already.
17. **`app`: `/v1/idle` and `/v1/test/letters` answer without a sign-in** while the shared sign-in is on. The second gives, for every letter to a patient, the code and the birth date that open the bill on the patient page, and the balance. Everything is made up and `app` has no live mode, so nothing leaks today. Leave them out when `LM_ACCESS_KEYS` is set, or ask for the key that programs use.

## Small

6. (Fixed in claims, 5c8e09a or before, checked again.) **`claims`: a price near the largest number a computer holds wraps round**, and a trip is "ready" with a total below zero. Normal mistakes are caught: a price with two zeros too many is held. Refuse prices above, say, $1,000,000 when the batch is read.
7. ~~`learning`: an expected amount below zero is taken, and shows up as money lost below zero.~~ Fixed in 09bd404.

## Nothing found

- **Payments** kept every claim balanced, posted nothing twice and never changed its input, through damaged payment files, damaged reference data, approvals and repeated approvals.
- **Compliance**: whatever was sent, the log still opened and still proved itself.
- **One agency never saw another's data** in `core`, `patients`, `clients`, `charting` and `crew`, with a key or sign-in of the other agency, or with none. Four addresses say yes to anybody signed in; each was read by hand and touches only the caller's own agency. `dispatch` has no sign-in of its own until passes are on, and says so.
- **The same request 16 times at once** gave no server error anywhere, and the same message always got the same answer.
- **Years of old work** (100,000 rows in the largest table) made no page of `core`, `patients`, `clients`, `crew`, `charting` or `workspace` slow that programs or crews use. The pages of `core` for people were not measured, because they need a person's one-time code.
- **Behind one sign-in**, 19 of the 21 parts that hold data turned every stranger away at every address.
- **Odd names stay names.** 5,900 names, notes and addresses were changed to words that try to run as code on a page. 143 pages of `access`, `core`, `patients`, `clients`, `dispatch`, `crew`, `intake` and `state` showed them as plain words, and none ran. `workspace` and `charting` keep their work in files and were not reached this way.
- **600 callers who never finish** did not slow any part down, and each part cut them off.
- **No part crashed** during the attack on its addresses.
