# Go-live

One list of everything that has to be settled before the first real patient: what no part of this program could verify,
what is not built yet, and what somebody has to look at. It is sorted by who can answer it, prints a question sheet for
each of them, and keeps the answers with their proof.

Every part says in its own `README.md` what is open. This part reads those pages, so nobody has to keep a second list.
It reads nothing else, sends nothing, and changes nothing in another folder.

On 2026-12-31 it found 394 points in 54 folders: 188 to settle first, 46 that can wait, and 160 that are only good to know.

## Run it

```sh
DATABASE_URL=postgres://... go run . serve        # http://127.0.0.1:8420
go run . list                                     # the list as JSON, without a database
```

| Setting | What it is |
|---|---|
| `DATABASE_URL` | A PostgreSQL database. It makes its own schema, `golive` |
| `-root`, `LM_ROOT` | The folder that holds all parts. `..` by default |
| `-every` | How often it reads them again. `1h` by default |
| `LM_TIMEZONE` | `America/Chicago` by default |
| `LM_ACCESS_KEYS` | The public keys of [`access`](../access). With it, only people who signed in there get in |
| `LM_GOLIVE_KEY` | The key for our own programs, at least 24 letters |

`ops` starts it by the file `ops.json` here. It answers only on this computer.

## How it reads

It looks for headings such as "Not verified", "What is not confirmed", "Not done", "Not built", "Not here yet",
"Before real ...", "Limits" and "What it cannot tell". Below them, each bullet, numbered line, paragraph or table row is
a point. In a table, the last columns say what the program does until somebody knows.

A point is named after its number in the table, such as `claims-U09`, or after its first six words.

| What happens in the part's README | What happens here |
|---|---|
| New words at the end of a point | An answer that was given comes back once, to be read again |
| New words at the beginning | The same, when at least half of all its words are still there. If not, it is a new point |
| The point is taken out | It is closed, and keeps its past. If it comes back, so does its answer |
| The folders can not be read | Nothing changes |

Who can answer, and whether it has to be settled first, is a guess from the words (`gather/sort.go`). 124 points were
sorted by hand (`gather/by-hand.json`). A manager can change both on the screen.

| `who` | |
|---|---|
| `lawyer`, `coder`, `accountant`, `doctor`, `security` | People to hire |
| `medicare`, `medicaid`, `payers`, `clearing` | Whoever pays or carries the claims |
| `guides` | Books of rules that are sold |
| `testers` | People who try it on real devices, with real mail, with a screen reader, in Spanish |
| `owner` | The billing company decides |
| `build` | Work for a programmer |
| `know` | Nothing to ask. It says how the program behaves |

## What can be written down

Nothing is ever changed or deleted. The last word counts.

| Word | What it means | It needs |
|---|---|---|
| `asked` | Somebody was asked. On `again_on` it comes back | `name` |
| `settled` | There is an answer. With `right: false` it stays open until the program was changed | `name`, `text`, `proof`, `right` |
| `fixed` | The program was changed, or the thing was built | `text` |
| `accepted` | It stays as it is, and we know it | `text` |
| `moved` | Somebody else can answer it, or it can wait | `who`, `must` |
| `kept` | The words changed, and the answer still holds | |
| `opened` | It is open again | `text` |
| `noted` | A remark | `text` |

A point is then `open`, `asked`, `change` (answered, and the program has to change), `changed` (its words changed after
the answer), `settled`, `accepted`, `know` or `gone`.

## JSON

An error is `{"code": "proof", "error": "Write down where ..."}`. People need `log.look` at every agency to read, and
`people.manage` at every agency to write. Programs may read `/v1/todo`.

`GET /v1/todo` says how far we are. `ready` is true when nothing is open that has to be settled first.

```json
{
  "today": "2027-01-10", "ready": false,
  "all": {"must": 186, "must_open": 184, "later": 46, "asked": 1, "settled": 1, "accepted": 1, "late": 1, "know": 160},
  "roles": {"medicaid": {"must": 21, "must_open": 20, "later": 1, "asked": 1, "settled": 1, "accepted": 0, "late": 1, "know": 0}},
  "to_do": [{"text": "Ask again: Texas Medicaid, about 1 question.", "role": "medicaid", "day": "2027-01-09", "late": true}]
}
```

