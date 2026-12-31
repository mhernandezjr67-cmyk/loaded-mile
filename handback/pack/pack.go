// Package pack writes the package an agency gets, and proves it against the books by
// reading it again.
package pack

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"loadedmile/handback/books"
)

// Item is one file of the package.
type Item struct {
	Name   string `json:"name"`
	Rows   *int   `json:"rows,omitempty"` // lines below the heading, for a list
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Check is one thing that was proved, or was not.
type Check struct {
	What string `json:"what"`
	OK   bool   `json:"ok"`
	Why  string `json:"why,omitempty"`
}

// Manifest lists what is in the package. It is its last file.
type Manifest struct {
	MadeUp   bool   `json:"made_up_data"`
	AgencyID string `json:"agency_id"`
	Agency   string `json:"agency_name"`
	AsOf     string `json:"as_of"`
	MadeBy   string `json:"made_by"`
	Totals   Totals `json:"totals"`
	Files    []Item `json:"files"`
}

// Totals are the sums the agency can hold against its own bank and lists.
type Totals struct {
	Trips         int64 `json:"trips"`
	Patients      int64 `json:"patients"`
	Claims        int64 `json:"claims"`
	ChargeCents   int64 `json:"charge_cents"`
	OwedCents     int64 `json:"still_owed_cents"`
	InsurersCents int64 `json:"paid_by_insurers_cents"`
	BankCents     int64 `json:"bank_cents"`
}

// Result is a finished package.
type Result struct {
	Manifest Manifest `json:"manifest"`
	Checks   []Check  `json:"checks"`
	Bytes    int64    `json:"bytes"`
	SHA256   string   `json:"sha256"` // of the whole zip
}

// OK says whether everything was proved.
func (r *Result) OK() bool {
	return len(r.Checks) > 0 && !slices.ContainsFunc(r.Checks, func(c Check) bool { return !c.OK })
}

type counter struct {
	w io.Writer
	h hash.Hash
	n int64
}

func (c *counter) Write(b []byte) (int, error) {
	c.h.Write(b)
	n, err := c.w.Write(b)
	c.n += int64(n)
	return n, err
}

type maker struct {
	z     *zip.Writer
	root  string
	at    time.Time
	items []Item
	names map[string]bool
}

func (m *maker) file(name string, rows *int, do func(io.Writer) error) error {
	w, err := m.z.CreateHeader(&zip.FileHeader{Name: m.root + "/" + name, Method: zip.Deflate, Modified: m.at})
	if err != nil {
		return err
	}
	c := &counter{w: w, h: sha256.New()}
	if err := do(c); err != nil {
		return err
	}
	m.items = append(m.items, Item{name, rows, c.n, hex.EncodeToString(c.h.Sum(nil))})
	return nil
}

// plain makes a name every computer can keep. Two that would become the same get a number.
func (m *maker) plain(folder, name string) string {
	s := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._- ", r) {
			return r
		}
		return '_'
	}, name)
	if s = strings.Trim(s, " ."); s == "" {
		s = "file"
	}
	if len(s) > 180 {
		s = strings.ToValidUTF8(s[len(s)-180:], "_") // the end says what kind it is
	}
	for i, t := 2, s; ; i++ {
		if k := strings.ToLower(folder + "/" + t); !m.names[k] {
			m.names[k] = true
			return folder + "/" + t
		}
		t = strconv.Itoa(i) + "-" + s
	}
}

// harmless keeps a spreadsheet from running a value as a formula.
func harmless(s string) string {
	if s == "" || !strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return s
	}
	if (s[0] == '+' || s[0] == '-') && strings.Trim(s[1:], "0123456789.,() -") == "" { // a phone or an amount
		return s
	}
	return "'" + s
}

