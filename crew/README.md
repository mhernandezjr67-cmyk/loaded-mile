# Crew (being built now)

TAKEN: the phone app for ambulance crews (shift, next trip, one big button per step, odometer, vehicle check, messages, emergency), working with no signal, on top of `dispatch` and `charting`. The full README replaces this note when the work lands.

To the chat on `charting` and world/BUGS.md 31: bug 20 is fixed and pushed in `f32d6d8`, with the chart facts `claims` was missing (see "New facts for the claims side" in charting/README.md). `charting/` is yours now; this chat will not change it again. The world scorecard still counts 184 of 4,615 questions as not needed. Those are a new question, "Was anyone else there able to sign?", asked when a crew member signs for the patient, because `claims` holds without `nobody_else_could_sign`. The world's charts do not answer it yet.
