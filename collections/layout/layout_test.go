package layout

import (
	"strings"
	"testing"
)

const head = "type,file_no,account_ref,date,payment_ref,amount_cents,fee_cents,reason,words,lines,net_cents,trace\r\n"

func TestAGoodFile(t *testing.T) {
	f, err := Read([]byte("\xef\xbb\xbf" + head + "GOT,3,LM1,2026-03-01,,,,,,,,\r\nPAYMENT,3,LM1,2026-03-02,P1,1000,250,,\"paid, by card\",,,\r\nREVERSAL,3,LM1,2026-03-03,P0,-400,-100,,,,,\r\nEND,3,,2026-03-04,,600,150,,,3,450,TR1\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if f.No != 3 || f.Gross != 600 || f.Fee != 150 || f.Net != 450 || f.Trace != "TR1" || len(f.Rows) != 3 || f.Rows[1]["words"] != "paid, by card" {
		t.Fatalf("%+v", f)
	}
}

func TestFilesThatAreNotUsed(t *testing.T) {
	end := "END,1,,2026-03-04,,0,0,,,0,0,\n"
	pay := func(s string) string { return head + s + "\nEND,1,,2026-03-04,,1000,250,,,1,750,T\n" }
	for name, raw := range map[string]string{
		"empty":                       "",
		"only blanks":                 " \n\n",
		"broken letters":              head + "GOT,1,LM1,2026-03-01,,,,,\xff,,,\n",
		"a zero byte":                 head + "GOT,1,LM1,2026-03-01,,,,,\x00,,,\n",
		"no END":                      head + "GOT,1,LM1,2026-03-01,,,,,,,,\n",
		"lines below END":             head + end + "GOT,1,LM1,2026-03-01,,,,,,,,\n",
		"a line too few":              head + "END,1,,2026-03-04,,0,0,,,1,0,\n",
		"a column missing":            strings.Replace(head, ",trace", "", 1) + "END,1,,2026-03-04,,0,0,,,0,0\n",
		"a column twice":              strings.Replace(head, "words", "reason", 1) + end,
		"a line with too few columns": head + "GOT,1,LM1\n" + end,
		"an unknown type":             head + "HELLO,1,LM1,2026-03-01,,,,,,,,\n" + "END,1,,2026-03-04,,0,0,,,1,0,\n",
		"no account":                  head + "GOT,1,,2026-03-01,,,,,,,,\n" + "END,1,,2026-03-04,,0,0,,,1,0,\n",
		"no such day":                 head + "GOT,1,LM1,2026-02-30,,,,,,,,\n" + "END,1,,2026-03-04,,0,0,,,1,0,\n",
		"money on a line without":     head + "GOT,1,LM1,2026-03-01,,500,,,,,,\n" + "END,1,,2026-03-04,,0,0,,,1,0,\n",
		"dollars instead of cents":    pay("PAYMENT,1,LM1,2026-03-02,P1,10.00,2.50,,,,,"),
		"a payment below zero":        pay("PAYMENT,1,LM1,2026-03-02,P1,-1000,-250,,,,,"),
		"a reversal above zero":       pay("REVERSAL,1,LM1,2026-03-02,P1,1000,250,,,,,"),
		"a part above the payment":    head + "PAYMENT,1,LM1,2026-03-02,P1,1000,1001,,,,,\nEND,1,,2026-03-04,,1000,1001,,,1,0,\n",
		"no payment number":           pay("PAYMENT,1,LM1,2026-03-02,,1000,250,,,,,"),
		"a huge payment":              head + "PAYMENT,1,LM1,2026-03-02,P1,10000001,0,,,,,\nEND,1,,2026-03-04,,10000001,0,,,1,10000001,T\n",
		"sums that do not match":      pay("PAYMENT,1,LM1,2026-03-02,P1,1100,250,,,,,"),
		"money without a trace":       head + "PAYMENT,1,LM1,2026-03-02,P1,1000,250,,,,,\nEND,1,,2026-03-04,,1000,250,,,1,750,\n",
		"file number zero":            strings.Replace(head+end, "END,1", "END,0", 1),
	} {
		if f, err := Read([]byte(raw)); err == nil {
			t.Errorf("%s: was read: %+v", name, f)
		}
	}
	if _, err := Read([]byte(pay("PAYMENT,1,LM1,2026-03-02,P1,1000,250,,,,,"))); err != nil {
		t.Errorf("the right one was refused: %v", err)
	}
	if _, err := Read([]byte(head + end)); err != nil {
		t.Errorf("a file with nothing to say was refused: %v", err)
	}
}

func TestWordsCannotBecomeFormulas(t *testing.T) {
	raw := string(Write(Out, []Row{{"type": Answer, "account_ref": "LM1", "words": "=HYPERLINK(\"http://x\")\nnext, line", "amount_cents": "-5"}}, Row{"file_no": "1"}))
	if !strings.Contains(raw, `"'=HYPERLINK(""http://x"") next, line"`) || !strings.Contains(raw, ",-5,") || strings.Count(raw, "\r\n") != 3 {
		t.Fatal(raw)
	}
}

func FuzzRead(f *testing.F) {
	f.Add([]byte(head + "PAYMENT,1,LM1,2026-03-02,P1,1000,250,,,,,\nEND,1,,2026-03-04,,1000,250,,,1,750,T\n"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		x, err := Read(raw)
		if err != nil {
			return
		}
		if x.No < 1 || x.Net != 0 && x.Trace == "" {
			t.Fatalf("%+v", x)
		}
	})
}
