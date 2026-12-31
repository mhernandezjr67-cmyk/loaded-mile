# Protocols

The medical director's treatment protocols and the agency's own policies, as one book. It keeps every version, who signed it, which one counted on a given day, and who has read it. A crew finds the right page by any word in it, on a computer here or on the phone in the [`crew`](../crew) app, where the book is there without a signal too.

All data in this folder is made up. The sample is not medical advice, and names no doses on purpose.

## Run it

    DATABASE_URL=postgres://... go run . serve -sample

Then open http://127.0.0.1:8089. The sample is one agency with 13 people and 25 pages. Without the shared sign-in you can try it as anybody on the staff list; "This computer" is the medical director.

| Setting | Meaning |
|---|---|
| `DATABASE_URL` | PostgreSQL. This part uses only the schema `protocols` |
| `ADDR` or `-addr` | Where to listen; 127.0.0.1:8089 unless said |
| `DISPATCH_URL`, `LM_DISPATCH_KEY` | The `dispatch` part. Agencies and people come from there, every minute |
| `LM_PROTOCOLS_KEY` | Lets `crew` carry the book to the phones, and say who read what |
| `LM_TIMEZONE` | America/Chicago unless said. For agencies without a time zone of their own |
| `LM_ACCESS_KEYS` | The shared sign-in. Without it, only this computer can open the program |

## Begin

1. A manager names the medical director in the setup, by their user ID in the shared sign-in.
2. Paste the book you have. Every line that begins with `# ` starts a page. Or write one page at a time, or add a PDF to a page.
3. The medical director reads each draft and signs it.

## A page

| Mark | Meaning |
|---|---|
| `## Steps` | A heading |
| `1. ` and `- ` | A step, a point |
| `> ` | A warning |
| `\| What \| How many \|` | A table; its first line is the head |
| `**word**` | A strong word |
| `EMT: ` in front of a line, or `ECA: `, `AEMT: `, `Paramedic: ` | From this level on. Whoever is below sees it paler |

## How versions work

- **A draft counts for nothing** until somebody signs it. Only a medical director signs a treatment protocol or the list of equipment. A manager may sign a policy or a notice.
- **Nobody signs what they did not read:** when a draft changed after the page was opened, the signature is refused.
- **A signed version never changes,** not even by somebody who can write to the database. The next change is the next version, and says in a few words what is new.
- Each version counts from a day of its own. A new one cannot reach back. The first may, because the paper book was signed long ago.
- **"The book as it was on"** shows any day, for a review of a chart or a letter from a lawyer.
- Whoever a page is for confirms that they read it, within 14 days unless the setup says otherwise. A new person has that time from their first day. A page may ask up to ten questions, and all the answers have to be right.
- Once a year, unless the setup says otherwise, a page asks to be looked at again.

## What the state asks

| Rule | What this part does |
|---|---|
| Protocols for adults, children and newborns, approved and signed by the medical director (25 TAC 157.11(c)(7)(Q), 22 TAC 169.13) | Signatures, and a list of subjects that says what is missing |
| Written policies and standing orders with an effective date, and what each level may do (157.11(i)) | A first day for each version, and levels in front of steps |
| A complete, current, signed copy for the crew, on paper or on a screen (157.11(k)(8)(A), (n)(17)) | The phone, and "Print all of it" |
| Staff review the policies and procedures (157.11(n)(14)) | Who has read which version |
| Everyone gets the policies when they are hired and when they change (157.11(n)(27)) | The same |

The list of 23 subjects comes from section 157.11. A page covers a subject when its cover says so. Whether it says enough is for people to judge.

## Who may do what

| Who | May |
|---|---|
| `dispatch.look`, `dispatch.work` | Read what is signed, every version of it, and confirm their own reading |
| A medical director from the setup, with any of these permissions | Write, sign, and see who has read what |
| `people.manage` | Write, sign policies and notices, see who has read what, change the setup, and note a signature that is on paper |

## JSON

IDs are text. Dates are `YYYY-MM-DD`, and none is `""`. An address below starts with `/api/agencies/{agency_id}` unless it is written in full. A refusal is `{"code": "not_director", "error": "Only a medical director signs this."}` with status 400, 403, 404, 409 or 413. Unknown fields are refused.

