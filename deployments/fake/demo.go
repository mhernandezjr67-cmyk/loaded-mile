// Package fake makes a made-up agency with a finished deployment and one that is under way.
package fake

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"time"

	"loadedmile/deployments/rules"
	"loadedmile/deployments/store"
)

// Agency is the made-up one.
const Agency = "BAY"

func paper(shade uint8) []byte {
	m := image.NewGray(image.Rect(0, 0, 60, 90))
	for i := range m.Pix {
		m.Pix[i] = 255
	}
	for y := 10; y < 80; y += 8 {
		for x := 8; x < 50; x++ {
			m.SetGray(x, y, color.Gray{Y: shade})
		}
	}
	var b bytes.Buffer
	png.Encode(&b, m) //nolint:errcheck // memory
	return b.Bytes()
}

type maker struct {
	ctx context.Context
	s   *store.Store
	n   int
	err error
}

func (m *maker) file(name string) string {
	if m.err != nil {
		return ""
	}
	m.n++
	id, err := m.s.Upload(m.ctx, Agency, name, paper(uint8(m.n%200)), "demo")
	m.err = err
	return id
}

func (m *maker) did(id, person string, l ...rules.Did) {
	if m.err != nil {
		return
	}
	for i := range l {
		m.n++
		l[i].OpID = fmt.Sprintf("demo%d", m.n)
	}
	if _, err := m.s.Did(m.ctx, Agency, id, person, l, person); err != nil {
		m.err = fmt.Errorf("%s: %w", person, err)
	}
}

func (m *maker) put(id, kind string, x store.Item) {
	if m.err == nil {
		_, m.err = m.s.Put(m.ctx, Agency, id, kind, "", x, "demo")
	}
}

// Sign signs every day that is over.
func (m *maker) sign(id, person string, but string) {
	if m.err != nil {
		return
	}
	w, err := m.s.Mission(m.ctx, Agency, id)
	if err != nil {
		m.err = err
		return
	}
	for i := range w.Mission.People {
		p := &w.Mission.People[i]
		if p.ID != person {
			continue
		}
		today := w.Now(m.s.Now())[:10]
		for _, t := range w.Days(p, m.s.Now()) {
			if t.Day != but && (t.Day < today || p.Until != "") {
				m.did(id, person, rules.Did{Do: "sign", Day: t.Day, Of: t.Of})
			}
		}
	}
}

