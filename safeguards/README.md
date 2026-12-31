# safeguards: the Security Rule's work, with its proof

The HIPAA Security Rule (45 CFR 164.302 to 164.318) binds a billing company directly. It asks for a risk analysis, contracts, training, access reviews, backups that were tried, rules for laptops and written policies. After a breach, and before an agency signs a contract, somebody asks to see all of it.

This part has the rule's 62 points on one page. What the program can prove by itself, it proves every day. What a person has to do has a day and a name. Made-up data only. It sends nothing anywhere.

## What it does

- **Checks by itself.** 14 checks every hour, from [`access`](../access), [`ops`](../ops) and [`privacy`](../privacy): who may sign in, screens left open, alerts nobody looked at, a changed log, copies and whether they come back, breaches with a missed day.
- **Rounds.** Nine things people do again and again, such as reading the alerts, with the next day for each.
- **Lists.** Contracts with their clauses, courses, devices, policies, risks and incidents.
- **To do.** Everything that is missing or late, the late ones first. The first page of `access` shows how many.
- **Decisions.** A point that is done in another way, or is not for this company, with the written reason that the rule wants.
- **The binder.** All of it on paper, for an auditor or an agency.
- **Old days.** Where everything stood on each day, as it was seen on that day.

**A green point means that something behind it was shown.** Saying "we do it" never makes a point green while its proof is missing. Proof older than two days counts as not known.

## Try it

Needs Go 1.26 or newer and PostgreSQL 16 or newer.

    export DATABASE_URL=postgres://user@127.0.0.1:5432/some_database
    go build -o safeguards .
    ./safeguards demo      # a made-up company, in an empty database
    ./safeguards serve     # http://127.0.0.1:8380

| Setting | What it does |
| --- | --- |
| `DATABASE_URL` | The database. Everything is in the schema `safeguards`, made at the start |
| `ADDR` or `-addr` | Where it listens. Only on this computer |
| `-every` | How often the other parts are asked. One hour unless set. The whole log is read again once a day |
| `LM_TIMEZONE` | Where the company is. `America/Chicago` unless set |
| `ACCESS_URL`, `LM_ACCESS_KEY` | The sign-in, and a key made with `access service-key safeguards` |
| `OPS_URL` | The status page of `ops` |
| `PRIVACY_URL`, `LM_PRIVACY_KEY` | The part `privacy` and its key |
| `LM_ACCESS_KEYS` | `data/keys/public.txt` of `access`. Then only signed-in people get in |
| `LM_SAFEGUARDS_KEY` | The key for other programs, 24 letters or more. They may only ask `GET /v1/todo` |

`ops` fills all of these in by itself ([ops.json](ops.json)).

All of this belongs to the billing company, not to one agency. `log.look` at every agency may read it. `people.manage` at every agency may write.

## The interface

JSON in and out. Days are `YYYY-MM-DD`. An unknown field is an error. An error looks like `{"code": "changed", "error": "Somebody else has changed this meanwhile. Load the page again and look."}`. With the sign-in, names come from the pass, and `by` counts for nothing.

| Address | In | Out |
| --- | --- | --- |
| `GET /v1/me` | | Who asks, whether they may write, and the words the lists take |
| `GET /v1/view` | | `{"view": View, "entries": [Saved], "people": [], "agencies": [], "settings": Settings}` |
| `GET /v1/todo` | | `{"today", "to_do": [Todo]}` |
| `POST /v1/entries/{kind}` | `{"version": 0, "by": "R. Example", "doc": {...}}` | Saved |
| `GET /v1/entries/{kind}/{id}` | | `{"versions": [Saved]}`, the newest first |
| `GET /v1/days?from=&to=` | | `{"days": [{"day", "counts"}]}` |
| `GET /v1/days/{day}` | | The View as it was on that day |
| `POST /v1/again` | `{}` | Asks the other parts now, and reads the whole log again |
| `GET /healthz` | | `{"ok": true}` when the database answers |

