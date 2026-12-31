package bank

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type record struct {
	code   string
	fields []string // after the code
	raw    string   // text after the code, for 16 records
	lines  int      // physical lines, 88s included
}

// join puts 88 records back onto the record they continue.
func join(s string) ([]record, error) {
	var out []record
	open := false // the last line ended inside a text field
	for n, line := range strings.Split(strings.ReplaceAll(s, "\r", "\n"), "\n") {
		line = strings.TrimRight(line, " \t")
		if line == "" {
			continue
		}
		code, rest, ok := strings.Cut(line, ",")
		if !ok || len(code) != 2 {
			return nil, fmt.Errorf("line %d is not a BAI2 record", n+1)
		}
		ended := strings.HasSuffix(rest, "/")
		rest = strings.TrimSuffix(rest, "/")
		if code != "88" {
			out = append(out, record{code: code, raw: rest, lines: 1})
		} else {
			if len(out) == 0 {
				return nil, fmt.Errorf("line %d continues nothing", n+1)
			}
			last := &out[len(out)-1]
			if !open {
				last.raw += ","
			}
			last.raw += rest
			last.lines++
		}
		open = !ended
	}
	for i := range out {
		out[i].fields = strings.Split(out[i].raw, ",")
	}
	return out, nil
}

func (r record) f(n int) string {
	if n < len(r.fields) {
		return strings.TrimSpace(r.fields[n])
	}
	return ""
}

func num(s string) (int64, error) {
	if s = strings.TrimPrefix(strings.TrimSpace(s), "+"); s == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a whole number", s)
	}
	return n, nil
}

// skipFunds steps over the funds type at i and the extra fields some types bring.
func (r record) skipFunds(i int) (int, error) {
	switch strings.ToUpper(r.f(i)) {
	case "", "0", "1", "2", "Z":
		return i + 1, nil
	case "V":
		return i + 3, nil
	case "S":
		return i + 4, nil
	case "D":
		n, err := num(r.f(i + 1))
		if err != nil || n < 0 || n > 100 {
			return 0, fmt.Errorf("a list of value dates is broken")
		}
		return i + 2 + int(2*n), nil
	}
	return 0, fmt.Errorf("unknown funds type %q", r.f(i))
}