// Demo fills an empty database. The finished deployment lies three weeks back.
func Demo(ctx context.Context, s *store.Store) (home, away string, err error) {
	m := &maker{ctx: ctx, s: s}
	set := &rules.Settings{Name: "Bayou Sample EMS", Address: "100 Sample Road, Port Example, TX 77999", Contact: "Robin Sample, 361-555-0140, robin@example.com", Backfill: "half", PolicyFile: m.file("pay-policy.png")}
	if m.err == nil {
		m.err = s.SaveSettings(ctx, Agency, set, "demo")
	}
	now := s.Now().In(time.UTC)
	day := func(n int) string { return now.AddDate(0, 0, n).Format(time.DateOnly) }

	people := func(from, until string) []rules.Person {
		return []rules.Person{
			{ID: "CRW-01", Name: "Avery Sample", Role: "paramedic", Pay: "hourly", HourlyCents: 2650, Fringe: 2810, FringeOver: 765, From: from, Until: until},
			{ID: "CRW-02", Name: "Jordan Example", Role: "emt", Pay: "hourly", HourlyCents: 1925, Fringe: 2810, FringeOver: 765, From: from, Until: until},
			{ID: "CRW-03", Name: "Casey Draft", Role: "paramedic", Pay: "hourly", HourlyCents: 2475, Fringe: 2810, FringeOver: 765, From: from, Until: until},
			{ID: "CRW-04", Name: "Riley Pretend", Role: "aemt", Pay: "volunteer", From: from, Until: until},
			{ID: "OFF-01", Name: "Robin Sample", Role: "leader", Pay: "salary", SalaryCents: 7800000, Fringe: 2650, FringeOver: 765, From: from, Until: until},
		}
	}
	units := []rules.Unit{{ID: "Medic 4", Kind: "micu", Make: "Ford", Model: "F-450", Year: 2023}, {ID: "Medic 7", Kind: "als", Make: "Ram", Model: "4500", Year: 2021}, {ID: "Command 1", Kind: "other", Make: "Ford", Model: "Expedition", Year: 2022}}
	crews := map[string]string{"CRW-01": "Medic 4", "CRW-02": "Medic 4", "CRW-03": "Medic 7", "CRW-04": "Medic 7", "OFF-01": "Command 1"}
	order := []string{"CRW-01", "CRW-02", "CRW-03", "CRW-04", "OFF-01"}

	// The finished one: nine days.
	a, z := -30, -22
	x := &rules.Mission{Name: "Tropical Storm Sample", SMA: "SMA-26-0917", Star: "STAR-104233", Place: "Victoria, TX", Work: "Moved patients from two nursing homes, then stood by at the staging area.", Office: rules.Office{Name: "Sample Regional Advisory Council", Email: "emtf@example.org"},
		From: day(a) + "T06:00", Until: day(z+3) + "T23:59", SMAFile: m.file("213.png"), Tasking: m.file("tasking.png"), Patients: "not", Told: "R. Example, regional office, by email", Units: units, People: people(day(a)+"T07:30", day(z)+"T15:00")}
	if m.err == nil {
		home, m.err = s.SaveMission(ctx, Agency, "", 0, x, "demo")
	}
	for i, p := range order {
		var l []rules.Did
		for d := a; d <= z; d++ {
			from, to := day(d)+"T06:30", day(d)+"T19:00"
			if d == a {
				from = day(a) + "T07:30"
			}
			if d == z {
				to = day(z) + "T15:00"
			}
			l = append(l, rules.Did{Do: "fix", From: from, To: to, Unit: crews[p]}, rules.Did{Do: "check", Day: day(d), Unit: crews[p], OK: d != a+4 || p != "CRW-03", Text: map[bool]string{true: "Right rear tire low, filled"}[d == a+4 && p == "CRW-03"]})
			for h, t := range map[string]string{"08:15": "Briefing at the staging area", "11:40": "Moved a patient from Sample Manor to the shelter", "17:30": "Back at staging, on standby. Available for immediate recall"} {
				l = append(l, rules.Did{Do: "note", At: day(d) + "T" + h, Text: t})
			}
			if d < z {
				l = append(l, rules.Did{Do: "sleep", Day: day(d), Text: "Sample Inn", Room: fmt.Sprint(210 + i)})
			}
			if d == a+3 {
				l = append(l, rules.Did{Do: "meals", Day: day(d), Yes: true})
			}
		}
		m.did(home, p, l...)
		m.sign(home, p, map[string]string{"CRW-02": day(z)}[p]) // one forgot the last day
		m.put(home, "receipt", &rules.Receipt{Kind: "lodging", Vendor: "Sample Inn", Place: "Victoria, TX", Day: day(a), Until: day(z), Cents: 8 * 11445, NightCents: 10500, Room: fmt.Sprint(210 + i), People: []string{p}, Itemized: true, Paid: i != 3, File: m.file("hotel.png")})
		if p != "CRW-04" && p != "CRW-03" {
			m.put(home, "stub", &rules.Stub{Person: p, From: day(a - 6), Until: day(z + 5), File: m.file("stub-" + p + ".png")})
		}
	}
	m.put(home, "receipt", &rules.Receipt{Kind: "materials", Vendor: "Sample Hardware", Place: "Victoria, TX", Day: day(a + 1), Cents: 6418, Items: "Batteries, tarp, two water jugs for the staging area", Itemized: true, Paid: true, File: m.file("hardware.png")})
	m.put(home, "receipt", &rules.Receipt{Kind: "materials", Vendor: "Sample Corner Store", Place: "Victoria, TX", Day: day(a + 2), Cents: 2380, Items: "Ice, cigarettes", Itemized: true, Paid: true, File: m.file("corner.png")})
	m.put(home, "receipt", &rules.Receipt{Kind: "repair", Vendor: "Sample Tire", Place: "Victoria, TX", Day: day(z + 2), Cents: 184000, Deduct: 100000, Insurer: "told", Response: true, Why: "The road was under water, and debris bent the front bumper.", Unit: "Medic 7", Itemized: true, Paid: true, File: m.file("repair.png")})
	m.put(home, "home", &rules.Home{Person: "CRW-01", Day: day(a - 1), Minutes: 12 * 60})
	m.put(home, "backfill", &rules.Backfill{For: "CRW-01", Name: "Morgan Sample", Day: day(a + 2), Minutes: 720, Over: 720, HourlyCents: 2590, Fringe: 765, Sheet: true, File: m.file("backfill.png")})

	// The one that is under way since the day before yesterday.
	y := &rules.Mission{Name: "Border Heat Sample", SMA: "", Place: "Eagle Pass, TX", Office: rules.Office{Name: "Sample Regional Advisory Council"}, From: day(-2) + "T00:00", Units: units[:1], People: people(day(-2)+"T09:00", "")[:2]}
	if m.err == nil {
		away, m.err = s.SaveMission(ctx, Agency, "", 0, y, "demo")
	}
	for _, p := range order[:2] {
		m.did(away, p, rules.Did{Do: "fix", From: day(-2) + "T09:00", To: day(-2) + "T21:00", Unit: "Medic 4"}, rules.Did{Do: "check", Day: day(-2), Unit: "Medic 4", OK: true}, rules.Did{Do: "note", At: day(-2) + "T14:20", Text: "At the reception site"}, rules.Did{Do: "sleep", Day: day(-2), Text: "Sample Lodge", Room: "12"},
			rules.Did{Do: "start", At: day(-1) + "T07:00", Unit: "Medic 4"}, rules.Did{Do: "note", At: day(-1) + "T10:05", Text: "On standby"})
	}
	return home, away, m.err
}
