package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"loadedmile/world"
)

// freeScore is what became of patients who asked for help with a bill, and
// whether the report to the state (supplement) counts their free care right.
type freeScore struct {
	Asked      int     `json:"patients_who_asked_for_help"`
	Given      int     `json:"trips_with_free_care"`
	Cents      int64   `json:"free_care_cents"`
	Lifted     int     `json:"free_care_ended_because_the_state_insured_them_later"`
	Plans      int     `json:"patients_who_pay_month_by_month"`
	PaidPlans  int     `json:"plans_paid_to_the_end"`
	EndedPlans int     `json:"plans_that_ended_because_nothing_was_owed_any_more"`
	Reports    int     `json:"reports_to_the_state"`
	Numbers    int     `json:"numbers_compared"`
	Right      int     `json:"numbers_right"`
	Wrong      []Count `json:"wrong"`
	Findings   []Count `json:"what_the_report_asks_about"`
}

// needy is the evening on which patients who can not pay ask for help, on the
// website their letter names.
func (j *joined) needy(ctx context.Context) error {
	for _, t := range j.trips {
		n, code := j.need[t.TripID], j.codes[t.TripID]
		if n == nil || j.person[t.Patient] != nil || code[0] == "" || j.pleaded[t.TripID] || j.told[t.TripID] || j.day < world.AddDays(j.letterOn[t.TripID], n.Days) {
			continue
		}
		j.pleaded[t.TripID] = true
		at, _, err := j.visit(ctx, code[0], code[1])
		if err != nil {
			return fmt.Errorf("trip %s: %w", t.TripID, err)
		}
		where, err := at("/bill/help", url.Values{"people": {fmt.Sprint(n.Household)}, "income": {fmt.Sprint(n.Income / 100)}, "story": {"I can not pay this."}})
		if err != nil {
			return err
		}
		if strings.HasPrefix(where, "/bill?done=") {
			j.r.Free.Asked++
		} else {
			j.odd["the patients' website did not take a request for help"] = t.TripID + " " + where
		}
	}
	return nil
}

// plead is the office's answer to a request for help.
func (j *joined) plead(k jobItem, t *world.Trip) (string, *reply) {
	n := j.need[t.TripID]
	if n == nil {
		return "", nil
	}
	if k.Detail.Poverty != n.Poverty() || k.Detail.Household != n.Household {
		j.odd["the program works out another share of the poverty guideline"] = fmt.Sprintf("%s: %d percent for %d people, and it is %d", t.TripID, k.Detail.Poverty, k.Detail.Household, n.Poverty())
	}
	off := n.Forgiven(j.owing[t.TripID]) // the list of work does not say how much it is about
	if off == 0 {
		return "biller", &reply{Action: "answer", Words: "Your income is over our limit. We can offer you a payment plan."}
	}
	if j.free[t.TripID] == 0 {
		j.r.Free.Given++
	}
	j.free[t.TripID] += off
	j.r.Free.Cents += off
	return "biller", &reply{Action: "write_off", Words: fmt.Sprintf("The home earns %d percent of the poverty guideline. Our policy covers up to 300.", n.Poverty()), Fields: map[string]string{"cents": fmt.Sprint(off)}}
}

// payment is one part of a bill paid month by month.
type payment struct {
	on    string
	cents int64
}

// startPlan lets one in five of those who pay ask to pay in three parts. The
// program asks for them 30 days after, and then every month.
func (j *joined) startPlan(ctx context.Context, t *world.Trip, code, birth string, pay, balance int64) (bool, error) {
	if pay != balance || balance < 15_000 || j.paid[t.TripID] > 0 || !world.Roll(j.w.Seed, "payment plan", t.TripID).Chance(2000) {
		return false, nil
	}
	at, _, err := j.visit(ctx, code, birth)
	if err != nil {
		return false, err
	}
	where, err := at("/bill/plan", url.Values{"months": {"3"}})
	if err != nil {
		return false, err
	}
	if !strings.HasPrefix(where, "/bill?done=") {
		j.odd["the patients' website did not take a payment plan"] = t.TripID + " " + where
		return false, nil
	}
	j.r.Free.Plans, j.until = j.r.Free.Plans+1, max(j.until, world.AddDays(j.day, 95))
	each := (balance + 2) / 3
	for i, cents := range []int64{each, each, balance - 2*each} {
		j.plans[t.TripID] = append(j.plans[t.TripID], payment{world.AddDays(j.day, 30+31*i), cents})
	}
	return true, nil
}

