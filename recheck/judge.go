package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Booked is the insurance a ride was booked with.
type Booked struct {
	PayerName string `json:"payer_name"`
	PayerKind string `json:"payer_kind"`
	MemberID  string `json:"member_id"`
}

// answer is what we read of coverage's result.
type answer struct {
	Complete bool    `json:"complete"`
	Covers   []cover `json:"covers"`
	Asked    []struct {
		PayerID string `json:"payer_id"`
		Result  string `json:"result"`
		Why     string `json:"why"`
		Because string `json:"because"`
	} `json:"asked"`
	Problems []problem `json:"problems"`
	Died     string    `json:"death_date"`
	Hospice  bool      `json:"hospice"`
	NotAsked bool      `json:"insurance_not_asked"`
}

type problem struct {
	Code     string `json:"code"`
	Why      string `json:"why"`
	TryAgain bool   `json:"try_again"`
}

type cover struct {
	PayerID  string `json:"payer_id"`
	Kind     string `json:"kind"`
	MemberID string `json:"member_id"`
}

// Verdict is what the check means for the rides ahead.
type Verdict struct {
	Kind string `json:"kind"` // fine, no_answer, or one of the findings in the README
	Say  string `json:"say"`
	Do   string `json:"do"`
	Now  string `json:"now"` // the insurance in force, in words
}

func key(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToUpper(s))
}

// first are the kinds that usually pay before Medicare or Medicaid when they are there.
var first = []string{"commercial", "va", "workers_comp", "auto_no_fault", "liability"}

// judge compares the booking with what the payers say. name gives a payer's name.
func judge(b Booked, a *answer, name func(string) string) Verdict {
	var now []string
	for _, c := range a.Covers {
		now = append(now, fmt.Sprintf("%s, number %s", name(c.PayerID), c.MemberID))
	}
	v := func(kind, say, do string) Verdict { return Verdict{kind, say, do, strings.Join(now, "; ")} }
	if a.Died != "" {
		return v("died", "A payer says the patient died on "+a.Died+".", "Make sure, without asking the family about money, and cancel the rides.")
	}
	var person, again []string
	for _, p := range a.Problems {
		if p.TryAgain {
			again = append(again, p.Why)
		} else {
			person = append(person, p.Why)
		}
	}
	if len(person) > 0 {
		return v("person", strings.Join(person, ". ")+".", "Call the patient or the facility before the ride, and correct the booking.")
	}
	if len(again) > 0 || !a.Complete {
		return v("no_answer", strings.Join(again, ". "), "")
	}
	card := "" // the payer the booking names
	for _, x := range a.Asked {
		if x.Because == "the card names it" && card == "" {
			card = x.PayerID
		}
	}
	at := slices.IndexFunc(a.Covers, func(c cover) bool {
		return card != "" && c.PayerID == card || card == "" && b.MemberID != "" && key(c.MemberID) == key(b.MemberID)
	})
	was := cmp.Or(b.PayerName, "no insurance")
	switch {
	case len(a.Covers) == 0 && b.PayerName == "" && a.NotAsked:
		return v("not_asked", "The ride is booked without insurance, and nobody we could ask knows the patient. A private plan would be known only to the patient.", "Ask the patient or the facility before the ride. Without insurance, say what the ride costs before it is driven.")
	case len(a.Covers) == 0 && b.PayerName == "":
		return v("fine", "", "")
	case len(a.Covers) == 0:
		return v("ended", was+" does not cover the patient any more, and nobody else we could ask does.", "Ask the patient for the new card before the ride. Without one, say what the ride costs before it is driven.")
	case at < 0 && b.PayerName == "":
		return v("found", "The ride is booked without insurance, and the patient has some.", "Put it on the booking.")
	case at < 0:
		return v("changed", "The ride is booked with "+was+", and it does not cover the patient that day. Another one does.", "Put the new insurance on the booking.")
	}
	c := a.Covers[at]
	if c.Kind == "medicare" || c.Kind == "medicare_supplement" || strings.HasSuffix(c.Kind, "medicaid") || c.Kind == "medicare_advantage" {
		for _, o := range a.Covers {
			if slices.Contains(first, o.Kind) {
				return v("pays_first", name(o.PayerID)+" covers the patient too, and may have to pay before "+was+".", "Find out which one pays first, and whether it wants to approve the rides.")
			}
			if strings.HasSuffix(c.Kind, "medicaid") && strings.HasPrefix(o.Kind, "medicare") {
				return v("pays_first", name(o.PayerID)+" covers the patient too, and pays before "+was+".", "Put it on the booking. Its rules for approvals and the physician's statement count.")
			}
		}
	}
	if b.MemberID != "" && key(c.MemberID) != key(b.MemberID) {
		return v("new_number", was+" still covers the patient, under another number: "+c.MemberID+".", "Correct the member number on the booking.")
	}
	if a.Hospice {
		return v("hospice", "Medicare says the patient is in hospice care.", "Ask the hospice before the ride whether it sends the ambulance and pays for it.")
	}
	return v("fine", "", "")
}