`version` is 0 for something new, which gets its `id` here. For a change it is the version you saw. If somebody was faster, the answer is `409`.

```json
{"kind": "risk", "id": "R-7K2M9QXA", "version": 2, "at": "2027-03-01T18:00:00Z", "by": "R. Example", "doc": {"id": "R-7K2M9QXA", "what": "A laptop is stolen from a car"}}
```

### View

```json
{"today": "2027-03-01", "counts": {"good": 24, "decided": 2, "unknown": 3, "bad": 33},
 "points": [{"ref": "164.308(a)(1)(ii)(A)", "title": "Risk analysis", "need": "required", "words": "Conduct an accurate and thorough assessment ...", "read": "one", "here": "A list of what could go wrong", "by": ["risk_analysis", "risk_list"], "url": "https://www.ecfr.gov/current/title-45/section-164.308",
             "state": "good", "shown_by": [{"id": "risk_analysis", "title": "Go through the risks", "state": "good", "says": "Last on 2026-12-01, again by 2027-12-01."}], "decision": null}],
 "checks": [{"id": "backup", "title": "Everything is copied every day", "state": "good", "says": "The last one is from 2027-03-01 11:00. It is encrypted.", "from": "ops"}],
 "duties": [{"id": "walk", "title": "Walk through the office", "how": "Doors, keys, visitors", "every_days": 365, "usual_days": 365, "who": "R. Example", "last_on": "2026-05-01", "note": "All well.", "due_on": "2027-05-01", "state": "good"}],
 "to_do": [{"what": "Desk 3 is not encrypted", "about": "Device D-3LLFADVN", "on": "", "late": true, "page": "devices", "id": "D-3LLFADVN"}]}
```