| Address | What |
|---|---|
| `GET /healthz` | `{"ok": true, "part": "protocols"}` |
| `GET /api/agencies` | The agencies this person may see, with `may_manage`, `may_write`, `director`, `zone` and `today` |
| `POST /api/agencies` | `{"agency_id": "AGY-CEDAR", "name": "Cedar Fork EMS (sample)", "timezone": "America/Chicago"}` |
| `GET /book?day=2026-12-31` | The book of a day, below. Without a day it is today's |
| `GET /documents/{id}` | One document with every version, and `in_force`, the ID of the one that counts today |
| `POST /documents` and `PUT /documents/{id}` | `{"kind": "protocol", "section": "3.1", "title": "Chest pain", "subject": "adult", "levels": ["emt", "aemt", "paramedic"]}`. No levels means everybody. Answers `{"doc_id": "DOC-1"}` |
| `POST /documents/{id}/draft` | below. Answers `{"version_id": "VER-1", "saves": 1}` |
| `POST /documents/{id}/draft/file?name=map.pdf` | The PDF itself, up to 20 MB |
| `POST /documents/{id}/draft/file/remove` | `{}` |
| `POST /documents/{id}/draft/drop` | `{}` |
| `POST /documents/{id}/draft/sign` | `{"saves": 1, "name": "Pat Manager", "title": "Director"}`. A medical director's name comes from the setup |
| `POST /documents/{id}/end` | `{"last_day": "2027-01-31", "why": "It is part of page 3.2 now"}` |
| `POST /versions/{id}/reviewed` | `{"note": "Still right"}` |
| `POST /versions/{id}/read` | `{"answers": [1]}` for oneself, or `{"staff_id": "CRW-CEDAR-02"}` by a manager for a signature on paper |
| `GET /files/{id}` | The PDF of a version |
| `GET /work` | Drafts, pages to look at again, the state's subjects and what covers them |
| `GET /readers` | Everybody and every page that has to be read |
| `POST /import` | `{"kind": "protocol", "text": "# 3.1 Chest pain\n...", "apply": false}`. Without `apply` it only says what would happen. A page whose title is here already is left alone |
| `GET /people` | The staff list |
| `POST /people` and `PUT /people/{id}` | `{"staff_id": "", "name": "Office Person", "level": "office", "came": "2026-12-31", "active": true}` |
| `GET /settings` and `PUT /settings` | below |
| `GET /events?before=0` | Who changed what, 200 at a time, newest first |
| `GET /api/v1/book?agency_id=AGY-CEDAR&staff_id=CRW-CEDAR-02&day=2026-12-31` | For programs: the same as `GET /book`, for one person if named |
| `GET /api/v1/file?agency_id=AGY-CEDAR&version_id=VER-1` | For programs: a PDF |
| `POST /api/v1/read?agency_id=AGY-CEDAR` | For programs: `{"staff_id": "CRW-CEDAR-02", "version_id": "VER-1", "answers": [1], "read_at": "2026-12-31T09:00:00-06:00"}`. Sent twice, it counts once |

Programs send the key in `LM_PROTOCOLS_KEY` as the password of HTTP Basic sign-in. Without a key, only this computer can ask.

A draft. `saves` is how often it was saved when you read it, 0 for a new one; 409 `changed` when somebody else saved since. `right` counts from 0.

```json
{"saves": 0, "text": "1. Rest.\n2. EMT: Oxygen only when the level is low.", "from_date": "2027-01-15", "change": "Less oxygen", "must_read": true, "questions": [{"ask": "Oxygen for everybody?", "options": ["Yes", "Only when the level is low"], "right": 1}]}
```

The book of a day. `version` counts on that day, and `next` is signed and counts from a later one; either may be `null`. `read_by` is empty when this person need not read it. When there is a `next` that has to be read, `read_by` and `read_at` are about that one.

```json
{"day": "2026-12-31", "staff_id": "CRW-CEDAR-02", "documents": [{"doc_id": "DOC-1", "kind": "protocol", "section": "3.1", "title": "Chest pain", "subject": "adult", "levels": ["emt"], "last_day": "", "why_ended": "", "version": {"version_id": "VER-1", "number": 2, "text": "1. Rest.", "questions": [], "from_date": "2026-12-11", "change": "Shorter", "must_read": true, "saves": 1, "by": "MD-1", "at": "2026-12-07T09:00:00-06:00", "print": "0a03668e", "signed_at": "2026-12-07T09:00:00-06:00", "signed_by": "MD-1", "signed_name": "Dr. Robin Fakewell", "signed_title": "Medical director", "file": "", "review_by": "2027-12-11", "reviewed_on": ""}, "next": null, "read_at": null, "read_by": "2026-12-25"}]}
```

Settings. `PUT` sends `version` and `settings`.

```json
{"version": 1, "settings": {"directors": [{"user_id": "MD-1", "name": "Dr. Robin Fakewell", "title": "Medical director"}], "sign_days": 14, "review_months": 12}, "dispatch": true}
```

## Tests

    TEST_DATABASE_URL=postgres://.../protocols_test go test ./...      # drops the schema "protocols" there first
    node --test test/model.test.mjs
    PROTOCOLS=... DATABASE_URL=<empty database> node test/e2e.mjs

- **What counted, found twice:** 200 random drafts, signatures and endings on top of the sample, then every day of 15 months asked of the program and of one SQL question. The same versions came out.
- **Comparing two texts:** from 400 random comparisons both texts can be put together again.
- **Every screen in a browser:** Chromium and WebKit, at desktop and phone size, light and dark, with axe looking for accessibility faults. Somebody else saves a draft while the director reads it, and the signature is refused.

**Not tested:** a real book of protocols, a real medical director. No physician and no lawyer has looked at this part.

## Choices

- A signature here is a name, a time and the sign-in it came from, with a fingerprint of the words and the PDF. Ask the state whether that is signature enough for a license, or print the book and sign the first page.
- Pages keep their text as people type it. There are no colors and no pictures in it; a flow chart goes in as a PDF.
- When a page changes, the old reading does not count for the new version. A writer can switch that off for a small change.
- Somebody whom dispatch has no more is asked to read nothing more. What they read stays.
- The questions are there so that a page is read, and are no exam. The answers can be tried again.

## Folders

| Folder | What it does |
|---|---|
| `book` | The rules: which version counts, who reads what by when, the state's subjects; no database |
| `sample` | The made-up agency and its book |
| `server`, `web` | The program and its screens |

The sign-in and the serving of files come from `state`, which this part imports. [gate.json](gate.json) is its door in `access`; a test compares it with the code.
