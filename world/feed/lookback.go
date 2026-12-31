package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"loadedmile/world"
)

// lookScore is what the checkup part found in a careless office's old claim
// and payment files, against what really became of every ride.
type lookScore struct {
	Agencies  int     `json:"agency_years"`
	Files     int     `json:"files"`
	Rides     int     `json:"rides_in_them"`
	Lost      int     `json:"rides_an_insurer_still_owed_for"`
	LostCents int64   `json:"what_insurers_still_owed_cents"`
	Found     int     `json:"of_those_rides_named"`
	FoundOwed int64   `json:"still_owed_on_the_named_rides_cents"`
	Says      int64   `json:"what_it_says_was_missed_cents"`
	Hidden    int     `json:"of_those_not_named_the_files_hold_no_sign"`
	Contract  int     `json:"of_those_not_named_only_a_plans_contract_shows_it"`
	Late      int     `json:"of_those_not_named_it_is_too_late_for"`
	LateSay   int     `json:"rides_it_says_it_is_too_late_for"`
	Missed    int     `json:"of_those_not_named_the_files_show_it"`
	NoFile    int     `json:"rides_named_whose_payment_file_is_not_in_the_folder"`
	Rightly   int     `json:"rides_named_that_an_insurer_refused_rightly"`
	False     int     `json:"rides_named_that_lack_nothing"`
	FalseSay  int64   `json:"what_it_says_was_missed_on_those_cents"`
	Twice     int     `json:"rides_paid_too_much"`
	TwiceHit  int     `json:"of_those_named"`
	TwiceNot  int     `json:"rides_it_calls_paid_twice_that_are_not"`
	Kinds     []Count `json:"what_it_named"`
	Wrong     []Count `json:"wrong"`
}

