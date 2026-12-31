package bank

import (
	"encoding/csv"
	"fmt"
	"html"
	"slices"
	"strings"
	"time"
)

// readOFX reads both kinds of OFX: the old one, whose fields have no closing tags, and the XML one.
func readOFX(s string, rules func(string) Rules) ([]Line, error) {
	up := strings.ToUpper(s)
	if !strings.Contains(up, "</OFX>") {
		return nil, fmt.Errorf("the file was cut off: it has no closing OFX tag")
	}
	var out []Line
	var account string
	var l *Line
	refs := map[string]bool{}
	for i := 0; i < len(s); {
		a := strings.IndexByte(s[i:], '<')
		if a < 0 {
			break
		}
		a += i
		b := strings.IndexByte(s[a:], '>')
		if b < 0 {
			return nil, fmt.Errorf("a tag is broken")
		}
		tag := strings.ToUpper(strings.TrimSpace(s[a+1 : a+b]))
		i = a + b + 1
		end := strings.IndexByte(s[i:], '<')
		if end < 0 {
			end = len(s) - i
		}
		val := strings.TrimSpace(html.UnescapeString(s[i : i+end]))
		switch tag {
		case "ACCTID":
			account = val
		case "CURDEF":
			if strings.ToUpper(val) != "USD" {
				return nil, fmt.Errorf("the account is in %s, not dollars", val)
			}
		case "STMTTRN":
			l = &Line{Account: account, stable: !rules(account).ChangingIDs}
		case "/STMTTRN":
			if l == nil || l.Date == "" {
				return nil, fmt.Errorf("a line has no date")
			}
			if l.Ref == "" {
				l.stable = false
			} else if l.stable {
				if refs[l.Account+"|"+l.Ref] {
					return nil, fmt.Errorf("the bank gave two lines the same number %s", l.Ref)
				}
				refs[l.Account+"|"+l.Ref] = true
			}
			if l.Fixes == "" {
				l.Removes = false
			}
			out, l = append(out, *l), nil
		}
		if l == nil {
			continue
		}
		var err error
		switch tag {
		case "TRNTYPE":
			l.Type = strings.ToUpper(val)
		case "DTPOSTED":
			var d time.Time
			if d, err = time.Parse("20060102", strings.ReplaceAll(val, "-", "")[:min(8, len(strings.ReplaceAll(val, "-", "")))]); err == nil {
				l.Date = d.Format(time.DateOnly)
			}
		case "TRNAMT":
			l.Cents, err = cents(val)
		case "FITID":
			l.Ref = val
		case "CHECKNUM":
			l.Check = digits(val)
		case "NAME", "MEMO":
			l.Text = strings.TrimSpace(l.Text + " " + val)
		case "CORRECTFITID":
			l.Fixes = val
		case "CORRECTACTION":
			l.Removes = strings.ToUpper(val) == "DELETE"
		}
		if err != nil {
			return nil, fmt.Errorf("a line cannot be read: %w", err)
		}
	}
	if account == "" {
		return nil, fmt.Errorf("the file names no account")
	}
	return out, nil
}

// way gives an amount the sign that a word such as CREDIT or DEBIT asks for. Without named, the amounts are known to have
// signs, and it only looks whether the two agree.
func way(cents int64, word string, named bool) (int64, error) {
	in, out := false, false
	switch strings.ToUpper(word) {
	case "CREDIT", "CR", "CREDITS", "DEPOSIT":
		in = true
	case "DEBIT", "DR", "DEBITS", "WITHDRAWAL":
		out = true
	case "C", "+", "IN":
		in = named
	case "D", "-", "OUT", "CHECK":
		out = named
	}
	switch {
	case !in && !out && named && cents != 0:
		return 0, fmt.Errorf("%q does not say whether money came in or went out", word)
	case in && cents < 0, out && cents > 0 && !named:
		return 0, fmt.Errorf("the amount and the word %s do not agree", word)
	case out && cents > 0:
		return -cents, nil
	}
	return cents, nil
}

