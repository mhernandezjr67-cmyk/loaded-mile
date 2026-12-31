// Package pretend is a make-believe set of payers for tests and demos. It reads
// real 270 files, looks people up in a made-up list, and answers with 271 files
// laid out like the samples Medicare publishes. It listens on this computer only.
package pretend

import (
	"fmt"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Policy is one made-up policy at one payer.
type Policy struct {
	Payer                   string // the number in the question's NM109
	Last, First, Birth, Sex string
	Number                  string
	From, To                string
	Lines                   []string // extra benefit segments, without the terminator
	Bare                    bool     // no standard EB line: Lines are the whole answer
	Insured                 []string // last, first: the policy is theirs
	Died                    string
}

type House struct {
	User, Password string
	Policies       []Policy
	Claims         []Claim
	Approve        func(q string) []string // the decision segments for a 278; nil approves in full
	Inquire        func(q string) []string // the patient and the cases for a 278 inquiry; nil knows of none
	Medicare       string                  // this payer needs a number and never searches by name

	mu    sync.Mutex
	Asked []string // every question, raw
	Fault func(n int, w http.ResponseWriter, payer string) (handled bool, change func(string) string)
}

// SetFault changes how answers go wrong, also while questions are coming in.
func (h *House) SetFault(f func(n int, w http.ResponseWriter, payer string) (handled bool, change func(string) string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.Fault = f
}

// Heard returns every question so far.
func (h *House) Heard() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.Asked...)
}

func compact(s string) string { return strings.ReplaceAll(s, "-", "") }

func (h *House) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		http.Error(w, "not a form", 400)
		return
	}
	f := func(k string) string { return r.FormValue(k) }
	if f("UserName") != h.User || f("Password") != h.Password {
		http.Error(w, "no", 401)
		return
	}
	q := f("Payload")
	h.mu.Lock()
	h.Asked = append(h.Asked, q)
	n, fault := len(h.Asked), h.Fault
	h.mu.Unlock()
	var raw, payer string
	reply := "X12_271_Response_005010X279A1"
	if strings.HasPrefix(f("PayloadType"), "X12_276") {
		reply = "X12_277_Response_005010X212"
		raw, payer = h.status(q)
	} else if f("PayloadType") == "X12_278_Request_005010X215" {
		reply = "X12_278_Response_005010X215"
		raw, payer = h.inquire(q)
	} else if strings.HasPrefix(f("PayloadType"), "X12_278") {
		reply = "X12_278_Response_005010X217"
		raw, payer = h.approve(q)
	} else {
		raw, payer = h.answer(q)
	}
	if fault != nil {
		done, change := fault(n, w, payer)
		if done {
			return
		}
		if change != nil {
			raw = change(raw)
		}
	}
	m := multipart.NewWriter(w)
	w.Header().Set("Content-Type", m.FormDataContentType())
	for _, x := range [][2]string{{"PayloadType", reply}, {"ProcessingMode", "RealTime"}, {"PayloadID", f("PayloadID")}, {"TimeStamp", time.Now().UTC().Format("2006-01-02T15:04:05Z")},
		{"SenderID", f("ReceiverID")}, {"ReceiverID", f("SenderID")}, {"CORERuleVersion", "2.2.0"}, {"ErrorCode", "Success"}, {"ErrorMessage", ""}, {"Payload", raw}} {
		m.WriteField(x[0], x[1])
	}
	m.Close()
}

