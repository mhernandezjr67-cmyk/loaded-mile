package world

import "testing"

func TestOnPaper(t *testing.T) {
	w := Make(4, 20000)
	n, back, cut := 0, 0, 0
	for _, f := range w.Careless("LNC").Pays {
		p, err := f.OnPaper()
		if err != nil { // some files arrive cut in half
			cut++
			continue
		}
		sum := int64(0)
		for _, x := range p.Trips {
			for _, l := range x.Lines {
				if l.Paid < 0 {
					t.Errorf("%s: %+v", f.Name, l)
				}
				if x.Back {
					sum -= l.Paid
				} else {
					sum += l.Paid
				}
			}
			if x.Back {
				back++
			}
		}
		for _, o := range p.Others {
			sum -= o.Cents
		}
		if sum != p.Cents || p.Trace == "" || p.Day > f.Day {
			t.Errorf("%s: adds up to %s, and the check is %s of %s", f.Name, dollars(sum), dollars(p.Cents), p.Day)
		}
		n += len(p.Trips)
	}
	if n < 500 || back == 0 || cut > 20 {
		t.Errorf("%d trips, %d taken back, %d files cut off", n, back, cut)
	}
}
