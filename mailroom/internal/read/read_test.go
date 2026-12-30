package read

import (
	"image"
	"testing"

	"loadedmile/mailroom/internal/scan"
)

func TestDates(t *testing.T) {
	good := map[string]string{"12/14/2026": "2026-12-14", "1/2/26": "2026-01-02", "January 5, 2027": "2027-01-05", "Dec 14 2026": "2026-12-14", "14 Dec 2026": "2026-12-14",
		"2026-10-06": "2026-10-06", "l2/O4/2026": "2026-12-04", "December5, 2026": "2026-12-05", "04/18/57": "1957-04-18"}
	for in, want := range good {
		if got, ok := ParseDate(in); !ok || got != want {
			t.Errorf("ParseDate(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "13/40/2026", "02/30/2026", "December 19,", "December 19, .", "12-14", "555-0142", "May"} {
		if got, ok := ParseDate(in); ok {
			t.Errorf("ParseDate(%q) = %q, want nothing", in, got)
		}
	}
}

func TestMoney(t *testing.T) {
	good := map[string]int64{"$1,234.56": 123456, "804.56": 80456, "S804.56": 80456, "***1,051.03": 105103, "$739.26**": 73926, "$0.00": 0}
	for in, want := range good {
		if got, ok := ParseMoney(in); !ok || got != want {
			t.Errorf("ParseMoney(%q) = %d %v, want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"80456", "804,56", "051.03", "$1,23.00", "1.234", "", "$"} {
		if got, ok := ParseMoney(in); ok {
			t.Errorf("ParseMoney(%q) = %d, want nothing", in, got)
		}
	}
}

func TestNames(t *testing.T) {
	good := map[string]string{"Jessup, Otis": "Jessup, Otis", "Otis B Jessup": "Jessup, Otis B", "ROSALIND E IBARRA": "Ibarra, Rosalind E"}
	for in, want := range good {
		if got, ok := ParseName(in); !ok || got != want {
			t.Errorf("ParseName(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"Signature Form", "Date of Birth", "Jessup", "LM12345678 Otis", "Trip Date"} {
		if got, ok := ParseName(in); ok {
			t.Errorf("ParseName(%q) = %q, want nothing", in, got)
		}
	}
}

func TestWords(t *testing.T) {
	for in, want := range map[string]int64{"one thousand fifty-one": 1051, "eight hundred four": 804, "TWELVE THOUSAND THREE HUNDRED": 12300, "ninety": 90} {
		if got, ok := WordsToNumber([]string{in}); !ok || got != want {
			t.Errorf("%q = %d %v, want %d", in, got, ok, want)
		}
	}
	if _, ok := WordsToNumber([]string{"one", "purple"}); ok {
		t.Error("an unknown word must not be passed over")
	}
}

func TestWorkingDays(t *testing.T) {
	// 30 working days after December 18, 2026 skips Christmas, New Year's Day
	// and Martin Luther King Jr. Day.
	if got := addDays("2026-12-18", 30, true); got != "2027-02-03" {
		t.Errorf("got %s", got)
	}
	if got := addDays("2026-12-18", 30, false); got != "2027-01-17" {
		t.Errorf("got %s", got)
	}
}

var blankPage = scan.White(1700, 2200)

// sheetOf sets lines of text as if they had been read from a page.
func sheetOf(kind string, lines ...string) *Sheet {
	img := blankPage
	r := &scan.Reading{Upright: &scan.Upright{Img: img, Clean: img, W0: 1700, H0: 2200, Back: scan.Affine{A: 1, E: 1}}}
	for i, l := range lines {
		x := 130
		start := 0
		for j := 0; j <= len(l); j++ {
			if j == len(l) || l[j] == ' ' {
				if j > start {
					r.Words = append(r.Words, scan.Word{Text: l[start:j], Conf: 0.95, Box: image.Rect(x+start*14, 200+i*50, x+j*14-3, 224+i*50)})
				}
				start = j + 1
			}
		}
	}
	p := NewPage(r, 1)
	s := &Sheet{Group: &Group{Pages: []*Page{p}, Kind: kind}, Facts: map[string]*Fact{}}
	if f := p.topDate(); f != nil {
		s.Put(f)
	}
	return s
}

func TestDeadlines(t *testing.T) {
	for _, c := range []struct{ kind, text, more, want string }{
		{Denial, "You may appeal within 60 days of the date of this letter.", "", "2027-02-08"},
		{Denial, "You must file your appeal within ninety (90) days from the date of this letter.", "", "2027-03-10"},
		{Denial, "Appeals must be submitted within 60 days of receipt of this notice.", "", "2027-02-13"},
		{Denial, "Your appeal must be received by January 15, 2027.", "", "2027-01-15"},
		{Denial, "A peer-to-peer call may be requested within 14 days of the date of this letter.", "To appeal, write within 180 days of the date of this letter.", "2027-06-08"},
		{Records, "Please send the records no later than 01/20/2027.", "", "2027-01-20"},
		{Records, "We will answer within 10 days of the date of this letter.", "", ""},
		{Denial, "The service on 10/14/2026 was not covered.", "", ""},
		{Legal, "You must produce the records on or before January 6, 2027.", "", "2027-01-06"},
		{Denial, "You may appeal this decision by writing to us.", "", ""},
	} {
		s := sheetOf(c.kind, "December 10, 2026", "", c.text, c.more)
		s.SetDeadline("2026-12-15")
		got := ""
		if s.Deadline != nil {
			got = s.Deadline.Date
		}
		if got != c.want {
			t.Errorf("%q: got %q, want %q", c.text, got, c.want)
		}
	}
}

// A label that is not known must not lend its first word to a wrong date.
func TestLetterDateLabels(t *testing.T) {
	for _, c := range [][2]string{
		{"Date of this notice: 12/19/2026", "2026-12-19"},
		{"Date of our letter: 12/19/2026", "2026-12-19"},
		{"Date: 12/19/2026", "2026-12-19"},
		{"Date of last visit: 12/19/2026", ""},
	} {
		s := sheetOf(Denial, "Texas Medicaid", c[0], "", "Date of Service:   11/22/2026")
		v, _, _ := s.Pages[0].pull(fLetter)
		if got, _ := v.val.(string); got != c[1] {
			t.Errorf("%q gave the letter date %q, want %q", c[0], got, c[1])
		}
	}
}

func TestRequestedRecords(t *testing.T) {
	names := func(s *Sheet) (out []string) {
		for _, i := range s.Items {
			out = append(out, i.Type)
		}
		return
	}
	s := sheetOf(Records, "Letterhead line", "Another line", "Please send copies of the following records:", "  - Run report", "  - Itemized bill", "Do not send crew certifications.")
	s.items(s.Group)
	if n := names(s); len(n) != 2 || n[0] != "patient_care_report" || n[1] != "itemized_bill" {
		t.Errorf("got %v", n)
	}
	// Something in a sentence that is not known must be put to a person.
	s = sheetOf(Records, "Letterhead line", "Another line", "Please send us the run report, the helicopter log, and the EKG.")
	s.items(s.Group)
	unknown := 0
	for _, i := range s.Items {
		if i.Type == "" {
			unknown++
		}
	}
	if len(s.Items) != 3 || unknown != 1 {
		t.Errorf("got %v", names(s))
	}
	s = sheetOf(Records, "Letterhead line", "Another line", "Please provide any and all records for this patient.")
	s.items(s.Group)
	if !s.Everything {
		t.Error("a request for everything was not noticed")
	}
}

func FuzzValues(f *testing.F) {
	f.Add("December 5, 2026")
	f.Add("$1,2.")
	f.Add(", ")
	f.Fuzz(func(t *testing.T, s string) {
		ParseDate(s)
		ParseMoney(s)
		ParseName(s)
		ParseID(s)
		if len(s) < 200 {
			sheetOf(Records, s, s, s).SetDeadline("2026-12-15")
		}
	})
}
