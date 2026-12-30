# What official NEMSIS certification still requires

This app is **not NEMSIS certified** and must not be described as compliant. Passing the public files is a start, not the test. Only the NEMSIS Technical Assistance Center (TAC) can certify software.

Read on 2026-12-30 from the NEMSIS TAC's *Compliance Process: Collect Data* (January 15, 2025), its *Compliance Policy*, and the public files at version 3.5.1.251001CP2. Check them again before applying; they change.

## Where the app stands

| | Now | Needed |
|---|---|---|
| Patient care report fields (EMSDataSet) | 201 of 438 | all of them, in the screens |
| National fields | 144 of 145; the last is deprecated | all |
| Agency fields (DEMDataSet) | none | all 157, in the screens |
| Structure and national rules | exports pass | checked by the software itself every time a record is finished |

Some of the 201 are exported but have no box on screen: hospital outcomes are always sent as not recorded, and so is the CMS service level, which crews are deliberately not asked for.

## Still to build

1. **Agency data (DEMDataSet).** Screens for every field, its own export, its own structure and rule checks, and an automatic send whenever it changes.
2. **The rest of the EMSDataSet.** The other 237 fields, including airway confirmation, devices, labs, crash details, coded history and allergies, and choosing *Not Recorded*, *Not Applicable*, *Refused* or *Unable to Complete* by hand.
3. **Checks when a record is finished.** The software must run the schema and Schematron rules itself, show each message in plain language, stop on errors and allow warnings. Today the server runs them on request, after finishing. A way to do this with no internet is also needed.
4. **Extra rule files.** State and test rule files must load without rebuilding. The checker accepts them; the server has no screen for it.
5. **State setup file (StateDataSet).** Read one and configure the software from it.
6. **Custom elements.** Show, save and export fields that a state defines.
7. **Defined lists.** The six current lists are in for care reports. They need a way to update, and to be used in the agency screens.
8. **Sending by web service.** Submit both datasets with the NEMSIS SOAP service and fetch the result of each submission.

## Then, with the NEMSIS TAC

1. Finish the public pre-testing package: type in its agency and five care reports, and match its reference files. This was not done; it needs items 1 to 6.
2. Apply to the NEMSIS TAC.
3. Enter the active test cases by hand, send them to its testing service, and clear its validation and comparison reports.
4. Show the software in a web conference: data entry, an automatic agency update, custom elements, a rule error that blocks finishing, a warning that does not, and the full defined lists.
5. The product must be final, versioned, installable and ready to sell.
6. To stay certified: test again within two years, attend at least 70% of the twice-monthly calls, and attend the annual meeting.

States can add their own rules, fields and approval. Ask each state before sending it anything.

## Also needed before real patients

NEMSIS certification does not cover these.

- A HIPAA security review, agreements with vendors, and written policies. Charts on the tablet and in the database are **not encrypted by this app**, and finished charts stay on a tablet until its browser data is cleared.
- Backups of the server's database, and a tested way to restore them.
- Stronger sign-in than a PIN, a screen to add and remove people, and control over which tablets are allowed.
- The agency's own consent, refusal and signature wording, approved by its lawyer. The app shows none.
- A clinical review by the agency's medical director.
- A licence check for the SNOMED CT treatment codes and other code sets before selling this.