func (h *House) answer(q string) (string, string) {
	at := parts(q)
	payer, trace := at("NM1PR", 9), at("TRN", 2)
	last, first, number, birth := at("NM1IL", 3), at("NM1IL", 4), at("NM1IL", 9), at("DMG", 2)
	var body []string
	add := func(s ...string) { body = append(body, s...) }
	add("ST*271*0001*005010X279A1", "BHT*0022*11*"+trace+"*20261230*0900", "HL*1**20*1", "NM1*PR*2*SAMPLE PAYER*****PI*"+payer, "HL*2*1*21*1", "NM1*1P*2*"+at("NM11P", 3)+"*****XX*"+at("NM11P", 9), "HL*3*2*22*0", "TRN*2*"+trace+"*"+at("TRN", 3))
	var hit *Policy
	near := ""
	for i := range h.Policies {
		p := &h.Policies[i]
		if p.Payer != payer {
			continue
		}
		same := (birth == "" || compact(p.Birth) == birth) && (first == "" || p.First == first)
		if number != "" && p.Number == number {
			if p.Last != last {
				near = "73"
			} else if birth != "" && compact(p.Birth) != birth {
				near = "71"
			} else {
				hit = p
			}
		} else if number == "" && p.Last == last && same {
			hit = p
		}
	}
	who := func(l, f, n string) string {
		s := "NM1*IL*1*" + l + "*" + f
		if n != "" {
			s += "****MI*" + n
		}
		return s
	}
	switch {
	case hit == nil:
		add(who(last, first, number))
		if near == "" {
			near = "75"
			if number != "" {
				near = "72"
			}
		}
		add("AAA*N**" + near + "*C")
	default:
		if len(hit.Insured) == 2 {
			body[6] = "HL*3*2*22*1"
			add(who(hit.Insured[0], hit.Insured[1], hit.Number), "N3*9 PARENT ROAD", "N4*HOUSTON*TX*77003", "DMG*D8*19850303*F", "HL*4*3*23*0", "NM1*03*1*"+hit.Last+"*"+hit.First, "INS*N*19")
		} else {
			add(who(hit.Last, hit.First, hit.Number))
		}
		add("N3*1 SAMPLE STREET", "N4*HOUSTON*TX*77000", "DMG*D8*"+compact(hit.Birth)+"*"+hit.Sex)
		if hit.Died != "" {
			add("DTP*442*D8*" + compact(hit.Died))
		}
		when := "DTP*291*D8*" + compact(hit.From)
		if hit.To != "" {
			when = "DTP*291*RD8*" + compact(hit.From) + "-" + compact(hit.To)
		}
		if !hit.Bare {
			if payer == h.Medicare {
				add("EB*1**30^10^45*MA", when, "MSG*0 - Beneficiary insured due to age OASI", "EB*C**30*MA**29*1676", "EB*1**30^2^3^42*MB", when, "MSG*0 - Beneficiary insured due to age OASI", "EB*C**30*MB**23*257", "DTP*291*RD8*20260101-20261231", "EB*A**30*MB**27**.2", "DTP*291*RD8*20260101-20261231")
			} else {
				add("EB*1**30", when)
			}
		}
		add(hit.Lines...)
	}
	return seal(q, "HB", "005010X279A1", body), payer
}

// parts reads a question into its segments. NM1, DTP and REF are named with their first element.
func parts(q string) func(k string, i int) string {
	get := map[string][]string{}
	for _, s := range strings.Split(q, q[105:106]) {
		p := strings.Split(s, q[3:4])
		k := p[0]
		if k == "NM1" || k == "DTP" || k == "REF" {
			k += p[1]
		}
		get[k] = p
	}
	return func(k string, i int) string {
		if i < len(get[k]) {
			return strings.TrimSpace(get[k][i])
		}
		return ""
	}
}

// seal puts the envelope around an answer, in the separators the question used.
func seal(q, group, version string, body []string) string {
	at := parts(q)
	out := []string{fmt.Sprintf("ISA*00*          *00*          *ZZ*%-15s*ZZ*%-15s*261230*0900*^*00501*%s*0*T*:", "PRETEND", at("ISA", 6), at("ISA", 13)), "GS*" + group + "*PRETEND*" + at("ISA", 6) + "*20261230*0900*1*X*" + version}
	out = append(append(out, body...), fmt.Sprintf("SE*%d*0001", len(body)+1), "GE*1*1", "IEA*1*"+at("ISA", 13))
	for i, s := range out {
		out[i] = strings.NewReplacer("*", q[3:4], "^", q[82:83], ":", q[104:105]).Replace(s)
	}
	return strings.Join(out, q[105:106]) + q[105:106]
}
