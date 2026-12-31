package load

import (
	"fmt"
	"strings"

	"loadedmile/migrate/internal/columns"
	"loadedmile/migrate/internal/table"
	"loadedmile/migrate/internal/value"
)

// reader reads the fields of one row through its mapping.
type reader struct {
	b     *builder
	t     *table.Table
	m     *columns.Mapping
	at    map[string]int
	row   *table.Row
	extra map[string]string
	bad   []string // fields that could not be read
}

func newReader(b *builder, t *table.Table, m *columns.Mapping) *reader {
	r := &reader{b: b, t: t, m: m, at: map[string]int{}}
	for i, c := range m.Columns {
		if c.Field != "" && i < len(t.Columns) {
			r.at[c.Field] = i
		}
	}
	return r
}

func (r *reader) has(f string) bool { _, ok := r.at[f]; return ok }

func (r *reader) from() string { return fmt.Sprintf("%s:%d", r.t.ID, r.row.At) }

// set points the reader at a row. It returns why the row can not be used, if so.
func (r *reader) set(row *table.Row) (string, string) {
	r.row, r.bad, r.extra = row, nil, map[string]string{}
	if row.Bad != "" {
		return "row_broken", row.Note
	}
	for i, c := range r.m.Columns {
		if i < len(row.Cells) && c.Field == "" && c.State != columns.Private && strings.TrimSpace(row.Cells[i]) != "" {
			r.extra[c.Name] = row.Cells[i]
		}
	}
	for f, i := range r.at {
		switch columns.ByName(f).Type {
		case "money":
			if _, err := value.Cents(row.Cells[i]); err != nil {
				return "money_unreadable", fmt.Sprintf("%s is %q", r.t.Columns[i], row.Cells[i])
			}
		case "id":
			if _, err := value.ID(row.Cells[i]); (err != nil || excelError(row.Cells[i])) && (strings.HasSuffix(f, ".no") || f == "payment.check_no") {
				return "number_damaged", fmt.Sprintf("%s is %q", r.t.Columns[i], row.Cells[i])
			}
		}
	}
	for f, i := range r.at {
		if excelError(row.Cells[i]) {
			r.miss(f)
		}
	}
	return "", ""
}

func (r *reader) raw(f string) string {
	i, ok := r.at[f]
	if !ok || i >= len(r.row.Cells) {
		return ""
	}
	if excelError(r.row.Cells[i]) {
		return ""
	}
	return r.row.Cells[i]
}

// excelError: what a spreadsheet leaves behind when a formula breaks.
func excelError(s string) bool {
	switch strings.TrimSpace(s) {
	case "#REF!", "#VALUE!", "#NAME?", "#DIV/0!", "#NULL!", "#NUM!", "#####":
		return true
	}
	return false
}

func (r *reader) str(f string) string {
	s := strings.TrimSpace(r.raw(f))
	if value.Blank(s) {
		return ""
	}
	return s
}

func (r *reader) name(f string) string { return value.Name(r.raw(f)) }

func (r *reader) id(f string) string { s, _ := value.ID(r.raw(f)); return s }

func (r *reader) miss(f string) {
	r.bad = append(r.bad, f)
	r.extra[r.t.Columns[r.at[f]]] = r.row.Cells[r.at[f]]
}

func (r *reader) date(f string) string {
	i, ok := r.at[f]
	if !ok {
		return ""
	}
	d, _, err := value.Date(r.raw(f), r.m.Columns[i].Order, r.b.today)
	if err != nil {
		r.miss(f)
	}
	return d
}

func (r *reader) clock(f string) string {
	if !r.has(f) {
		return ""
	}
	c, err := value.Clock(r.raw(f))
	if err != nil {
		var e2 error
		if _, c, e2 = value.Date(r.raw(f), r.m.Columns[r.at[f]].Order, r.b.today); e2 != nil {
			r.miss(f)
			return ""
		}
	}
	return c
}

func (r *reader) try(f string, read func(string) (string, error)) string {
	if !r.has(f) {
		return ""
	}
	s, err := read(r.raw(f))
	if err != nil {
		r.miss(f)
	}
	return s
}

func (r *reader) tenths(f string) int64 {
	if !r.has(f) {
		return 0
	}
	n, err := value.Tenths(r.raw(f))
	if err != nil {
		r.miss(f)
	}
	return n
}

// money returns nil when the file does not say.
func (r *reader) money(f string) *int64 {
	if !r.has(f) || value.Blank(r.raw(f)) {
		return nil
	}
	n, _ := value.Cents(r.raw(f)) // set has already refused rows with bad amounts
	return &n
}

func (r *reader) word(f string) string {
	s := strings.TrimSpace(r.raw(f))
	if s == "" {
		return ""
	}
	return r.m.Words[f][s]
}

