package hl7

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

var texas, _ = time.LoadLocation("America/Chicago")

func parse(t *testing.T, s string) *Message {
	t.Helper()
	m, err := Parse([]byte(strings.ReplaceAll(s, "\n", "\r")))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

const sample = `MSH|^~\&|EPIC|STB^1.2.3^ISO|LM|BAY|20261220143000-0600||ADT^A04^ADT_A01|C1|P|2.5.1
EVN|A04|20261220143000
PID|1||778812^^^STB^MR~99^^^TX^DL||Ravenel^Minerva^J||19430619|F|||12 Oak \T\ Elm^Apt 3^Houston^TX^77002||713-555-0101
PV1|1|E|ED^4^^STB||||||||||||||||V100
IN1|1|MCR|1|Medicare||||||||||||Ravenel^Minerva|SEL`

func TestParse(t *testing.T) {
	m := parse(t, sample)
	h := m.Head(texas)
	if h.Type != "ADT" || h.Event != "A04" || h.Control != "C1" || h.FromPlace != "STB" || h.Sent.UTC().Hour() != 20 {
		t.Fatalf("%+v", h)
	}
	p := m.First("PID")
	if r := p.Reps(3); len(r) != 2 || r[1].C(5) != "DL" || r[0].C(1) != "778812" {
		t.Fatal(r)
	}
	if got := p.Reps(11)[0].C(1); got != "12 Oak & Elm" {
		t.Fatal(got)
	}
	if m.First("PV1").Get(19) != "V100" || m.First("ZZZ").Get(3) != "" || m.First("ZZZ").Has() {
		t.Fatal("fields")
	}
	if m.First("IN1").Get(16) != "Ravenel" || m.First("IN1").Get(17) != "SEL" {
		t.Fatal("IN1")
	}
	s := m.Shape()
	if strings.Contains(s, "Ravenel") || strings.Contains(s, "1943") || !strings.Contains(s, "PV1|1|E|") {
		t.Fatal(s)
	}
}

func TestOtherMarksAndLetters(t *testing.T) {
	m := parse(t, "MSH#*~!%#A#B#C#D#20260101##ADT*A08#1#P#2.3\nPID#1##9%8*x##O!F!Neil*J#x")
	if g := m.First("PID").Reps(5)[0]; g.C(1) != "O#Neil" || g.C(2) != "J" {
		t.Fatal(g)
	}
	if m.First("PID").Reps(3)[0].At(1, 2) != "8" {
		t.Fatal("subcomponent")
	}
	m, err := Parse([]byte("MSH|^~\\&|A|B|||20260101||ADT^A08|1|P|2.3\rPID|1||9||Mu\xf1oz^Jos\xe9"))
	if err != nil || m.First("PID").Get(5) != "Muñoz" {
		t.Fatal(err, m.First("PID").Get(5))
	}
	m = parse(t, "MSH|^~\\&|A|B|||20260101||ADT^A08|1|P|2.3\nPID|1||9||Jos\\XC3A9\\^C:\\temp\\.br\\x^a\\H\\b\\N\\c")
	if g := m.First("PID").Reps(5)[0]; g.C(1) != "José" || g.C(2) != `C:\temp x` || g.C(3) != "abc" {
		t.Fatalf("%q %q %q", g.C(1), g.C(2), g.C(3))
	}
	m = parse(t, "MSH|^~\\&|A|B|||20260101||ADT^A08|1|P|2.3\nNTE|1||a text\nthat goes on|x\nPV1|1|I")
	if m.First("NTE").Get(3) != "a text that goes on" || m.First("PV1").Get(2) != "I" {
		t.Fatal(m.Segments)
	}
}

func TestBad(t *testing.T) {
	for _, s := range []string{"", "MSH", "PID|1", "MSH|^~", "MSH||||||||", "MSHA^~\\&A", "MSH|^^\\&|x|y", "MSH|^~\\&|A\rMSH|^~\\&|B", "MSH|\r\r\r\r\r"} {
		if _, err := Parse([]byte(s)); err == nil {
			t.Errorf("%q was read", s)
		}
	}
}

func TestTime(t *testing.T) {
	for _, x := range []struct {
		s          string
		want       string
		day, clock bool
	}{
		{"20261220", "2026-12-20T00:00:00-06:00", true, false},
		{"202612201430", "2026-12-20T14:30:00-06:00", true, true},
		{"20260704143001.1234-0400", "2026-07-04T13:30:01-05:00", true, true},
		{"20260704000000", "2026-07-04T00:00:00-05:00", true, false},
		{"2026", "", false, false}, {"20261345", "", false, false}, {`""`, "", false, false}, {"2026-12-20", "", false, false}, {"202612201430+9900", "", false, false}, {"unknown1", "", false, false},
	} {
		v, day, clock := Time(x.s, texas)
		if day != x.day || clock != x.clock || day && v.In(texas).Format(time.RFC3339) != x.want {
			t.Errorf("%s: %v %v %v", x.s, v, day, clock)
		}
	}
}

func TestFrames(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("\n\n")
	WriteFrame(&b, []byte("one"))
	b.WriteString("\r\n")
	WriteFrame(&b, []byte("two\x1cstill two"))
	b.WriteString("\x0bcut off")
	WriteFrame(&b, []byte("three"))
	b.WriteString("\x0bhalf")
	r := bufio.NewReader(&b)
	for _, want := range []string{"one", "two\x1cstill two", "three"} {
		if g, err := ReadFrame(r); err != nil || string(g) != want {
			t.Fatalf("%q %v, want %q", g, err, want)
		}
	}
	if _, err := ReadFrame(r); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	r = bufio.NewReader(io.MultiReader(strings.NewReader("\x0b"), &endless{}))
	if _, err := ReadFrame(r); !errors.Is(err, ErrTooLong) {
		t.Fatal(err)
	}
}

type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

func TestSplitAndAck(t *testing.T) {
	l := Split([]byte("FHS|^~\\&\r\nBHS|^~\\&\r\n" + strings.ReplaceAll(sample, "\n", "\r\n") + "\r\n\r\n" + sample + "\nBTS|2\nFTS|1"))
	if len(l) != 2 {
		t.Fatal(len(l))
	}
	m, err := Parse(l[1])
	if err != nil || m.First("PV1").Get(19) != "V100" {
		t.Fatal(err)
	}
	a, err := Parse(Ack(m, Error, "No | patient ^ here", "X9", time.Now()))
	if err != nil || a.First("MSA").Get(1) != "AE" || a.First("MSA").Get(2) != "C1" || a.First("MSA").Get(3) != "No | patient ^ here" || a.First("MSH").Get(5) != "EPIC" || a.First("MSH").Get(3) != "LM" {
		t.Fatal(err, a)
	}
	if _, err := Parse(Ack(nil, Reject, "x", "1", time.Now())); err != nil {
		t.Fatal(err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(sample))
	f.Add([]byte("MSH|^~\\&|a|b\rPID|1||\\X\\~\\\\|\\"))
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := Parse(b)
		if err != nil {
			return
		}
		m.Head(texas)
		m.Shape()
		for _, s := range m.Segments {
			for i := range 60 {
				for _, r := range s.Reps(i) {
					r.At(2, 3)
					r.Whole(1)
				}
			}
		}
		if _, err := Parse(Ack(m, Accept, "", "1", time.Now())); err != nil {
			t.Fatal(err)
		}
	})
}
