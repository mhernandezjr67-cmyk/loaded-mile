package store

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Leaving is what is agreed about an agency that ends its contract.
type Leaving struct {
	LastRide    string `json:"last_ride_on"`   // rides after this day are billed by somebody else
	FinishUntil string `json:"finish_until"`   // until when we go on with the claims that are open; empty when the next one does
	Next        string `json:"next_biller"`    // who bills after us
	Payers      string `json:"payers_told_on"` // the agency told the insurers where payments go now
	Reason      string `json:"reason"`         // for our own list
	GivenOn     string `json:"given_on"`       // the last package went out
	GivenTo     string `json:"given_to"`       //
	ReceivedOn  string `json:"received_on"`    // they wrote that they can open it
	Kept        string `json:"kept"`           // what we have to keep, and why
	DestroyedOn string `json:"destroyed_on"`   // everything else was destroyed
	DestroyedBy string `json:"destroyed_by"`   //
	How         string `json:"destroyed_how"`  //
	CalledOff   bool   `json:"called_off"`     // they stay after all
}

// Task is something to do, with its last day when it has one.
type Task struct {
	Code string `json:"code"`
	Text string `json:"text"`
	By   string `json:"by,omitempty"`
	Late bool   `json:"late"`
	Done bool   `json:"done"`
	Cite string `json:"cite,omitempty"`
}

func refuse(s string, a ...any) error { return Problem{400, "refused", fmt.Sprintf(s, a...)} }

// Check refuses what can not be.
func (l *Leaving) Check() error {
	for _, x := range []struct {
		what string
		day  *string
	}{{"last_ride_on", &l.LastRide}, {"finish_until", &l.FinishUntil}, {"payers_told_on", &l.Payers}, {"given_on", &l.GivenOn}, {"received_on", &l.ReceivedOn}, {"destroyed_on", &l.DestroyedOn}} {
		*x.day = strings.TrimSpace(*x.day)
		if _, err := time.Parse(time.DateOnly, *x.day); err != nil && *x.day != "" {
			return refuse("%s has to be a day such as 2027-03-31.", x.what)
		}
	}
	for _, x := range []*string{&l.Next, &l.Reason, &l.GivenTo, &l.Kept, &l.DestroyedBy, &l.How} {
		*x = strings.TrimSpace(*x)
		if !utf8.ValidString(*x) || strings.ContainsRune(*x, 0) || len(*x) > 1000 {
			return refuse("A text is longer than 1,000 letters, or has broken letters.")
		}
	}
	switch {
	case l.LastRide == "":
		return refuse("Say from which ride on somebody else bills: last_ride_on.")
	case l.FinishUntil != "" && l.FinishUntil < l.LastRide:
		return refuse("finish_until is before the last ride.")
	case l.GivenOn != "" && l.GivenOn < l.LastRide:
		return refuse("The last package has to be made after the last ride, or it does not hold everything.")
	case l.GivenOn != "" && l.GivenTo == "":
		return refuse("Say who got the package.")
	case l.ReceivedOn != "" && (l.GivenOn == "" || l.ReceivedOn < l.GivenOn):
		return refuse("They can not confirm a package before it was given.")
	case l.DestroyedOn != "" && l.ReceivedOn == "":
		return refuse("Nothing may be destroyed before the agency wrote that it can open the package.")
	case l.DestroyedOn != "" && (l.DestroyedOn < l.ReceivedOn || l.DestroyedOn < l.FinishUntil):
		return refuse("destroyed_on is before the agency confirmed the package, or before our own work on the claims ended.")
	case l.DestroyedOn != "" && (l.DestroyedBy == "" || l.How == ""):
		return refuse("Say who destroyed it, and how.")
	}
	return nil
}

