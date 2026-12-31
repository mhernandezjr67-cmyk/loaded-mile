package pays

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// LienView says whether a lien for an ambulance is possible, for how much, and why not.
type LienView struct {
	Allowed bool     `json:"allowed"`
	Cents   int64    `json:"amount_cents"`
	County  string   `json:"county"`
	Trips   []int    `json:"-"` // the trips it is for
	Why     []string `json:"why"`
	Ask     []string `json:"ask"` // fields that are missing
	Laws    []Law    `json:"laws"`
}

// County writes a county's name one way: "bell county" becomes "Bell".
func County(s string) string {
	l := strings.Fields(strings.ToLower(s))
	if n := len(l); n > 1 && l[n-1] == "county" {
		l = l[:n-1]
	}
	for i, w := range l {
		_, n := utf8.DecodeRuneInString(w)
		l[i] = strings.ToUpper(w[:n]) + w[n:]
	}
	return strings.Join(l, " ")
}

// within72 says whether care began within 72 hours of the accident: yes, no or ask.
func within72(a *Accident, t *Trip) string {
	d := int(day(t.ServiceDate).Sub(day(a.Date)).Hours() / 24)
	switch {
	case a.Date == "":
		return "ask"
	case d < 0 || d > 3:
		return "no"
	case d < 3:
		return "yes"
	}
	x, err := time.Parse("15:04", a.Time)
	y, err2 := time.Parse("15:04", t.ServiceTime)
	if err != nil || err2 != nil {
		return "ask"
	}
	if y.After(x) {
		return "no"
	}
	return "yes"
}

// Lien looks at every trip of one patient after one accident together, because the law's limit counts for them together.
func Lien(a *Accident, trips []*Trip, c *Case, today string) LienView {
	v := LienView{Why: []string{}, Ask: []string{}, Laws: []Law{LienWho, LienOn, LienAmount, LienSecure}}
	no := func(s string) {
		if !slices.Contains(v.Why, s) {
			v.Why = append(v.Why, s)
		}
	}
	ask := func(f string) {
		if !slices.Contains(v.Ask, f) {
			v.Ask = append(v.Ask, f)
		}
	}
	switch {
	case a.Happened == "no" || c.CalledOff || a.Private:
		no("This is not an accident somebody else has to pay for.")
		return v
	case a.Fault == "":
		ask("fault")
	case a.Fault != "other":
		no("A lien needs somebody else at fault.")
	}
	if a.Kind == "assault" {
		no("A lien needs carelessness by somebody else, and this was done on purpose.")
	}
	if a.SettledOn != "" {
		no("The patient has been paid already. The lien had to be filed before that.")
	}
	for i, t := range trips {
		if t.OpenCents <= 0 {
			continue
		}
		if a.AtWork == "yes" && a.Comp.Has != "no" {
			if wc := t.bill("workers_comp"); wc == nil || wc.Status != "denied" || wc.Reason != "not_work" && wc.Reason != "no_coverage" {
				no("Workers' compensation pays, and a lien does not reach that.")
				continue
			}
		}
		own := t.bill("health")
		switch {
		case t.Health.plan() && (own == nil || own.Status != "denied"):
			no("The patient's health plan pays us directly, so there is nothing for a lien.")
			continue
		case t.Health.Kind != "none" && own != nil && (own.Status == "sent" || own.Status == "paid"):
			no("The patient's own coverage has the bill.")
			continue
		case Decide(a, t, c, today).State == "health":
			no("The patient's own coverage gets the bill now, so there is no claim against the other side.")
			continue
		}
		if t.State != "" && t.State != "TX" {
			no("The care was given outside Texas. That state's rules are not in this program.")
			continue
		}
		county := County(t.County)
		if county == "" {
			ask("county")
			continue
		}
		if slices.Contains(bigCounties, strings.ToLower(county)) {
			no("Texas gives ambulances no lien in a county with more than 800,000 people.")
			if !slices.Contains(v.Laws, Population) {
				v.Laws = append(v.Laws, Population)
			}
			continue
		}
		switch within72(a, t) {
		case "no":
			no("A lien is only for care within 72 hours of the accident.")
			continue
		case "ask":
			if a.Date == "" {
				ask("date")
			} else {
				ask("time")
			}
			continue
		}
		if v.County != "" && v.County != county {
			no("Another trip was in another county. One lien is filed in one county, where the first care was given.")
			continue
		}
		v.County = county
		v.Cents += min(t.OpenCents, t.ChargeCents)
		v.Trips = append(v.Trips, i)
	}
	v.Cents = min(v.Cents, LienCap)
	blocked := a.Fault != "" && a.Fault != "other" || a.Kind == "assault" || a.SettledOn != ""
	v.Allowed = a.Fault == "other" && !blocked && v.Cents > 0 && len(v.Ask) == 0
	if blocked {
		v.Cents, v.County, v.Trips, v.Ask = 0, "", nil, []string{}
	}
	return v
}