// Make writes the package to f and proves it.
func Make(ctx context.Context, b *books.Books, agency, by string, f *os.File) (*Result, error) {
	r := &Result{}
	var sums books.Sums
	renamed := map[string]string{} // name in the books -> name in the package
	whole := &counter{w: f, h: sha256.New()}
	err := b.See(ctx, agency, func(v *books.View) (err error) {
		if sums, err = v.Sums(ctx); err != nil {
			return err
		}
		zone, err := time.LoadLocation(v.Agency.Timezone)
		if err != nil {
			zone = time.UTC
		}
		at := v.At.In(zone)
		m := &maker{z: zip.NewWriter(whole), root: agency + "-" + at.Format("2006-01-02"), at: at, names: map[string]bool{}}
		r.Manifest = Manifest{MadeUp: true, AgencyID: agency, Agency: v.Agency.Billing.Name, AsOf: at.Format(time.RFC3339), MadeBy: by,
			Totals: Totals{sums.Trips, sums.Patients, sums.Claims, sums.Charge, sums.Owed, sums.Paid, sums.Bank}}
		if err := m.file("START-HERE.txt", nil, func(w io.Writer) error { return start(w, &r.Manifest) }); err != nil {
			return err
		}
		for _, t := range books.Tables {
			n := 0
			if err := m.file("lists/"+t.Name+".csv", &n, func(w io.Writer) error {
				c := csv.NewWriter(w)
				c.UseCRLF = true
				var head []string
				for _, x := range t.Cols {
					head = append(head, x.Name)
				}
				c.Write(head) //nolint:errcheck // Flush tells
				if err := t.Rows(ctx, v, func(row ...string) error {
					n++
					for i := range row {
						row[i] = harmless(row[i])
					}
					return c.Write(row)
				}); err != nil {
					return err
				}
				c.Flush()
				return c.Error()
			}); err != nil {
				return fmt.Errorf("%s: %w", t.Name, err)
			}
		}
		if err := v.Files(ctx, func(folder, name string, _ time.Time, body []byte) error {
			to := m.plain("files/"+folder, name)
			renamed[folder+"/"+name] = to
			return m.file(to, nil, func(w io.Writer) error { _, err := w.Write(body); return err })
		}); err != nil {
			return err
		}
		r.Manifest.Files = m.items
		w, err := m.z.CreateHeader(&zip.FileHeader{Name: m.root + "/manifest.json", Method: zip.Deflate, Modified: at})
		if err != nil {
			return err
		}
		e := json.NewEncoder(w)
		e.SetIndent("", " ")
		return errors.Join(e.Encode(r.Manifest), m.z.Close())
	})
	if err != nil {
		return nil, err
	}
	r.Bytes, r.SHA256 = whole.n, hex.EncodeToString(whole.h.Sum(nil))
	z, err := zip.NewReader(f, r.Bytes)
	if err != nil {
		return nil, fmt.Errorf("the package can not be read again: %w", err)
	}
	r.Checks = prove(z, &sums, renamed)
	return r, nil
}

// Again holds a package against the books as they stand now, without making one.
func Again(ctx context.Context, b *books.Books, agency string, f io.ReaderAt, size int64) (*Result, error) {
	z, err := zip.NewReader(f, size)
	if err != nil {
		return nil, err
	}
	r := &Result{Bytes: size}
	renamed := map[string]string{}
	return r, b.See(ctx, agency, func(v *books.View) error {
		sums, err := v.Sums(ctx)
		if err != nil {
			return err
		}
		m := &maker{names: map[string]bool{}}
		if err := v.Files(ctx, func(folder, name string, _ time.Time, _ []byte) error {
			renamed[folder+"/"+name] = m.plain("files/"+folder, name)
			return nil
		}); err != nil {
			return err
		}
		r.Checks = prove(z, &sums, renamed)
		return nil
	})
}

