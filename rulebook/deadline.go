package rulebook

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// federalHoliday reports whether offices are closed for a holiday set by law.
func federalHoliday(r *Rule, d Date) bool {
	t := d.time()
	for _, day := range param[[]string](r, "fixed") {
		for _, year := range []int{t.Year(), t.Year() + 1} {
			h := Date(fmt.Sprintf("%d-%s", year, day)).time()
			switch h.Weekday() {
			case time.Saturday:
				h = h.AddDate(0, 0, -1)
			case time.Sunday:
				h = h.AddDate(0, 0, 1)
			}
			if h.Equal(t) {
				return true
			}
		}
	}
	for _, f := range param[[]string](r, "floating") { // "01 mon 3" or "05 mon last"
		part := strings.Fields(f)
		if len(part) != 3 || fmt.Sprintf("%02d", t.Month()) != part[0] || strings.ToLower(t.Weekday().String()[:3]) != part[1] {
			continue
		}
		if part[2] == "last" {
			if t.AddDate(0, 0, 7).Month() != t.Month() {
				return true
			}
		} else if n, _ := strconv.Atoi(part[2]); (t.Day()-1)/7+1 == n {
			return true
		}
	}
	return false
}

func (x *asker) nextWorkday(d Date) Date {
	for {
		r := x.useOn("medicare.deadline.holidays", d)
		if !d.weekend() && !federalHoliday(r, d) {
			return d
		}
		d = d.AddDays(1)
	}
}

func (x *asker) addWorkdays(d Date, n int) Date {
	for ; n > 0; n-- {
		d = x.nextWorkday(d.AddDays(1))
	}
	return d
}

func (x *asker) medicareFiling() {
	r := x.use("medicare.deadline.filing")
	// Stopping at the end of February gives February 28 for a February 29 trip,
	// which is what the manual requires.
	due := x.q.TripDate.addMonths(12 * param[int](r, "years"))
	x.due(due, x.nextWorkday(due), "trip_date")
}

// due records a deadline and compares it with the day the claim or appeal goes out.
func (x *asker) due(counted, moved Date, from string) {
	x.a.Result["due"], x.a.Result["counted_from"] = moved, from
	if moved != counted {
		x.say(string(counted) + " is not a workday, so the deadline moves to " + string(moved) + ".")
	}
	if s := x.t.SubmitDate; s != "" {
		x.a.Result["in_time"] = s <= moved
		if s > moved {
			x.person("The deadline has passed. A person must look for an exception.")
		}
	}
}

func (x *asker) medicareAppeal() {
	t := x.t
	levels := []string{"redetermination", "reconsideration", "alj_hearing", "council", "court"}
	x.need(t.AppealLevel != "", "appeal_level")
	x.need(t.NoticeDate != "" || t.ReceivedDate != "", "notice_date")
	x.halt()
	if !has(levels, t.AppealLevel) {
		x.refuse("appeal_level must be one of: " + strings.Join(levels, ", ") + ".")
	}
	r := x.use("medicare.deadline." + t.AppealLevel)
	got, from := t.ReceivedDate, "received_date"
	if got == "" {
		got, from = t.NoticeDate.AddDays(param[int](r, "receipt_days")), "notice_date"
		x.say(fmt.Sprintf("Medicare presumes the notice arrives %d days after its date.", param[int](r, "receipt_days")))
	}
	due := got.AddDays(param[int](r, "days"))
	x.due(due, due, from)
	x.say("The appeal must arrive by this date. It is not moved for weekends or holidays because the regulation does not say so.")
	name := map[string]string{"alj_hearing": "alj_cents", "court": "court_cents"}[t.AppealLevel]
	if name == "" {
		return
	}
	x.need(t.SubmitDate != "", "submit_date")
	x.need(t.AmountInDispute > 0, "amount_in_dispute_cents")
	x.halt()
	least := param[int64](x.useOn("medicare.deadline.minimums", t.SubmitDate), name)
	x.a.Result["minimum_cents"], x.a.Result["enough_in_dispute"] = least, t.AmountInDispute >= least
	if t.AmountInDispute < least {
		x.person("The amount in dispute is below " + show(least) + ". A person may be able to join claims together.")
	}
}