// payPlans is the evening on which patients pay the parts that are due.
func (j *joined) payPlans(ctx context.Context) error {
	for _, t := range j.trips {
		for i, p := range j.plans[t.TripID] {
			if p.on != j.day || p.cents <= 0 {
				continue
			}
			code := j.codes[t.TripID]
			var no *notTaken
			if err := j.card(ctx, fmt.Sprintf("plan-%s-%s-%d", t.TripID, j.day, i), code[0], code[1], p.cents); errors.As(err, &no) {
				delete(j.plans, t.TripID) // the payer took its money back meanwhile, and nothing is owed any more
				j.r.Free.EndedPlans++
				break
			} else if err != nil {
				return fmt.Errorf("trip %s, part %d of a plan: %w", t.TripID, i+1, err)
			}
			j.paid[t.TripID] += p.cents
			j.books.cards[t.Agency.AgencyID+"|"+j.day[:7]] += p.cents
			if i == 2 {
				j.r.Free.PaidPlans++
			}
		}
	}
	return nil
}

// report has the supplement part write a government agency's report to the state
// from the program's own books, and holds it against the truth.
func (j *joined) reportToState(ctx context.Context, repo, dir, setup string, env []string) error {
	at := filepath.Join(dir, "supplement")
	if err := os.MkdirAll(at, 0o700); err != nil {
		return err
	}
	pull, report := filepath.Join(at, "pull"), filepath.Join(at, "supplement")
	for bin, from := range map[string]string{pull: "./cmd/pull", report: "./cmd/supplement"} {
		if out, err := command(filepath.Join(repo, "supplement"), nil, "go", "build", "-o", bin, from); err != nil {
			return fmt.Errorf("the supplement part does not build: %s", lastLines(out, 3))
		}
	}
	year, end := j.r.From[:4], j.r.From[:4]+"-09-30" // the state's year ends in September
	if j.r.From > end {
		year = world.AddDays(end, 200)[:4]
		end = year + "-09-30"
	}
	wrong, asks := newList(), newList()
	for _, id := range j.r.Agencies {
		book, out := filepath.Join(at, id+".json"), filepath.Join(at, id)
		if o, err := commandContext(ctx, at, env, pull, "-agency", id, "-year", year, "-setup", setup, "-agency-file", filepath.Join(repo, "supplement", "cmd", "pull", "agency.example.json"), "-out", book); err != nil {
			wrong.add("it could not read the books: "+plainReason(lastLines(o, 1)), id)
			continue
		}
		if o, err := commandContext(ctx, at, env, report, "report", "-in", book, "-out", out); err != nil {
			wrong.add("no report: "+plainReason(lastLines(o, 1)), id)
			continue
		}
		b, err := os.ReadFile(filepath.Join(out, "report.json"))
		if err != nil {
			return err
		}
		var r struct {
			Charges []struct {
				Key   string `json:"key"`
				Cents int64  `json:"cents"`
			} `json:"charges"`
			Findings []struct {
				About, Check, Level, What string
			} `json:"findings"`
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return err
		}
		j.r.Free.Reports++
		got := map[string]int64{}
		for _, c := range r.Charges {
			got[c.Key] = c.Cents
		}
		var free, paid int64
		for _, t := range j.trips {
			if t.Agency.AgencyID == id && j.free[t.TripID] > 0 && len(t.Covers) == 0 && j.freeOn[t.TripID] <= end {
				free += j.free[t.TripID]
				paid += j.paid[t.TripID] + j.back[t.TripID] - j.refunded(t)
			}
		}
		for what, want := range map[string]int64{"uninsured_charity": free, "charity_payments": paid} {
			j.r.Free.Numbers++
			if got[what] == want {
				j.r.Free.Right++
			} else {
				wrong.add(what, fmt.Sprintf("%s: report %s, truth %s", id, dollars(got[what]), dollars(want)))
			}
		}
		for _, f := range r.Findings {
			if t := j.byID[f.About]; t != nil {
				asks.add(f.Level+": "+f.Check, f.About)
				if f.Level == "left_out" && j.free[f.About] > 0 && len(t.Covers) == 0 && j.freeOn[f.About] <= end {
					wrong.add("free care left out: "+f.Check, f.About+": "+f.What)
				}
			}
		}
	}
	j.r.Free.Wrong, j.r.Free.Findings = wrong.list(), asks.list()
	return nil
}
