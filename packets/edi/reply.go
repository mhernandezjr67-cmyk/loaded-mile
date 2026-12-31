package edi

import (
	"fmt"
	"strconv"
	"strings"
)

// Reply is what a payer says about one of our files.
type Reply struct {
	Kind   string `json:"kind"`   // TA1, 999 or 824
	Number int64  `json:"number"` // our file number, 0 when the reply gives another name
	ID     string `json:"id"`     // our name for the file, when the reply gives it
	State  string `json:"state"`  // arrived, refused, or look: a person has to read it
	Words  string `json:"words"`
}

// ReadReplies reads the answers to our files. An answer it cannot understand is never good news.
func ReadReplies(raw []byte) ([]Reply, error) {
	files, err := Parse(raw)
	if err != nil {
		return nil, err
	}
	var out []Reply
	for _, f := range files {
		for _, s := range f.Segments {
			if s[0] != "TA1" {
				continue
			}
			r := Reply{Kind: "TA1", Number: number(s.At(1)), State: "look", Words: "The payer has a remark about the envelope of the file, code " + s.At(5) + "."}
			switch s.At(4) {
			case "A":
				r.State, r.Words = "arrived", "The file arrived."
			case "R":
				r.State, r.Words = "refused", "The file was turned away at the door, code "+s.At(5)+"."
			}
			out = append(out, r)
		}
		sets, _ := f.Sets()
		for _, set := range sets {
			switch set.Body[0].At(1) {
			case "999", "997":
				out = append(out, set.read999()...)
			case "824":
				out = append(out, set.read824()...)
			case "277":
				return nil, fmt.Errorf("this is a 277. A payer's request for papers is added under requests")
			default:
				return nil, fmt.Errorf("this is a %s, not an answer to an attachment", set.Body[0].At(1))
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("there is no answer in this file")
	}
	return out, nil
}

func number(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func (set Set) read999() []Reply {
	r := Reply{Kind: "999", State: "look"}
	var faults []string
	group, one := "", ""
	bad := func(s string) bool { return oneOf(s, "R", "M", "W", "X") }
	worse := func(old, new string) string { // of several words the worst one counts, whatever comes after it
		if bad(old) || old != "" && old != "A" && !bad(new) {
			return old
		}
		return new
	}
	where := ""
	for _, s := range set.Body {
		switch s[0] {
		case "AK1":
			if s.At(1) != "PI" { // an answer to claims or another kind of file
				return nil
			}
			r.Number = number(s.At(2))
		case "IK3", "AK3":
			where = "segment " + s.At(1) + ", number " + s.At(2) + " in the file"
			if s.At(4) != "" {
				faults = append(faults, where+", fault "+s.At(4))
			}
		case "IK4", "AK4":
			faults = append(faults, where+", element "+s.At(1)+", fault "+s.At(3))
		case "IK5", "AK5":
			one = worse(one, s.At(1))
		case "AK9":
			group = worse(group, s.At(1))
		}
	}
	switch {
	case bad(group) || bad(one):
		r.State, r.Words = "refused", "The file was refused."
	case group == "A" && (one == "A" || one == ""):
		r.State, r.Words = "arrived", "The file was read without a fault. This does not say that the papers were tied to the claim."
	default:
		r.Words = "The file was taken with remarks."
	}
	if len(faults) > 0 {
		r.Words += " " + strings.ToUpper(faults[0][:1]) + strings.Join(faults, "; ")[1:] + "."
	}
	return []Reply{r}
}

func (set Set) read824() (out []Reply) {
	id := ""
	for _, s := range set.Body {
		switch s[0] {
		case "BGN":
			id = s.At(6) // the name of the file that is answered
		case "OTI":
			r := Reply{Kind: "824", ID: id, Number: number(s.At(8)), State: "look", Words: "The payer has a remark, code " + s.At(1) + "."}
			switch s.At(1) {
			case "TA", "IA", "GA", "BA":
				r.State, r.Words = "arrived", "The payer took the papers."
			case "TR", "IR", "GR", "BR":
				r.State, r.Words = "refused", "The payer refused the papers."
			}
			if v := s.At(3); v != "" {
				r.Words += " It names " + v + "."
			}
			out = append(out, r)
		case "TED", "NTE", "RED", "MSG":
			if n := len(out); n > 0 {
				out[n-1].Words += " " + strings.Join(strings.Fields(strings.Join(s[1:], " ")), " ") + "."
			}
		}
	}
	return
}
