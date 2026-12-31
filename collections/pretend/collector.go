// Package pretend is a made-up collection agency. It shares no code with the books: it reads the files it gets with its
// own few lines, keeps its own list of who owes what, and writes its files itself. The proof compares the two sides.
package pretend

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"
)

// Debt is one account in the collector's own list.
type Debt struct {
	Ref                       string
	Owed                      int64
	Got                       string // the day it came
	Stopped                   string // the day it was told to stop
	Left                      bool   // it told us that it is done with it
	Waiting                   bool   // a dispute waits for an answer
	Worked                    int
	Fate                      float64
	Name, Zip, Itemized, Bill string
}

type pay struct {
	ref, account, day string
	cents, fee        int64
}

// Collector works its debts a little every day.
type Collector struct {
	R       *rand.Rand
	Rate    int64
	Gross   bool // sends all it collects and bills its part
	Calm    bool
	Debts   map[string]*Debt
	NextIn  int64 // the number of the next file it expects
	Twice   int   // files it got twice, which is harmless
	Wrong   []string
	Paid    map[string]int64 // what the patient of each account paid it, less what came undone
	Fees    int64
	Sent    map[string]int64 // money sent to the bank by trace
	Odd     map[string]bool  // what it did wrong on purpose: the question it should raise, and the file
	order   []string         // as they came, so that a seed gives the same world
	lines   [][]string
	recent  []pay
	fileNo  int64
	payNo   int
	minus   int64
	started bool
}

func New(seed uint64, rate int64, gross, calm bool) *Collector {
	return &Collector{R: rand.New(rand.NewPCG(seed, 77)), Rate: rate, Gross: gross, Calm: calm, Debts: map[string]*Debt{}, NextIn: 1, Paid: map[string]int64{}, Sent: map[string]int64{}, Odd: map[string]bool{}}
}

func (c *Collector) odd(kind string) { c.Odd[kind+" "+i(c.fileNo+1)] = true }

func (c *Collector) wrong(f string, a ...any) { c.Wrong = append(c.Wrong, fmt.Sprintf(f, a...)) }

func (c *Collector) say(kind, ref, day string, more ...string) {
	row := []string{kind, "", ref, day, "", "", "", "", "", "", "", ""}
	copy(row[4:], more)
	c.lines = append(c.lines, row)
}

// Take reads a file from the ambulance agency.
func (c *Collector) Take(raw []byte, day string) {
	rows, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
	if err != nil || len(rows) < 2 {
		c.wrong("a file cannot be read: %v", err)
		return
	}
	at := map[string]int{}
	for i, h := range rows[0] {
		at[h] = i
	}
	get := func(r []string, k string) string { return r[at[k]] }
	num := func(r []string, k string) int64 { n, _ := strconv.ParseInt(get(r, k), 10, 64); return n }
	last := rows[len(rows)-1]
	if get(last, "type") != "END" || num(last, "lines") != int64(len(rows)-2) {
		c.wrong("a file is cut short")
		return
	}
	switch no := num(last, "file_no"); {
	case no < c.NextIn:
		c.Twice++
		return
	case no > c.NextIn:
		c.wrong("file %d came and %d did not", no, c.NextIn)
		return
	}
	c.NextIn++
	for _, r := range rows[1 : len(rows)-1] {
		ref, d := get(r, "account_ref"), c.Debts[get(r, "account_ref")]
		switch kind := get(r, "type"); kind {
		case "PLACE":
			if d != nil {
				c.wrong("%s was placed twice", ref)
				continue
			}
			d = &Debt{Ref: ref, Owed: num(r, "balance_cents"), Got: day, Fate: c.R.Float64(), Name: get(r, "first_name") + " " + get(r, "last_name"), Zip: get(r, "zip"), Itemized: get(r, "itemization_date"), Bill: get(r, "bill_to")}
			c.Debts[ref] = d
			c.order = append(c.order, ref)
			if num(r, "itemization_cents")+num(r, "interest_cents")+num(r, "fees_cents")-num(r, "payments_since_cents")-num(r, "credits_since_cents") != d.Owed {
				c.wrong("%s: the letter to the patient does not add up", ref)
			}
			for _, k := range []string{"creditor", "creditor_address", "creditor_phone", "last_name", "address1", "city", "state", "zip", "date_of_service", "itemization_date"} {
				if get(r, k) == "" {
					c.wrong("%s: %s is empty", ref, k)
				}
			}
			if d.Owed <= 0 || get(r, "credit_reporting") != "no" {
				c.wrong("%s: owed %d, credit reporting %q", ref, d.Owed, get(r, "credit_reporting"))
			}
			if c.Calm || d.Fate > 0.02 {
				c.say("GOT", ref, day)
			} else {
				c.say("REFUSED", ref, day, "", "", "", "we do not work in that state")
				d.Left = true
			}
		case "PAID_DIRECT", "ADJUST", "RECALL", "ANSWER":
			if d == nil {
				c.wrong("%s for %s, which never came", kind, ref)
				continue
			}
			switch kind {
			case "PAID_DIRECT":
				d.Owed -= num(r, "amount_cents")
			case "ADJUST":
				d.Owed += num(r, "amount_cents")
			case "ANSWER":
				d.Waiting = false
			case "RECALL":
				if d.Stopped != "" {
					c.wrong("%s was asked back twice", ref)
				}
				d.Stopped = day
				if !d.Left && (c.Calm || c.R.Float64() > 0.03) { // sometimes they forget to say it, for a week or two
					c.say("RECALLED", ref, day)
					d.Left = true
				}
			}
		default:
			c.wrong("there is no line type %s", kind)
		}
	}
}

