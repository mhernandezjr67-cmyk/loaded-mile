// Package sample makes a made-up agency by living its days: every check, fuel stop,
// repair, delivery and trip goes through the program itself.
package sample

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"loadedmile/fleet/server"
)

// Agency is the made-up agency's ID.
const Agency = "AGY-CEDAR"

type truck struct {
	id, name, level, call, vin, plate, maker, model string
	year                                            int
	odo                                             float64 // miles
	perDay, trouble                                 float64
}

var trucks = []truck{
	{"VEH-201", "Cedar 1", "ALS", "Medic 1", "", "SMP 1001", "Ford", "F-450", 2024, 41210, 148, .5},
	{"VEH-202", "Cedar 2", "ALS", "Medic 2", "", "SMP 1002", "Ford", "E-450", 2019, 162480, 121, 1.7},
	{"VEH-203", "Cedar 3", "BLS", "Basic 3", "", "SMP 1003", "Ram", "3500", 2022, 88940, 132, .8},
	{"VEH-204", "Cedar 4", "BLS", "Basic 4", "", "SMP 1004", "Chevrolet", "G3500", 2017, 211300, 87, 2.2},
	{"VEH-205", "Van 5", "WC", "Van 5", "", "SMP 1005", "Ford", "Transit", 2021, 97820, 96, .7},
}

// checks are the same lines the crews' app shows.
var checks = []struct {
	key, label string
	must       bool
	often      float64 // faults a day on an average vehicle
	words      []string
	cents      int64
}{
	{"tires", "Tires and wheels", true, .004, []string{"Low tread on the inside rear", "Slow leak, left front"}, 61000},
	{"brakes", "Brakes and parking brake", true, .003, []string{"Grinding when stopping", "Pedal goes low"}, 84000},
	{"lights", "Headlights, brake lights, signals", true, .005, []string{"Right brake light is out", "Left signal blinks fast"}, 3500},
	{"warning", "Emergency lights and siren", false, .005, []string{"Rear left strobe is out"}, 14500},
	{"fluids", "Fluid leaks, oil, coolant", false, .006, []string{"Oil spot under the engine", "Coolant is low again"}, 22000},
	{"stretcher", "Stretcher locks and straps", true, .002, []string{"One strap does not lock"}, 9800},
	{"suction", "Suction", false, .003, []string{"Weak on battery"}, 12000},
	{"heat", "Heat and air conditioning", false, .005, []string{"No cold air in the back"}, 47500},
}

// what a trip may use, by the item's code, and how often.
var uses = []struct {
	code  string
	often float64
	als   bool
}{
	{"392230005", .55, true}, {"268400002", .5, true}, {"33747003", .45, false}, {"371907003", .3, false}, {"371908008", .09, false}, {"313002", .3, true}, {"435", .06, true}, {"214199", .05, true}, {"26225", .16, true},
	{"7242", .03, true}, {"4850", .02, false}, {"1795477", .02, true}, {"3498", .015, true}, {"328316", .01, true}, {"317361", .012, true}, {"47545007", .015, false}, {"425447009", .02, false}, {"20655006", .004, false}, {"430824005", .008, true}, {"296", .006, true},
}

// Count says what was made.
type Count struct{ Days, Trips, Checks, Faults, Jobs, Fuel, Orders, Corrected int }

