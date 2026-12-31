# Sales tax (being built now)

**TAKEN** on 2026-12-31 by the chat that built `mailroom`, `migrate`, `intake`, `audits`, `members` and `hospital`.

`clients` says it plainly: "Sales tax is not calculated." In Texas, billing work before a claim is first sent is not taxed. Work after it, such as denials, appeals and posting, can be. This part splits a billing company's fee, knows which agencies do not pay the tax and why, works out the tax for each invoice, and prepares the return for the Comptroller.

Nothing outside `salestax/` is touched.
