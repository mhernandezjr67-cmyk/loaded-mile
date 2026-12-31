package x12

import "fmt"

// balance adds up what the earlier payers did. Payers send a claim back when these
// amounts do not agree: on each line what a payer paid and took off make the charge,
// its payments on the lines make its payment on the claim, and what it left to the
// patient (EAF) is what it took off with the group PR. Where the answer is given once
// for the whole claim, as on a hospital's, the claim's total takes the line's place.
func balance(t Transaction) []FieldError {
	errs := []FieldError{}
	wrong := func(i int, loop string) {
		s := t.Segments[i]
		errs = append(errs, FieldError{s[0], fmt.Sprint(i + 1), loop, "2", "6", s.At(2)})
	}
	type answer struct {
		at, eaf             int // where AMT*D and AMT*EAF are, or -1
		paid, left          int64
		taken, own, onLines int64 // all adjustments, those with PR, and payments on lines
		cas, lines          bool
	}
	payers := map[string]*answer{}
	var p *answer // the other payer being read, before its number is known
	var charge, total, paid, taken, own int64
	line, claim, svd := false, false, -1
	done := func() { // the payer's answer on a line is complete
		if svd >= 0 && paid+taken != charge {
			wrong(svd, "2430")
		}
		svd, paid, taken, own = -1, 0, 0, 0
	}
	for i, s := range t.Segments {
		switch s[0] {
		case "CLM":
			total, claim = cents(s.At(2)), true
		case "SBR":
			if claim { // the first one names the payer of this claim
				p = &answer{at: -1, eaf: -1}
			}
		case "NM1":
			if p != nil && s.At(1) == "PR" {
				if old := payers[s.At(9)]; old != nil { // two policies with one insurer
					old.paid, old.taken, old.left, old.own = old.paid+p.paid, old.taken+p.taken, old.left+p.left, old.own+p.own
				} else {
					payers[s.At(9)] = p
				}
				p = nil
			}
		case "LX":
			done()
			line = true
		case "SV1":
			charge = cents(s.At(2))
		case "SVD":
			done()
			svd, paid = i, cents(s.At(2))
			if a := payers[s.At(1)]; a != nil {
				a.onLines, a.lines = a.onLines+paid, true
			} else {
				errs = append(errs, FieldError{"SVD", fmt.Sprint(i + 1), "2430", "1", "7", s.At(1)}) // no such payer on the claim
			}
		case "CAS":
			sum := int64(0)
			for n := 3; n < len(s); n += 3 {
				sum += cents(s.At(n))
			}
			switch {
			case line:
				taken += sum
				if s.At(1) == "PR" {
					own += sum
				}
			case p != nil:
				p.taken, p.cas = p.taken+sum, true
				if s.At(1) == "PR" {
					p.own += sum
				}
			}
		case "AMT":
			switch {
			case s.At(1) == "EAF" && line:
				if cents(s.At(2)) != own {
					wrong(i, "2430")
				}
			case p == nil:
			case s.At(1) == "EAF":
				p.eaf, p.left = i, cents(s.At(2))
			case s.At(1) == "D":
				p.at, p.paid = i, cents(s.At(2))
			}
		}
	}
	done()
	for i := range t.Segments { // in the order of the file
		for _, a := range payers {
			switch {
			case a.at == i && a.lines && a.paid != a.onLines-a.taken, a.at == i && !a.lines && a.cas && a.paid+a.taken != total:
				wrong(i, "2320")
			case a.eaf == i && a.left != a.own:
				wrong(i, "2320")
			}
		}
	}
	return errs
}
