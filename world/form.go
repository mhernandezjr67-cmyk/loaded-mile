package world

import (
	"fmt"
	"strconv"
	"strings"
)

// FormBox is one thing printed on a CMS-1500 (02/12), the paper claim form.
type FormBox struct {
	Box   string `json:"box"`
	Value string `json:"value"`
}

// ReadForm is the clerk in a payer's mail room, who types a paper claim in from
// what is printed on it. Whatever is not on the form is not known. notice is the
// statement of the payer before, stapled to it.
func (h *House) ReadForm(pages [][]FormBox, notice []Paid) (*Filed, error) {
	if len(pages) == 0 {
		return nil, fmt.Errorf("nothing is printed")
	}
	c := &Filed{Frequency: "1", Prior: notice}
	cents := func(s string) (int64, error) { // dollars, a space, cents
		d, x, ok := strings.Cut(strings.TrimSpace(s), " ")
		if !ok || len(x) != 2 {
			return 0, fmt.Errorf("%q is not an amount", s)
		}
		n, err := strconv.ParseInt(d+x, 10, 64)
		return n, err
	}
	for i, page := range pages {
		on := map[string]string{}
		for _, b := range page {
			if on[b.Box] != "" {
				return nil, fmt.Errorf("box %s is printed twice", b.Box)
			}
			on[b.Box] = strings.TrimSpace(b.Value)
		}
		for _, need := range []string{"payer name", "1a", "2", "3 month", "3 day", "3 year", "26", "28", "31", "33a", "21A", "24.1 D"} {
			if on[need] == "" {
				return nil, fmt.Errorf("box %s is empty", need)
			}
		}
		if i == 0 {
			for _, p := range h.w.Payers {
				if strings.EqualFold(formWords(p.Name), on["payer name"]) {
					c.ClearingID = p.ClearingID
				}
			}
			if c.ClearingID == "" {
				return nil, fmt.Errorf("no payer is called %q", on["payer name"])
			}
			name := func(s string) (last, first string) {
				x := strings.Split(s, ",")
				if len(x) > 1 {
					first = strings.TrimSpace(x[1])
				}
				return strings.TrimSpace(x[0]), first
			}
			c.ClaimID, c.Member, c.NPI, c.Auth = on["26"], on["1a"], on["33a"], on["23"]
			c.PatientLast, c.PatientFirst = name(on["2"])
			c.Last, c.First, c.Birth, c.Sex = c.PatientLast, c.PatientFirst, on["3 year"]+"-"+on["3 month"]+"-"+on["3 day"], "U"
			for _, x := range []string{"M", "F"} {
				if on["3 "+x] != "" {
					c.Sex = x
				}
			}
			if on["4"] != "" && on["6 Self"] == "" { // someone else holds the policy
				c.Last, c.First = name(on["4"])
				c.Birth = on["11a year"] + "-" + on["11a month"] + "-" + on["11a day"]
			}
			c.Taxonomy = strings.TrimPrefix(on["33b"], "ZZ")
			if on["1 Medicare"] != "" { // Medicare wants the pickup's ZIP code where others want the authorization
				c.PickupZip, c.Auth = c.Auth, ""
			}
			if on["22"] != "" {
				c.Frequency, c.OriginalNo = on["22"], on["22 original number"]
			}
			for l := 'A'; l <= 'L'; l++ {
				if x := on["21"+string(l)]; x != "" {
					c.Diagnoses = append(c.Diagnoses, x)
				}
			}
			c.Day = "20" + on["24.1 from year"] + "-" + on["24.1 from month"] + "-" + on["24.1 from day"]
		} else if on["26"] != c.ClaimID {
			return nil, fmt.Errorf("the sheets belong to different claims")
		}
		for n := 1; n <= 6; n++ {
			at := fmt.Sprintf("24.%d ", n)
			if on[at+"D"] == "" {
				break
			}
			l := Line{Code: on[at+"D"], ID: fmt.Sprintf("%s-%d", c.ClaimID, len(c.Lines)+1)}
			for m := 1; m <= 4; m++ {
				if x := on[at+fmt.Sprintf("modifier %d", m)]; x != "" {
					l.Mods = append(l.Mods, x)
				}
			}
			var err error
			if l.Charge, err = cents(on[at+"F"]); err != nil {
				return nil, fmt.Errorf("line %d: %w", n, err)
			}
			whole, part, _ := strings.Cut(on[at+"G"], ".")
			if l.Tenths, err = strconv.ParseInt(whole+(part + "0")[:1], 10, 64); err != nil || len(part) > 1 {
				return nil, fmt.Errorf("line %d: %q is not a number of units", n, on[at+"G"])
			}
			c.Total += l.Charge
			c.Lines = append(c.Lines, l)
		}
		if i == len(pages)-1 {
			if n, err := cents(on["28"]); err != nil || n != c.Total {
				return nil, fmt.Errorf("box 28 says %s and the lines add up to %s", on["28"], plain(c.Total))
			}
		}
	}
	return c, nil
}

// formWords is a name as the form wants it: capitals, no marks.
func formWords(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(".,-()", r) {
			return ' '
		}
		return r
	}, strings.ToUpper(s))
	return strings.Join(strings.Fields(s), " ")
}

// Mail is a paper claim that has arrived. The receipt is empty when it was refused.
func (h *House) Mail(c *Filed) string {
	h.Log["claims_on_paper"]++
	h.Log["claims_filed_by_hand"]--
	return h.ByHand(c)
}
