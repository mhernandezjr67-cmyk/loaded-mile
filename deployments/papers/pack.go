package papers

import (
	"archive/zip"
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"loadedmile/deployments/rules"
)

// File is an upload.
type File struct {
	Name, Type string
	Body       []byte
}

var plain = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safe(s string) string { return strings.Trim(plain.ReplaceAllString(s, "-"), "-.") }

// Pack makes the packet of these lines: a workbook in the order of the state's own form, a log
// for each day of each person, and the papers that prove every amount. get reads an upload.
func Pack(b *rules.Book, lines []rules.Line, from, until, kind string, now time.Time, get func(id string) (*File, error)) ([]byte, string, error) {
	m := &b.Mission
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	put := func(name string, body []byte) error {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now.UTC()})
		if err == nil {
			_, err = w.Write(body)
		}
		return err
	}
	// The papers, each once, and where each lies.
	where := map[string]string{}
	add := func(id, name string) error {
		if id == "" || where[id] != "" {
			return nil
		}
		f, err := get(id)
		if err != nil {
			return fmt.Errorf("the file for %s: %w", name, err)
		}
		where[id] = name + strings.ToLower(path.Ext(safe(f.Name)))
		return put(where[id], f.Body)
	}
	for _, x := range [][2]string{{m.SMAFile, "1-assignment/State-Mission-Assignment"}, {m.Tasking, "1-assignment/Mission-Tasking"}, {b.Settings.PolicyFile, "4-pay/Pay-Policy"}} {
		if err := add(x[0], x[1]); err != nil {
			return nil, "", err
		}
	}
	days := map[string]bool{} // person/day whose log goes with it
	for i, l := range lines {
		folder := "5-receipts"
		if l.Tab == "labor" || l.Tab == "backfill" {
			folder = "4-pay"
		}
		for k, id := range l.Files {
			name := fmt.Sprintf("%s/%s-%s", folder, l.Day, safe(cmp.Or(l.Who, l.What)))
			if folder == "5-receipts" {
				name = fmt.Sprintf("%s/%03d-%s-%s-%d", folder, i+1, l.Day, l.Tab, k+1)
			}
			base := name
			for n := 2; slices.ContainsFunc(slices.Collect(maps.Values(where)), func(s string) bool { return strings.TrimSuffix(s, path.Ext(s)) == name }); n++ {
				name = fmt.Sprintf("%s-%d", base, n)
			}
			if err := add(id, name); err != nil {
				return nil, "", err
			}
		}
		if l.Person != "" && l.Tab != "backfill" {
			days[l.Person+"/"+l.Day] = true
		}
	}
	logs := 0
	for i := range m.People {
		p := &m.People[i]
		for _, t := range b.Days(p, now) {
			// Also days without a line of their own, such as one a hotel or a vehicle needs.
			if !days[p.ID+"/"+t.Day] && (t.Day < from || t.Day > until || t.Signed == nil) {
				continue
			}
			logs++
			if err := put(fmt.Sprintf("3-logs/%s-%s.pdf", t.Day, safe(p.Name)), Form214(b, p, &t)); err != nil {
				return nil, "", err
			}
		}
	}
	if err := put("2-invoice/Reimbursement.xlsx", Workbook(book(b, lines, from, until, where), now)); err != nil {
		return nil, "", err
	}
	if err := put("READ-FIRST.txt", []byte(strings.ReplaceAll(first(b, lines, from, until, kind, logs, where), "\n", "\r\n"))); err != nil {
		return nil, "", err
	}
	if err := z.Close(); err != nil {
		return nil, "", err
	}
	h := sha256.Sum256(out.Bytes())
	return out.Bytes(), hex.EncodeToString(h[:]), nil
}

func hours(min int) float64 { return float64(min*100/60) / 100 }

