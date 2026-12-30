# Learning

This part studies past trips, claims, denials, payments and biller decisions, and then:

- predicts which unsent claims will be denied, and why
- finds money that never came in, and puts denials in the order that has brought back the most
- notices when a payer starts denying more, answering slower or paying less
- forecasts what payers will send over the next four weeks
- puts each payer next to Medicare, so an agency knows which contract to talk about, and spots prices set too low
- turns repeated biller decisions into rules a person can approve
- writes a daily brief and a monthly report for each agency

It reads and writes JSON files. It never sends a claim, moves money or turns a rule on. It uses only Go's standard library.

**Made-up data only.** It refuses any input that does not say `"made_up_data": true`.

## How accurate is it?

Tested on 20 made-up histories, 101 to 110 and 201 to 210. Each time it learned from claims answered by July 31 and was tested on about 2,000 claims sent after that.

| | This model | Simple checklist |
|---|---:|---:|
| When it flags a claim, how often it is right | 59% | 59% |
| Share of all denials it catches | 43% | 41% |
| Ranking score (0.5 is a coin flip, 1 is perfect) | 0.77 | 0.68 |
| Names the right reason, when it catches one | 83% | it gives none |

The checklist flags any claim with a missing paper, an incomplete pickup address, or coverage that is not active.

- **It misses more than half of all denials.** Many come from things nobody can see before sending. A perfect predictor would score about 0.82 on this data.
- **At picking claims, it is about as good as the checklist.** What it adds is a chance for each claim, a reason and an order to work in. Keep the checklist too.
- **For an agency it has never seen, it does worse.** It is right 53% of the time and catches 22%, and the checklist catches 32%. Use the checklist alone until a new agency has its own history.
- **These numbers say nothing about real claims.** The history is made up, so the causes of denials are too. Measure it again on real, properly protected data before anyone relies on it.

Run `go run ./cmd/learn trial -from 101 -to 110` to get half of the table again. The full report for one history is in `examples/output/accuracy.json`.

### When it stays quiet

A warning costs a person's time, so it has to earn its place. A claim is flagged only when all of this is true:

1. Its chance of denial is at least 20%.
2. That is at least 1.5 times what its payer denies anyway.
3. On the newest fifth of the history, held back from training, the warnings beat the payer's usual rate by more than luck explains (less than 1 chance in 1,000).

If the third test fails, nothing is flagged, and the predictions, the accuracy report and the daily brief say why. Quiet does not mean the claims are safe.

- **When denials are luck, it says nothing.** The year in `world/` denies clean claims by mistake, at random. Before this rule, only 5% to 8% of warnings there were right. On six of those years (20,000 trips each) it now raises none. It also catches none, because there is nothing to see before sending.
- **Luck did not fool it.** With each payer's answers shuffled, it raised no warning in 40 of 40 tries.
- **One payer that denies at random does not flood the list.** With a payer that denies 30% of everything, it made 118 warnings about that payer over six histories. Without the second test it made 882.
- **This has a cost.** Where denials do have causes, it now catches 43% to 44% of them, where it caught 48% before.
- **With little history it is often quiet for no good reason.** With about 800 trips it stayed quiet in 6 of 10 histories that did have a pattern. With 1,500 trips or more that did not happen.

### Payer changes

Each day it compares a payer's claims with that payer's earlier ones, at the same age, so a busy month or a pile of new claims does not look like a change. Claims with our own paper missing are left out, so our mistakes are not blamed on the payer.

Tested on 12 unseen histories (101 to 112), one change planted in each run, played every third day:

| Planted change | All agencies together | The smallest agency alone |
|---|---|---|
| A payer starts denying 1 in 6 claims that lack a run report | 12 of 12, after about 27 days | 10 of 12, after about 66 days |
| A payer pays 21 days later | 12 of 12, after about 9 days | 12 of 12, after about 18 days |
| A payer pays 1 claim in 4 at 10% under the price | 12 of 12, after about 3 days | 12 of 12, after about 27 days |
| False alarms in 14 years | 1 | 0 |

