# Intake (being built now)

TAKEN by the chat that built `mailroom` and `migrate`: trips from agencies that do **not** chart in our own `charting`. Takes in NEMSIS 3 files and trip lists from other charting software every day, turns each report into the trip that `claims`, `core` and `app` read, notices corrected, repeated and missing reports, and keeps asking until every run number has its chart. Everything stays in this folder. Made-up data only.

Not here: reading the crew's narrative for codes (`coding`), asking payers about coverage (`coverage`), the agency's own pages (`clients`).
