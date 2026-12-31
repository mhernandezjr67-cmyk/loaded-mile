package pretend

import (
	"fmt"
	"strings"
	"time"

	"loadedmile/claims/x12"
)

// Member is one made-up person a pretend payer covers.
type Member struct {
	PayerID   string `json:"office_ally_payer_id"`
	MemberID  string `json:"member_id"`
	LastName  string `json:"last_name"`
	FirstName string `json:"first_name"`
	BirthDate string `json:"birth_date"` // YYYY-MM-DD
	Sex       string `json:"sex"`
}

// Refusal is a status the pretend house gives on purpose. By says who refuses.
type Refusal struct {
	By     string `json:"by"` // clearinghouse or payer
	Status string `json:"status"`
	Times  int    `json:"times"` // how many times before it relents
}

// File is one reply.
type File struct {
	Name string
	Body []byte
}

// House holds the rules the pretend clearinghouse and payers follow.
type House struct {
	Now      func() time.Time
	User     string
	Members  []Member
	Refuse   map[string]*Refusal // by claim_id
	NoX12    bool                // answer with text reports only, as Office Ally does by default
	SilentOn map[string]bool     // claims it never answers about
	Decided  map[string]string   // claims the payer has decided, by claim_id, with its own number. They may come again corrected

	nextFile int
	nextCtl  int
	controls map[string]bool
	accepted map[string]bool // claims already taken in
}

type claim struct {
	id, batch, set, payer, member, last, first, birth, sex, total, tax, npi, code, diag, dos, patient string
	pickupZip, frequency, original                                                                    string
	errs                                                                                              []x12.FieldError
	verdict, payerVerdict                                                                             string // a status such as A7:500:PW, or "" when fine
}

func (h *House) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// Answer plays the clearinghouse and then the payer for one claim file.
func (h *House) Answer(name string, body []byte) []File {
	if h.controls == nil {
		h.controls, h.accepted, h.nextFile = map[string]bool{}, map[string]bool{}, 700000000
	}
	h.nextFile++
	id, day := fmt.Sprint(h.nextFile), h.now().Format("20060102")
	reply999 := id + "_" + name + "_999.999"
	f, err := x12.Parse(body)
	if err != nil {
		if len(body) < 106 || !strings.HasPrefix(string(body), "ISA") {
			return nil // nothing it could even address a reply to
		}
		return []File{{reply999, h.wrap("", "TA1*"+strings.Split(string(body[:105]), "*")[13]+"*"+h.now().Format("060102*1504")+"*R*024~")}}
	}
	isa := f.Segments[0]
	if h.controls[isa.At(13)] {
		return []File{{reply999, h.wrap("", "TA1*"+isa.At(13)+"*"+isa.At(9)+"*"+isa.At(10)+"*R*025~")}}
	}
	h.controls[isa.At(13)] = true

	claims := []*claim{}
	for _, t := range f.Transactions() {
		c := read(f, t)
		c.errs = x12.CheckSet(f, t)
		if len(c.errs) == 0 {
			h.judge(c)
		}
		claims = append(claims, c)
	}
	gs := f.Segments[1]
	out := []File{}
	if !h.NoX12 {
		out = append(out, File{reply999, h.ack999(gs, claims)}, File{fmt.Sprintf("%s_%s_HCFA_277ca_%s.txt", h.User, id, day), h.ack277("AY", claims, false)})
	}
	out = append(out, File{"FS_HCFA_" + id + "_IN_C.txt", h.summary(claims)})
	passed := []*claim{}
	for _, c := range claims {
		if len(c.errs) == 0 && c.verdict == "" && !h.SilentOn[c.id] {
			passed = append(passed, c)
		}
	}
	if len(passed) > 0 {
		if !h.NoX12 {
			out = append(out, File{fmt.Sprintf("%s_EDI_STATUS_HCFA_%s.277", id, day), h.ack277("PR", passed, true)})
		}
		out = append(out, File{fmt.Sprintf("%s_EDI_STATUS_%s.txt", id, day), h.status(id, passed)})
	}
	return out
}