// Fill lives the days before now. The same seed makes the same days.
func Fill(ctx context.Context, s *server.Server, days int, seed uint64) (c Count, err error) {
	r := rand.New(rand.NewPCG(seed, 5))
	real := s.Now
	defer func() { s.Now = real }()
	now := real().In(s.Zone)
	day0 := time.Date(now.Year(), now.Month(), now.Day()-days, 0, 0, 0, 0, s.Zone)
	clock := day0
	s.Now = func() time.Time { return clock }
	set := func(d int, hour float64) bool {
		clock = time.Date(day0.Year(), day0.Month(), day0.Day()+d, 0, 0, 0, 0, s.Zone).Add(time.Duration(hour * float64(time.Hour)))
		return clock.Before(now)
	}
	const who = "FLEET-1"
	set(0, 5)
	if err := s.AddAgency(ctx, Agency, "Cedar Fork EMS (sample)"); err != nil {
		return c, err
	}
	fleet := append([]truck{}, trucks...)
	for i, t := range fleet {
		v := server.Vehicle{Active: true, VehicleID: t.id, Name: t.name, Level: t.level, CallSign: t.call, VIN: MakeVIN(seed, i), Plate: t.plate, Make: t.maker, Model: t.model, Year: &t.year}
		if err := s.Adopt(ctx, Agency, t.id, t.name, t.level); err != nil {
			return c, err
		}
		if _, err := s.SaveVehicle(ctx, Agency, who, v); err != nil {
			return c, err
		}
		if err := s.Reading(ctx, Agency, who, t.id, int64(t.odo*10), false); err != nil {
			return c, err
		}
	}
	var services []string
	for _, v := range server.UsualServices {
		id, err := s.SaveService(ctx, Agency, who, v)
		if err != nil {
			return c, err
		}
		services = append(services, id)
	}
	// What was done before this program came, as far as the old folder says.
	for i, t := range fleet {
		for k, v := range server.UsualServices {
			if r.Float64() < .15 {
				continue
			}
			back := r.Float64() * .9
			miles, d := t.odo-back*float64(v.EveryMiles), int(back*float64(v.EveryDays))
			if v.EveryDays == 0 {
				d = int(back * float64(v.EveryMiles) / t.perDay)
			}
			if err := s.LogDone(ctx, Agency, who, fleet[i].id, services[k], day0.AddDate(0, 0, -d-1).Format(time.DateOnly), int64(miles*10)); err != nil {
				return c, err
			}
		}
		for k, p := range []string{"Registration", "Insurance card", "State EMS vehicle permit", "Fire extinguisher inspection"} {
			ends := day0.AddDate(0, 0, days+[]int{12, 95, 210, -3}[k]+i*[]int{41, 0, 0, 29}[k])
			if _, err := s.SavePaper(ctx, Agency, who, server.Paper{VehicleID: t.id, What: p, Number: fmt.Sprintf("SMP-%d%02d", 100+i, k), Ends: ends.Format(time.DateOnly), WarnDays: 30}); err != nil {
				return c, err
			}
		}
	}
	if _, err := s.SavePaper(ctx, Agency, who, server.Paper{What: "CLIA certificate (glucose meter)", Number: "SMP-CLIA", Ends: day0.AddDate(0, 0, days+45).Format(time.DateOnly), WarnDays: 60}); err != nil {
		return c, err
	}
	shelf, err := s.SaveShelf(ctx, Agency, who, server.Place{Name: "Supply room"})
	if err != nil {
		return c, err
	}
	prices := []int64{450, 6200, 38, 71, 1150, 2400, 3900, 780, 28900, 310, 95, 540, 330, 1650, 160, 295, 410, 12800, 640, 3150, 32, 85, 140, 3800, 1350, 2990, 890, 260}
	items := map[string]string{} // code to item
	list := []server.Item{}
	for i, it := range server.UsualItems {
		it.Cents = prices[i]
		if it.ItemID, err = s.SaveItem(ctx, Agency, who, it); err != nil {
			return c, err
		}
		for _, code := range it.Codes {
			items[code] = it.ItemID
		}
		list = append(list, it)
	}
	receive := func(id string, n int64, life int) error {
		var it server.Item
		for _, x := range list {
			if x.ItemID == id {
				it = x
			}
		}
		lot, ends := "", ""
		if it.Dated {
			lot, ends = fmt.Sprintf("SMP%05d", r.IntN(100000)), clock.AddDate(0, 0, life).Format(time.DateOnly)
		}
		return s.Receive(ctx, Agency, "SUPPLY-1", shelf, id, lot, ends, n, "", "")
	}
	for _, it := range list {
		if err := receive(it.ItemID, it.WantVehicle*int64(len(fleet))+it.WantShelf/2+1, days+20+r.IntN(300)); err != nil {
			return c, err
		}
		if err := receive(it.ItemID, it.WantShelf/2+1, days/3+r.IntN(days+1)); err != nil {
			return c, err
		}
	}
	place := func(t truck) string { return "PLC-" + strings.TrimPrefix(t.id, "VEH-") }
	for _, t := range fleet {
		if t.level == "WC" { // a wheelchair van carries little
			for _, it := range list {
				n := int64(0)
				if strings.HasPrefix(it.Name, "Gloves") {
					n = 1
				}
				if err := s.Want(ctx, Agency, who, place(t), it.ItemID, &n); err != nil {
					return c, err
				}
			}
		}
		if t.level == "BLS" {
			for _, u := range uses {
				if n := int64(0); u.als {
					if err := s.Want(ctx, Agency, who, place(t), items[u.code], &n); err != nil {
						return c, err
					}
				}
			}
			for _, code := range []string{"703", "1223", "4832", "426220008"} {
				if n := int64(0); items[code] != "" {
					if err := s.Want(ctx, Agency, who, place(t), items[code], &n); err != nil {
						return c, err
					}
				}
			}
		}
		if _, _, err := s.Restock(ctx, Agency, "SUPPLY-1", place(t), shelf, nil); err != nil {
			return c, err
		}
	}
	type ill struct {
		check int
		words string
		since int
		told  bool
	}
	bad := map[string][]ill{}
	type job struct {
		id, vehicle string
		faults      []string
		services    []string
		done        int
		cents       int64
		what        string
	}
	var jobs []job
	type order struct {
		at    int
		lines []server.OrderLine
	}
	var orders []order
	seq := int64(0)
	for d := range days + 1 {
		if !set(d, 5.5) {
			break
		}
		c.Days++
		for i := 0; i < len(orders); {
			if orders[i].at > d {
				i++
				continue
			}
			for _, l := range orders[i].lines {
				if err := receive(l.ItemID, l.N, 150+r.IntN(500)); err != nil {
					return c, err
				}
			}
			orders = append(orders[:i], orders[i+1:]...)
		}
		inShop := map[string]bool{}
		for i := 0; i < len(jobs); {
			j := jobs[i]
			if j.done > d {
				inShop[j.vehicle] = true
				i++
				continue
			}
			set(d, 6.2)
			f := server.Finish{DoneOn: clock.Format(time.DateOnly), SignedBy: "Pat Example, Sample Diesel", Parts: j.cents * 6 / 10, Labor: j.cents * 4 / 10, Fixed: j.faults, Services: j.services, BackOn: true}
			if err := s.FinishWork(ctx, Agency, who, j.id, f); err != nil {
				return c, fmt.Errorf("finishing %s: %w", j.what, err)
			}
			if len(j.faults) > 0 {
				bad[j.vehicle] = nil
			}
			jobs = append(jobs[:i], jobs[i+1:]...)
		}
		for i := range fleet {
			t := &fleet[i]
			if inShop[t.id] {
				continue
			}
			for k, x := range checks {
				if r.Float64() < x.often*1.7*t.trouble {
					bad[t.id] = append(bad[t.id], ill{k, x.words[r.IntN(len(x.words))], d, false})
				}
			}
			for shift := range 2 {
				if !set(d, 6.8+12*float64(shift)+r.Float64()*.3) {
					break
				}
				seq++
				n := server.Note{Seq: seq, NoteID: fmt.Sprintf("SMP-N%06d", seq), Kind: "check", AgencyID: Agency, VehicleID: t.id, StaffID: fmt.Sprintf("CREW-%d%d", i+1, shift+1), At: clock, CanDrive: true}
				o := int64(t.odo * 10)
				if r.Float64() < .004 { // a finger slipped
					o *= 10
				}
				n.Odometer = &o
				for k, x := range checks {
					it := server.CheckItem{Key: x.key, Label: x.label, Must: x.must, State: "ok"}
					for _, b := range bad[t.id] {
						if b.check == k && r.Float64() < .8 { // not every crew sees it
							it.State, it.Note = "problem", b.words
						}
					}
					n.Items = append(n.Items, it)
				}
				if err := s.TakeNote(ctx, n); err != nil {
					return c, err
				}
				c.Checks++
				t.odo += t.perDay / 2 * (.6 + .8*r.Float64())
				trips := 1 + r.IntN(4)
				if t.level == "WC" {
					trips = 0
				}
				for range trips {
					if !set(d, clockHour(clock)+1.5) {
						break
					}
					c.Trips++
					trip := fmt.Sprintf("TRP-S%05d", c.Trips)
					used := map[string]int64{}
					for _, u := range uses {
						if (!u.als || t.level == "ALS") && r.Float64() < u.often {
							used[items[u.code]] = 1 + int64(r.IntN(6)/5)
						}
					}
					if err := s.Use(ctx, Agency, trip, place(*t), clock, used); err != nil {
						return c, err
					}
					if len(used) > 0 && r.Float64() < .02 { // the crew corrects the chart
						for k := range used {
							delete(used, k)
							break
						}
						if err := s.Use(ctx, Agency, trip, place(*t), clock, used); err != nil {
							return c, err
						}
						c.Corrected++
					}
				}
			}
			if d%2 == i%2 && set(d, 20) {
				gal := int64(t.perDay * 2 / (8.6 + float64(i)*.35) * 1000 * (.85 + .3*r.Float64()))
				if _, err := s.NewCost(ctx, Agency, "FUEL-CARD", server.Cost{VehicleID: t.id, OnDate: clock.Format(time.DateOnly), Kind: "fuel", Cents: gal * 339 / 1000, Gallons: &gal}); err != nil {
					return c, err
				}
				c.Fuel++
			}
			if set(d, 19.9) && r.Float64() < .8 { // supplies are filled up on most evenings
				if _, _, err := s.Restock(ctx, Agency, "SUPPLY-1", place(*t), shelf, nil); err != nil {
					return c, err
				}
			}
		}
		if !set(d, 9) {
			break
		}
		// The fleet manager looks at the page once a day.
		if d >= days-1 { // and has not come to the newest things yet
			continue
		}
		for _, t := range fleet {
			page, err := s.VehiclePage(ctx, Agency, t.id)
			if err != nil {
				return c, err
			}
			if inShop[t.id] {
				continue
			}
			var j job
			unsafe := false
			for _, f := range page["faults"].([]server.Fault) {
				if f.Status != "open" || f.WorkID != nil {
					continue
				}
				age := clock.Sub(f.FirstAt).Hours() / 24
				if f.Must || age > 3 {
					j.faults = append(j.faults, f.FaultID)
					unsafe = unsafe || f.Must
					for _, x := range checks {
						if x.key == f.Key {
							j.cents += x.cents * int64(80+r.IntN(50)) / 100
						}
					}
				}
			}
			for _, l := range page["services"].([]server.DueLine) {
				if l.State == "late" || l.State == "soon" && (len(j.faults) > 0 || r.Float64() < .12) {
					j.services = append(j.services, l.ServiceID)
					j.cents += 9000 + int64(r.IntN(12000))
				}
			}
			if len(j.faults) == 0 && len(j.services) == 0 {
				continue
			}
			j.vehicle, j.done = t.id, d+1+r.IntN(3)
			j.what = "Repair and service"
			if len(j.services) > 0 && len(j.faults) == 0 {
				j.what, j.done = "Service", d+1
			}
			if j.id, err = s.OpenWork(ctx, Agency, who, t.id, j.what, "Sample Diesel", j.faults, unsafe || j.done > d+1); err != nil {
				return c, err
			}
			c.Jobs++
			jobs = append(jobs, j)
		}
		if d%30 == 12 { // once a month somebody counts every vehicle
			for _, t := range fleet {
				if err := count(ctx, s, place(t)); err != nil {
					return c, err
				}
			}
		}
		if d%7 == 1 {
			sup, err := s.Supplies(ctx, Agency)
			if err != nil {
				return c, err
			}
			if l := sup["order"].([]server.OrderLine); len(l) > 0 {
				want := map[string]int64{}
				for _, x := range l {
					want[x.ItemID] = x.N
				}
				if err := s.Ordered(ctx, Agency, "SUPPLY-1", want); err != nil {
					return c, err
				}
				orders = append(orders, order{d + 4 + r.IntN(4), l})
				c.Orders++
			}
			for _, h := range sup["soon"].([]server.Held) {
				if *h.Days < 0 {
					if err := s.Move(ctx, Agency, "SUPPLY-1", h.PlaceID, "", h.LotID, h.N, "expired", ""); err != nil {
						return c, err
					}
				}
			}
		}
	}
	err = s.DB.QueryRow(ctx, `SELECT count(*) FROM fleet.faults WHERE agency_id=$1`, Agency).Scan(&c.Faults)
	return c, errors.Join(err)
}