It raised no alarm in three years of `world/`, where payers never change. Smaller changes than these take longer or go unseen. Looser settings were tried: they were a few days quicker and gave 10 to 20 times the false alarms.

    go run ./cmd/learn trial-watch -from 101 -to 112

### Cash forecast

It follows how each payer's money arrives day by day after a claim is sent or denied, and makes the same forecast on up to 12 past days to see how far off it usually is. The range comes from that.

| Four-week forecasts, not used while building it | Off by | "Same as the last four weeks" is off by | Landed inside its range |
|---|---:|---:|---:|
| 60 for all agencies together, histories 101 to 110 | 2.3% | 5.5% | 85% |
| 180 for single agencies, same histories | 3.1% to 4.7% | 7.6% to 12.1% | 75% to 87% |
| 108 for single agencies in `world/`, years 4 to 6 | 3.1% to 8.8% | 2.7% to 24.0% | 67% to 100% |

The range is meant to hold 8 times in 10. In one `world/` agency the simple guess did better. It cannot see a holiday, a lost contract or a payer that stops paying until it shows in the numbers.

    go run ./cmd/learn trial-forecast -from 101 -to 110

### Which denials first

It learns how much money came back when people worked each kind of denial, and sorts by the amount times that share. On six histories the first 30% of the list held 51% of the money that came back. Sorted by amount alone it held 47%. In `world/`, where denials are random, it made no difference. It only sets an order. It never says to drop a denial, and deadlines always come first.

### Contracts and prices

`contracts` writes a page for each agency. It learns what Medicare allows that agency for each level and mile, then says what every other payer allows for the same trips: 166% of Medicare, or 83%. It adds how often the payer denies first, how long it takes, and what 1% more would bring in a year.

