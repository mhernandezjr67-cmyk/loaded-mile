# Operations


Keeps the Loaded Mile billing software running without anyone watching it. It finds each part by itself, starts it, restarts what fails, backs up, updates safely, and tells a person when a person is needed.

Everything here runs on made-up data. Nothing is deployed, bought or signed up for, and no message leaves the computer until sending is switched on.

## Start everything on this computer

Needs [Go](https://go.dev/dl/) 1.26 or newer and PostgreSQL 14 or newer.

| Windows | Mac or Linux |
|---|---|
| `ops\start.cmd` | `ops/start.sh` |

It copies the code, builds every part, makes a private PostgreSQL in `ops/.run`, starts the parts and opens a status page at http://127.0.0.1:7070. Press Ctrl+C to stop. To install PostgreSQL on Windows: `winget install PostgreSQL.PostgreSQL.17`. It does not have to be running, because this program uses its own copy of the server.

The first start puts made-up work in the parts that bring their own, such as `core`, `clients` and `facilities`. Where a part makes up people too, `up` says in which file their passwords are. To watch a whole business at work instead, with trips, payers and patients: `cd together`, then `go run . show`.

If there are no parts yet, two small sample parts start instead.

## Commands

Run these in the `ops` folder, for example `go run . status`.

| Command | What it does |
|---|---|
| `up` | Builds and starts everything. Add `--once` to start, check, back up, test the restore and stop |
| `status` | Says how everything is doing |
| `parts` | Lists the parts found and what will be started |
| `test [part]` | Runs the parts' own tests, each with an empty database |
| `backup`, `backups` | Makes a backup now, or lists them |
| `restore-test` | Restores the newest backup on an empty server and compares every row |
| `restore ID` | Puts a backup in place of the live data. The live data is set aside, not deleted |
| `new-keys` | Gives every part a new database password and new keys, and ends the old ones. 7 seconds with 48 programs |
| `keygen FILE` | Makes a backup key pair |
| `update REF` | Installs a version from Git, and undoes it if it fails |
| `serve` | Starts the installed version without building. For a server |
| `scan` | Looks for passwords and patient details in the code |
| `hook` | Runs the scan before every commit on this computer |
| `prove` | Breaks things on purpose and checks that they recover. See [PROOF.md](docs/PROOF.md) |

What to do when something goes wrong: [RUNBOOK.md](docs/RUNBOOK.md). Where to host it, what it costs and what to sign: [HOSTING.md](docs/HOSTING.md).

## What counts as a part

Any top-level folder with a Go program in it, apart from `ops`, `dist`, `docs`, `internal`, `licenses`, `test`, `tools` and `winres`.

- A program that opens a web page, or is called `worker` or `scheduler`, is kept running.
- Any other program is a command. It is built and tested, and run when needed.
- Commands named `serve` and `migrate`, and an `-addr` setting, are noticed and used.

When a guess is wrong, correct it in [parts.json](parts.json). Nothing in the part's own folder has to change. A part can also carry the same settings itself, in a file `ops.json` in its folder, without its name around them. That file goes first, and it changes together with the part. What it leaves out stays as [parts.json](parts.json) has it.

```json
{
  "patients": {
    "processes": [{
      "package": "cmd/patientbilling",
      "setup": ["migrate"],
      "args": ["serve"],
      "env": {"SITE_URL": "{url:patients}"},
      "health": "/v1/health"
    }]
  }
}
```

Also possible for a program: `"localArgs"` (more arguments when started with `up`, such as made-up sign-ins). For the whole part: `"needs": ["tesseract"]` (it waits until that program is installed, and nothing counts as broken) and `"localSetup": ["seed"]` (run once with `up`, to put made-up data in an empty database. What it prints is kept in `loaded-mile-sample.txt` in its data folder), and `"files": {"trips.json": {"trips": []}}` (put in its data folder when missing, never changed after). `"config"` files look the same but are written again at every start with the placeholders filled in.

Also possible: `"ports": 5` for a program that uses five ports in a row, `"skip": true`, `"command": true`, `"database": "a_shared_name"`, `"worker": true`, `"noTrial": true`, and `"build"` steps that run in the copy. Placeholders are `{port}`, `{addr}`, `{db}`, `{data}` and `{url:part}`, or `{url:part+1}` for the next port of a part that has several. `{data:part}` is another part's folder, and `{read:part}` a database login that can read everything another part has and change nothing. A part that names another one starts after it.

Behind one sign-in, programs need keys: `"programKey": "LM_DISPATCH_KEY"` names the setting that tells a part its own key, `"usesKeysOf": ["dispatch"]` hands it another part's, `"serviceKey": "LM_ACCESS_KEY"` has the `access` part make one for it, and `"signInArgs"` are more arguments for a program when the sign-in is on.

Pages people open by name: `"sites": {"pay": 0}` gives the part's first port the name `pay`, and `{site:pay}` stands for its address, `https://pay.example.com` or a port on this computer when there is no domain. `"siteArgs"` are more arguments for a program when there is a domain, and `"siteEach"` is added once for every page after the first, with `{name}` and `{at}`.

### What a part is given

| Setting | Meaning |
|---|---|
| `DATABASE_URL`, and `PGHOST`, `PGUSER` and so on | Its own database and login |
| `PORT`, `ADDR`, `LISTEN`, `LISTEN_ADDR`, `HTTP_ADDR` | Where to listen |
| `DATA_DIR` | A folder for its own files. It is backed up |
| `CORE_URL`, `PATIENTS_URL` and so on | Where the other parts are |
| `LM_TEST=1` | This is a test setup |
| `LM_TRIAL=1` | This is a trial on a copy of the data. **Send nothing to anyone** |

A part gets none of this program's own keys. Its own secrets go in `secrets/PART.env` in the run folder, and a trial does not get those either.

### What a part should do

1. Answer 200 on `/healthz` when it can really work, database included.
2. Update its own tables when it starts, or have a `migrate` command. Running it twice must be harmless.
3. Survive being killed at any moment.
4. Respect `LM_TRIAL`.

## How it protects the work

**Watchdog.** Each web part is asked if it is well, and each process is watched. A stopped part restarts within a second. A part that is frozen is replaced. One that keeps failing is tried once a minute while the others carry on, and a person is told. The database is watched the same way, and healthy parts are left alone while it recovers.

**Backups.** Every database and every part's own files, encrypted before they reach the backup folder. Making a backup needs only the public key, so a stolen server cannot open its own backups. With `LM_BACKUP_COPY_DIR`, every backup is also copied to a second place, read back and checked. When that place is out of reach a person is told, backups go on, and the copies catch up later. A restore test builds an empty server, restores everything there and compares every row, file, index, trigger and rule.

**Updates.** In order: check the code for secrets, build it, back up, and try it on a copy of the real data on a separate server. A failure up to here never touches the live system. Then it stops the parts, sets the data aside, switches, and watches. A failure there brings the old version back. The data stays as it is if the old version can use it, so nothing entered meanwhile is lost. If it cannot, the untouched copy goes back, the newer data is kept aside and a person is told. Measured on a computer with 2 processors, with every part and 36 databases of made-up work: 1 minute 45 seconds in all, and the parts were stopped for 8.5 of them.

**Power cuts.** When everything stops in the middle of an update, the next start brings the old version back before anyone works on it, and says so. An undo that was cut off is finished, not begun again. Half-made copies are cleared away. Restoring a backup by hand is the one thing it cannot finish alone: it tells a person to run it again.

**Disk.** Warns at 20 percent left. At 10 percent it clears old logs and spare backups, refuses updates and calls a person. When nothing at all is left it gives up its emergency space, one piece at a time, so the database can start saving again once whatever filled the disk stops.

**Memory.** A part may hold half of the computer's memory. One that takes more, such as for a small file that unpacks to gigabytes, is ended and started again within a second, and a person is told. On Linux the system is also told to end a part before the database if memory ever runs out.

**One sign-in.** On a server, every part that can check it lets in only people who came through the `access` part, and only programs that hold the right key. This program makes the keys, keeps them and hands each part only those it needs. With `up` it is off, so each part can be tried alone; `LM_SIGNIN=on` turns it on. The first owner is added with `run access first-owner USER_ID EMAIL "NAME"`.

**Connections.** Our own database takes 400 connections at once, because two dozen parts each keep a few. At 85 percent a person is told.

**Private details.** Everything a part prints is cleaned before it reaches a file: passwords, keys, names, birth dates, addresses, phone numbers, member numbers and claim file lines. The part and the kind of detail are reported, never the words. The code is scanned for the same things on every push and again before every update.

## Alerts

By default alerts are only written down. To send them, set `LM_ALERTS=send` with `LM_ALERT_WEBHOOK` (any service that accepts a JSON message), or with `LM_ALERT_EMAIL_TO`, `LM_ALERT_EMAIL_FROM`, `LM_SMTP_HOST`, `LM_SMTP_USER` and `LM_SMTP_PASSWORD`. An alert names the part and the problem. It never holds log lines.

## Settings

| Setting | Default |
|---|---|
| `LM_DIR` | `ops/.run` |
| `LM_PAGE` | `127.0.0.1:7070`. Only addresses on this computer are allowed, because the page has no sign-in |
| `LM_BACKUP_EVERY` | `6h`. `0s` turns it off |
| `LM_RESTORE_TEST_EVERY` | `24h`. Needs the private key on this computer |
| `LM_BACKUP_DIR`, `LM_BACKUP_KEY_FILE`, `LM_BACKUP_PUBLIC_KEY_FILE` | Under `LM_DIR` |
| `LM_BACKUP_COPY_DIR` | Empty. A folder on another machine or drive for second copies |
| `LM_ALIVE_URL` | Empty. An address from an outside monitoring service, asked for every minute. When it stops, the service calls you. Only used with `LM_ALERTS=send` |
| `LM_DISK_LIMIT_GB` | `10` |
| `LM_SITE` | Empty. Your domain, such as `example.com`. Each part's pages are then at a name under it with HTTPS, such as `workspace.example.com`, behind a web server. `front` prints that server's settings |
| `LM_SIGNIN` | `on` with `serve`, `off` with `up`. One sign-in for every part |
| `LM_PART_MEMORY_MB` | Half of the computer's memory. `0` means no limit |
| `LM_UPDATE_TRIAL`, `LM_UPDATE_WATCH` | `5s`, `20s`. Use longer times on a server |
| `LM_DATABASE_ADMIN_URL` | Empty, which means a private PostgreSQL |
| `LM_PG_BIN` | Found by itself |

## Automatic tests

[ops.yml](../.github/workflows/ops.yml) runs on every push: each part's tests, everything started together with a backup and a restore, and the safety scans. The drills and the Windows start run when this folder changes, and all of it runs every night. A failed check marks the commit red. It cannot stop a push straight to `main`. To make it block, turn on branch protection in GitHub.

## Known limits

- **One computer at a time.** If the machine is lost, the software is down until someone starts it elsewhere from a backup.
- **Work since the last backup** is lost if the disk is lost. The gap is `LM_BACKUP_EVERY`.
- **Backups stay on the same machine** unless `LM_BACKUP_COPY_DIR` is set.
- **Second copies are only as safe as the folder.** Someone who controls this server can delete them there too. Use storage that keeps old versions.
- **The log guard works by pattern.** It can miss a name with no label beside it. Parts should not log patient details at all.
- **The trial depends on parts respecting `LM_TRIAL`.** So far `app` and `gateway` read it. Check the others. They all still run in test mode, so nothing real can be sent today.
- **A background worker is only watched as a process.** One that is stuck but running is not noticed.
- **A stop on Windows is sudden**, because Windows has no polite way to stop such programs.
