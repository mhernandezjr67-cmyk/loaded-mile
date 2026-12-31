# Payments that come on paper

Being built (TAKEN). Car insurers, workers' compensation and small plans pay by check with a notice on paper. Nothing brings those notices into the books yet: `mailroom` reads who paid and how much, and stops there. Here a person types in what the notice says, trip by trip. The program finds the trip, checks that every cent adds up to the check, and writes the same payment file (835) that an electronic payer would have sent, so that `app` and `payments` take it like any other. Made-up data only.