func (c *Collector) fee(n int64) int64 { return (n*c.Rate*2 + 10000) / 20000 }

func (c *Collector) pays(d *Debt, n int64, day string) {
	c.payNo++
	p := pay{fmt.Sprintf("P%06d", c.payNo), d.Ref, day, n, c.fee(n)}
	if !c.Calm && c.R.Float64() < 0.01 && p.fee > 200 { // it keeps too much
		p.fee += 100
		c.odd("fee")
	}
	d.Owed -= n
	c.Paid[d.Ref] += n
	c.Fees += p.fee
	c.say("PAYMENT", d.Ref, day, p.ref, i(p.cents), i(p.fee))
	c.recent = append(c.recent, p)
}

func i(n int64) string { return strconv.FormatInt(n, 10) }

// Work is one day of letters, calls, payments and trouble.
func (c *Collector) Work(day string) {
	for _, ref := range c.order {
		d := c.Debts[ref]
		if d.Stopped != "" {
			if !d.Left && c.R.Float64() < 0.1 {
				c.say("RECALLED", ref, day)
				d.Left = true
			}
			// A check that was in the mail when we said stop.
			if !c.Calm && d.Owed > 0 && day <= plus(d.Stopped, 4) && c.R.Float64() < 0.02 {
				c.pays(d, min(d.Owed, 2500), day)
			}
			continue
		}
		if d.Left || d.Waiting || d.Owed <= 0 {
			continue
		}
		d.Worked++
		x := c.R.Float64()
		switch {
		case d.Fate < 0.35 && x < 0.04: // pays all of it
			c.pays(d, d.Owed, day)
			d.Left = true
		case d.Fate < 0.55 && x < 0.08: // pays bit by bit
			c.pays(d, min(d.Owed, 2500+100*c.R.Int64N(80)), day)
			d.Left = d.Owed == 0
		case x > 0.999:
			c.say("BANKRUPT", ref, day, "", "", "", "", "Case 26-00001, made up")
			d.Waiting = true
		case x > 0.998:
			c.say("DIED", ref, day)
			d.Waiting = true
		case x > 0.996:
			c.say("INSURANCE", ref, day, "", "", "", "", "Says a health plan covers it")
			d.Waiting = true
		case x > 0.991:
			c.say("DISPUTE", ref, day, "", "", "", "", "\"I never got this ride,\" he says")
			d.Waiting = true
		case d.Worked > 120:
			c.say("RETURN", ref, day, "", "", "", "no answer in 120 days")
			d.Left = true
		}
	}
	// A check that did not clear. The debt lives again if they still have it.
	if len(c.recent) > 40 && c.R.Float64() < 0.15 {
		k := c.R.IntN(len(c.recent))
		p := c.recent[k]
		c.recent = append(c.recent[:k], c.recent[k+1:]...)
		c.Paid[p.account] -= p.cents
		c.Fees -= p.fee
		c.say("REVERSAL", p.account, day, p.ref, i(-p.cents), i(-p.fee), "check did not clear")
		if d := c.Debts[p.account]; !d.Left {
			d.Owed += p.cents
		}
	}
	if !c.Calm && len(c.recent) > 10 {
		if c.R.Float64() < 0.03 { // a line from another file, once more, with no money behind it
			if p := c.recent[c.R.IntN(len(c.recent))]; plus(p.day, 7) < day { // the first one has surely arrived
				c.say("PAYMENT", p.account, day, p.ref, i(p.cents), i(p.fee))
				c.odd("lines")
			}
		}
		if c.R.Float64() < 0.02 { // another customer's debt
			c.payNo++
			c.say("PAYMENT", "XX"+i(int64(c.payNo)), day, fmt.Sprintf("P%06d", c.payNo), "5000", i(c.fee(5000)))
			c.odd("lines")
		}
	}
}

// File writes what there is to say, or nothing.
func (c *Collector) File(day string) (raw []byte, no int64, trace string, net int64) {
	if len(c.lines) == 0 {
		return nil, 0, "", 0
	}
	c.fileNo++
	var gross, fee int64
	for _, l := range c.lines {
		l[1] = i(c.fileNo)
		if l[0] == "PAYMENT" || l[0] == "REVERSAL" {
			a, _ := strconv.ParseInt(l[5], 10, 64)
			f, _ := strconv.ParseInt(l[6], 10, 64)
			gross, fee = gross+a, fee+f
		}
	}
	if net = gross; !c.Gross {
		net -= fee
	}
	net += c.minus // what we may keep because payments came undone
	c.minus = min(net, 0)
	if net = max(net, 0); net > 0 {
		trace = fmt.Sprintf("CO%d%05d", c.Rate, c.fileNo)
		c.Sent[trace] = net
	}
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	w.Write(strings.Split("type,file_no,account_ref,date,payment_ref,amount_cents,fee_cents,reason,words,lines,net_cents,trace", ","))
	w.WriteAll(c.lines)
	w.Write([]string{"END", i(c.fileNo), "", day, "", i(gross), i(fee), "", "", i(int64(len(c.lines))), i(net), trace})
	w.Flush()
	c.lines = nil
	return b.Bytes(), c.fileNo, trace, net
}

func plus(day string, n int) string {
	t, _ := time.Parse(time.DateOnly, day)
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}
