package x12

import (
	"fmt"
	"regexp"
	"strings"
)

// CheckSet looks at one claim transaction the way a clearinghouse's front door
// would, using rows of CMS's public edit list. It is not a certified validator.
func CheckSet(f *File, t Transaction) []FieldError {
	var errs []FieldError
	loop := ""
	bad := func(i int, element int, code string) {
		s := t.Segments[i]
		e := FieldError{Segment: s[0], Position: fmt.Sprint(i + 1), Loop: loop, Code: code}
		if element > 0 {
			e.Element, e.Value = fmt.Sprint(element), s.At(element)
		}
		errs = append(errs, e)
	}
	oneOf := func(i, element int, allowed string) {
		if v := t.Segments[i].At(element); v == "" {
			bad(i, element, "1") // required element missing
		} else if !strings.Contains(" "+allowed+" ", " "+v+" ") {
			bad(i, element, "7") // invalid code value
		}
	}
	match := func(i, element int, re *regexp.Regexp) {
		if v := t.Segments[i].At(element); v == "" {
			bad(i, element, "1")
		} else if !re.MatchString(v) {
			bad(i, element, "6")
		}
	}
	size := func(i, element, max int) {
		if v := t.Segments[i].At(element); strings.TrimSpace(v) == "" {
			bad(i, element, "1")
		} else if len(v) > max {
			bad(i, element, "5")
		}
	}
	id := func(i, element int) { // an ID has at least two characters
		if size(i, element, 80); len(t.Segments[i].At(element)) == 1 {
			bad(i, element, "4")
		}
	}
	seen := map[string]int{}
	total, lines := int64(0), int64(0)
	claimAt := -1
	hospital, planned := t.Segments[0].At(3) == VersionI, false
	// On a hospital's claim an earlier insurer's payment and reasons add up to the whole
	// claim (edit X223.143.2300.CLM02.080).
	amtAt, answered := -1, int64(0)
	answer := func() {
		if hospital && amtAt >= 0 && answered != total {
			bad(amtAt, 2, "6")
		}
		amtAt, answered = -1, 0
	}
	for i, s := range t.Segments {
		switch s[0] {
		case "BHT":
			oneOf(i, 1, "0019")
			oneOf(i, 2, "00 18")
			size(i, 3, 50)
			oneOf(i, 6, "CH RP 31")
		case "HL":
			loop = map[string]string{"20": "2000A", "22": "2000B", "23": "2000C"}[s.At(3)]
			oneOf(i, 3, "20 22 23")
			oneOf(i, 4, "0 1")
		case "NM1":
			names := map[string]string{"41": "1000A", "40": "1000B", "85": "2010AA", "IL": "2010BA", "PR": "2010BB", "QC": "2010CA", "PW": "2310E", "45": "2310F", "77": "2310C"}
			if hospital {
				names = map[string]string{"41": "1000A", "40": "1000B", "85": "2010AA", "IL": "2010BA", "PR": "2010BB", "QC": "2010CA", "71": "2310A"}
				if names[s.At(1)] == "" {
					bad(i, 1, "7")
				}
			}
			loop = names[s.At(1)]
			if claimAt >= 0 && s.At(1) == "IL" {
				loop = "2330A"
			} else if claimAt >= 0 && s.At(1) == "PR" {
				loop = "2330B"
			}
			oneOf(i, 1, "41 40 85 IL PR QC PW 45 71 77")
			oneOf(i, 2, "1 2")
			seen[loop]++
			switch loop {
			case "1000A", "1000B":
				size(i, 3, 60)
				oneOf(i, 8, "46")
				id(i, 9)
			case "2010AA":
				size(i, 3, 60)
				oneOf(i, 8, "XX")
				match(i, 9, reNPI)
			case "2010BA", "2330A":
				size(i, 3, 60)
				if s.At(2) == "2" && len(s) == 4 { // an employer, and the patient has no number
					break
				}
				oneOf(i, 8, "MI")
				id(i, 9)
			case "2010BB", "2330B":
				size(i, 3, 60)
				oneOf(i, 8, "PI")
				id(i, 9)
			case "2310E":
				if len(s) > 3 {
					bad(i, 3, "I10") // not used here
				}
			case "2310F":
				size(i, 3, 60)
			case "2310C":
				oneOf(i, 2, "2")
				size(i, 3, 60)
				oneOf(i, 8, "XX")
				match(i, 9, reNPI)
			case "2310A":
				size(i, 3, 60)
				size(i, 4, 35)
				oneOf(i, 8, "XX")
				match(i, 9, reNPI)
			}
		case "N3":
			size(i, 1, 55)
		case "N4":
			size(i, 1, 30)
			match(i, 2, reState)
			match(i, 3, reZip)
			if (loop == "2010AA" || loop == "2310C") && len(s.At(3)) != 9 {
				bad(i, 3, "4")
			}
		case "DMG":
			oneOf(i, 1, "D8")
			match(i, 2, reDay)
			oneOf(i, 3, "F M U")
		case "SBR":
			if claimAt >= 0 {
				loop = "2320"
				answer()
			}
			oneOf(i, 1, "P S T")
			size(i, 9, 2)
		case "CLM":
			loop, claimAt = "2300", i
			seen["2300"]++
			size(i, 1, 38)
			match(i, 2, reMoney)
			total = cents(s.At(2))
			if hospital {
				if !strings.Contains(" 13 22 23 83 85 ", " "+f.Part(s.At(5), 1)+" ") || f.Part(s.At(5), 2) != "A" || !strings.Contains("017", f.Part(s.At(5), 3)) || f.Part(s.At(5), 3) == "" {
					bad(i, 5, "7")
				}
				oneOf(i, 7, "A B C")
				oneOf(i, 8, "N W Y")
				oneOf(i, 9, "I Y")
				break
			}
			if f.Part(s.At(5), 1) != "41" || f.Part(s.At(5), 2) != "B" || !strings.Contains("17", f.Part(s.At(5), 3)) || f.Part(s.At(5), 3) == "" {
				bad(i, 5, "7")
			}
			oneOf(i, 6, "N Y")
			oneOf(i, 7, "A B C")
			oneOf(i, 8, "N W Y")
			oneOf(i, 9, "I Y")
		case "CR1":
			if s.At(2) != "" {
				oneOf(i, 1, "LB")
			}
			oneOf(i, 4, "A B C D E")
			oneOf(i, 5, "DH")
			match(i, 6, reQuantity)
		case "CRC":
			oneOf(i, 1, "07")
			oneOf(i, 2, "N Y")
			for n := 3; n < len(s); n++ {
				oneOf(i, n, "01 04 05 06 07 08 09 12")
			}
		case "CL1":
			seen["CL1"]++
			match(i, 1, reOne)
			match(i, 2, reOne)
			match(i, 3, reTwo)
		case "SV2":
			match(i, 1, reRevenue)
			if f.Part(s.At(2), 1) != "HC" || !reHCPCS.MatchString(f.Part(s.At(2), 2)) || !strings.Contains(" QM QN ", " "+f.Part(s.At(2), 4)+" ") {
				bad(i, 2, "7")
			}
			code := f.Part(s.At(2), 2)
			planned = planned || (code == "A0426" || code == "A0428") && f.Part(s.At(2), 3) != "QL"
			match(i, 3, reMoney)
			lines += cents(s.At(3))
			oneOf(i, 4, "UN")
			match(i, 5, reQuantity)
		case "HI":
			if kind := f.Part(s.At(1), 1); hospital && kind != "ABK" {
				if kind == "BE" && f.Part(s.At(1), 2) == "A0" && reZip.MatchString(f.Part(s.At(1), 5)) {
					seen["value code A0"]++
				}
				if !strings.Contains(" ABF BE BH BG ", " "+kind+" ") {
					bad(i, 1, "7")
				}
				break
			}
			if s.At(1) == "BG:02" { // on a claim after workers' compensation
				break
			}
			for n := 1; n < len(s); n++ {
				want := "ABF"
				if n == 1 {
					want = "ABK"
				}
				if f.Part(s.At(n), 1) != want || !reDiagnosis.MatchString(f.Part(s.At(n), 2)) {
					bad(i, n, "7")
				}
			}
			if len(s) > 1 {
				seen["HI"]++
			}
		case "NTE":
			oneOf(i, 1, "ADD CER DCP DGN TPO")
			size(i, 2, 80)
		case "LX":
			loop = "2400"
			seen["2400"]++
			if s.At(1) != fmt.Sprint(seen["2400"]) {
				bad(i, 1, "7")
			}
		case "SV1":
			if f.Part(s.At(1), 1) != "HC" || !reHCPCS.MatchString(f.Part(s.At(1), 2)) {
				bad(i, 1, "7")
			}
			match(i, 2, reMoney)
			lines += cents(s.At(2))
			oneOf(i, 3, "UN")
			match(i, 4, reQuantity)
			if s.At(7) == "" {
				bad(i, 7, "1")
			}
			if s.At(9) != "" {
				oneOf(i, 9, "Y") // there is no "N": a line that is no emergency says nothing
			}
		case "DTP":
			if hospital && s.At(1) == "434" {
				seen["DTP"]++
				oneOf(i, 2, "RD8")
				match(i, 3, reDays)
				break
			}
			oneOf(i, 1, "435 439 472 573")
			oneOf(i, 2, "D8")
			match(i, 3, reDay)
		case "QTY":
			oneOf(i, 1, "PT")
		case "CAS":
			oneOf(i, 1, "CO CR OA PI PR")
			for n := 3; n < len(s); n += 3 {
				answered += cents(s.At(n))
			}
		case "AMT":
			oneOf(i, 1, "D EAF F5")
			match(i, 2, reMoney)
			if s.At(1) == "D" { // EAF says what is left, and is part of what CAS says
				amtAt, answered = i, answered+cents(s.At(2))
			}
		}
	}
	answer()
	needs := []string{"1000A", "1000B", "2010AA", "2010BA", "2010BB", "2300", "HI", "2310E", "2400"}
	if hospital {
		needs = []string{"1000A", "1000B", "2010AA", "2010BA", "2010BB", "2300", "DTP", "CL1", "HI", "value code A0", "2400"}
		if planned {
			needs = append(needs, "2310A") // only an unplanned ride goes without the attending physician
		} else if seen["2310A"] > 0 {
			errs = append(errs, FieldError{Segment: "NM1", Position: fmt.Sprint(len(t.Segments)), Loop: "2310A", Code: "2"})
		}
	}
	for _, need := range needs {
		if seen[need] == 0 {
			errs = append(errs, FieldError{Segment: need, Position: fmt.Sprint(len(t.Segments)), Loop: need, Code: "I6"}) // situation needs it
		}
	}
	if claimAt >= 0 && total != lines {
		loop = "2300"
		bad(claimAt, 2, "6")
	}
	return errs
}