- `need`: `standard`, `required`, or `addressable` (do it, or write down why something else is reasonable).
- `read` says how the words were read: `two`, `one` or `title`. See [Not verified](#not-verified).
- `state`: `good`, `bad`, `unknown`, and for a point also `decided`.

### What can be written down

| `kind` | `doc` |
| --- | --- |
| `company` | Settings: `{"company", "official", "contact", "since", "every": {"walk": 180}, "who": {"walk": "R. Example"}, "courses": [], "again_days": 365, "new_days": 30}`. Its `id` is `company` |
| `contract` | `{"id", "kind": "agency", "agency_id", "party", "what", "signed_on", "ends_on", "tell_within_days", "clauses": [], "paper", "ended_on", "records", "records_on"}`. `kind`: `agency` or `helper` (works for us). `records`: `returned` or `destroyed` |
| `taught` | `{"id", "user_id", "what": "course", "course", "on", "paper"}`. `what`: `course`, `agreement` or `clearance` |
| `risk` | `{"id", "what", "where", "likely": 2, "harm": 3, "now", "plan", "who", "due_on", "state": "open", "reason"}`. `state`: `open`, `reduced` or `accepted` |
| `device` | `{"id", "kind": "laptop", "name", "serial", "user_id", "encrypted": true, "checked_on", "got_on", "gone_on", "gone", "proof"}`. `gone`: `wiped`, `shredded`, `returned` or `lost` |
| `policy` | `{"id", "title", "covers": ["access"], "version", "paper", "approved_by", "approved_on", "read_on", "replaced_on"}` |
| `incident` | `{"id", "on", "found_on", "what", "done", "records": "unknown", "breach_id", "closed_on", "learned"}`. `records`: did they get out? `yes`, `no` or `unknown` |
| `round` | `{"id", "duty": "walk", "on", "note"}`. It cannot be changed afterwards |
| `decision` | `{"id": "164.308(a)(4)(ii)(A)", "choice": "not_us", "words"}`. `choice`: `done`, `instead` (only for addressable points), `not_us`, or `open` to take it back |

Clauses: `uses`, `safeguards`, `report`, `helpers`, `rights`, `books`, `end`, `breach_of_contract`.
Topics of the policies: `access`, `sanctions`, `incidents`, `emergency`, `workplace`, `disposal`, `sending`.
Duties: `risk_analysis`, `evaluation`, `people_review`, `log_read`, `reminder`, `malware`, `plan_tried`, `walk`, `disk`.
Checks: `two_steps`, `jobs`, `logoff`, `left_open`, `idle_people`, `alerts`, `emergencies`, `log_whole`, `backup`, `second_copy`, `restore`, `alarms`, `https`, `breaches`.

## How it was tested

    TEST_DATABASE_URL=postgres://.../something_test go test -race -p 1 ./...
    DATABASE_URL=postgres://.../something_test node test/screen.js

- **One thing broken at a time:** 71 cases, each day at its edge. The right point turns, and somebody is told.
- **Any mix:** 3,000 random companies. No point is green without something green behind it, and trouble always reaches the list of things to do.
- **The quotes** are held against copies of both sources in `rule/testdata`.
- **Rights, versions, twenty people at once, old days**, and neighbors that are down, slow, lie or refuse our key.
- **Nothing can be taken away.** The database refuses to change, delete or empty any table here.
- **Do the tests notice?** 66 rules were broken on purpose. 58 were caught at once and 5 more after new tests. One showed a line that did nothing, and it is gone. The last two do the same thing in another way.
- **The screen** in Chromium: 104 checks over every page and form, with axe, in light, dark and phone size, and without a mouse.

Not tried: a real company, a screen reader used by a person, Safari and Firefox.

## Not verified

**None of the rule was read in the Code of Federal Regulations itself.** It did not open here. A lawyer should look at all of this once.

1. **The words of the points.** 22 are quoted alike by two security projects on GitHub ([ComplianceAsCode](https://github.com/ComplianceAsCode/content/blob/master/controls/hipaa.yml) and [Prowler](https://github.com/prowler-cloud/prowler/blob/master/prowler/compliance/aws/hipaa_aws.json)). 22 are quoted by one of them. For 18, only the number and title were checked, in a third ([Offset Abide](https://github.com/offsetsecurity/offset-abide)). Those say in our own words what they ask, from general knowledge. Each point on the page says which kind it is.
2. **Which points are required and which addressable** is from general knowledge.
3. **What a contract has to hold** (45 CFR 164.504(e)(2), 164.314(a)(2)) and the 60 days to report a breach (164.410(b)) are from general knowledge.
4. **The rewrite proposed in January 2025** is not in here. It would make encryption and a second proof a must. The third project says that it is still a proposal, and that a final rule is not expected before 2027. That was not looked up elsewhere.
5. **How often** each round is done is our choice. The rule says "periodic".
6. 164.314(b) is left out. It is only for group health plans.

## Not done

- The texts of the policies are not written here, and no course is taught.
- What the program calls proof is its own word. An auditor may want to see for themselves.
- `ops` says that its copies are encrypted. Whether the server's disk is, a person has to look.
- No list of people who may not work in health care (the government's exclusion list) is checked here. `compliance` has rules for it.

## Choices made

1. A point is only as good as the worst thing behind it.
2. A new company has 30 days for the first round of everything, and a new person 30 days for the courses.
3. An alert may stay open for 7 days, an incident for 30, and nobody may leave open for more than 3 days whether records got out.
4. An access nobody has used for 90 days should go.
5. Four times a year somebody looks over who may see what. Once a month somebody reads the alerts.
6. A lost device that was not encrypted needs an incident with its number in the proof.
7. The day's state is kept in the first round after midnight.
8. The common risks are only offered. The program scores none of them.

## Folders

| Folder | Holds |
| --- | --- |
| `rule/` | The 62 points, their words and how each was read |
| `work/` | What can be written down, and what follows from it |
| `read/` | Asking `access`, `ops` and `privacy` |
| `store/` | PostgreSQL |
| `web/` | The interface and the screen |
| `fake/` | The made-up company |
| `door/`, `pass/` | Who gets in. Copies from `packets` and `access` |