// agency is the one this row names, or the only one there is.
func (r *reader) agency() string {
	if a := r.word("agency"); a != "" {
		return a
	}
	return r.b.in.AgencyID
}

func (r *reader) address(pre string) Address {
	a := Address{Street: value.Name(r.raw(pre + "street")), City: value.Name(r.raw(pre + "city")), State: r.try(pre+"state", value.State), Zip: r.try(pre+"zip", value.Zip)}
	if x := value.Name(r.raw(pre + "street2")); x != "" {
		a.Street = strings.TrimSpace(a.Street + " " + x)
	}
	return a
}

func (r *reader) insurance() []Insurance {
	var out []Insurance
	for i, pre := range []string{"insurance.", "insurance2.", "insurance3."} {
		x := Insurance{Order: i + 1, PayerName: value.Name(r.raw(pre + "payer_name")), PayerNo: r.id(pre + "payer_no"), PayerKind: r.word(pre + "payer_kind"), MemberID: r.id(pre + "member_id"), GroupNo: r.id(pre + "group_no")}
		if x.PayerName == "" && x.MemberID == "" && x.PayerNo == "" {
			continue
		}
		if i == 0 && r.has("insurance.order") {
			n, ok := columns.Order(r.raw("insurance.order"))
			if !ok && r.str("insurance.order") != "" {
				r.miss("insurance.order")
			}
			x.Order = n
		}
		out = append(out, x)
	}
	return out
}

// person reads the patient in this row. ok is false when the row names nobody.
func (r *reader) person() (p *Patient, ok bool) {
	p = &Patient{MiddleName: r.name("patient.middle_name"), Suffix: value.Suffix(r.str("patient.suffix")), LastName: r.name("patient.last_name"), FirstName: r.name("patient.first_name"),
		BirthDate: r.date("patient.birth_date"), DeathDate: r.date("patient.death_date"), Sex: r.try("patient.sex", value.Sex), Phone: r.try("patient.phone", phone), Email: r.try("patient.email", email), Address: r.address("patient.")}
	no := r.id("patient.no")
	if p.LastName == "" && r.has("patient.full_name") {
		full := r.name("patient.full_name")
		l, f, m, s, good := value.Split(full)
		if good {
			p.LastName, p.FirstName = l, f
			if m != "" {
				p.MiddleName = m
			}
			if s != "" {
				p.Suffix = s
			}
		} else {
			p.LastName = full
			r.b.problem("name_not_split", no+full, r, no, fmt.Sprintf("%q", full), 0)
		}
	} else if p.Suffix == "" {
		// "SMITH JR" in the last name column.
		if w := strings.Fields(p.LastName); len(w) > 1 {
			switch s := value.Suffix(w[len(w)-1]); s {
			case "JR", "SR", "II", "III", "IV":
				p.LastName, p.Suffix = strings.Join(w[:len(w)-1], " "), s
			}
		}
	}
	for i, c := range r.m.Columns {
		if c.State == columns.Private && i < len(r.row.Cells) {
			if d := value.Digits(r.row.Cells[i]); len(d) == 9 && isSSN(c.Name) && d != "000000000" && d != "999999999" && d != "123456789" {
				p.ssn = d
			}
		}
	}
	if no != "" {
		p.OldNumbers = []string{no}
		p.key = "no:" + no
		return p, true
	}
	if p.LastName == "" && p.FirstName == "" {
		return nil, false
	}
	p.OldNumbers = []string{}
	id := []string{value.Key(p.LastName), value.Key(p.FirstName), value.Key(p.MiddleName), p.Suffix, p.BirthDate, p.Sex, value.Digits(p.Phone), value.Key(p.Address.Street), p.Address.Zip}
	if p.BirthDate == "" {
		// Not enough to say two such rows are one person. The key holds nothing about
		// where the row stands, since that changes with every export.
		no := r.id("trip.no") + "|" + r.id("claim.no")
		if no == "|" {
			no = strings.Join(r.row.Cells, "|")
		}
		id = append(id, no)
	}
	p.key = "who:" + Hash(strings.Join(id, "|")) + Hash("2"+strings.Join(id, "|"))
	return p, true
}

// phone and email stay as written, but only when they can be one.
func phone(s string) (string, error) {
	if value.Blank(s) {
		return "", nil
	}
	if n := len(value.Digits(s)); n < 7 || n > 20 {
		return "", value.ErrRead
	}
	return strings.TrimSpace(s), nil
}

func email(s string) (string, error) {
	if value.Blank(s) {
		return "", nil
	}
	if s = strings.TrimSpace(s); !strings.Contains(s, "@") || strings.ContainsAny(s, " ") {
		return "", value.ErrRead
	}
	return s, nil
}

func isSSN(name string) bool {
	for _, w := range columns.Reduce(name) {
		if w == "ssn" || w == "social" || w == "soc" {
			return true
		}
	}
	return false
}
