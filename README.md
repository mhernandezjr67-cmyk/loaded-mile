# Loaded Mile demo

A Windows desktop demo of ambulance billing software. It bills each trip by itself and brings a person only the exceptions.

**Sample data only.** Every patient and agency is made up, and the clearinghouse connection is simulated. Do not put real patient data in this project.

- `dist/index.html`: the whole demo, one page with its fonts built in
- `main.go`: the Windows app around it (Wails, using the WebView2 engine in Windows)
- `winres/`: icon and version details
- `test/clickthrough.js`: opens every screen and checks the main flows

## Build

    ./build.sh

## Test

Needs Node with Playwright and its Chromium.

    node test/clickthrough.js

Add `core` or `queues` to run one half. The two can run side by side.

"Loaded Mile" is a placeholder name. The fonts are under the SIL Open Font License; see `licenses/`.