// texasMove applies TMHP's own weekend and holiday list. Where no list is
// recorded for a year the date is left alone, so it can only be too early.
func (x *asker) texasMove(d Date) Date {
	for {
		r := x.b.find("texas_medicaid.deadline.holidays", d)
		if r == nil || r.Status != Verified {
			x.a.Result["may_be_later"] = true
			x.say("TMHP's holiday list for " + string(d[:4]) + " is not recorded, so the date shown is not moved and may be a little early.")
			return d
		}
		x.cite(r)
		if !d.weekend() && !hasDate(param[[]Date](r, "dates"), d) {
			return d
		}
		d = d.AddDays(1)
	}
}

func (x *asker) texasNextBusinessDay(d Date) Date { return x.texasMove(d) }

func hasDate(list []Date, d Date) bool {
	for _, v := range list {
		if v == d {
			return true
		}
	}
	return false
}

func (x *asker) texasFiling() {
	t := x.t
	x.need(t.OutOfStateProvider != nil, "out_of_state_provider")
	x.halt()
	base := x.use("texas_medicaid.deadline.filing")
	limit := x.q.TripDate.AddDays(param[int](base, "federal_days"))
	given := 0
	for _, d := range []Date{t.MedicareDecision, t.OtherPayerDecision, t.EligibilityAdded} {
		if d != "" {
			given++
		}
	}
	if given > 1 || given == 1 && yes(t.OutOfStateProvider) {
		x.person("More than one special deadline could apply. A person must choose.")
		panic(stop{})
	}
	due, from := x.q.TripDate.AddDays(param[int](base, "days")), "trip_date"
	switch {
	case yes(t.OutOfStateProvider):
		due = x.q.TripDate.AddDays(param[int](x.use("texas_medicaid.deadline.out_of_state"), "days"))
	case t.MedicareDecision != "":
		due, from = t.MedicareDecision.AddDays(param[int](x.use("texas_medicaid.deadline.after_medicare"), "days")), "medicare_decision_date"
	case t.OtherPayerDecision != "":
		due, from = t.OtherPayerDecision.AddDays(param[int](x.use("texas_medicaid.deadline.after_other"), "days")), "other_payer_decision_date"
	case t.EligibilityAdded != "":
		due, from = t.EligibilityAdded.AddDays(param[int](x.use("texas_medicaid.deadline.added_later"), "days")), "eligibility_added_date"
	}
	moved := x.texasMove(due)
	if moved > limit {
		due, moved = limit, limit
		x.say("The 365-day federal limit comes first.")
	}
	x.due(due, moved, from)
	x.say("TMHP must have the claim by this date.")
}

func (x *asker) texasAppeal() {
	t := x.t
	x.need(t.AppealLevel != "", "appeal_level")
	x.need(t.NoticeDate != "", "notice_date")
	x.halt()
	switch t.AppealLevel {
	case "appeal":
		due := t.NoticeDate.AddDays(param[int](x.use("texas_medicaid.deadline.appeal"), "days"))
		x.due(due, x.texasMove(due), "notice_date")
	case "second_appeal":
		r := x.use("texas_medicaid.deadline.second_appeal")
		due := t.NoticeDate.AddDays(param[int](r, "days"))
		if last := x.q.TripDate.addMonths(param[int](r, "months_from_trip")); last < due {
			due = last
			x.say(fmt.Sprintf("HHSC reviews appeals only within %d months of the trip, and that comes first.", param[int](r, "months_from_trip")))
		}
		x.due(due, due, "notice_date")
	default:
		x.refuse("appeal_level must be appeal or second_appeal.")
	}
}
