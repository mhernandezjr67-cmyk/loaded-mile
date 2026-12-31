package papers

import (
	"cmp"
	"fmt"
	"strings"

	"loadedmile/deployments/rules"
)

// Form214 prints one day of one person with the fields of ICS form 214, the activity log.
func Form214(b *rules.Book, p *rules.Person, t *rules.Today) []byte {
	const left, wide = 40.0, 532.0
	d := &doc{}
	m := &b.Mission
	var rows [][2]string
	for _, x := range t.Times {
		rows = append(rows, [2]string{x[:5], "On duty from " + x})
	}
	for _, c := range t.Checks {
		s := "Looked over " + c.Unit + ": in good order"
		if !c.OK {
			s = "Looked over " + c.Unit + ": " + c.Note
		} else if c.Note != "" {
			s += ". " + c.Note
		}
		rows = append(rows, [2]string{"", s})
	}
	for _, a := range t.Acts {
		rows = append(rows, [2]string{a.At[11:], a.What})
	}
	if t.Given {
		rows = append(rows, [2]string{"", "All three meals were given by the camp"})
	}
	if t.Night != nil {
		rows = append(rows, [2]string{"", strings.TrimSuffix(fmt.Sprintf("Slept at %s, room %s", t.Night.Hotel, cmp.Or(t.Night.Room, "not known")), ", room ")})
	}
	type line struct {
		at, s string
	}
	var lines []line
	for _, r := range rows {
		for i, s := range wrap(r[1], 10, 440) {
			at := ""
			if i == 0 {
				at = r[0]
			}
			lines = append(lines, line{at, s})
		}
	}
	unit := ""
	for _, x := range t.Times {
		if _, u, ok := strings.Cut(x, ", "); ok && !strings.Contains(unit, u) {
			unit = strings.TrimPrefix(unit+", "+u, ", ")
		}
	}
	of := 1
	const first, more = 27, 42
	for n := len(lines) - first; n > 0; n -= more {
		of++
	}
	cell := func(x, y, w, h float64, name, s string) {
		d.box(x, y, w, h)
		d.text(x+4, y+10, 7.5, true, name)
		for i, l := range wrap(s, 10, w-8) {
			if i < 2 {
				d.text(x+4, y+23+float64(i)*11, 10, false, l)
			}
		}
	}
	for page := 1; page <= of; page++ {
		d.page()
		d.text(left, 40, 15, true, "ACTIVITY LOG (ICS 214)")
		d.text(left+400, 40, 9, false, fmt.Sprintf("Page %d of %d", page, of))
		y, n := 50.0, first
		if page == 1 {
			cell(left, y, 300, 38, "1. Incident name", m.Name+", assignment "+cmp.Or(m.SMA, "number not known"))
			cell(left+300, y, 232, 38, "2. Operational period", long(t.Day)+", 00:00 to 23:59")
			cell(left, y+38, 180, 38, "3. Name", p.Name)
			cell(left+180, y+38, 160, 38, "4. ICS position", cmp.Or(rules.RoleWords[p.Role], p.Role))
			cell(left+340, y+38, 192, 38, "5. Home agency", b.Settings.Name)
			cell(left, y+76, wide, 38, "6. Resources assigned", cmp.Or(unit, "None"))
			cell(left, y+114, wide, 38, "Hours", fmt.Sprintf("%d h %02d min on duty. %s", t.Min/60, t.Min%60, m.Place))
			y += 160
		} else {
			n = more
			d.text(left, y+10, 10, false, p.Name+", "+long(t.Day))
			y += 18
		}
		d.text(left, y+10, 9, true, "7. Activity log")
		d.text(left, y+24, 8, true, "Time")
		d.text(left+60, y+24, 8, true, "What was done")
		y += 28
		for _, l := range lines[:min(n, len(lines))] {
			d.line(left, y, wide)
			d.text(left, y+11, 10, false, l.at)
			d.text(left+60, y+11, 10, false, l.s)
			y += 15
		}
		lines = lines[min(n, len(lines)):]
	}
	d.box(left, 700, wide, 44)
	d.text(left+4, 711, 7.5, true, "8. Prepared by")
	if t.Signed != nil {
		d.text(left+4, 726, 10, false, fmt.Sprintf("%s, %s", p.Name, cmp.Or(rules.RoleWords[p.Role], p.Role)))
		d.text(left+4, 739, 9, false, fmt.Sprintf("Signed electronically by %s on %s. Check number %s", t.Signed.By, strings.Replace(t.Signed.At, "T", " ", 1), t.Signed.Of))
	} else {
		d.text(left+4, 726, 10, false, "NOT SIGNED")
	}
	return d.bytes()
}

func long(d string) string {
	if len(d) != 10 {
		return d
	}
	return rules.Short(d) + ", " + d[:4]
}