func read(f *x12.File, t x12.Transaction) *claim {
	c := &claim{set: t.Segments[0].At(2)}
	where := ""
	for _, s := range t.Segments {
		switch s[0] {
		case "BHT":
			c.batch = s.At(3)
		case "NM1":
			where = s.At(1)
			switch {
			case where == "IL" && c.member == "":
				c.last, c.first, c.member = s.At(3), s.At(4), s.At(9)
				c.patient = c.last + "," + c.first
			case where == "PR" && c.payer == "":
				c.payer = s.At(9)
			case where == "85":
				c.npi = s.At(9)
			case where == "QC":
				c.patient = s.At(3) + "," + s.At(4)
			}
		case "DMG":
			if where == "IL" && c.birth == "" || where == "QC" && c.birth == "" { // the patient's own, when the holder is somebody else
				c.birth, c.sex = s.At(2), s.At(3)
			}
		case "N4":
			if where == "PW" {
				c.pickupZip = s.At(3)
			}
		case "REF":
			if s.At(1) == "EI" {
				c.tax = s.At(2)
			}
			if s.At(1) == "F8" {
				c.original = s.At(2)
			}
		case "CLM":
			c.id, c.total, c.frequency = s.At(1), s.At(2), f.Part(s.At(5), 3)
		case "HI":
			switch f.Part(s.At(1), 1) {
			case "ABK":
				c.diag = f.Part(s.At(1), 2)
			case "BE":
				if f.Part(s.At(1), 2) == "A0" {
					c.pickupZip = f.Part(s.At(1), 5)
				}
			}
		case "SV2":
			if c.code == "" {
				c.code = f.Part(s.At(2), 2)
			}
		case "SV1":
			if c.code == "" {
				c.code = f.Part(s.At(1), 2)
			}
		case "DTP":
			if s.At(1) == "472" {
				c.dos = s.At(3)
			}
		}
	}
	return c
}

func (h *House) judge(c *claim) {
	if r := h.Refuse[c.id]; r != nil && r.Times > 0 {
		r.Times--
		if r.By == x12.FromPayer {
			c.payerVerdict = r.Status
		} else {
			c.verdict = r.Status
			return
		}
	}
	number, decided := h.Decided[c.id]
	if c.frequency == "7" && (!decided || c.original != number) {
		c.verdict = "A7:464" // it does not know the claim being replaced
		return
	}
	if h.accepted[c.id] && !decided {
		c.verdict = "A3:54"
		return
	}
	if strings.HasPrefix(c.pickupZip, "000") {
		c.verdict = "A7:500:PW"
		return
	}
	known := false
	var who *Member
	for i := range h.Members {
		h.Members[i].MemberID = strings.ReplaceAll(h.Members[i].MemberID, "-", "") // claims carry no dashes
		m := h.Members[i]
		if m.PayerID != c.payer {
			continue
		}
		known = true
		birth := strings.ReplaceAll(m.BirthDate, "-", "")
		if m.MemberID == c.member || (strings.EqualFold(m.LastName, c.last) && strings.EqualFold(m.FirstName, c.first) && birth == c.birth) {
			who = &h.Members[i]
		}
	}
	if !known {
		c.verdict = "A3:116"
		return
	}
	if c.payerVerdict == "" {
		switch {
		case who == nil:
			c.payerVerdict = "A3:33:IL"
		case who.MemberID != c.member:
			c.payerVerdict = "A7:164:IL"
		case !strings.EqualFold(who.LastName, c.last):
			c.payerVerdict = "A7:504:IL"
		case !strings.EqualFold(who.FirstName, c.first):
			c.payerVerdict = "A7:505:IL"
		case strings.ReplaceAll(who.BirthDate, "-", "") != c.birth:
			c.payerVerdict = "A7:158:IL"
		case who.Sex != c.sex:
			c.payerVerdict = "A7:157:IL"
		}
	}
	if c.payerVerdict == "" {
		h.accepted[c.id] = true
	}
}