var (
	reNPI       = regexp.MustCompile(`^\d{10}$`)
	reState     = regexp.MustCompile(`^[A-Z]{2}$`)
	reZip       = regexp.MustCompile(`^\d{5}(\d{4})?$`)
	reDay       = regexp.MustCompile(`^(18|19|20)\d\d(0[1-9]|1[0-2])(0[1-9]|[12]\d|3[01])$`)
	reMoney     = regexp.MustCompile(`^\d{1,8}(\.\d{1,2})?$`)
	reQuantity  = regexp.MustCompile(`^\d{1,4}(\.\d{1,3})?$`)
	reDiagnosis = regexp.MustCompile(`^[A-Z][0-9A][0-9A-Z]{1,5}$`)
	reOne       = regexp.MustCompile(`^[0-9A-Z]$`)
	reTwo       = regexp.MustCompile(`^\d{2}$`)
	reRevenue   = regexp.MustCompile(`^054[023568]$`)
	reDays      = regexp.MustCompile(`^\d{8}-\d{8}$`)
	reHCPCS     = regexp.MustCompile(`^(A0\d{3}|Q3014)$`)
)

func cents(s string) int64 {
	whole, frac, _ := strings.Cut(s, ".")
	n := int64(0)
	for _, c := range whole + (frac + "00")[:2] {
		if c < '0' || c > '9' {
			return -1
		}
		n = n*10 + int64(c-'0')
	}
	return n
}