func book(b *rules.Book, lines []rules.Line, from, until string, where map[string]string) []Sheet {
	m := &b.Mission
	by := map[string][]rules.Line{}
	for _, l := range lines {
		by[l.Tab] = append(by[l.Tab], l)
	}
	sum := Sheet{Name: "Invoice", Wide: []float64{34, 60, 14}}
	row := func(v ...any) { sum.Rows = append(sum.Rows, v) }
	row("Responding agency", b.Settings.Name)
	row("Address", b.Settings.Address)
	row("Contact", b.Settings.Contact)
	row("Send the packet to", strings.TrimSpace(m.Office.Name+"  "+m.Office.Email))
	row("Incident", m.Name)
	row("State Mission Assignment", m.SMA)
	row("STAR", m.Star)
	row("Place", m.Place)
	row("Work", m.Work)
	row("Days in this packet", long(from)+" to "+long(until))
	row("")
	for _, t := range rules.Tabs {
		if len(by[t]) > 0 {
			row(rules.TabWords[t], fmt.Sprintf("%d lines", len(by[t])), rules.Sum(by[t]))
		}
	}
	row("Total", "", rules.Sum(lines))
	out := []Sheet{sum}
	proof := func(l rules.Line) string {
		var s []string
		for _, f := range l.Files {
			s = append(s, where[f])
		}
		return strings.Join(s, ", ")
	}
	for _, t := range rules.Tabs {
		if len(by[t]) == 0 {
			continue
		}
		s := Sheet{Name: rules.TabWords[t], Head: 1}
		switch t {
		case "labor", "backfill":
			s.Wide = []float64{12, 26, 26, 10, 10, 12, 12, 12, 44}
			s.Rows = append(s.Rows, []any{"Date", "Name", "Role or for whom", "Hours", "Overtime", "Rate", "Benefits", "Amount", "Proof"})
			for _, l := range by[t] {
				s.Rows = append(s.Rows, []any{l.Day, l.Who, l.What, hours(l.Min), hours(l.Over), l.Rate, l.Fringe, l.Cents, proof(l)})
			}
			s.Rows = append(s.Rows, []any{"Total", "", "", "", "", "", "", rules.Sum(by[t])})
		case "equipment":
			s.Wide = []float64{12, 34, 34, 16, 16, 10, 12, 12}
			s.Rows = append(s.Rows, []any{"Date", "Vehicle", "Operators", "Make", "Model", "Hours", "Rate", "Amount"})
			for _, l := range by[t] {
				u := rules.Unit{}
				for _, x := range m.Units {
					if strings.HasPrefix(l.Key, "equipment/"+x.ID+"/") {
						u = x
					}
				}
				s.Rows = append(s.Rows, []any{l.Day, l.What, l.Who, u.Make, strings.TrimSpace(fmt.Sprint(u.Model, map[bool]string{true: fmt.Sprintf(", %d", u.Year)}[u.Year > 0])), hours(l.Min), l.Rate, l.Cents})
			}
			s.Rows = append(s.Rows, []any{"Total", "", "", "", "", "", "", rules.Sum(by[t])})
		default:
			s.Wide = []float64{12, 34, 70, 12, 44}
			s.Rows = append(s.Rows, []any{"Date", "Who", "What", "Amount", "Proof"})
			for _, l := range by[t] {
				s.Rows = append(s.Rows, []any{l.Day, l.Who, l.What, l.Cents, proof(l)})
			}
			s.Rows = append(s.Rows, []any{"Total", "", "", rules.Sum(by[t])})
		}
		out = append(out, s)
	}
	return out
}

func first(b *rules.Book, lines []rules.Line, from, until, kind string, logs int, where map[string]string) string {
	m := &b.Mission
	var s strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&s, f+"\n", a...) }
	p("Reimbursement packet: %s, State Mission Assignment %s", m.Name, cmp.Or(m.SMA, "(number missing)"))
	p("%s, %s to %s%s", b.Settings.Name, long(from), long(until), map[string]string{"part": ". This is a part of a longer deployment", "supplement": ". This is a supplement to an earlier packet"}[kind])
	p("Total: %s", rules.Dollars(rules.Sum(lines)))
	p("")
	p("What the state asks for (%s):", rules.Guide)
	tick := func(ok bool, what, at string) {
		if ok {
			p("  [x] %s: %s", what, at)
		} else {
			p("  [ ] %s: STILL MISSING", what)
		}
	}
	tick(m.SMAFile != "", "State Mission Assignment (form 213)", where[m.SMAFile])
	tick(m.Tasking != "", "Mission tasking", where[m.Tasking])
	p("  [ ] Texas Standard Incident Reimbursement Form: copy it from 2-invoice/Reimbursement.xlsx, whose tabs are in nearly the same order")
	p("  [ ] Voucher B-13: the regional office makes it")
	tick(logs > 0, "Activity logs ICS 214", fmt.Sprintf("%d in 3-logs", logs))
	hired := slices.ContainsFunc(lines, func(l rules.Line) bool { return l.Tab == "labor" && len(l.Files) > 0 })
	if hired {
		tick(b.Settings.PolicyFile != "", "Pay policy", where[b.Settings.PolicyFile])
		p("  [x] Pay stubs and timesheets: 4-pay")
	}
	for _, v := range b.Drives {
		if slices.ContainsFunc(lines, func(l rules.Line) bool { return l.Key == "drives/"+v.ID }) {
			p("  [x] Map for %s to %s: %s", v.From, v.To, v.Map)
		}
	}
	p("  [x] Receipts with proof of payment: 5-receipts")
	p("")
	p("The logs were signed electronically. Ask the regional office whether it wants them signed by hand.")
	return s.String()
}
