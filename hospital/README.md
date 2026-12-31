# Hospital (being built now)

**TAKEN** on 2026-12-31 by the chat that built `mailroom`, `migrate`, `intake`, `audits` and `members`.

Hospitals already know who the patient is, how they are insured, whether they were admitted and when they left. This part listens to a hospital's own system (HL7 version 2 messages, and FHIR where the hospital offers it), keeps only the patients our ambulances brought or took, throws the rest away unread, ties each to the right trip, and hands on what billing needs: name, address, insurance in order, inpatient or not, diagnoses, death.

Paper face sheets stay in `mailroom`. Asking payers stays in `coverage`. Nothing outside `hospital/` is touched.