func start(w io.Writer, m *Manifest) error {
	p := func(s string, a ...any) { fmt.Fprintf(w, strings.ReplaceAll(s, "\n", "\r\n"), a...) }
	p("%s: everything we keep for you\n\nAs of %s. Made-up data only.\n\n", cmp.Or(m.Agency, m.AgencyID), m.AsOf)
	p("THIS PACKAGE HOLDS PATIENTS' DATA. Keep it encrypted, and give it only to people who need it.\n\n")
	p("What is in it\n\n")
	p("  lists/            Tables that open in Excel or any other program (CSV, UTF-8)\n  files/sent/       Every claim file as it went out, byte for byte (X12 837)\n  files/received/   Every file that came back, byte for byte (X12 835, 277, 999 and text)\n  files/charts/     Every patient care report with its signatures (JSON)\n  files/letters/    Every letter to a patient\n  files/papers/     What was read from papers that came by mail or fax (JSON)\n  manifest.json     Every file with its size and SHA-256, to see that nothing is missing or changed\n\n")
	p("The totals\n\n  Trips                    %d\n  Patients                 %d\n  Claims                   %d\n  Charged                  $%s\n  Paid by insurers         $%s\n  Still owed               $%s\n\n", m.Totals.Trips, m.Totals.Patients, m.Totals.Claims, books.Dollars(m.Totals.ChargeCents), books.Dollars(m.Totals.InsurersCents), books.Dollars(m.Totals.OwedCents))
	p("The lists\n\nDays are written 2026-12-31. Amounts are dollars. A value that a spreadsheet would run as a formula has a ' before it.\nThe lists belong together by trip_number, claim_number and patient_number.\n")
	for _, t := range books.Tables {
		p("\n%s.csv\n%s\n", t.Name, t.What)
		for _, c := range t.Cols {
			if c.What != "" {
				p("  %-28s %s\n", c.Name, c.What)
			} else {
				p("  %s\n", c.Name)
			}
		}
	}
	return nil
}

type sheet struct {
	at    map[string]int
	rows  [][]string
	count int
}

// needed are the columns the proof looks at. The rest is not kept, as a list can have
// millions of rows.
var needed = map[string][]string{
	"trips":                {"trip_number", "charge", "insurance_paid", "patient_paid", "contractual_adjustment", "written_off", "sent_to_collections", "balance", "patient_number"},
	"patients":             {"patient_number"},
	"money":                {"entry_number", "account", "amount"},
	"claims":               {"claim_number", "trip_number", "carried_by", "claim_file"},
	"payer_payments":       {"payment_number", "paid", "payment_file", "check_or_trace_number"},
	"patient_bills":        {"trip_number", "balance"},
	"patient_bill_entries": {"trip_number", "amount"},
}

// sheetOf reads a list and keeps the columns named.
func sheetOf(r io.Reader, cols []string) (*sheet, int, error) {
	c := csv.NewReader(r)
	c.ReuseRecord = true
	head, err := c.Read()
	if err != nil {
		return nil, 0, err
	}
	t := &sheet{at: map[string]int{}}
	var from []int
	for _, n := range cols {
		i := slices.Index(head, n)
		if i < 0 {
			return nil, 0, fmt.Errorf("it has no column %s", n)
		}
		t.at[n] = len(from)
		from = append(from, i)
	}
	same := map[string]string{} // the same text is kept once
	for n := 0; ; n++ {
		row, err := c.Read()
		if errors.Is(err, io.EOF) {
			return t, n, nil
		}
		if err != nil {
			return nil, n, err
		}
		if len(from) == 0 {
			continue
		}
		keep := make([]string, len(from))
		for k, i := range from {
			x, ok := same[row[i]]
			if !ok {
				x = strings.Clone(row[i])
				same[x] = x
			}
			keep[k] = x
		}
		t.rows = append(t.rows, keep)
	}
}

func (s *sheet) get(r []string, col string) string { return r[s.at[col]] }

func cents(s string) int64 {
	neg := strings.HasPrefix(s, "-")
	a, b, _ := strings.Cut(strings.TrimPrefix(s, "-"), ".")
	n, err := strconv.ParseInt(a+(b + "00")[:2], 10, 64)
	if err != nil {
		return 1 << 60 // no sum can come out right with it
	}
	if neg {
		return -n
	}
	return n
}

