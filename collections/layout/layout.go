// Package layout reads and writes the files that go between an ambulance agency and its collection agency.
//
// A file is a table with commas between the columns, as every spreadsheet program reads it. The first line names the
// columns. The last line has the type END with the number of lines above it and the sum of their money, so that a file
// that was cut short is noticed. Money is whole cents and dates are YYYY-MM-DD.
package layout

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Row is one line. Which columns count depends on its type; the rest stay empty.
type Row map[string]string

// Out are the columns of a file to the collection agency, and In those of a file from it.
var (
	Out = []string{"type", "file_no", "account_ref", "date", "creditor", "creditor_address", "creditor_phone", "bill_to", "first_name", "last_name", "address1", "address2", "city", "state", "zip", "phone", "language",
		"date_of_service", "itemization_date", "itemization_cents", "interest_cents", "fees_cents", "payments_since_cents", "credits_since_cents", "balance_cents", "disputed", "credit_reporting", "amount_cents", "reason", "words", "lines"}
	In = []string{"type", "file_no", "account_ref", "date", "payment_ref", "amount_cents", "fee_cents", "reason", "words", "lines", "net_cents", "trace"}
)

// What a line can say.
const (
	Place      = "PLACE"       // collect this debt
	PaidDirect = "PAID_DIRECT" // the patient paid the ambulance agency
	Adjust     = "ADJUST"      // the debt changed for another reason
	Recall     = "RECALL"      // stop, and give it back
	Answer     = "ANSWER"      // our answer to a dispute

	Got       = "GOT"       // they have it
	Refused   = "REFUSED"   // they do not take it
	Payment   = "PAYMENT"   // the patient paid them
	Reversal  = "REVERSAL"  // a payment to them came undone
	Dispute   = "DISPUTE"   // the patient says it is wrong
	Died      = "DIED"      //
	Bankrupt  = "BANKRUPT"  //
	Insurance = "INSURANCE" // the patient named insurance
	Return    = "RETURN"    // they give up
	Recalled  = "RECALLED"  // they stopped, as asked

	End = "END"
)

// Write makes a file. It adds the last line itself.
func Write(columns []string, rows []Row, end Row) []byte {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	w.UseCRLF = true
	w.Write(columns)
	var cents int64
	line := func(r Row) {
		rec := make([]string, len(columns))
		for i, c := range columns {
			rec[i] = plain(c, r[c])
		}
		w.Write(rec)
	}
	for _, r := range rows {
		n, _ := strconv.ParseInt(r["amount_cents"], 10, 64)
		cents += n
		line(r)
	}
	last := Row{"type": End, "lines": strconv.Itoa(len(rows)), "amount_cents": strconv.FormatInt(cents, 10)}
	for k, v := range end {
		last[k] = v
	}
	line(last)
	w.Flush()
	return b.Bytes()
}

// plain keeps a spreadsheet from running a patient's words as a formula, and keeps each line on one line.
func plain(column, s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s != "" && strings.ContainsRune("=+-@", rune(s[0])) && !strings.HasSuffix(column, "_cents") {
		return "'" + s
	}
	return s
}

// File is one that arrived.
type File struct {
	No    int64
	Rows  []Row
	Gross int64 // payments less reversals
	Fee   int64
	Net   int64
	Trace string
	Date  string
}

var ref = regexp.MustCompile(`^[A-Za-z0-9._-]{1,60}$`)

