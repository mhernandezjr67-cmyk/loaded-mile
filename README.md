# Loaded Mile demo

A Windows desktop demo of ambulance billing software. It bills each trip by itself and brings a person only the exceptions.

**Sample data only.** Every patient and agency is made up, and the clearinghouse connection is simulated. Do not put real patient data in this project.

- `dist/index.html`: the whole demo, one page with its fonts built in
- `main.go`: the Windows app around it (Wails, using the WebView2 engine in Windows)
- `updater.go`, `internal/update/`: looks for a new version, checks it and installs it
- `updates.json`: where updates come from. Empty means the app never goes online
- `learn.go`, `learning/`: predicts denials, finds lost money and proposes rules. It runs inside the Windows app. The web page shows results saved by `node tools/learned.js`
- `winres/`: icon and version details
- `test/`: the click-through and the update tests
- `docs/RELEASING.md`: how to put out a new version
- `docs/HOSTING-AND-SIGNING.md`: where to host updates, and what removes the Windows warning

## Live demo

https://mhernandezjr67-cmyk.github.io/loaded-mile/ is republished after each change to `main` that passes the Windows tests. Anyone with the link can open it.

## Build

    ./build.sh

## Test

GitHub runs everything on Windows after each push and keeps the screenshots for 14 days: **Actions > the newest run > Artifacts**.

By hand, with Node and `npm ci && npx playwright install chromium`:

    go test ./internal/...
    node test/clickthrough.js
    node test/queues.js
    node test/learning.js
    node tools/learned.js --check
    node test/update-screen.js

"Loaded Mile" is a placeholder name. The fonts are under the SIL Open Font License; see `licenses/`.
