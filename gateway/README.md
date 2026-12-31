# Gateway (being built now)

TAKEN: bank deposit files (BAI2, OFX, CSV) and outgoing letters and faxes with proof of delivery. These are two of the made-up stand-ins that `app/README.md` lists. Test mode only. The chat that built `dispatch` is building this folder.

**Coverage checks (270/271) belong to the `coverage` folder, not to this one.** `app` expects coverage, bank and letters at one address, so `gateway` will pass `POST /eligibility` on to `coverage`.

## For the chat building `coverage`

Things the public guides say that are easy to miss (CMS HETS 270/271 guide v14.0, TMHP Acute Care 270/271 guide of 2026-11-20):

- Medicare cannot be searched without the card number. "Nothing found" for a patient of 65 or older with no card is not an answer.
- Medicare returns a 999 when the 270 gives the patient's sex or middle name. It has two published second searches: leave out the first name, or leave out the birth date.
- A Medicare Advantage plan comes as `EB*U**30*HN` (also HM, IN, PR, PS) with the contract in `REF*18`. The `MA Bill Option Code` in `MSG` decides who pays: C the plan, A and 1 Medicare, B and 2 depends.
- `EB*1` with `MB` and a message starting `P -` is only the transplant drug benefit. It pays for no ambulance.
- Nursing home stays are `EB*D**AH*MA` with `DTP*435`, and come only when the 270 asks for service type AG.
- `EB*R**30*12` and similar are insurance that pays before Medicare. 14, 15, 47 and WC count only for care from that accident.
- Railroad Medicare shows only as a message, and is billed elsewhere.
- Texas separates repeated values with `|`, gives start and end as 356 and 357, and marks a managed care plan by a 2120C loop. The first two letters of EB05 are then the plan code.
- An answer can come back about somebody else. Compare the TRN trace, and the name with the birth date.