// Read reads a file from a collection agency. It is all or nothing: one line that cannot be true, and the whole file is
// refused, because half a file cannot be told apart from a wrong one.
func Read(raw []byte) (*File, error) {
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errors.New("the file is empty")
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return nil, errors.New("the file holds letters that cannot be read")
	}
	r := csv.NewReader(bytes.NewReader(raw))
	head, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("line 1: %w", err)
	}
	for i, h := range head {
		head[i] = strings.ToLower(strings.TrimSpace(h))
		if slices.Index(head[:i], head[i]) >= 0 {
			return nil, fmt.Errorf("the column %q is there twice", head[i])
		}
	}
	for _, c := range In {
		if !slices.Contains(head, c) {
			return nil, fmt.Errorf("the column %q is missing", c)
		}
	}
	f := &File{}
	ended := false
	for n := 2; ; n++ {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if ended {
			return nil, fmt.Errorf("line %d stands below the END line", n)
		}
		row := Row{}
		for i, c := range head {
			row[c] = strings.TrimSpace(rec[i])
		}
		if err := f.take(row, &ended); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
	}
	if !ended {
		return nil, errors.New("the END line is missing, so the file was cut short")
	}
	return f, nil
}

func (f *File) take(r Row, ended *bool) error {
	if r["type"] == End {
		*ended = true
		n, err := whole(r, "lines")
		if err != nil {
			return err
		}
		if n != int64(len(f.Rows)) {
			return fmt.Errorf("END says %d lines and there are %d", n, len(f.Rows))
		}
		gross, err1 := whole(r, "amount_cents")
		fee, err2 := whole(r, "fee_cents")
		net, err3 := whole(r, "net_cents")
		no, err4 := whole(r, "file_no")
		if err := errors.Join(err1, err2, err3, err4); err != nil {
			return err
		}
		if gross != f.Gross || fee != f.Fee {
			return fmt.Errorf("END says %d collected and %d kept; the lines add up to %d and %d", gross, fee, f.Gross, f.Fee)
		}
		if no < 1 {
			return errors.New("file_no must be 1 or more")
		}
		if !day(r["date"]) {
			return fmt.Errorf("%q is not a date", r["date"])
		}
		if net != 0 && r["trace"] == "" {
			return errors.New("money was sent and the trace is empty")
		}
		f.No, f.Net, f.Trace, f.Date = no, net, r["trace"], r["date"]
		return nil
	}
	if !slices.Contains([]string{Got, Refused, Payment, Reversal, Dispute, Died, Bankrupt, Insurance, Return, Recalled}, r["type"]) {
		return fmt.Errorf("there is no line type %q", r["type"])
	}
	if !ref.MatchString(r["account_ref"]) {
		return errors.New("account_ref is missing or has odd letters")
	}
	if !day(r["date"]) {
		return fmt.Errorf("%q is not a date", r["date"])
	}
	if r["type"] == Payment || r["type"] == Reversal {
		amount, err1 := whole(r, "amount_cents")
		fee, err2 := whole(r, "fee_cents")
		if err := errors.Join(err1, err2); err != nil {
			return err
		}
		sign := int64(1)
		if r["type"] == Reversal {
			sign = -1
		}
		if amount*sign <= 0 || fee*sign < 0 || fee*sign > amount*sign {
			return errors.New("a PAYMENT is above zero, a REVERSAL below, and the fee is no larger than the payment")
		}
		if amount*sign > 100_000_00 {
			return errors.New("the amount is over $100,000")
		}
		if !ref.MatchString(r["payment_ref"]) {
			return errors.New("payment_ref is missing or has odd letters")
		}
		f.Gross += amount
		f.Fee += fee
	} else if r["amount_cents"] != "" && r["amount_cents"] != "0" || r["fee_cents"] != "" && r["fee_cents"] != "0" {
		return fmt.Errorf("a %s line has no money", r["type"])
	}
	f.Rows = append(f.Rows, r)
	return nil
}

func whole(r Row, c string) (int64, error) {
	n, err := strconv.ParseInt(r[c], 10, 64)
	if err != nil || n > 1e13 || n < -1e13 {
		return 0, fmt.Errorf("%s is %q and must be a whole number", c, r[c])
	}
	return n, nil
}

func day(s string) bool {
	t, err := time.Parse(time.DateOnly, s)
	return err == nil && t.Year() >= 2000 && t.Year() < 2100
}