`GET /v1/view` is everything the screen shows.

```json
{
  "view": {
    "today": "2027-01-10", "ready": false, "all": {}, "roles": {}, "parts": {},
    "items": [{
      "id": "claims-U09", "part": "claims", "under": "What is not confirmed",
      "text": "Mileage rounding for any payer other than Medicare.", "until": "Sends the recorded miles.",
      "who": "medicaid", "must": true, "print": "9d76f61537a5",
      "state": "settled", "open": false, "last": 7, "own": false, "moved": false, "late": false, "remarks": 0,
      "asked": {"seq": 4, "at": "2027-01-02T15:00:00Z", "by": "Dana Ruiz", "id": "claims-U09", "what": "asked", "print": "9d76f61537a5", "on": "2027-01-02", "name": "TMHP", "again_on": "2027-01-09"},
      "answer": {"seq": 7, "at": "2027-01-05T15:00:00Z", "by": "Dana Ruiz", "id": "claims-U09", "what": "settled", "print": "9d76f61537a5", "on": "2027-01-05", "name": "TMHP", "text": "One decimal.", "proof": "Call 48213", "right": true},
      "fixed": null
    }],
    "reach": {"medicaid": {"seq": 1, "at": "2027-01-02T14:00:00Z", "by": "Dana Ruiz", "id": "role:medicaid", "what": "reach", "print": "", "name": "TMHP", "reach": "555-0100"}}
  },
  "to_do": [], "silent": ["hours"], "read_at": "2027-01-10T14:00:00Z",
  "parts": {"claims": {"title": "Ambulance claims engine", "text": "It takes ambulance trips as JSON."}}
}
```

`POST /v1/write/settled`, or any other word of the table. It is for one point or for many, all or none. `last` is the
number of the last thing that you saw about the point. If somebody has written since, the answer is 409 `changed`.

```json
{"by": "Dana Ruiz", "points": [{"id": "claims-U09", "last": 4}], "on": "2027-01-05", "name": "TMHP", "text": "One decimal.", "proof": "Call 48213", "right": true}
```

`by` counts only without the sign-in. With it, the name comes from there.

| Address | In | Out |
|---|---|---|
| `GET /v1/me` | | `{"you": "", "work": true, "today": "2027-01-10", "roles": [{"id": "lawyer", "name": "Health care lawyer", "ask": "..."}]}` |
| `GET /v1/sheet/{role}` | `?all=1` adds what can wait | `{"role": {}, "reach": {}, "today": "", "groups": [{"part": "claims", "about": {}, "points": []}], "text": "for a mail"}` |
| `GET /v1/points/{id}` | | `{"words": [{"at": "", "gone": false, "text": ""}], "notes": []}`, the last first |
| `POST /v1/points` | `{"text": "", "until": "", "who": "lawyer", "must": true}`, a question of our own | `{"id": "us-k3v7q2ma"}` |
| `POST /v1/roles/{role}` | `{"name": "", "reach": "", "text": ""}`, whom we ask | The line as it was kept |
| `POST /v1/again` | `{}` | `{"read": true}` |

## Tests

```sh
TEST_DATABASE_URL=postgres://.../something_test go test -race ./...
DATABASE_URL=postgres://.../something_test node test/screen.js      # 72 checks in a real browser
```

The tests drop the schema `golive` of the database they are given. They use the made-up parts in `testdata`. One test
reads the real folders. It only warns when `by-hand.json` names a point that is gone.

## Not verified

- Whether each point went to the right person. The words decide, and a person has looked at the list only once.
- Whether the parts name everything that is open. A part that says nothing is shown as such, and that proves nothing.

## Choices

- It reads the parts' own words, and does not copy them into a second file that would grow old.
- "It can stay so" needs a reason and a name, but any manager may say it, also about a lawyer's question.
- An answer without a place where it can be read again is not taken.
- The question sheet names no person of ours and no agency. Whoever sends it writes the letter around it.
- Only managers of the whole company see the list, as it says where the program is weak.
- It does not stop anybody from going live. `GET /v1/todo` says whether the list is empty.