- **Tested against known prices:** in 5 made-up histories with 3 agencies each, all 60 ratios were within 2 points of the truth. In year 4 of `world/`, two plans built to pay 160% and 125% of Medicare came out as 160% and 125%.
- **It matches trips by level and miles only.** A payer that often pays for a lower level than was billed also looks low here, and so does one with many rural trips if Medicare's are in town.
- **With under 20 payments** from Medicare for a level, or from the payer, it says there are too few.
- **Prices set too low:** Medicare pays the smaller of the charge and its own fee ([42 CFR 414.610(a)](https://www.ecfr.gov/current/title-42/section-414.610)), and many contracts do the same. Where a payer allowed the whole charge and the expected price was higher, the difference was never asked for. The page adds it up for each code. It needs `expected_allowed_cents`.

It is a set of numbers for a person to take into a talk. It proposes no price and compares no agency with another.

## Run it

From this folder:

    go run ./cmd/learn sample   -out book.json
    go run ./cmd/learn run      -in book.json -rules rules.json -out out
    go run ./cmd/learn month    -in book.json -rules rules.json -out out -month 2026-11
    go run ./cmd/learn contracts -in book.json -out out
    go run ./cmd/learn accuracy -in book.json -out out
    go run ./cmd/learn approve  -rules rules.json -id rule-... -by "Pat Sample" -date 2026-12-18
    go run ./cmd/learn close    -rules rules.json -id rule-... -by "Pat Sample" -date 2026-12-18 -why "We check each one"
    go test ./...

Run `run` once a day. Keep `rules.json` between runs, because it holds the approvals. `close` rejects a proposed rule or switches off one that is on.

Go code can call the package directly: `ReadFile`, `Train`, `Predict`, `FindLost`, `UpdateRules`, `AnswerQuestions`, `DailyBriefs`, `AddForecasts`, `MonthlyReports`, `Measure`, `WatchPayers`, `ForecastCash`, `CompareContracts`.

## In the Loaded Mile app

The **Learning** screen in the Windows app runs this package through `learn.go` and `desk/`. The page hands over its own trips and answers without names, birth dates or member numbers. `desk` adds a made-up year of history for the same three agencies, because the app's own 600 trips are too few to learn from. The page keeps the rule book with the rest of its saved work.

In this demo a rule that is on can answer one kind of question by itself: a missing authorization. A web page cannot run Go, so the live demo shows results saved in the page. After changing this package or the sample trips, run `node tools/learned.js` from the main folder.

## Shared rules

- IDs are text: `agency_id`, `trip_id`, `claim_id`.
- Money is whole cents, in fields ending in `_cents`.
- Dates are `YYYY-MM-DD`. A field that can be empty is `null`.
- Fields it does not know are ignored. A bad value stops the run with a list of every problem.
- Never put a patient's name, birth date or member number in the input. Nothing here needs one.

## Input

One JSON object. `examples/input.json` is a small complete one.

| Field | What it is |
|---|---|
| `made_up_data` | must be `true` |
| `as_of` | the day the data was taken |
| `agencies` | `agency_id`, `name` |
| `payers` | see below |
| `trips`, `claims`, `denials`, `payments`, `decisions`, `questions` | see below |

**`payers`**

| Field | Values |
|---|---|
| `payer_id`, `name` | text |
| `kind` | `medicare`, `medicare_advantage`, `medicaid`, `commercial`, `auto`, `self_pay` |
| `filing_limit_days` | days from the trip to file, 0 for none |
| `appeal_limit_days` | days from the denial to appeal, 0 for none |

The limits come from you. This package does not know any payer's real rules.

**`trips`**

| Field | Values |
|---|---|
| `trip_id`, `agency_id`, `payer_id`, `crew_id` | text |
| `date_of_service` | date |
| `base_code` | such as `A0429` |
| `origin`, `destination` | one-letter place codes, such as `R` and `H` |
| `emergency`, `repetitive` | `true` or `false` |
| `miles_tenths` | loaded miles times ten, so 6.2 miles is `62` |
| `chart_done_on` | date or `null` |
| `not_billable_reason` | empty when the trip can be billed |
| `expected_allowed_cents` | what the payer should allow, or `null` |

**`claims`**

| Field | Values |
|---|---|
| `claim_id`, `trip_id`, `agency_id`, `payer_id` | text |
| `created_on` | date |
| `sent_on` | date, or `null` if it has not gone |
| `replaces_claim_id` | the claim this one corrects, or empty |
| `charge_cents` | whole cents |
| `expected_allowed_cents` | whole cents or `null` |
| `facts` | the papers **as they stood when the claim was sent** |

**`facts`** appears on claims, decisions and questions. Copy it at that moment and never update it. If later news gets in, the accuracy numbers become false.

| Field | Values |
|---|---|
| `authorization` | `on_file`, `missing`, `not_needed` |
| `certification` | `on_file`, `missing`, `not_needed` |
| `signature` | `on_file`, `missing` |
| `eligibility` | `active`, `inactive`, `other_payer`, `unchecked` |
| `pickup_address` | `complete`, `incomplete` |
| `run_report` | `attached`, `not_attached` |

**`denials`**: `denial_id`, `claim_id`, `trip_id`, `agency_id`, `denied_on`, `reason_code` (such as `CO-197`), `amount_cents`, `worked_on` (date or `null`).

**`payments`**: `payment_id`, `claim_id`, `trip_id`, `agency_id`, `paid_on`, `allowed_cents`, `paid_cents`, `patient_cents`, `sequestration_cents`. Send a takeback as negative amounts.

**`decisions`**: one answer to one question.

| Field | Values |
|---|---|
| `decision_id`, `trip_id`, `claim_id`, `agency_id` | text |
| `payer_id` | the payer when the decision was made |
| `decided_on`, `undone_on` | date, `undone_on` may be `null` |
| `made_by` | `person` or `rule` |
| `biller_id`, `rule_id` | who, or which rule |
| `topic`, `action` | see the table under Rules. Use topic `underpayment` when a short payment is disputed |
| `facts` | as above |

**`questions`**: waiting for an answer now. `question_id`, `trip_id`, `claim_id`, `agency_id`, `payer_id`, `asked_on`, `topic`, `facts`.

## Output

`predictions.json`, `lost_money.json`, `answers.json`, `payer_watch.json`, `forecast.json` and `rules.json` hold every agency, so they are for the billing company. The files in `daily`, `monthly` and `contracts` hold one agency each and are safe to send to it.

### `predictions.json`

```json
{
  "as_of": "2026-12-18",
  "trained_on_claims": 7842,
  "trained_on_denials": 1166,
  "flag_at_or_above": 0.2,
  "note": "A chance, not a verdict. It never holds, sends or changes a claim.",
  "claims": [
    {
      "claim_id": "C031053", "trip_id": "T031052", "agency_id": "BAY", "payer_id": "harbor",
      "denial_chance": 0.34, "flagged": true,
      "likely_reason": "document", "reason_words": "Payer wants a document",
      "because": ["The run report is not attached", "Harborstone Health denies this more often than most"],
      "fix": "Attach the run report.",
      "expected_allowed_cents": 110870, "expected_is_estimate": false
    }
  ]
}
```

`likely_reason` is `authorization`, `coverage`, `information`, `necessity`, `document`, `late`, `duplicate` or `other`. With under 300 answered claims or 40 denials, `claims` is empty and `note` says why.

When warnings cannot be trusted, every claim still has its `denial_chance`, none is `flagged`, and `no_warnings_because` says why. The field is left out otherwise.

### `lost_money.json`

```json
{
  "as_of": "2026-12-18",
  "note": "...",
  "paid_claims_without_expected_amount": 0,
  "items_without_an_amount": 0,
  "agencies": [
    {
      "agency_id": "BAY",
      "still_collectible_cents": 76580, "likely_lost_cents": 0,
      "cents_by_kind": {"unbilled_trip": 0, "missed_deadline": 0, "underpayment": 0, "unworked_denial": 76580},
      "count_by_kind": {"unbilled_trip": 0, "missed_deadline": 0, "underpayment": 0, "unworked_denial": 1},
      "items": [
        {
          "kind": "unworked_denial", "agency_id": "BAY", "trip_id": "T1", "claim_id": "C1", "payer_id": "meridian",
          "amount_cents": 76580, "amount_is_estimate": false, "still_collectible": true, "due_on": "2027-05-19", "share_that_usually_comes_back": null,
          "what": "Denied 28 days ago (CO-252: Payer wants a document) and nobody has worked it.",
          "do": "Work it: correct and resend, or appeal."
        }
      ]
    }
  ]
}
```

| Kind | When |
|---|---|
| `unbilled_trip` | no claim sent more than 3 days after the chart was done, or the chart still open after 3 days |
| `missed_deadline` | the filing or appeal limit passed. Counted as likely lost |
| `underpayment` | allowed, or paid, more than $1 under what it should be |
| `unworked_denial` | not worked after 7 days, with time left to appeal |

`share_that_usually_comes_back` is filled for unworked denials once 40 worked ones have had 90 days to pay. Like the denial chance, it is learned from every agency together. Prices never are.

A trip is counted once. Amounts are what the payer should allow, with the patient's share. When a trip has no expected amount, the middle amount that payer allowed the same agency for the same code is used and marked as an estimate. Estimates are never used to call a payment short.

### `rules.json`

```json
{
  "as_of": "2026-12-18",
  "rules": [
    {
      "rule_id": "rule-5621c41d1c7e", "agency_id": "NLM", "status": "proposed",
      "words": "When the pickup address is incomplete, copy the pickup address from the dispatch record.",
      "limits": "It answers only situations this agency's billers have already faced. ...",
      "topic": "pickup_address", "action": "use_dispatch_address",
      "conditions": {"payer_id": ["gulfstar", "medicare"], "emergency": ["no", "yes"], "repetitive": ["no", "yes"]},
      "decisions": 182, "agreed": 181, "billers": 3,
      "newest_decisions_test": "Billers also gave this answer on 60 of the 61 newest matching decisions, which were kept aside",
      "replay": {
        "past_decisions_matched": 243, "same_answer": 241, "would_have_changed": 2,
        "results_when_billers_did_this": {"answered": 219, "denied_or_too_late": 45},
        "results_when_they_did_not": {"answered": 1, "denied_or_too_late": 0},
        "changed_trips": [{"trip_id": "T1", "decided_on": "2026-05-02", "biller_did": "...", "rule_would": "...", "what_happened": "Not denied"}],
        "words": "On 243 past decisions it gives the billers' answer 241 times and a different one 2 times. ..."
      },
      "proposed_on": "2026-12-18", "approved_by": "", "approved_on": "",
      "closed_by": "", "closed_on": "", "why": "",
      "results_since_on": {"answered": 0, "denied_or_too_late": 0}, "uses_since_on": 0, "undone_since_on": 0
    }
  ]
}
```

`status` is `proposed`, `on`, `off`, `rejected` or `withheld`. Numbers in these examples are for show.

### `answers.json`

What the rules that are on say about today's `questions`. Your software carries out the action, then records it as a decision with `made_by` set to `rule`.

```json
{
  "as_of": "2026-12-18",
  "answers": [{"question_id": "Q1", "trip_id": "T1", "claim_id": "C1", "agency_id": "NLM", "rule_id": "rule-5621c41d1c7e", "topic": "pickup_address", "action": "use_dispatch_address", "words": "..."}],
  "questions_left_for_people": 17,
  "questions_where_rules_disagree": 0
}
```

### `daily/<agency_id>-<date>.json` and `.md`

`agency_id`, `name`, `date`, `headline`, `paid_yesterday_cents`, `claims_paid_yesterday`, `claims_denied_yesterday`, `claims_waiting_to_go`, `claims_likely_to_be_denied`, `no_warnings_because` (only when there are none to trust), `lost_money_still_collectible_cents`, `lost_money_cents_by_kind`, `do_first`, `more_tasks`, `payer_changes`, `money_on_the_way`, `rules_waiting_for_approval`, `rules_switched_off`.

Each item in `do_first` has `kind` (`deadline`, `risky_claim`, `unbilled_trip`, `underpayment`, `unworked_denial`), `trip_id`, `claim_id`, `amount_cents`, `due_on`, `what` and `do`. Deadlines in the next 14 days come first, then the most money.

`payer_changes` is a list like the one in `payer_watch.json`, and `money_on_the_way` is like `forecast.json`. Both use this agency's own claims only.

### `payer_watch.json`

`as_of`, `note` and `changes`. Each change has `agency_id` (empty: every agency together), `payer_id`, `kind` (`more_denials`, `slower_answers`, `pays_short`), `reason` (for `more_denials`, the words `likely_reason` uses), `since_about`, `rate_before`, `rate_now`, `claims_since`, `events_since`, `events_expected`, `proof`, `amount_cents`, `what` and `do`.

An event is a denial, an answer or a short payment, by kind. `proof` is a log likelihood ratio, and nothing under 9 is shown. `amount_cents` is what was denied, is still waiting or was paid short since the change.

### `forecast.json`

`agency_id` (empty: every agency together), `as_of`, `note`, `weeks` (`from`, `to`, `cents`), `total_cents`, `low_cents`, `high_cents`, `from_claims_already_sent_cents`, `from_claims_not_sent_yet_cents`, `usual_miss` (0.03 is 3%) and `past_forecasts_checked`.

It covers payments from payers only. With under 100 answered claims `weeks` is empty and `note` says so. With under 4 past forecasts to check, `usual_miss` is `null` and the range is 0.

### `monthly/<agency_id>-<month>.json` and `.md`

`agency_id`, `name`, `month`, `through`, `month_not_over`, `this_month`, `month_before`, `denials_by_reason`, `lost_money_cents_by_kind`, `lost_money_trips_by_kind`, `lost_money_still_collectible_cents`, `rules`.

`this_month` and `month_before` have `trips`, `claims_sent`, `billed_cents`, `paid_cents`, `claims_answered`, `claims_denied` and `middle_days_from_trip_to_payment`. A claim counts in the month its first answer came. A finished month never changes when later data arrives.

### `contracts/<agency_id>-<date>.json` and `.md`

`agency_id`, `name`, `from`, `to`, `note`, `payers` and `prices_set_too_low`.

Each payer has `payer_id`, `name`, `kind`, `claims_paid`, `claims_denied_first`, `allowed_cents`, `middle_days_to_pay`, `of_medicare` (1.25 is a quarter more than Medicare; `null` with too few payments), `of_medicare_low`, `of_medicare_high`, `payments_compared` and `one_percent_more_is_cents_a_year`. Each price has `base_code`, `trips`, `lost_cents` and `what`.

### `accuracy.json`

`trained_to`, `test_from`, `test_to`, `trained_on_claims`, `test_claims`, `test_denied`, `test_claims_never_answered`, `flag_at_or_above`, `no_warnings_because` (only when it raised none), `model`, `model_95_percent_range`, `simple_checklist`, `ranking_score_auc`, `checklist_ranking_score_auc`, `brier_error`, `brier_error_if_always_guessing_the_average`, `caught_denials_with_the_right_reason`, `predicted_against_actual`, `by_agency`, `by_payer`, `words`.

`model`, `simple_checklist` and each agency and payer hold `flagged`, `denials_caught`, `share_of_flags_that_were_right` and `share_of_denials_caught`. Each row of `predicted_against_actual` has `from`, `to`, `claims`, `average_predicted` and `actually_denied`.

`model_95_percent_range` is low and high for how often a flag is right, then low and high for the share of denials caught. When `no_warnings_because` is there, `share_of_flags_that_were_right` is 0 because there were no flags, not because they were wrong. Show `words` instead.

## Rules

A rule can only ever be one of these:

| Topic | Actions |
|---|---|
| `authorization` | `request_late_authorization`, `call_facility`, `send_without_authorization` |
| `coverage` | `check_eligibility_again`, `bill_other_payer_first`, `send_as_is` |
| `document` | `attach_run_report`, `send_without_report` |
| `pickup_address` | `use_dispatch_address`, `ask_crew`, `send_as_is` |

**Signatures, medical necessity, level of service, write-offs and refunds are not on the list, so they can never become rules.** A rule cannot even look at them, and a trip with a missing signature or certification always goes to a person. The list is in `rules.go`, and anything new is blocked until someone adds it there.

**Proposed** when one agency's billers gave the same answer at least 20 times and at least 90% of the time, and the newest quarter of decisions, kept aside, agrees. Decisions made by rules are never counted.

**Withheld** when billers agree but a third or more of those claims were denied or too late. It is shown and cannot be approved.

**On** only after `approve` with a person's name. The ID is made from what the rule does, so an edited rule loses its approval and the file is refused. The name is typed in, not checked, so your software must make sure who is signed in.

**Off** by itself when either of these happens:

- more of its claims are denied within 30 days of sending, or miss the filing limit, than before the rule, by more than luck explains (at least 8 answered claims, 5% test)
- people undo it 3 times or more, and at least 1 time in 10

It then needs a new approval. In tests, when denials rose from 8% to 35%, it switched off 19 times in 20 after 40 uses. With no change it never switched off in 20 tries. A small rise takes much longer to notice, and every rise takes about a month, because payers need time to answer.
