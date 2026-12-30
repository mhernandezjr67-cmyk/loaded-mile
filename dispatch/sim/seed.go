// Package sim holds the made-up agencies and the simulated month that tests them. No real person or company appears here.
package sim

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"loadedmile/dispatch/core"
)

type spec struct {
	id, name, zone string
	lat, lon       float64
	bls, als, wc   int
	cct            bool
	repeats        int
}

var specs = []spec{
	{"AGY-CEDAR", "Cedar Fork EMS (sample)", "America/Chicago", 31.45, -98.20, 3, 2, 2, true, 16},
	{"AGY-MESA", "Blue Mesa Transport (sample)", "America/Denver", 36.70, -106.10, 2, 1, 1, false, 9},
}

var first = []string{"Avery", "Blair", "Casey", "Devon", "Emery", "Finley", "Harper", "Indigo", "Jules", "Kendall", "Lane", "Marlow", "Nico", "Oakley", "Perry", "Quinn", "Reese", "Sage", "Tatum", "Vale"}
var last = []string{"Testwood", "Samplin", "Mockridge", "Fakenham", "Demoray", "Placeholt", "Pretenda", "Trialsen", "Exampleton", "Fixturio", "Stubbs-Null", "Dummond"}

// Seed fills an empty database. start is the first day of shifts and standing rides.
func Seed(ctx context.Context, s *core.Service, start time.Time) error {
	var n int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM agencies`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("the database already has agencies in it; sample data only goes into an empty one")
	}
	for i, a := range specs {
		if err := seedAgency(ctx, s, a, start, rand.New(rand.NewPCG(7, uint64(i)))); err != nil {
			return fmt.Errorf("%s: %w", a.id, err)
		}
	}
	return nil
}

func seedAgency(ctx context.Context, s *core.Service, a spec, start time.Time, r *rand.Rand) error {
	var err error
	exec := func(sql string, args ...any) {
		if err == nil {
			_, err = s.DB.Exec(ctx, sql, args...)
		}
	}
	tag := a.id[4:]
	date := func(days int) string { return start.AddDate(0, 0, days).Format(time.DateOnly) }
	exec(`INSERT INTO agencies (agency_id, name, timezone) VALUES ($1,$2,$3)`, a.id, a.name, a.zone)
	for level, c := range map[string][2]int64{"WC": {4500, 275}, "BLS": {42500, 1185}, "ALS": {68500, 1395}, "CCT": {142000, 1875}} {
		exec(`INSERT INTO rates VALUES ($1,$2,$3,$4)`, a.id, level, c[0], c[1])
	}
	names := 0
	name := func() string {
		names++
		return first[(names*7)%len(first)] + " " + last[(names*5+names/len(first))%len(last)]
	}
	for i := 1; i <= 3; i++ {
		exec(`INSERT INTO staff (staff_id, agency_id, name, role) VALUES ($1,$2,$3,'dispatcher')`, fmt.Sprintf("DSP-%s-%d", tag, i), a.id, name())
	}
	people := 0
	hire := func(cert string) string {
		people++
		id := fmt.Sprintf("CRW-%s-%02d", tag, people)
		exp := date(200 + people)
		if a.id == "AGY-CEDAR" && people == 13 { // a paramedic whose certificate runs out during the month
			exp = date(17)
		}
		exec(`INSERT INTO staff VALUES ($1,$2,$3,'crew',$4,$5,true)`, id, a.id, name(), cert, exp)
		return id
	}
	place := func(id, title, kind string) string {
		id = fmt.Sprintf("PLC-%s-%s", tag, id)
		exec(`INSERT INTO places VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, a.id, title, kind, "100 Sample Road", a.lat+(r.Float64()-0.5)*0.22, a.lon+(r.Float64()-0.5)*0.26)
		return id
	}
	base := []string{place("BASE1", "North Station", "base"), place("BASE2", "South Station", "base")}
	hosp := []string{place("HOSP1", "Sample General Hospital", "hospital"), place("HOSP2", "Placeholder Medical Center", "hospital")}
	dial := []string{place("DIAL1", "Riverbend Kidney Center", "dialysis"), place("DIAL2", "Hilltop Kidney Center", "dialysis")}
	var homes []string
	for i, t := range []string{"Willow Bend Care Home", "Stone Creek Nursing", "Maple Row Rehab", "Quiet Harbor Living"} {
		homes = append(homes, place(fmt.Sprintf("HOME%d", i+1), t, "nursing_home"))
	}
	for i := 1; i <= 8; i++ {
		homes = append(homes, place(fmt.Sprintf("RES%d", i), fmt.Sprintf("Residence %d", i), "residence"))
	}
	place("CLIN1", "Westside Wound Clinic", "clinic")

	vehicles := 0
	vehicle := func(level string) string {
		vehicles++
		id := fmt.Sprintf("VEH-%s-%02d", tag, vehicles)
		limit := map[string]int{"WC": 600, "BLS": 500, "ALS": 500, "CCT": 700}[level]
		exec(`INSERT INTO vehicles (vehicle_id, agency_id, name, level, max_weight_lb, base_id) VALUES ($1,$2,$3,$4,$5,$6)`,
			id, a.id, fmt.Sprintf("%s-%d", map[string]string{"WC": "Van", "BLS": "Basic", "ALS": "Medic", "CCT": "Critical"}[level], vehicles), level, limit, base[vehicles%2])
		return id
	}
	pattern := func(v string, days []int, at string, crew ...string) {
		exec(`INSERT INTO shift_patterns VALUES ($1,$2,$3,$4,$5,$6,12,$7,NULL)`, s.NewID("PTN"), a.id, v, crew, days, at, date(-1))
	}
	early, late := []int{0, 1, 2, 3}, []int{4, 5, 6}
	for i := 0; i < a.bls; i++ {
		v := vehicle("BLS")
		at := []string{"05:00", "06:00", "09:00"}[i%3]
		pattern(v, early, at, hire("EMT"), hire("EMT"))
		pattern(v, late, at, hire("EMT"), hire("EMT"))
	}
	for i := 0; i < a.als; i++ {
		v := vehicle("ALS")
		for _, days := range [][]int{early, late} {
			pattern(v, days, "07:00", hire("PARAMEDIC"), hire("EMT"))
			pattern(v, days, "19:00", hire("PARAMEDIC"), hire("EMT"))
		}
	}
	for i := 0; i < a.wc; i++ {
		v := vehicle("WC")
		pattern(v, early, "05:00", hire("DRIVER"))
		pattern(v, late, "05:00", hire("DRIVER"))
	}
	if a.cct {
		v := vehicle("CCT")
		pattern(v, early, "07:00", hire("CCP"), hire("EMT"))
		pattern(v, late, "07:00", hire("CCP"), hire("EMT"))
	}
	vehicle("BLS") // spares
	vehicle("ALS")
	for _, c := range []string{"EMT", "EMT", "EMT", "PARAMEDIC", "PARAMEDIC", "DRIVER"} {
		hire(c)
	}

	type payer struct{ id, name, kind, rule string }
	payers := []payer{{"MCR", "Medicare (sample)", "medicare", "repeat"}, {"MCD", "State Medicaid (sample)", "medicaid", "non_emergency"},
		{"COM", "Example Health Plan", "commercial", "non_emergency"}, {"FAC", "Facility pays", "facility", "never"}, {"SELF", "Self pay", "self_pay", "never"}}
	for _, p := range payers {
		exec(`INSERT INTO payers VALUES ($1,$2,$3,$4,$5)`, "PAY-"+tag+"-"+p.id, a.id, p.name, p.kind, p.rule)
	}
	patients := 60
	for i := 1; i <= patients; i++ {
		id := fmt.Sprintf("PAT-%s-%03d", tag, i)
		var pay any = "PAY-" + tag + "-" + payers[[]int{0, 0, 0, 1, 2, 0, 3, 4}[i%8]].id
		member := fmt.Sprintf("TEST%06d", 100000+i)
		if i%19 == 0 {
			pay, member = nil, "" // nobody has the insurance yet
		} else if i%13 == 0 {
			member = ""
		}
		weight := 110 + r.IntN(200)
		if i%23 == 0 {
			weight = 620 // too heavy for most stretchers
		}
		exec(`INSERT INTO patients VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, a.id, name(), fmt.Sprintf("19%02d-%02d-%02d", 30+r.IntN(40), 1+r.IntN(12), 1+r.IntN(28)), weight, pay, member)
	}
	signer := "Dr. " + name()
	for i := 1; i <= a.repeats; i++ {
		pat := fmt.Sprintf("PAT-%s-%03d", tag, i)
		level, why := "BLS", "Bed-confined: cannot sit upright or bear weight, needs a stretcher and monitoring"
		if i%4 == 0 {
			level, why = "WC", ""
		}
		days := [][]int{{1, 3, 5}, {2, 4, 6}}[i%2]
		slot := []string{"05:40", "06:20", "10:15", "11:00"}[i%4]
		c, _ := time.Parse("15:04", slot)
		back := c.Add(5 * time.Hour).Format("15:04")
		exec(`INSERT INTO repeat_rides (repeat_id, agency_id, patient_id, origin_id, destination_id, level, weekdays, pickup_local, appointment_local, return_local, reason, why_ambulance, start_date)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`, fmt.Sprintf("RPT-%s-%02d", tag, i), a.id, pat, homes[i%len(homes)], dial[i%2], level, days,
			slot, c.Add(60*time.Minute).Format("15:04"), back, "Dialysis three times a week for end-stage kidney disease", why, date(0))
		if level != "WC" && i%5 != 0 { // some papers run out inside the month, some were never received
			signed := -(i * 7 % 50)
			exec(`INSERT INTO pcs VALUES ($1,$2,$3,$4,'MD',$5,$6,true,$7)`, s.NewID("PCS"), a.id, pat, signer, date(signed), date(signed+60), "DSP-"+tag+"-1")
		}
		if i%6 != 0 && err == nil {
			_, err = s.DB.Exec(ctx, `INSERT INTO authorizations SELECT $1,$2,patient_id,payer_id,$4,$5,$6,$7,$8 FROM patients WHERE patient_id=$3 AND payer_id IS NOT NULL`,
				s.NewID("AUT"), a.id, pat, fmt.Sprintf("PA-TEST-%04d", i), date(-10), date(50), []int{16, 80, 24}[i%3], "DSP-"+tag+"-1")
		}
	}
	_ = hosp
	return err
}