func readCSV(s, account string, r Rules) ([]Line, error) {
	if r.DateColumn == "" || r.AmountColumn == "" && r.CreditColumn == "" {
		return nil, fmt.Errorf("this looks like a spreadsheet, and nobody has told us which column is which for this bank")
	}
	if !strings.HasSuffix(s, "\n") && !r.NoLastNewline { // half a last row would come back whole tomorrow, as a second deposit
		return nil, fmt.Errorf("the spreadsheet may be cut off: its last row does not end")
	}
	rd := csv.NewReader(strings.NewReader(s))
	rd.TrimLeadingSpace = true
	rd.FieldsPerRecord = -1 // rows are counted below
	rows, err := rd.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("the spreadsheet cannot be read: %w", err)
	}
	named := []string{r.DateColumn, r.AmountColumn, r.CreditColumn, r.DebitColumn, r.WayColumn, r.TextColumn, r.RefColumn, r.CheckColumn, r.AccountColumn}
	above := 0
	for i, row := range rows[:min(len(rows), 30)] { // some banks write a few lines about the account above the names of the columns
		if !slices.ContainsFunc(named, func(n string) bool {
			return n != "" && !slices.ContainsFunc(row, func(h string) bool { return strings.EqualFold(strings.TrimSpace(h), n) })
		}) {
			above = i
			break
		}
	}
	rows = rows[above:]
	col := map[string]int{}
	for i, h := range rows[0] {
		h = strings.ToLower(strings.TrimSpace(h))
		if _, twice := col[h]; twice && h != "" {
			return nil, fmt.Errorf("two columns are called %q", h)
		}
		col[h] = i
	}
	for _, need := range named {
		if _, ok := col[strings.ToLower(need)]; need != "" && !ok {
			return nil, fmt.Errorf("there is no column called %q", need)
		}
	}
	layout := map[string]string{"": "2006-01-02", "YYYY-MM-DD": "2006-01-02", "MM/DD/YYYY": "1/2/2006", "MM/DD/YY": "1/2/06", "YYYYMMDD": "20060102"}[r.DateFormat]
	if layout == "" {
		return nil, fmt.Errorf("unknown date format %q", r.DateFormat)
	}
	var out []Line
	for n, row := range rows[1:] {
		get := func(name string) string {
			if name == "" {
				return ""
			}
			return strings.TrimSpace(row[col[strings.ToLower(name)]])
		}
		if strings.Join(row, "") == "" {
			continue
		}
		n += above
		if len(row) < len(rows[0]) || strings.TrimSpace(strings.Join(row[len(rows[0]):], "")) != "" { // commas too many at the end are harmless
			return nil, fmt.Errorf("row %d has %d fields and there are %d columns", n+2, len(row), len(rows[0]))
		}
		d, err := time.Parse(layout, get(r.DateColumn))
		if err != nil {
			return nil, fmt.Errorf("row %d has no date we can read", n+2)
		}
		l := Line{Account: account, Date: d.Format(time.DateOnly), Ref: get(r.RefColumn), Check: digits(get(r.CheckColumn)), Text: get(r.TextColumn)}
		if a := get(r.AccountColumn); a != "" {
			l.Account = a
		}
		l.stable = l.Ref != "" && !r.ChangingIDs
		if r.AmountColumn != "" {
			if l.Cents, err = cents(get(r.AmountColumn)); err == nil {
				l.Cents, err = way(l.Cents, get(r.WayColumn), r.WayColumn != "")
			}
			for i, h := range rows[0] { // a column that nobody told us about must not say the opposite
				if err == nil && r.WayColumn == "" && !strings.EqualFold(strings.TrimSpace(h), r.TextColumn) {
					if _, other := way(l.Cents, strings.TrimSpace(row[i]), false); other != nil {
						return nil, fmt.Errorf("row %d has the amount %s, and its column %q says %s. Name that column as direction_column in the setup", n+2, get(r.AmountColumn), strings.TrimSpace(h), strings.TrimSpace(row[i]))
					}
				}
			}
		} else {
			in, out := get(r.CreditColumn), get(r.DebitColumn)
			switch {
			case in != "" && out != "":
				err = fmt.Errorf("it has money both in and out")
			case in != "":
				l.Cents, err = cents(in)
			case out != "":
				if l.Cents, err = cents(out); l.Cents > 0 {
					l.Cents = -l.Cents
				}
			default:
				err = fmt.Errorf("it has no amount")
			}
		}
		if err != nil {
			return nil, fmt.Errorf("row %d cannot be read: %w", n+2, err)
		}
		out = append(out, l)
	}
	return out, nil
}