// Tasks says what is to do about it. ready is the day of the newest package that was proved.
func (l *Leaving) Tasks(today, ready string) []Task {
	if l == nil || l.CalledOff {
		return nil
	}
	after := func(day string, n int) string {
		t, err := time.Parse(time.DateOnly, day)
		if err != nil {
			return ""
		}
		return t.AddDate(0, 0, n).Format(time.DateOnly)
	}
	end := max(l.LastRide, l.FinishUntil)
	var out []Task
	add := func(code, by string, done bool, cite, text string, a ...any) {
		out = append(out, Task{Code: code, Text: fmt.Sprintf(text, a...), By: by, Done: done, Late: !done && by != "" && by < today, Cite: cite})
	}
	next := l.Next
	if next == "" {
		next = "the next billing office"
	}
	add("next", l.LastRide, l.Next != "", "", "Ask who bills the rides after %s", l.LastRide)
	add("payers", l.LastRide, l.Payers != "", "", "Have the agency tell every insurer where payments and payment files go from now on. Medicare, Medicaid and the clearinghouse each want their own form, signed by the agency")
	if l.FinishUntil != "" {
		add("finish", l.FinishUntil, today > l.FinishUntil, "", "Go on with the open claims of rides up to %s. After %s they go to %s", l.LastRide, l.FinishUntil, next)
	} else {
		add("hand_over", after(l.LastRide, 1), l.GivenOn != "", "", "The open claims go to %s right after the last ride. They are in still_open.csv, with their claim numbers", next)
	}
	add("package", after(end, 5), ready > end || l.GivenOn != "", "", "Make the last package after %s, when everything is in it", end)
	add("give", after(end, 10), l.GivenOn != "", "45 CFR 164.504(e)(2)(ii)(J)", "Give the package to the agency in a way that nobody else can open, and write down who got it")
	add("receipt", after(max(end, l.GivenOn), 30), l.ReceivedOn != "", "", "Have the agency write that it can open the package and that the totals are right")
	add("destroy", after(max(end, l.ReceivedOn), 60), l.DestroyedOn != "", "45 CFR 164.504(e)(2)(ii)(J)", "Destroy what we still have of its patients, also in backups, or write down what has to stay and why. What stays keeps the protection of the contract")
	return out
}

// Letter is what goes with the last package, ready to sign.
func (l *Leaving) Letter(agency string, p *Package) string {
	var b strings.Builder
	w := func(s string, a ...any) { fmt.Fprintf(&b, s+"\n", a...) }
	day := func(s string) string {
		t, err := time.Parse(time.DateOnly, s[:min(10, len(s))])
		if err != nil {
			return s
		}
		return t.Format("January 2, 2006")
	}
	w("To: %s\n", agency)
	w("All data we hold for you\n")
	if p != nil && p.Result != nil {
		t := p.Result.Manifest.Totals
		w("With this letter you get everything we hold for you, as of %s:", day(p.Result.Manifest.AsOf))
		w("  %d trips of %d patients, %d claims", t.Trips, t.Patients, t.Claims)
		w("  $%s charged, $%s paid by insurers, $%s still owed", money(t.ChargeCents), money(t.InsurersCents), money(t.OwedCents))
		w("The file has %d bytes. Its SHA-256 is\n  %s\n", p.Result.Bytes, p.Result.SHA256)
		w("Before we packed it, we held it against our books. START-HERE.txt in it explains every list.\n")
	} else {
		w("(No package has been made yet.)\n")
	}
	w("We billed your rides up to %s.", day(l.LastRide))
	if l.FinishUntil != "" {
		w("We go on with the claims of those rides until %s. What is open then is in still_open.csv.\n", day(l.FinishUntil))
	} else {
		w("What is open is in still_open.csv, with the claim numbers the insurers know.\n")
	}
	w("Please write to us within 30 days that you can open the package and that the totals are right. After that we destroy what we still hold of your patients, as our contract and 45 CFR 164.504(e)(2)(ii)(J) ask.")
	if l.Kept != "" {
		w("We keep only this: %s. It stays protected as our contract says.", strings.TrimSuffix(l.Kept, "."))
	}
	w("\n________________________________      ____________\nName and signature                    Date")
	if l.DestroyedOn != "" {
		w("\n\nDestruction of data\n\nOn %s, %s destroyed all patient data that we held for %s: %s.", day(l.DestroyedOn), l.DestroyedBy, agency, strings.TrimSuffix(l.How, "."))
		if l.Kept != "" {
			w("Not destroyed: %s.", strings.TrimSuffix(l.Kept, "."))
		}
		w("\n________________________________      ____________\nName and signature                    Date")
	}
	return b.String()
}

func money(c int64) string {
	s := fmt.Sprint(c / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s.%02d", s, c%100)
}