// prove reads the package like a stranger would, and holds it against sums that were asked
// from the books in another way.
func prove(z *zip.Reader, s *books.Sums, renamed map[string]string) (out []Check) {
	say := func(what string, bad []string) {
		c := Check{What: what, OK: len(bad) == 0}
		if !c.OK {
			c.Why = strings.Join(bad[:min(3, len(bad))], "; ")
			if len(bad) > 3 {
				c.Why += fmt.Sprintf("; and %d more", len(bad)-3)
			}
		}
		out = append(out, c)
	}
	files := map[string]*zip.File{}
	for _, f := range z.File {
		_, n, _ := strings.Cut(f.Name, "/")
		files[n] = f
	}
	open := func(name string) (io.ReadCloser, error) {
		f := files[name]
		if f == nil {
			return nil, errors.New("it is not there")
		}
		return f.Open()
	}
	read := func(name string) ([]byte, error) {
		r, err := open(name)
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return io.ReadAll(r)
	}
	var m Manifest
	raw, err := read("manifest.json")
	if err == nil {
		err = json.Unmarshal(raw, &m)
	}
	if err != nil {
		say("The list of files can be read", []string{err.Error()})
		return out
	}

	var bad []string
	lists := map[string]*sheet{}
	for _, f := range m.Files {
		if err := func() error {
			r, err := open(f.Name)
			if err != nil {
				return err
			}
			defer r.Close()
			c := &counter{w: io.Discard, h: sha256.New()}
			all := io.TeeReader(r, c)
			if n, ok := strings.CutPrefix(f.Name, "lists/"); ok {
				t, rows, err := sheetOf(all, needed[strings.TrimSuffix(n, ".csv")])
				if err != nil {
					return err
				}
				if f.Rows == nil || rows != *f.Rows {
					return fmt.Errorf("it has %d rows, not what the list says", rows)
				}
				t.count = rows
				lists[strings.TrimSuffix(n, ".csv")] = t
			}
			if _, err := io.Copy(io.Discard, all); err != nil {
				return err
			}
			if c.n != f.Bytes || hex.EncodeToString(c.h.Sum(nil)) != f.SHA256 {
				return errors.New("it is not what was written")
			}
			return nil
		}(); err != nil {
			bad = append(bad, f.Name+": "+err.Error())
		}
	}
	say(fmt.Sprintf("Every one of the %d files is there and unchanged", len(m.Files)), bad)
	for _, t := range books.Tables {
		if lists[t.Name] == nil {
			say("The lists can be read", []string{t.Name + " can not"})
			return out
		}
	}

	bad = nil
	count := func(what string, have int, want int64) {
		if int64(have) != want {
			bad = append(bad, fmt.Sprintf("%s: %d in the package, %d in the books", what, have, want))
		}
	}
	folder := func(n string) (c int) {
		for k := range files {
			if strings.HasPrefix(k, "files/"+n+"/") {
				c++
			}
		}
		return c
	}
	for _, x := range []struct {
		n    string
		want int64
	}{{"trips", s.Trips}, {"patients", s.Patients}, {"claims", s.Claims}, {"payer_payments", s.Payments}, {"money", s.Entries}, {"patient_bills", s.Bills}, {"questions", s.Questions}, {"history", s.Steps}, {"letters", s.Letters}} {
		count(x.n, lists[x.n].count, x.want)
	}
	count("claim files", folder("sent"), s.Sent)
	count("files that came back", folder("received"), s.Received)
	count("patient reports", folder("charts"), s.Charts)
	count("letters", folder("letters"), s.Letters)
	count("papers", folder("papers"), s.Papers)
	say(fmt.Sprintf("Nothing is left out: %d trips, %d claims, %d payment lines, %d entries, %d steps, %d claim files, %d files that came back and %d letters", s.Trips, s.Claims, s.Payments, s.Entries, s.Steps, s.Sent, s.Received, s.Letters), bad)

	bad = nil
	trips := lists["trips"]
	var charge, owed int64
	known, people := map[string]bool{}, map[string]bool{}
	for _, r := range lists["patients"].rows {
		people[lists["patients"].get(r, "patient_number")] = true
	}
	var strangers []string
	for _, r := range trips.rows {
		id := trips.get(r, "trip_number")
		known[id] = true
		c, o := cents(trips.get(r, "charge")), cents(trips.get(r, "balance"))
		charge, owed = charge+c, owed+o
		for _, n := range []string{"insurance_paid", "patient_paid", "contractual_adjustment", "written_off", "sent_to_collections"} {
			c -= cents(trips.get(r, n))
		}
		if c != o {
			bad = append(bad, "trip "+id)
		}
		if p := trips.get(r, "patient_number"); p != "" && !people[p] {
			strangers = append(strangers, "trip "+id)
		}
	}
	say("On every trip the charge, less everything that was paid or taken off, is what is still owed", bad)
	bad = nil
	if charge != s.Charge || owed != s.Owed {
		bad = append(bad, fmt.Sprintf("charged %s and owed %s in the package, %s and %s in the books", books.Dollars(charge), books.Dollars(owed), books.Dollars(s.Charge), books.Dollars(s.Owed)))
	}
	say(fmt.Sprintf("All trips together: $%s charged, $%s still owed, the same as in the books", books.Dollars(s.Charge), books.Dollars(s.Owed)), bad)
	say("Every trip's patient is in the list of patients", strangers)

	bad = nil
	sum := map[string]int64{}
	var bank int64
	t := lists["money"]
	for _, r := range t.rows {
		n := cents(t.get(r, "amount"))
		sum[t.get(r, "entry_number")] += n
		if t.get(r, "account") == "bank" {
			bank += n
		}
	}
	for _, k := range slices.Sorted(maps.Keys(sum)) {
		if sum[k] != 0 {
			bad = append(bad, "entry "+k)
		}
	}
	if bank != s.Bank {
		bad = append(bad, "the bank: "+books.Dollars(bank)+", not "+books.Dollars(s.Bank))
	}
	say(fmt.Sprintf("Every one of the %d entries in the books adds up to zero, and the bank has $%s", len(sum), books.Dollars(s.Bank)), bad)

	bad = nil
	// Every file is opened once, for everything that has to be in it.
	inside := func(folder string, want map[string][]string, report func(file, text string)) {
		for _, f := range slices.Sorted(maps.Keys(want)) {
			b, _ := read(renamed[folder+"/"+f]) // a file that is not there holds nothing
			for _, x := range want[f] {
				if !slices.ContainsFunc(strings.Split(x, "\n"), func(s string) bool { return bytes.Contains(b, []byte(s)) }) {
					report(f, x)
				}
			}
		}
	}
	want := map[string][]string{}
	t = lists["claims"]
	filed := 0
	for _, r := range t.rows {
		n, f := t.get(r, "claim_number"), t.get(r, "claim_file")
		if !known[t.get(r, "trip_number")] {
			bad = append(bad, "claim "+n+" is for no trip")
		}
		if f == "" {
			continue
		}
		filed++
		x := "CLM*" + n + "*"
		if by := t.get(r, "carried_by"); by != "" {
			x += "\nCLM*" + by + "*" // either will do
		}
		want[f] = append(want[f], x)
	}
	inside("sent", want, func(f, x string) {
		bad = append(bad, "claim "+strings.TrimSuffix(strings.TrimPrefix(strings.Split(x, "\n")[0], "CLM*"), "*")+" is not in "+f)
	})
	say(fmt.Sprintf("Every one of the %d claims that went out is in its file", filed), bad)

	bad = nil
	var paid int64
	clear(want)
	t = lists["payer_payments"]
	for _, r := range t.rows {
		paid += cents(t.get(r, "paid"))
		if f := t.get(r, "payment_file"); f != "" {
			want[f] = append(want[f], strings.TrimPrefix(t.get(r, "check_or_trace_number"), "'"))
		}
	}
	inside("received", want, func(f, x string) { bad = append(bad, "payment "+x+" is not in "+f) })
	if paid != s.Paid {
		bad = append(bad, books.Dollars(paid)+" in the package, "+books.Dollars(s.Paid)+" in the books")
	}
	say(fmt.Sprintf("Every payment line is in the file it came from, and together they are $%s", books.Dollars(s.Paid)), bad)

	bad = nil
	due := map[string]int64{}
	t = lists["patient_bill_entries"]
	for _, r := range t.rows {
		due[t.get(r, "trip_number")] += cents(t.get(r, "amount"))
	}
	var balance int64
	t = lists["patient_bills"]
	for _, r := range t.rows {
		n := cents(t.get(r, "balance"))
		balance += n
		if due[t.get(r, "trip_number")] != n {
			bad = append(bad, "the bill for trip "+t.get(r, "trip_number"))
		}
	}
	if balance != s.Balance {
		bad = append(bad, books.Dollars(balance)+" in the package, "+books.Dollars(s.Balance)+" in the books")
	}
	say(fmt.Sprintf("Every patient's bill is the sum of its entries, together $%s", books.Dollars(s.Balance)), bad)
	return out
}
