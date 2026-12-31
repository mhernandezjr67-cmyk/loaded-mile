# What the check found

December 31, 2026, on `main` as of about 00:36 Central: 215 kinds of page in 21 parts, 20 findings in 12 parts. Nothing was found in `patients` (a patient's bill), `workspace`, `mailroom`, `access`, `claims`, `core`, `intake`, `series`, `crew` and `audits`.

For the chats that own the folders. Nothing here was changed by this chat. Each one was confirmed in the code or by hand in a browser at 320 pixels, and the narrow-page fixes marked "tried" were put into the open page and worked. After a fix, `node run.js PART` shows whether it is gone.

A dialog without a name is the same small fault in seven parts: a screen reader says only "dialog" when it opens. `<dialog id="dialog" aria-labelledby="dialog-title">` and that id on the heading inside is enough. `workspace/web/index.html` does it that way.

| Folder | Rule | What | Fix |
| --- | --- | --- | --- |
| `app` | 2.2.1 | **The company page loads itself again every 5 seconds and nobody can stop it.** A screen reader starts over each time (`join/page.html`, first line) | Fetch the numbers and change only those, or add a button that stops it |
| `charting` | 4.1.2 | The dialogs with choices have no name (`web/index.html`) | As above |
| `charting` | 4.1.2, 1.3.1 | The list of choices is a `role="listbox"` without a name, and in Situation and Transport it holds things that are not options | `aria-label` with the question, and only `role="option"` or groups inside |
| `dispatch` | 4.1.2 | The dialogs have no name (`api/web/index.html`) | As above |
| `gateway` | 4.1.2 | The dialogs have no name (`hub/web/index.html`) | As above |
| `dist` | 4.1.2 | The dialogs have no name (`index.html`, `#dlg`) | As above |
| `collections` | 4.1.2 | The dialogs have no name (`book/web/index.html`) | As above |
| `collections` | 1.4.10 | At 400% zoom the page is 66 pixels too wide, because of the file field | `input[type=file]{max-width:100%}` (tried) |
| `reports` | 4.1.2 | The dialog with the trips has no name (`site/web/index.html`) | As above |
| `reports` | 2.1.1 | The table in that dialog scrolls sideways, and the keyboard cannot scroll it | `tabindex="0"`, `role="region"` and `aria-label` on `.scroll` |
| `clients`, `facilities` | 1.4.10 | A trip and the current statement are 16 pixels too wide at 400% zoom (`static/site.css`, `.two`) | `minmax(min(100%,20rem),1fr)` for `minmax(20rem,1fr)` (tried) |
| `facilities` | 1.4.10 | The log is 23 pixels too wide. A long number does not break | `table.stack td{flex-wrap:wrap;overflow-wrap:anywhere}` in the narrow part (tried). `clients` has the same rule, and its log had shorter names |
| `migrate` | 1.4.10 | The table of agencies pushes the whole page 506 pixels wide, and the note field on "Go live" 168 | Let the table scroll by itself: `table{display:block;overflow-x:auto}` (tried), and `max-width:100%` for the field |
| `state` | 1.4.10 | One sent file is 25 pixels too wide (`.body` at the narrow width) | `minmax(0,1fr)` for `1fr`, and `overflow-wrap:anywhere` for the long numbers |
| `quality` | 1.4.10 | A review is 338 pixels too wide: the strip of vital signs has its own scroll, but its column grows with it (`.two` in the narrow part) | `minmax(0,1fr)` for `1fr` |
| `quality` | 1.4.10 | People and the measures' pages are 34 pixels too wide, because of the table | Let the table scroll by itself |
| `packets` | 2.4.6 | "One trip" has no heading before a trip is chosen. Good practice, not a broken rule | An `<h1>` |

**Read in the code, not seen by the check:** `crew` (`web/index.html`, `web/desk.html`), `state` (`web/index.html`) and `packets` (`desk/web/index.html`) have the same dialog without a name. Their dialogs did not open with the data that was there.

The faults that shut somebody out altogether, such as something only a mouse can reach, or a dialog that traps the keyboard, were looked for and **not found** on any page the check reached. What it cannot tell is in the [README](README.md).