// lookBack lets checkup read each agency's folder of old files.
func lookBack(ctx context.Context, repo, work string, w *world.World) (*lookScore, error) {
	dir := filepath.Join(work, "checkup")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	bin := filepath.Join(dir, "checkup")
	if out, err := command(filepath.Join(repo, "checkup"), nil, "go", "build", "-o", bin, "."); err != nil {
		return nil, fmt.Errorf("the checkup part does not build: %s", lastLines(out, 3))
	}
	s, kinds, wrong := &lookScore{}, newList(), newList()
	for _, a := range w.Agencies {
		o := w.Careless(a.AgencyID)
		in, out := filepath.Join(dir, a.AgencyID), filepath.Join(dir, a.AgencyID+"-out")
		if err := os.MkdirAll(in, 0o700); err != nil {
			return nil, err
		}
		for _, f := range append(append([]world.File{}, o.Claims...), o.Pays...) {
			if err := put(filepath.Join(in, f.Name), []byte(f.Body)); err != nil {
				return nil, err
			}
			s.Files++
		}
		if said, err := commandContext(ctx, dir, nil, bin, "look", "-agency", a.Name, "-today", o.Until, "-out", out, in); err != nil {
			wrong.add("it would not look: "+plainReason(lastLines(said, 1)), a.AgencyID)
			continue
		}
		s.Agencies++
		raw, err := os.ReadFile(filepath.Join(out, "report.json"))
		if err != nil {
			return nil, err
		}
		var r struct {
			Missed struct{ Cents int64 } `json:"missed"`
			Late   struct{ Rides int }   `json:"late"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		s.Says += r.Missed.Cents
		s.LateSay += r.Late.Rides
		f, err := os.Open(filepath.Join(out, "list.csv"))
		if err != nil {
			return nil, err
		}
		rows, err := csv.NewReader(f).ReadAll()
		f.Close()
		if err != nil {
			return nil, err
		}
		text := strings.Builder{}
		for _, f := range o.Pays {
			text.WriteString(f.Body)
		}
		pays := text.String()
		worth, number := map[*world.Trip]int64{}, map[*world.Trip]string{}
		lost, twice := map[*world.Trip]string{}, map[*world.Trip]bool{}
		for _, x := range rows[1:] {
			b := o.Bills[x[1]]
			if b == nil {
				wrong.add("a claim number nobody sent", a.AgencyID+": "+x[1])
				continue
			}
			kinds.add(x[0], b.Trip.TripID)
			if strings.HasPrefix(x[0], "Paid twice") {
				twice[b.Trip] = true
			} else if lost[b.Trip] == "" {
				lost[b.Trip], number[b.Trip] = x[0], x[1]
				worth[b.Trip], _ = dollarsIn(x[5])
			}
		}
		for _, r := range o.Rides {
			if len(r.Bills) == 0 {
				continue // it never left the drawer, so no file knows it
			}
			s.Rides++
			owed, over, all := int64(0), int64(0), int64(0)
			for p, due := range r.Due {
				all += due
				owed += max(0, due-r.Got[p])
				over += max(0, r.Got[p]-due)
			}
			last, sent := r.Bills[len(r.Bills)-1], map[string]bool{}
			for _, b := range r.Bills {
				sent[b.PayerID] = true
			}
			id := r.Trip.TripID
			if over > 100 {
				if s.Twice++; twice[r.Trip] {
					s.TwiceHit++
				} else {
					wrong.add("paid too much and not named", fmt.Sprintf("%s: %s", id, dollars(over)))
				}
			} else if twice[r.Trip] {
				s.TwiceNot++
				wrong.add("called paid twice and it is not", id)
			}
			switch what := lost[r.Trip]; {
			case strings.HasPrefix(what, "Too new"):
			case what != "" && all == 0: // the files can not tell a right refusal from a wrong one
				s.Rightly++
			case what != "" && owed == 0 && !strings.Contains(pays, "*"+number[r.Trip]+"*"):
				s.NoFile++
			case what != "" && owed == 0:
				s.False++
				s.FalseSay += worth[r.Trip]
				wrong.add("named, and nothing is missing: "+what, id)
			case owed == 0 || world.DaysBetween(last.SentOn, o.Until) < 75: // too new to judge
			case what != "":
				s.Lost++
				s.Found++
				s.LostCents += owed
				s.FoundOwed += owed
			default:
				s.Lost++
				s.LostCents += owed
				short := r.Got[r.Bills[0].PayerID] > 0 && r.Trip.Covers[0].Payer.Kind != "medicare" && sent[r.Bills[len(r.Bills)-1].PayerID]
				unsent := int64(0)
				for p, due := range r.Due {
					if !sent[p] {
						unsent += due - r.Got[p]
					}
				}
				if unsent == owed { // a second insurer that no claim ever went to
					s.Hidden++
				} else if p := r.Trip.Covers[0].Payer; r.Got[p.PayerID] == 0 && p.FilingDays > 0 && (world.DaysBetween(r.Trip.Date, r.Bills[0].SentOn) > p.FilingDays || p.Texas() && world.DaysBetween(r.Trip.Date, o.Until) > p.FilingDays) { // the claim itself came too late
					s.Late++
				} else if k := r.Trip.Covers[0].Payer.Kind; (k == "medicare" || r.Trip.Covers[0].Payer.Texas()) && r.Got[r.Bills[0].PayerID] == 0 && world.DaysBetween(r.Bills[0].SentOn, o.Until) > 135 { // the list holds only what can still be won
					s.Late++
				} else if short {
					s.Contract++
				} else {
					s.Missed++
					wrong.add("lost and not named", fmt.Sprintf("%s: %s of %v, got %v", id, dollars(owed), r.Due, r.Got))
				}
			}
		}
	}
	s.Kinds, s.Wrong = kinds.list(), wrong.list()
	return s, nil
}

// dollarsIn reads an amount such as 1,234.50.
func dollarsIn(v string) (int64, error) {
	var whole, part int64
	_, err := fmt.Sscanf(strings.ReplaceAll(v, ",", ""), "%d.%d", &whole, &part)
	return whole*100 + part, err
}