// wrap puts an envelope around a reply. With no group it is a bare TA1.
func (h *House) wrap(group string, body string) []byte {
	h.nextCtl++
	ctl := fmt.Sprintf("%09d", h.nextCtl)
	isa := "ISA*00*          *00*          *ZZ*330897513      *ZZ*PRETEND        *" + h.now().Format("060102*1504") + "*^*00501*" + ctl + "*0*T*:~"
	if group == "" {
		return []byte(isa + body + "IEA*0*" + ctl + "~")
	}
	kind, version, _ := strings.Cut(group, " ")
	return []byte(isa + fmt.Sprintf("GS*%s*OA*PRETEND*%s*%d*X*%s~", kind, h.now().Format("20060102*1504"), h.nextCtl, version) + body + fmt.Sprintf("GE*%d*%d~IEA*1*%s~", strings.Count("~"+body, "~ST*"), h.nextCtl, ctl))
}

func set(kind, ctl, version string, segs []string) string {
	return fmt.Sprintf("ST*%s*%s*%s~%s~SE*%d*%s~", kind, ctl, version, strings.Join(segs, "~"), len(segs)+2, ctl)
}

func (h *House) ack999(gs x12.Segment, claims []*claim) []byte {
	segs := []string{"AK1*HC*" + gs.At(6) + "*" + gs.At(8)}
	good := 0
	for _, c := range claims {
		segs = append(segs, "AK2*837*"+c.set+"*"+gs.At(8))
		for _, e := range c.errs {
			if e.Element == "" {
				segs = append(segs, fmt.Sprintf("IK3*%s*%s*%s*%s", e.Segment, e.Position, e.Loop, e.Code))
			} else {
				segs = append(segs, fmt.Sprintf("IK3*%s*%s*%s*8", e.Segment, e.Position, e.Loop), fmt.Sprintf("IK4*%s**%s*%s", e.Element, e.Code, strings.ReplaceAll(e.Value, ":", " ")))
			}
		}
		if len(c.errs) > 0 {
			segs = append(segs, "IK5*R*5")
		} else {
			segs, good = append(segs, "IK5*A"), good+1
		}
	}
	all := "P"
	if good == len(claims) {
		all = "A"
	} else if good == 0 {
		all = "R"
	}
	segs = append(segs, fmt.Sprintf("AK9*%s*%d*%d*%d", all, len(claims), len(claims), good))
	return h.wrap("FA 005010X231A1", set("999", "0001", "005010X231A1", segs))
}