// count finds what the books say, so that only their gaps are closed.
func count(ctx context.Context, s *server.Server, place string) error {
	page, err := s.Sheet(ctx, Agency, place)
	if err != nil {
		return err
	}
	var items []string
	var lines []server.CountLine
	for _, l := range page["lines"].([]server.Line) {
		items = append(items, l.ItemID)
		for _, h := range l.Lots {
			lines = append(lines, server.CountLine{ItemID: l.ItemID, Lot: h.Lot, Expires: h.Expires, N: h.N})
		}
	}
	if len(items) == 0 {
		return nil
	}
	_, err = s.CountPlace(ctx, Agency, "SUPPLY-1", place, items, lines)
	return err
}

func clockHour(t time.Time) float64 { return float64(t.Hour()) + float64(t.Minute())/60 }

// MakeVIN makes a number of the right shape that belongs to no real vehicle's maker.
func MakeVIN(seed uint64, n int) string {
	b := []byte(fmt.Sprintf("SMPLE%03d0SAMP%04d", seed%1000, n))
	b = b[:17]
	b[13] = '0'
	weights := []int{8, 7, 6, 5, 4, 3, 2, 10, 0, 9, 8, 7, 6, 5, 4, 3, 2}
	value := map[byte]int{'S': 2, 'M': 4, 'P': 7, 'L': 3, 'E': 5, 'A': 1}
	sum := 0
	for i, c := range b {
		v := value[c]
		if c >= '0' && c <= '9' {
			v = int(c - '0')
		}
		sum += v * weights[i]
	}
	b[8] = "0123456789X"[sum%11]
	return string(b)
}
