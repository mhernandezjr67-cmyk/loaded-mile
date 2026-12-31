# Screens: can everyone use them?

Opens every screen of the system in a real browser, the way a person would, and looks for things that shut people out: someone who cannot use a mouse, cannot see the screen, or needs everything four times larger.

It changes nothing in the other parts. What it found is in [FINDINGS.md](FINDINGS.md), with the smallest fix for each. **Made-up data only.**

## Why it matters for ambulance billing

Counties, cities and emergency districts run many ambulance services, and the pages their patients and staff use must be usable by people with disabilities. The Justice Department's rule under Title II of the ADA asks for WCAG 2.1, levels A and AA. In April 2026 the dates were moved:

| Who | By when |
| --- | --- |
| Governments of 50,000 people or more | April 26, 2027 |
| Smaller governments, and special districts of any size | April 26, 2028 |

Source: [Federal Register, April 20, 2026](https://www.federalregister.gov/documents/2026/04/20/2026-07663/). It also covers what a contractor provides for the government. Whether a certain agency or page falls under it is a question for the agency's lawyer.

## What it checks

| Check | Looks for |
| --- | --- |
| Basics | Page language, title, a heading, zooming allowed on a phone, and fields about the person that say what they are for, so the browser can fill them |
| [axe-core](https://github.com/dequelabs/axe-core) (not in this folder) | Contrast, labels, names, roles, pictures without words, a refresh nobody can stop: its rules for WCAG 2.0 to 2.2, A and AA |
| 400% zoom | At 320 pixels wide the page must not have to be moved sideways. 10 pixels or less are let go |
| Wider letters | With the line and letter spacing a person may set, no words are cut off |
| Keyboard | Every control is reached with Tab, the focus can be seen, nothing holds it, and what works with a mouse works without one |
| Dialogs | The first dialogs of each page are opened with Enter. They need a name, must take the focus, close with Escape and give the focus back |

A "kind of page" is an address without its numbers, so 500 trips are one kind. Buttons that delete, reset, export or sign out are never pressed.

## Run it

Needs Node, Go, `psql`, a PostgreSQL login that may create databases, Playwright with Chromium, and axe-core (`npm pack axe-core`, then unpack).

```sh
cd together && go run . show                                   # leave it running
cd screens
SHOW_DISPATCH=http://127.0.0.1:… SHOW_CHARTING=http://127.0.0.1:… SHOW_APP=/tmp/together-…/app.json \
  PG=postgres://owner@127.0.0.1:5432 node others.js            # leave it running: the parts "show" does not open
AXE=/path/to/axe.min.js node run.js                            # everything, about 7 minutes
AXE=/path/to/axe.min.js node run.js clients dispatch           # only these parts
AXE=/path/to/axe.min.js node selftest.js                       # does the checker itself still see planted faults?
```

`show` prints the two addresses. Its `app.json` is in the folder it makes in the temporary folder. `others.js` **drops and makes databases** named `screens_…` on the server in `PG`, so never point it at one with real data. Name parts after it to start only those.

`run.js` writes `out/report.md` and `out/report.json` and ends with 1 when it found something. Without `AXE` it says so and skips colors, names and roles.

### Another page: `sites.json`

A list. `others.js` writes it, and a person may add to it.

```json
[{"part": "crew", "name": "a crew", "url": "http://127.0.0.1:28011", "fill": [["ID", "CRW-CEDAR-01"], ["PIN", "246810"]],
  "nav": "nav button", "start": ["/desk"], "max": 40, "workers": "allow"}]
```

| Field | Meaning |
| --- | --- |
| `fill` | Labels and what to type to sign in. `totp:SECRET` is worked out like an authenticator does |
| `press` | Or a button to press instead |
| `nav` | CSS for buttons that change the view without changing the address |
| `start`, `max` | More addresses to begin with, and the most kinds of page to look at (40) |
| `workers` | `allow` for a page that needs its service worker |

### The report: `out/report.json`

`sites`: `[{"part", "name", "pages": [text], "errors": [text]}]`. `findings`: `[{"part", "site", "rule", "what", "where", "how", "check", "pages": [text]}]`. `rule` is the WCAG number, `none` when the page could not be checked, and `how` the axe rule. The same fault on many pages is one finding.

## What it cannot tell

- **No machine can say a page is accessible.** It can only find some of the faults. Whether the words make sense read aloud, and whether the order is sensible, takes people. **Nobody who uses a screen reader has tried these screens.** That is the most useful thing left to do.
- Zero findings means zero of these checks failed, on the pages it reached, with the data that was there. An error message that never came up was not checked.
- PDFs are not checked: bills, statements, letters and claim forms.
- Only Chromium, on a computer. No phone, no Safari, no Windows high contrast.
- `compliance`, `owed`, `enroll` and `coverage` had no screen on December 31, 2026. The page of `ops` and any screen made later were not checked.

## Choices I made

- Findings are reported, not fixed, because each folder belongs to whoever builds it.
- "The page has no heading" is good practice more than a rule. It is listed because people with screen readers move by headings.
- A wide table that has its own sideways scroll is fine. The rule allows that for tables. A page that moves sideways as a whole is a finding.
- The self-test plants one fault per check and also has pages that must stay clean, because a checker nobody believes is worse than none.