func (h *House) ack277(who string, claims []*claim, payer bool) []byte {
	body, n, day := "", 0, h.now().Format("20060102")
	for _, c := range claims {
		if len(c.errs) > 0 || h.SilentOn[c.id] {
			continue
		}
		n++
		v, good := c.verdict, "A1:19:PR"
		if payer {
			v, good = c.payerVerdict, "A2:20:PR"
		}
		action := "WQ"
		if v == "" {
			v = good
		} else {
			action = "U"
		}
		segs := []string{"BHT*0085*08*" + fmt.Sprint(n) + "*" + day + "*0900*TH", "HL*1**20*1", "NM1*" + who + "*2*PRETEND HOUSE*****46*PRETEND", "TRN*1*" + fmt.Sprint(n), "DTP*050*D8*" + day, "DTP*009*D8*" + day,
			"HL*2*1*21*1", "NM1*41*2*PRETEND SENDER*****46*PRETEND", "TRN*2*" + c.batch, "STC*A1:19:PR*" + day + "*WQ*" + c.total,
			"HL*3*2*19*1", "NM1*85*2*PRETEND AGENCY*****XX*" + c.npi, "TRN*1*0", "STC*A1:19:PR**WQ*" + c.total, "HL*4*3*PT", "NM1*QC*1*" + strings.ReplaceAll(c.patient, ",", "*") + "****MI*" + c.member,
			"TRN*2*" + c.id, "STC*" + v + "*" + day + "*" + action + "*" + c.total}
		if payer && action == "WQ" {
			segs = append(segs, "REF*1K*PRETEND"+c.id[len(c.id)-6:])
		}
		segs = append(segs, "DTP*472*D8*"+c.dos)
		body += set("277", fmt.Sprintf("%04d", n), "005010X214", segs)
	}
	if n == 0 {
		// Every claim failed the format check. Say so for the batch, as nothing else is left to say.
		body = set("277", "0001", "005010X214", []string{"BHT*0085*08*1*" + day + "*0900*TH", "HL*1**20*1", "NM1*" + who + "*2*PRETEND HOUSE*****46*PRETEND", "HL*2*1*21*0", "NM1*41*2*PRETEND SENDER*****46*PRETEND", "TRN*2*NONE", "STC*A1:19:PR*" + day + "*WQ*0"})
	}
	return h.wrap("HN 005010X214", body)
}

func place(fields ...any) string {
	line := []rune(strings.Repeat(" ", 420))
	for i := 0; i < len(fields); i += 2 {
		copy(line[fields[i].(int)-1:], []rune(fields[i+1].(string)))
	}
	return strings.TrimRight(string(line), " ")
}

func slash(d string) string {
	if len(d) != 8 {
		return d
	}
	return d[4:6] + "/" + d[6:] + "/" + d[:4]
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func (h *House) summary(claims []*claim) []byte {
	groups := map[bool][]string{}
	for i, c := range claims {
		if h.SilentOn[c.id] {
			continue
		}
		bad := len(c.errs) > 0 || c.verdict != ""
		text := ""
		if len(c.errs) > 0 {
			text = "FORMAT ERROR"
		} else if bad {
			text = "PRETEND ERROR " + c.verdict
		}
		groups[bad] = append(groups[bad], place(1, fmt.Sprint(i+1), 8, fmt.Sprint(5000000000+h.nextFile%1000000*100+i), 20, clip(c.member, 17), 38, clip(c.patient, 19), 58, slash(c.birth), 71, slash(c.dos), 82, slash(c.dos), 93, c.code, 101, clip(c.diag, 7), 110, c.tax, 122, clip(c.id, 20), 137, c.npi[:min(9, len(c.npi))], 147, clip(c.payer, 5), 154, text))
	}
	return []byte("PRETEND CLEARINGHOUSE FILE SUMMARY\r\n\r\nERROR CLAIM DETAIL\r\n" + strings.Join(groups[true], "\r\n") + "\r\n\r\nACCEPTED CLAIM DETAIL\r\n" + strings.Join(groups[false], "\r\n") + "\r\n")
}

func (h *House) status(file string, claims []*claim) []byte {
	rows := []string{"PRETEND CLEARINGHOUSE EDI STATUS REPORT", ""}
	for i, c := range claims {
		st, msg, ref := "ACCEPTED", "CLAIM ACCEPTED FOR PROCESSING", "PRETEND"+c.id[max(0, len(c.id)-6):]
		if c.payerVerdict != "" {
			st, msg, ref = "REJECTED", "PRETEND PAYER REFUSED: "+c.payerVerdict, ""
		}
		rows = append(rows, place(5, file, 15, fmt.Sprint(5000000000+h.nextFile%1000000*100+i), 27, clip(c.id, 14), 42, clip(c.patient, 19), 62, clip(c.total, 9), 74, "PRETEND", 85, c.tax, 96, clip(c.payer, 5), 106, h.now().Format("01/02/2006"), 123, ref, 143, st, 153, msg))
	}
	return []byte(strings.Join(rows, "\r\n") + "\r\n")
}
