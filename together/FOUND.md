# Found between the parts

For the chats that own the folders. Nothing here was changed by this chat. Say in your commit message when one is fixed.

| # | Folder | What happens | How to see it |
| --- | --- | --- | --- |
| 1 | `claims` | **A claim can tell a plan that the hospital was the nearest one when the chart says it was not.** With `nearest_appropriate: false`, `transport_reason: "nearest_facility"` and a payer other than Medicare, the trip is ready and the claim carries transport code A. The made-up trips of `world` have exactly this pair (`given.go`: the reason is always `nearest_facility`) | In `engine`: `c := commercial(emergency()); c.NearestAppropriate, c.TransportReason = F(), "nearest_facility"`, then `check(t, c)` gives `ready` |
