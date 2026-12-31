// Package bank reads the files banks give their customers: BAI2, OFX and CSV.
// A file that does not add up is refused whole. Nothing is posted from half a file.
package bank

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Line is one movement on an account. Money out is negative.
type Line struct {
	Account string // as the bank writes it
	Date    string // YYYY-MM-DD
	Cents   int64
	Type    string
	Ref     string // the bank's own number, when it gives one
	Check   string
	Text    string
	Fixes   string // the Ref of an earlier line that this one replaces
	Removes bool   // with Fixes: the earlier line never happened
	stable  bool   // Ref is promised to stay the same in every file
}

// Rules are the settings for one bank's files.
type Rules struct {
	SkipSums      bool   `json:"skip_control_sums"` // some banks leave the sums at zero
	ChangingIDs   bool   `json:"ids_change"`        // the bank gives a line a new number in every download
	NoLastNewline bool   `json:"no_last_newline"`   // the rest is for CSV. This bank does not end the last row
	DateColumn    string `json:"date_column"`
	AmountColumn  string `json:"amount_column"` // signed, or use the next two
	CreditColumn  string `json:"credit_column"`
	DebitColumn   string `json:"debit_column"`
	WayColumn     string `json:"direction_column"` // with amount_column: says CREDIT or DEBIT, and the amounts have no sign
	TextColumn    string `json:"text_column"`
	RefColumn     string `json:"reference_column"`
	CheckColumn   string `json:"check_column"`
	AccountColumn string `json:"account_column"`
	DateFormat    string `json:"date_format"` // such as MM/DD/YYYY
}

// Read recognises the format and reads the whole file. account is used for formats that do not name one.
// rules gives the settings of one account by its exact number.
func Read(raw []byte, account string, rules func(account string) Rules) ([]Line, error) {
	if bytes.IndexByte(raw, 0) >= 0 {
		return nil, fmt.Errorf("the file is damaged: it holds a zero byte")
	}
	text := string(raw)
	if !utf8.Valid(raw) { // an old alphabet, in which every byte is one letter
		r := make([]rune, len(raw))
		for i, c := range raw {
			r[i] = rune(c)
		}
		text = string(r)
	}
	s := strings.TrimLeft(text, "\ufeff \r\n\t")
	switch {
	case s == "":
		return nil, fmt.Errorf("the file is empty")
	case strings.HasPrefix(s, "01,"):
		return readBAI(s, rules)
	case strings.Contains(s[:min(len(s), 4000)], "OFXHEADER") || strings.Contains(strings.ToUpper(s[:min(len(s), 4000)]), "<OFX>"):
		return readOFX(s, rules)
	default:
		return readCSV(s, account, rules(account))
	}
}

// IDs gives each line a name that stays the same when the bank sends the line again in another file.
// Two lines that look alike on one day are told apart by counting them.
func IDs(list []Line) []string {
	seen := map[string]int{}
	out := make([]string, len(list))
	for i, l := range list {
		key := strings.Join([]string{l.Account, "ref", l.Ref}, "|")
		if !l.stable || l.Ref == "" {
			key = strings.Join([]string{l.Account, l.Date, strconv.FormatInt(l.Cents, 10), l.Type, l.Ref, l.Check, strings.Join(strings.Fields(l.Text), " ")}, "|")
		}
		seen[key]++
		h := sha256.Sum256([]byte(key + "|" + strconv.Itoa(seen[key])))
		out[i] = "DEP-" + strings.ToUpper(hex.EncodeToString(h[:8]))
	}
	return out
}

// RefID is the name IDs gives to a line with a stable bank number.
func RefID(account, ref string) string {
	return IDs([]Line{{Account: account, Ref: ref, stable: true}})[0]
}

// Payers put the number of their payment file into the bank transfer as a TRN segment. The number is whole only when
// something ends it: banks cut long texts anywhere, and half a number would name another payment.
var trn = regexp.MustCompile(`(?i)TRN\s*\*\s*1\s*\*\s*([^*~\\]{1,50}?)\s*[*~\\]`)

// Trace finds the payment number that ties a deposit to a payment file: the TRN of an electronic payment, or the check number.
func (l Line) Trace() string {
	if m := trn.FindStringSubmatch(l.Text); m != nil {
		return strings.TrimSpace(m[1])
	}
	return strings.TrimLeft(l.Check, "0")
}

// cents reads money without ever passing through a floating point number.
func cents(s string) (int64, error) {
	t := strings.TrimSpace(s)
	neg := false
	if strings.HasPrefix(t, "(") && strings.HasSuffix(t, ")") {
		neg, t = true, t[1:len(t)-1]
	}
	t = strings.NewReplacer("$", "", ",", "", " ", "").Replace(t)
	if strings.HasPrefix(t, "-") {
		neg, t = !neg, t[1:]
	} else {
		t = strings.TrimPrefix(t, "+")
	}
	whole, part, dot := strings.Cut(t, ".")
	if whole == "" && dot && part != "" {
		whole = "0"
	}
	for len(part) < 2 {
		part += "0"
	}
	if strings.TrimRight(part[2:], "0") != "" {
		return 0, fmt.Errorf("%q has parts of a cent", s)
	}
	for _, c := range whole + part {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("%q is not an amount", s)
		}
	}
	n, err := strconv.ParseInt(whole+part[:2], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not an amount", s)
	}
	if neg {
		n = -n
	}
	return n, nil
}
