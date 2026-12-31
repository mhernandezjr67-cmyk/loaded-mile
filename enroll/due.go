package enroll

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// Due is one thing to do, and what happens otherwise.
type Due struct {
	What      string `json:"what"`
	About     string `json:"about"`
	DueDate   string `json:"due_date,omitempty"`
	DaysLeft  int    `json:"days_left"`
	OpensDate string `json:"opens_date,omitempty"`
	Level     string `json:"level"`
	Do        string `json:"do"`
	Otherwise string `json:"otherwise"`
}

// Deadlines lists what must be done, the most pressing first.
func (r *Record) Deadlines(asOf string) []Due {
	list := []Due{}
	add := func(d Due) {
		if d.DueDate == "" {
			d.Level = "now"
		} else {
			d.DaysLeft = between(asOf, d.DueDate)
			switch {
			case d.DaysLeft < 0:
				d.Level = "late"
			case d.DaysLeft <= 30:
				d.Level = "now"
			case d.DaysLeft <= 90:
				d.Level = "soon"
			case d.DaysLeft <= 210:
				d.Level = "later"
			default:
				return
			}
			if d.Level != "late" && asOf < d.OpensDate {
				return
			}
		}
		list = append(list, d)
	}

	for _, l := range r.Licenses {
		next := slices.ContainsFunc(r.Licenses, func(o License) bool {
			return o.LicenseID != l.LicenseID && o.Kind == l.Kind && o.State == l.State && o.VehicleID == l.VehicleID && o.To > l.To && (l.Kind != "other" && l.Kind != "agreement")
		})
		for _, s := range l.Suspended {
			if inside(asOf, s.From, s.To) && inside(asOf, l.From, l.To) {
				add(Due{What: "license_suspended", About: l.LicenseID, Do: "Take no trips on this license, and bring in compliance.", Otherwise: "Trips made while it is suspended cannot be billed."})
			}
		}
		if next {
			continue
		}
		if l.RenewalFiled == "" && l.Kind == "ems_provider" && l.State == "TX" && asOf <= l.To {
			add(Due{What: "license_renewal", About: l.LicenseID, DueDate: plus(l.To, -90),
				Do:        "Send Texas the full renewal application and fee.",
				Otherwise: "Texas wants it 90 days before the license runs out, and charges more after that."})
		}
		do := "Renew it, and record the new license when it comes."
		if l.RenewalFiled != "" {
			do = "The renewal was filed on " + l.RenewalFiled + ". Get the answer and record the new license."
		}
		lost := "Trips after that day cannot be billed."
		switch {
		case l.Kind == "lab_waiver":
			lost = "The crews may not run blood sugar tests after that day."
		case l.Kind == "other":
			lost = "Ask the person who recorded it."
		case l.Kind == "ems_provider" && l.State == "TX":
			lost = "After that day Texas lets the agency run no trips, and it must apply as a new provider."
		}
		add(Due{What: "license_expiry", About: l.LicenseID, DueDate: l.To, Do: do, Otherwise: lost})
	}

	for _, p := range r.Payers {
		if p.Enrollment == "required" {
			r.enrollmentWork(p, asOf, add)
		}
		if p.Enrollment == "required" && p.ApprovedDate == "" {
			continue // nothing to sign up for yet
		}
		if p.DirectDeposit == "off" {
			add(Due{What: "direct_deposit", About: p.PayerID, Do: "Sign up for direct deposit.", Otherwise: "Money comes by paper check, late. Medicare pays no other way."})
		}
		if p.ElectronicPayments == "off" {
			add(Due{What: "electronic_payment_files", About: p.PayerID, Do: "Sign up for payment files (835).", Otherwise: "Payments must be typed in by hand from paper."})
		}
	}

	for _, c := range r.Changes {
		if c.Reported != "" {
			continue
		}
		add(Due{What: "report_change", About: c.ChangeID, DueDate: plus(c.Date, changeKinds[c.Kind]),
			Do:        "Tell Medicare about this change (" + strings.ReplaceAll(c.Kind, "_", " ") + ").",
			Otherwise: "Medicare can shut the agency out, back to the day it should have been told."})
	}

	slices.SortStableFunc(list, func(a, b Due) int {
		rank := map[string]int{"late": 0, "now": 1, "soon": 2, "later": 3}
		return cmp.Or(cmp.Compare(rank[a.Level], rank[b.Level]), cmp.Compare(a.DueDate, b.DueDate), cmp.Compare(a.What, b.What), cmp.Compare(a.About, b.About))
	})
	return list
}

func (r *Record) enrollmentWork(p Payer, asOf string, add func(Due)) {
	if p.ApprovedDate == "" {
		if p.FiledDate == "" {
			add(Due{What: "apply", About: p.PayerID, Do: "Send the application.", Otherwise: "Nothing can be billed to this payer. With Medicare each day of waiting can cost a day of trips."})
		}
		return
	}
	for _, g := range p.Gaps {
		if !inside(asOf, g.From, g.To) {
			continue
		}
		switch g.Kind {
		case "deactivated":
			add(Due{What: "reactivate", About: p.PayerID, Do: "Send the application to be switched on again today.", Otherwise: "Every trip until the payer receives it goes unpaid for good."})
		case "stayed":
			// Medicare may set fewer than 60 days; the notice says. This is the last it can be.
			add(Due{What: "end_pause", About: p.PayerID, DueDate: plus(g.From, 59), Do: "Fix what the notice asks for. The notice may give fewer than the 60 days shown here.", Otherwise: "Trips made during the pause are lost."})
		case "revoked":
			if p.Kind == "medicare" && asOf <= plus(g.From, 60) {
				add(Due{What: "last_claims", About: p.PayerID, DueDate: plus(g.From, 60), Do: "Send every claim from before the revocation.", Otherwise: "Medicare takes them for 60 days only."})
			}
		}
	}
	if p.RevalidationDue != "" && (p.RevalidationFiled == "") {
		opens := ""
		switch p.Kind {
		case "medicare":
			t, _ := day(p.RevalidationDue)
			m := time.Date(t.Year(), t.Month()-7, 1, 0, 0, 0, 0, time.UTC)
			opens = m.AddDate(0, 0, min(t.Day(), m.AddDate(0, 1, -1).Day())-1).Format(time.DateOnly)
		case "texas_medicaid":
			opens = plus(p.RevalidationDue, -180)
		}
		add(Due{What: "revalidation", About: p.PayerID, DueDate: p.RevalidationDue, OpensDate: opens,
			Do: "Renew the enrollment.", Otherwise: "The payer can stop paying and shut the agency out. The days in between are not paid."})
	}
}
