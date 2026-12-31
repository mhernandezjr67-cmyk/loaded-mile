package world

import (
	"strings"
	"testing"
)

func TestOldBooksAddUp(t *testing.T) {
	w := Make(3, 3000)
	for _, a := range w.Agencies {
		o, again := w.Old(a.AgencyID), w.Old(a.AgencyID)
		for name, body := range o.Files {
			if body != again.Files[name] {
				t.Errorf("%s: %s is not the same twice", a.AgencyID, name)
			}
			head := strings.Split(strings.Split(body, "\r\n")[3], ",")
			if len(head) != len(o.Columns[name]) {
				t.Errorf("%s has %d headings and %d meanings", name, len(head), len(o.Columns[name]))
			}
			for _, h := range head {
				if _, ok := o.Columns[name][h]; !ok {
					t.Errorf("%s: nobody says what %q means", name, h)
				}
			}
		}
		for no, c := range o.Claims {
			if c.Charge != c.Payers+c.Patient+c.Adjusted+c.Written+c.Owed || c.Owed < 0 {
				t.Errorf("%s does not add up: %+v", no, *c)
			}
			if c.Trip.Key.Protected && c.Patient > 0 {
				t.Errorf("%s: a protected patient paid", no)
			}
		}
	}
}
