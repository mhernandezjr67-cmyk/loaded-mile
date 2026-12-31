# Access

One sign-in for all of Loaded Mile, and a gate that the other parts stand behind. It decides who may open what, and writes down who looked at every patient record.

**Made-up data only, and no live mode.** Letters such as sign-in links are written to a table and never sent. Read [Before real patients](#before-real-patients).

## Try it

Needs Go 1.26 or later and PostgreSQL 16 or later. Start the parts you want behind the gate, then:

    cd access
    export DATABASE_URL=postgres://...            # an empty database, owner login with CREATEROLE
    go run . serve -sample -part workspace=http://127.0.0.1:8790 -part dispatch=http://127.0.0.1:8090

Open http://127.0.0.1:8300. `-sample` adds 17 made-up people, ten of them the crews in `charting`'s sample, and prints their password. http://127.0.0.1:8300/letters shows the codes their phones would show. It refuses to run on a database that holds anyone else.

| Command | What it does |
|---|---|
| `serve [-addr 127.0.0.1:8300] [-data data] [-part name=url] [-site name=url] [-behind addresses] [-sample]` | The sign-in and the gate. It updates its own tables first |
| `migrate` | Builds or updates the tables |
| `first-owner USER_ID EMAIL "NAME"` | Adds the first owner and prints their link. It works once |
| `service-key PART` | Makes a key for another part. Shown once |
| `check-log [-keys public.txt] [seals.jsonl ...]` | Reads the whole log again and compares it with the seals |
| `letters [EMAIL]` | The newest letters |
| `health` | Asks a running copy how it is |

## What each job may do

| Job | Work screen | Papers | Patient bills | Dispatch | People | Log and alerts | Emergency |
|---|---|---|---|---|---|---|---|
| Billing company owner | All | All | All | All | Everyone | Every agency | Not needed |
| Biller | All | All | All | None | None | None | Yes |
| Agency manager | Reads | None | Reads | Reads | Their dispatchers and crews | Their agency | Yes |
| Dispatcher | None | None | None | All | None | None | Yes |
| Crew | None | None | None | Steps of a trip | None | None | No |
| Auditor | Reads | Reads | Reads | Reads | None | Reads every line | No |

- A job is given at one agency or at every agency. A person can have several.
- Nobody changes their own jobs. There is always at least one owner.
- The agency totals, the import of an old system and the `ops` page mix every agency, so they open only to someone who has that job at every agency.

## How it behaves

- **Signing in** takes an email, a password and a code from an authenticator app. A code works once. Ten spare codes cover a lost phone.
- **Passkeys** replace all three with a finger, a face or a PIN on a device the person added under **My sign-in**. The device signs only for this site, so a page that imitates it gets nothing. Up to ten each. A new phone link takes them all out, and one that seems copied stops working and the owners are told. Browsers allow them only at a name with HTTPS, or at `localhost`: open the sign-in as `http://localhost:8300` with `-site hub=http://localhost:8300` to try it.
- **Where you are signed in** lists each browser, and signs any of them out.
- **Guessing.** Five wrong tries lock that email for 15 minutes, whether or not it exists. A browser that signed in before has its own count, so a stranger cannot lock the real person out. One address gets 30 tries.
- **Leaving a desk.** After 15 minutes without a key or a mouse move, the person is signed out and every open page is covered. A page that refreshes itself does not count as use. After 12 hours everyone signs in again.
- **Forgotten password.** The link alone is not enough. It also takes a code.
- **Removing someone** counts from their next click, everywhere.
- **Changing people** needs a code typed in the last 10 minutes.
- **Emergency access** lets a biller, dispatcher or manager read one other agency for an hour. It needs a reason. It never allows a change, and the owners are told at once.
- **Alerts** come for: 60 records opened in 10 minutes, 2,000 patients paged through in lists, 10 records an hour at night (22:00 to 05:00 in the agency's time, dispatch left out), five refusals, a sign-in after many wrong ones, guessing at many people, a new owner, a new phone, emergency access and a changed log. Nobody can close an alert about themself.

### The log

- **Nothing is shown before it is written down.** If the log cannot take the line, the page is refused.
- **Changes are written down twice:** when asked for, and when done or refused.
- **Lists count too.** The log keeps which trips a list showed. The same list again within 5 minutes is one line.
- **Every line carries the fingerprint of the line before.** The database refuses to change a line, even for the owner of the tables.
- **Every minute the end of the log is sealed** with a signature. A copy goes to `data/seals.jsonl`. Keep copies of that file and of `data/keys/public.txt` somewhere the database's keeper cannot reach. With them, `check-log` finds a changed, missing or rewritten line. Without them, someone with full control of this computer could rewrite everything.
- A line younger than the last seal could still be cut off unseen, for up to a minute.

## Connecting the parts

The gate reads [gate/parts.json](gate/parts.json): every address of every part, what it needs, and what to write in the log. **An address that is not on the list is refused.** `go test ./gate` compares the list with the parts' own code and fails when a part gains an address nobody decided on. It prints the line that is missing, and whoever added the address may add it.

| Part | Works behind the gate now | Still to do in that part |
|---|---|---|
| `workspace` | Yes. Set `LM_ACCESS_KEYS` to the path of `data/keys/public.txt`. It then takes the person from the pass and shows only their agencies | Nothing |
| `dispatch` | Yes. Set `LM_ACCESS_KEYS`. Give each person their `staff_id` under **People > Names in other parts** | Nothing. The `crew` part needs `LM_DISPATCH_KEY`, see the dispatch README |
| `mailroom` | Yes. Set `LM_ACCESS_KEYS`. A person sees the papers of their own agencies. One that names another agency's trip, or nobody's yet, needs every agency | Nothing |
| `core`, `patients` | Yes. Set `LM_ACCESS_KEYS`. Their own staff sign-in is then off. Patients still open their own bills with the code from their letter, at an address of their own | Nothing |
| `claims` (`claims desk`) | Yes. Set `LM_ACCESS_KEYS` | Nothing |
| `app` | Yes. It wants a person's own key for each agency: `data/keys/parts.json`, as `{"app": {"BAY": {"msalinas": "key"}}}` | Accept the pass, so that an approver can use the work screen |
| `ops` | Yes, reading only | Nothing |
| `gateway`, `packets`, `collections`, `reports`, `rounds` | Yes. Set `LM_ACCESS_KEYS`. Other programs need the part's own key, such as `LM_GATEWAY_KEY` | Nothing |
| `clients`, `facilities`, `audits`, `intake`, `state`, `quality`, `privacy`, `migrate`, `members`, `enroll`, `series`, `drugs`, `fleet`, `approvals`, `accidents`, `salestax`, `hospital`, `response` | Yes. Set `LM_ACCESS_KEYS`. In `quality` the medical director still adds each person to the team | Nothing |
| `crew` | No. Crews sign in with a PIN on a phone that may have no signal. With `-access`, someone removed here is out there within a minute. Each crew member needs a person here, with their `staff_id` under **People > Names in other parts**, part `dispatch` | The dispatcher's page at `/desk` could accept the pass |
| `charting` | No. Tablets must work with no network, so crews keep their PIN | Done: it asks `POST /v1/may` at most once a minute and sends `POST /v1/seen` for every opened chart. What a crew charted before they were removed still arrives |

### A door for a new part

1. Take the pass (below), or answer nobody while `LM_ACCESS_KEYS` is set.
2. Put a file `gate.json` in your own folder. Its shape is that of one entry in `gate/parts.json`:

   ```json
   {"fleet": {
     "group": "Agencies", "name": "Vehicles and supplies", "text": "Service, faults and papers of every vehicle.", "opens": "dispatch.look",
     "routes": [
       {"on": "GET /{$}", "act": "open"},
       {"on": "GET /api/agencies/{agency_id}/today", "act": "look", "need": "dispatch.look", "say": "Vehicle work of the day"},
       {"on": "POST /api/agencies/{agency_id}/costs", "act": "change", "need": "dispatch.work|people.manage", "say": "Entered a vehicle cost"},
       {"on": "GET /v1/lots", "act": "look", "need": "dispatch.look", "agency": "pass", "say": "Looked for a lot"}
     ],
     "closed": {"POST /v1/feed": "Only for programs, with their key."}
   }}
   ```

3. Run `go run . take-doors` here, and commit `gate/parts.json` and `ops.json`. The part gets the next free port. Run it again after every change of a `gate.json`. When somebody forgot, the program still takes the door from that folder when it starts (`-doors`, the folder above when it runs in the source code, as `ops` starts it), and a test here gives a warning. A door with a mistake in it is not taken, and the one in `gate/parts.json` stays.

- `act` is `open` (no patient and no agency in it), `look` or `change`. `need` is a permission, or several with `|` between them. `say` is what the log says.
- `agency` is left out when `{agency_id}` or `{agency}` is in the address. `pass` means that the part itself keeps to the agencies in the pass. `all` needs the permission at every agency, and so does an address that says nothing about it.
- `group` is one of: Every day, Trips, Money, Agencies, Letters, audits and privacy, This program.
- An address nobody lists is refused.

### What waits, on the first page

The first page shows on each card how much waits there for this person. `waits` in [gate/parts.json](gate/parts.json) says how to count it:

```json
{"knows": "/v1/me", "waits": [{"get": "/v1/agencies/{agency_id}/work", "count": ["work[]"]}]}
```

- `get` has to be an address on the part's own list. With `{agency_id}` it is asked once for each agency.
- `count` says where the numbers are: `work[]` is how long a list is, `total.items` is a number. `series[] without closed` leaves out entries that have something in that field. Several are added up.
- `knows` is an address that answers `{"agencies": [{"agency_id": "BAY"}]}`. Then only those are asked about.
- Only agencies of the person's own jobs count, never those of an emergency. Only the number is used, so nothing is written in the log.
- **A part that does not answer, or answers oddly, shows no number.** It never shows a guess, or a zero that might be wrong.
- A number can be 20 seconds old. Above 300 agencies, a part that has to be asked one by one shows none.

**Until a part accepts the pass, someone on the same computer can still go around the gate** to that part's own port.

To accept the pass in Go, copy the folder `pass` (it uses only Go's own library) and wrap the part's handler:

```go
if gate := pass.FromEnv("dispatch"); gate != nil { // LM_ACCESS_KEYS is set
	handler = gate.Guard([]string{"/healthz"}, handler)
}

p := pass.From(r.Context())                 // in a handler
if !p.Can("dispatch.work", agencyID) { ... } // p.UserID is the name this part knows
```

A pass is good for 30 seconds, one part and one request. The key file is read again when a pass does not fit, so the gate may start later or change its key.

### Settings for `ops`

They are in [ops.json](ops.json), which `ops` reads by itself.

`WORKSPACE_URL`, `DISPATCH_URL` and so on, one for each name in [gate/parts.json](gate/parts.json), say where the parts are. With `APP_URL`, the joined program's own work screen, dispatch and patient bills win over the ones that run by themselves, and `core` is left out, because its engine is inside `app`.

A link from one part's page to another part is changed on its way, so that it leads to that part's door.

The sign-in uses the first port. Each part has the port that many after it as its `place` in `gate/parts.json` says. A place never changes. [ops.json](ops.json) asks for 120 ports in a row, one for each and some for parts to come. **Back up `data/keys`.** Without it, nobody's phone works and everyone needs a new link.

### On a real address

Put a web server with HTTPS in front, and give each part its own name:

    access serve -behind 127.0.0.1 -site hub=https://signin.example.com -site workspace=https://work.example.com ...

It refuses a site without HTTPS, and refuses to listen on anything but this computer.

## The JSON service

`agency_id` and `trip_id` are text. Times are UTC. Every call but `/v1/keys` and `/healthz` needs `Authorization: Bearer <key from service-key>`. Unknown fields are refused. Errors are `{"code": "...", "error": "words for a person"}` with 400, 401, 403, 404, 409, 429, or 503 for "try again".

### GET /healthz

```json
{"ok": true, "part": "access"}
```

### GET /v1/keys

The public keys that passes and seals are signed with, by name.

```json
{"keys": {"MZXW6YTB": "zN0c0Xh3o1b0m9m0Jr1mYxq3m0b7m1l8w2n4u6k8r0A="}}
```

### POST /v1/may

May this person do this, right now? Someone who was removed, and someone who never was, both get `false`. `user_id` may also be the name that the asking part has for them, from **People > Names in other parts**. `crew` and `charting` use the names of `dispatch`, so a crew member needs their `staff_id` there.

```json
{"user_id": "tnguyen", "permission": "dispatch.work", "agency_id": "AGY-CEDAR"}
```

```json
{"allowed": true, "emergency": "", "ended_at": null}
```

`emergency` holds an ID when emergency access is the only reason. `ended_at` is when the person was removed; `null` means that they were not, or that nobody knows them. Someone who left keeps their names in other parts until a name is given to another person, so a tablet that knows them by such a name still learns that they left. Permissions: `trips.look`, `trips.work`, `bills.look`, `bills.work`, `mail.look`, `mail.work`, `dispatch.look`, `dispatch.work`, `dispatch.step`, `people.manage`, `log.look`, `system.look`, `emergency.open`.

### POST /v1/seen

Writes a look or a change in the log, for a part that does not stand behind the gate. Up to 5,000 `trip_ids`.

```json
{"user_id": "cbell", "agency_id": "BAY", "trip_ids": ["700001"], "changed": false, "what": "Opened the chart on a tablet"}
```

```json
{"written": true}
```

### POST /v1/check

Checks a pass, for a part that is not written in Go. `method` and `path` are those of the request it came with.

```json
{"pass": "loaded-mile-pass-1.MZXW6YTB.eyJ...", "method": "GET", "path": "/api/agencies/BAY/board"}
```

```json
{
  "part": "dispatch",
  "user_id": "DSP-CEDAR-1",
  "name": "T. Nguyen",
  "session_id": "S-J5QXE3DFMQ2TK",
  "may": {"AGY-CEDAR": ["dispatch.look", "dispatch.work", "emergency.open"]},
  "emergency": "",
  "method": "GET",
  "path": "/api/agencies/BAY/board",
  "expires": 1798689630
}
```

`"*"` in `may` is every agency.

### GET /v1/proof

Only for the part [`safeguards`](../safeguards). What an auditor may want to see about the sign-in, with no patient in it. With `?check=yes` the whole log is read again.

```json
{"at": "2026-12-31T09:00:00Z", "idle_minutes": 15, "longest_hours": 12, "left_open": 0, "failed_30_days": 3, "refused_30_days": 1,
 "people": [{"user_id": "tnguyen", "name": "T. Nguyen", "state": "active", "grants": [{"role": "dispatcher", "agency_id": "AGY-CEDAR"}], "added_at": "2026-12-01T15:00:00Z", "seen_at": "2026-12-31T08:00:00Z", "removed_at": null, "passkeys": 1}],
 "agencies": [{"agency_id": "AGY-CEDAR", "name": "Cedar Fork EMS (sample)"}],
 "alerts": {"open": 1, "oldest_open_at": "2026-12-30T04:10:00Z", "closed_30_days": 4},
 "emergencies_90_days": [{"user_id": "tnguyen", "agency_id": "CFA", "at": "2026-12-20T02:00:00Z", "reason": "Their dispatcher collapsed and a crew is waiting"}],
 "log": {"lines": 81234, "since": "2026-01-02T15:00:00Z", "sealed_at": "2026-12-31T08:59:30Z", "checked": true, "trouble": ""}}
```

`left_open` counts sessions of people who were removed, and has to be 0. `trouble` says which line of the log was changed, if one was.

### GET /v1/people?agency_id=BAY

Who works at an agency, for a part that lets people hand work to each other. No email addresses.

```json
{"people": [{"user_id": "kpham", "name": "K. Pham", "roles": ["biller"]}]}
```

### Files

`data/seals.jsonl` has one seal on each line:

```json
{"seq": 1204, "hash": "9f2c...", "at": "2026-12-30T18:00:00Z", "key_id": "MZXW6YTB", "signature": "k3v..."}
```

**Log > Save as a file** gives up to 50,000 lines as CSV: `line`, `at_utc`, `user_id`, `name`, `action`, `what`, `part`, `agency_id`, `trip_id`, `trips_in_list`, `emergency`, `address`.

## Tests

    TEST_DATABASE_URL=postgres://.../access_test go test ./...
    DATABASE_URL=.../access_test DISPATCH_DATABASE_URL=.../dispatch_test node test/open.js
    ADMIN_URL=postgres://superuser@.../postgres node test/parts.js     # nine more parts, each really started behind the gate

The names of the databases must end in `test`: tables are dropped. `attack/` breaks in, against real pages, the real gate and a real database: guessing, used codes, old cookies, forged names, other agencies, raised jobs, other web sites, borrowed links, false passkeys and a rewritten log. `test/open.js` puts the real work screen, dispatch and mailroom behind the gate in a real browser, and signs in with a passkey.

## Before real patients

An outside security firm has to test this. It was attacked only by its own maker. They should look first at:

1. **The parts that do not accept the pass yet**, and whether anyone can reach their ports.
2. **The database's administrator.** Row rules and triggers bind the program, not the person who runs the server. Send the seals to a place that person cannot change.
3. **Phishing.** A person without a passkey can still be talked into typing a password and a code on a false page. Decide who must use a passkey only. That rule is not built.
4. **The keys** are files on the server. Real use needs a key service or a hardware module.
5. **What the parts themselves log and cache**, and what they do with addresses the gate lets through.
6. **Letters.** A real mail service has to be connected and tested, or nobody can set a password.

Also not built: signing in with a company account (SSO), and blocking someone automatically after an alert. How long to keep the log, what counts as odd, and who may use emergency access are choices for a health care lawyer and your compliance person.
