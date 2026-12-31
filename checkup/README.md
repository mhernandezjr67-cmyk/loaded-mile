# Checkup

Before an ambulance agency signs up, it wants to know one thing: what would change. This part answers from files the agency already has. It takes a year of its claim files (837) and payment files (835), from any billing program or clearinghouse, and writes a short report: what was left unpaid, what can still be claimed and until when, what has to be given back, why claims are refused, and how fast they go out.

Nothing is written to a disk. The files and the result live in memory until somebody throws them away, or for two hours. The report names no patient and no claim. **Made-up data only.** This is software, not legal or accounting advice.

## Run it

```sh
go build -o checkup .
./checkup serve                      # http://127.0.0.1:8410
./checkup sample some-folder         # a made-up year to try it with
./checkup look -agency "Palo Duro EMS" -out result some-folder
```

The last one writes `report.html`, `report.json` and `list.csv` without a server. Files can be single, in folders or in zips.

Alone, it only answers the computer it runs on. With `LM_ACCESS_KEYS` set, it takes the signed pass from `access` and wants `bills.work` for every agency, because the one that is looked at is no client yet. Everybody sees only their own looks. Other programs get in with the key in `LM_CHECKUP_KEY`.

## What it finds

| Kind | When | Worth |
|---|---|---|
| `denied` | Refused, and no payment came after that, whether somebody tried again or not | What the insurer itself pays for such a ride |
| `silent` | Sent, and no answer, though this insurer's answers are in the files and nearly all others came sooner | The same |
| `second` | The first insurer left a share, the claim names a second insurer, and nobody billed it | The share |
| `partly` | The ride was paid and a line was refused, most often the miles | That line |
| `underpaid` | Medicare took less than its own price, and the charge was not the reason | The difference |
| `kept_back` | An insurer kept money back from a later payment for a ride that was paid only once | What it kept |
| `no_miles` | A ride without any line for miles | The miles on the claim at Medicare's price, if they are there |
| `low_price` | The agency asked for less than Medicare pays. Medicare takes the lower one (42 CFR 414.610(a)) | The difference. It can not be claimed afterwards |
| `twice` | One insurer paid the same ride two times, or two paid as if each were the first, and nothing was kept back for it since | What came too much. It has to go back (42 CFR 401.305) |
| `waiting` | Too new to judge: the answer may still come, or the refusal is less than 45 days old | Not counted |
| `unseen` | This insurer's answers are not in the files | Not counted |

**Worth is an estimate, never the charge, and never holds what patients owe.** For Medicare it is its part (80 percent, less the 2 percent of the budget cut) of the published price for the ZIP Code, the year and the miles, from the lists in `rulebook` (Texas, 2024 to 2027), with the cut for dialysis rides. For all others it is the middle of what the same insurer paid for the same code, when there are at least five. If there are fewer, the ride is counted and gets no amount.

**Last days** are shown only where they are the same for everybody:

| | To send a claim | To appeal |
|---|---|---|
| Medicare | One year after the ride (42 CFR 424.44) | 120 days after the notice, and 5 for the mail (42 CFR 405.942). A claim that Medicare did not judge at all (remark MA130) is sent new |
| Texas Medicaid | 95 days after the ride, or after the other insurer's answer, and never more than 365 days after the ride | 120 days after the notice |

These were taken over from `rulebook`, which keeps the sources. For everybody else the report says "see contract".

## How it puts rides together

A claim that is sent again often gets a new number, and a second insurer answers under its own. So claims and answers are joined by the claim number, by the insurer's number, and by patient, day and direction. Dialysis there and back on one day stays two rides. Money taken back and paid again is no double payment. A file that is there twice counts once.

The kind of an insurer is taken from the agency's own claims, because many payment files give the same code for all of them.

## Addresses

| Address | What it does |
|---|---|
| `POST /v1/looks` | A form (`multipart/form-data`) with the field `agency` and any number of files, up to 400 MB. Gives the look with its report |
| `POST /v1/looks/sample` | The same with a made-up year |
| `GET /v1/looks/{look_id}` | The report as JSON |
| `GET /v1/looks/{look_id}/report` | The report as a page. `?save=yes` downloads it |
| `GET /v1/looks/{look_id}/list` | What can still be done, one line for each, as CSV: claim number, day, insurer, reason, worth, last day, what to do. No names |
| `DELETE /v1/looks/{look_id}` | Throws it away |