func readBAI(s string, rules func(string) Rules) ([]Line, error) {
	recs, err := join(s)
	if err != nil {
		return nil, err
	}
	if len(recs) < 2 || recs[0].code != "01" || recs[len(recs)-1].code != "99" {
		return nil, fmt.Errorf("the file was cut off: it has no closing 99 record")
	}
	var out []Line
	var account, date string
	var acctSum, groupSum, fileSum int64
	var acctLines, groupLines, fileLines, accounts, groups int
	inGroup, inAcct := false, false
	skip, skipFile := false, false // an account without sums leaves its group and file without them too
	check := func(what string, got, want int64) error {
		if got != want {
			return fmt.Errorf("the file does not add up: %s is %d and should be %d", what, got, want)
		}
		return nil
	}
	sums := func(what string, got int64, field string) error {
		if skip {
			return nil
		}
		want, err := num(field)
		if err != nil {
			return err
		}
		return check(what, got, want)
	}
	count := func(what string, got int, field string) error {
		want, err := num(field)
		if err != nil {
			return err
		}
		return check(what, int64(got), want)
	}
	for _, r := range recs {
		fileLines += r.lines
		if inGroup || r.code == "02" {
			groupLines += r.lines
		}
		if inAcct || r.code == "03" {
			acctLines += r.lines
		}
		switch r.code {
		case "01":
		case "02":
			if inGroup {
				return nil, fmt.Errorf("a group starts before the last one ended")
			}
			inGroup, groupSum, groupLines, accounts = true, 0, r.lines, 0
			switch r.f(2) { // group status
			case "1":
			case "4":
				return nil, fmt.Errorf("the bank marked this file as a test")
			default:
				return nil, fmt.Errorf("the bank marked this file as a deletion or correction of an earlier one (status %s). A person has to look at both", r.f(2))
			}
			if m := r.f(6); m == "3" || m == "4" {
				return nil, fmt.Errorf("this is a same-day file, and its lines can still change. Load the previous-day file")
			}
			d, err := time.Parse("060102", r.f(3))
			if err != nil {
				return nil, fmt.Errorf("the group has no date")
			}
			date = d.Format(time.DateOnly)
		case "03":
			if !inGroup || inAcct {
				return nil, fmt.Errorf("an account starts in the wrong place")
			}
			inAcct, acctSum, acctLines, account = true, 0, r.lines, r.f(0)
			skip = rules(account).SkipSums
			skipFile = skipFile || skip
			if c := strings.ToUpper(r.f(1)); c != "" && c != "USD" {
				return nil, fmt.Errorf("the account is in %s, not dollars", c)
			}
			for i := 2; i < len(r.fields); { // balances: type, amount, count, funds type
				n, err := num(r.f(i + 1))
				if err != nil {
					return nil, err
				}
				acctSum += n
				if i, err = r.skipFunds(i + 3); err != nil {
					return nil, err
				}
			}
		case "16":
			if !inAcct {
				return nil, fmt.Errorf("a line stands outside any account")
			}
			n, err := num(r.f(1))
			if err != nil {
				return nil, err
			}
			acctSum += n
			i, err := r.skipFunds(2)
			if err != nil {
				return nil, err
			}
			l := Line{Account: account, Date: date, Type: r.f(0), Ref: r.f(i)}
			if parts := strings.SplitN(r.raw, ",", i+3); len(parts) == i+3 {
				l.Text = strings.TrimSpace(parts[i+2])
			}
			kind, err := num(r.f(0))
			switch {
			case err != nil:
				return nil, err
			case kind >= 100 && kind < 400:
				l.Cents = n
			case kind >= 400 && kind < 700:
				l.Cents = -n
			default:
				return nil, fmt.Errorf("line type %d belongs to this bank alone, and nobody has told us whether it is money in or out", kind)
			}
			if kind == 115 || kind == 174 || kind == 301 || kind == 475 { // lockbox and checks carry the check number
				l.Check = digits(r.f(i + 1))
			}
			out = append(out, l)
		case "49":
			if !inAcct {
				return nil, fmt.Errorf("an account ends that never started")
			}
			if err := sums("an account's control sum", acctSum, r.f(0)); err != nil {
				return nil, err
			}
			if err := count("an account's record count", acctLines, r.f(1)); err != nil {
				return nil, err
			}
			ctl, _ := num(r.f(0))
			inAcct, groupSum, accounts = false, groupSum+ctl, accounts+1
		case "98":
			if inAcct || !inGroup {
				return nil, fmt.Errorf("a group ends in the wrong place")
			}
			skip = skipFile
			if err := sums("a group's control sum", groupSum, r.f(0)); err != nil {
				return nil, err
			}
			if err := count("a group's number of accounts", accounts, r.f(1)); err != nil {
				return nil, err
			}
			if err := count("a group's record count", groupLines, r.f(2)); err != nil {
				return nil, err
			}
			ctl, _ := num(r.f(0))
			inGroup, fileSum, groups = false, fileSum+ctl, groups+1
		case "99":
			if inGroup {
				return nil, fmt.Errorf("the file ends inside a group")
			}
			if err := sums("the file's control sum", fileSum, r.f(0)); err != nil {
				return nil, err
			}
			if err := count("the file's number of groups", groups, r.f(1)); err != nil {
				return nil, err
			}
			if err := count("the file's record count", fileLines, r.f(2)); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unknown record type %s", r.code)
		}
	}
	return out, nil
}

func digits(s string) string {
	for _, c := range s {
		if c < '0' || c > '9' {
			return ""
		}
	}
	return s
}