Everything but `GET` needs the header `X-Checkup: yes`. Errors are `{"code":"…","error":"…"}`. The heart of the report:

```json report
{"agency": "Palo Duro EMS", "today": "2026-12-31", "from": "2025-12-31", "to": "2026-12-26", "answers_to": "2026-12-14", "rides": 2563, "paid_cents": 136337200,
 "missed": {"rides": 704, "cents": 37078600, "unvalued": 0}, "can": {"rides": 180, "cents": 6039700, "unvalued": 0}, "ask": {"rides": 244, "cents": 20538400, "unvalued": 0}, "late": {"rides": 280, "cents": 10500500, "unvalued": 0},
 "back": {"rides": 48, "cents": 3445100, "unvalued": 0}, "low_price": {"rides": 0, "cents": 0, "unvalued": 0}, "shares": {"rides": 330, "cents": 4711000, "unvalued": 0},
 "kinds": [{"kind": "denied", "title": "Refused, and left there", "all": {"rides": 328, "cents": 26762836, "unvalued": 0}, "can": {"rides": 60, "cents": 2319050, "unvalued": 0}, "ask": {"rides": 170, "cents": 15373287, "unvalued": 0}, "late": {"rides": 98, "cents": 9070499, "unvalued": 0}, "next_on": "2027-01-02"}],
 "retry": {"refused": 452, "tried": 258, "won": 183}}
```

`missed` is `can`, `ask` and `late` together. `retry` says how often somebody tried again in these files, and with what luck. The report shows it, because not every refusal can be won.

## How it was tested

- **Six made-up years** with 17 kinds of stories planted, 1,500 rides each, in files written in five manners: different separators, line breaks after 80 letters, with and without the allowed amount. Every ride was judged as planted, and every amount that can be known was right to within two cents.
- **Estimates:** for 6,000 rides, what refused claims of one insurer were worth came within 3 percent of the truth, all together. A single one can be further off, as nobody knows its miles from a middle value.
- **A careless office's year, made by another chat** (`world`, `Careless`): 12 agency-years with 31,000 rides, in the layout of an old program, with files cut off, two emergencies of one patient on one day, and no word on what kind of insurer each is. What became of every ride is known there. Of the rides that are in the files and old enough to judge, $1,605,000 had been lost. The report said $1,456,000 (91 percent). Most of the rest are second insurers that none of the files name. All 421 second insurers it named were the right ones, but for 3 rides that had already got too much. It found all 21 rides that were paid twice, to the cent, and 3 more where the second payment had gone back by letter, which no file shows.
- **Files of another program:** the whole exchange of a season of `app prove`, 269 claim files and 373 payment files, with 1,345 files of other kinds between them. No Medicare payment was below the price list here. It found 12 refusals that were left there and 4 rides that were paid twice, which the season had thrown in.
- **The same files twice,** once more in copies, changed no number.
- **Payment files alone** gave no wrong finding, and the report says what it could not see.
- **1.5 million damaged files** did not stop it.

## What to know before relying on it

- **Real files hold patients' data.** The agency has to sign a business associate agreement first (45 CFR 164.504(e)).
- **A ride that was never billed is not in these files.** For that the list of runs is needed, which `intake` and `clients` compare.
- **What patients paid and payments on paper are not there either.** A missing file looks like missing money. The report warns when an insurer has a month without any.
- **What Medicare left** on rides without a second insurer is shown by itself. Most often there is one, and nobody asked.
- **`second` needs the second insurer on the claim,** or a payment from it for another ride of the same patient, with the same birth date. A car insurer or an employer's insurer is never taken over from another ride.
- **Only ambulance claims on the professional form (837P).** Hospital claims (837I) are refused with a message.
- **Medicare's price is known for Texas only.** Elsewhere its rides are valued like those of the others.
