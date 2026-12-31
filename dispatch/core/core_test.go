package core

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Tests that need PostgreSQL use TEST_DATABASE_URL, an empty scratch database that they wipe.
type world struct {
	*Service
	t   *testing.T
	ctx context.Context
	now time.Time
	mu  sync.Mutex
}

const ag, dsp = "AGY-T", "DSP-1"

func setup(t *testing.T, now string) *world {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	if !strings.Contains(url, "test") {
		t.Fatal("TEST_DATABASE_URL must name a database with 'test' in it, because the tests wipe it")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	w := &world{Service: New(db), t: t, ctx: ctx}
	w.at(now)
	w.Now = func() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now }
	w.sql(`DROP SCHEMA public CASCADE`)
	w.sql(`CREATE SCHEMA public`)
	if err := w.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := w.Migrate(ctx); err != nil {
		t.Fatal("running the schema twice: ", err)
	}
	w.sql(`INSERT INTO agencies (agency_id,name,timezone) VALUES ('AGY-T','Test','America/Chicago'),('AGY-OTHER','Other','America/Denver')`)
	w.sql(`INSERT INTO rates SELECT 'AGY-T', l, 42500, 1185 FROM unnest(ARRAY['WC','BLS','ALS','CCT']) l`)
	w.sql(`INSERT INTO staff (staff_id,agency_id,name,role,cert) VALUES ('DSP-1','AGY-T','Dee','dispatcher','NONE'),('DSP-X','AGY-OTHER','Xan','dispatcher','NONE'),
		('E1','AGY-T','E1','crew','EMT'),('E2','AGY-T','E2','crew','EMT'),('E3','AGY-T','E3','crew','EMT'),('E4','AGY-T','E4','crew','EMT'),('P1','AGY-T','P1','crew','PARAMEDIC')`)
	w.sql(`INSERT INTO places (place_id,agency_id,name,kind,lat,lon) VALUES ('B','AGY-T','Base','base',31,-98),('H','AGY-T','Hospital','hospital',31.05,-98),
		('N','AGY-T','Nursing','nursing_home',31,-98.05),('D','AGY-T','Dialysis','dialysis',31.03,-98.03),('X','AGY-OTHER','Elsewhere','clinic',31,-98)`)
	w.sql(`INSERT INTO vehicles (vehicle_id,agency_id,name,level,max_weight_lb,base_id) VALUES ('V1','AGY-T','One','BLS',500,'B'),('V2','AGY-T','Two','ALS',500,'B')`)
	w.sql(`INSERT INTO payers VALUES ('MCR','AGY-T','Medicare','medicare','repeat')`)
	w.sql(`INSERT INTO patients (patient_id,agency_id,name,payer_id,member_id) VALUES ('PT','AGY-T','Pat','MCR','TEST1'),('PT2','AGY-T','Quinn','MCR','TEST2')`)
	return w
}

func (w *world) at(s string) {
	loc, _ := time.LoadLocation("America/Chicago")
	n, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		w.t.Fatal(err)
	}
	w.mu.Lock()
	w.now = n
	w.mu.Unlock()
}
func (w *world) sql(q string, a ...any) {
	w.t.Helper()
	if _, err := w.DB.Exec(w.ctx, q, a...); err != nil {
		w.t.Fatal(err)
	}
}
func (w *world) one(q string, a ...any) (s string) {
	w.t.Helper()
	if err := w.DB.QueryRow(w.ctx, q, a...).Scan(&s); err != nil {
		w.t.Fatal(q, err)
	}
	return
}
func (w *world) ok(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}
func (w *world) refuse(err error, code string) {
	w.t.Helper()
	var p *Problem
	if !errors.As(err, &p) || p.Code != code {
		w.t.Fatalf("got %v, want refusal %q", err, code)
	}
}
func (w *world) shift(v string, hours int, crew ...string) string {
	w.t.Helper()
	id, err := w.AddShift(w.ctx, ag, dsp, NewShift{VehicleID: v, Crew: crew, StartAt: w.now, EndAt: w.now.Add(time.Duration(hours) * time.Hour)})
	w.ok(err)
	return id
}
func (w *world) tick() *TickReport { w.t.Helper(); r, err := w.Tick(w.ctx, ag); w.ok(err); return r }
func (w *world) book(b Booking) *Trip {
	w.t.Helper()
	if b.OriginID == "" {
		b.OriginID, b.DestinationID = "N", "H"
	}
	if b.Level == "" {
		b.Level = "BLS"
	}
	r, err := w.Book(w.ctx, ag, dsp, b)
	w.ok(err)
	return r.Trips[0]
}
func (w *world) trip(id string) *Trip {
	w.t.Helper()
	d, err := w.Trip(w.ctx, ag, id)
	w.ok(err)
	return d.Trip
}
func (w *world) go_(id string, odo int64, steps ...string) {
	w.t.Helper()
	for _, s := range steps {
		p := Progress{Status: s}
		if s == "transporting" || s == "arrived" {
			p.Odometer = &odo
		}
		w.ok(w.Advance(w.ctx, ag, dsp, id, p))
	}
}

func TestEmergencyNeedsADispatcher(t *testing.T) {
	w := setup(t, "2027-03-01 10:00")
	sh := w.shift("V1", 8, "E1", "E2")
	id := w.book(Booking{Priority: "emergency", Reason: "Fall with hip pain"}).TripID
	for range 5 {
		w.tick()
	}
	if s := w.trip(id).Status; s != "booked" {
		t.Fatalf("autopilot touched an emergency: %s", s)
	}
	// Even code that skips the service is stopped by the database.
	_, err := w.DB.Exec(w.ctx, `UPDATE trips SET shift_id=$2, status='assigned', assigned_by='autopilot' WHERE trip_id=$1`, id, sh)
	if err == nil || !strings.Contains(err.Error(), "person_confirms_emergency") {
		t.Fatalf("database allowed an unconfirmed emergency: %v", err)
	}
	w.refuse(w.Assign(w.ctx, ag, "E1", id, sh), "not_a_dispatcher")
	w.refuse(w.Assign(w.ctx, ag, "DSP-X", id, sh), "not_a_dispatcher")
	w.ok(w.Assign(w.ctx, ag, dsp, id, sh))
	// When that vehicle fails, the emergency comes back to the dispatcher; it does not hop to the other unit by itself.
	w.shift("V2", 8, "P1", "E3")
	_, err = w.SetVehicle(w.ctx, ag, dsp, "V1", VehicleStatus{Status: "out_of_service", Note: "Flat"})
	w.ok(err)
	if x := w.trip(id); x.ShiftID != nil || x.ConfirmedBy != nil {
		t.Fatal("emergency kept or moved without a new confirmation")
	}
	if n := w.one(`SELECT count(*)::text FROM alerts WHERE subject_id=$1 AND kind='confirm_emergency' AND closed_at IS NULL`, id); n != "1" {
		t.Fatal("no alert for the emergency")
	}
}

func TestConfirmedCrewThatNeverLeaves(t *testing.T) {
	w := setup(t, "2027-03-01 10:00")
	sh := w.shift("V1", 1, "E1", "E2")
	w.at("2027-03-01 10:50")
	id := w.book(Booking{Priority: "emergency", Reason: "Chest pain"}).TripID
	w.ok(w.Assign(w.ctx, ag, dsp, id, sh))
	w.at("2027-03-01 10:56")
	w.tick()
	if n := w.one(`SELECT count(*)::text FROM alerts WHERE subject_id=$1 AND kind='not_moving' AND closed_at IS NULL`, id); n != "1" {
		t.Fatal("nobody was told the crew is not moving")
	}
	w.at("2027-03-01 11:00")
	w.tick()
	if w.trip(id).ShiftID != nil {
		t.Fatal("emergency left with a crew whose shift is over")
	}
}

func TestBreakdownWithPatientAboard(t *testing.T) {
	w := setup(t, "2027-03-01 10:00")
	w.shift("V1", 8, "E1", "E2")
	pick := w.now.Add(30 * time.Minute)
	id := w.book(Booking{Priority: "scheduled", PatientID: "PT", PickupAt: &pick, Reason: "Wound care", WhyAmbulance: "Cannot sit"}).TripID
	w.tick()
	w.go_(id, 1000, "enroute", "on_scene", "transporting")
	odo := int64(1021)
	_, err := w.SetVehicle(w.ctx, ag, dsp, "V1", VehicleStatus{Status: "out_of_service", Note: "Engine", Odometer: &odo})
	w.ok(err)
	other := w.shift("V2", 8, "P1", "E3")
	w.tick()
	x := w.trip(id)
	if !x.NeedsRelief || x.ShiftID != nil {
		t.Fatalf("patient's relief crew was not left to a dispatcher: %+v", x)
	}
	w.refuse(w.Cancel(w.ctx, ag, dsp, id, "mistake", ""), "patient_aboard")
	w.ok(w.Assign(w.ctx, ag, dsp, id, other))
	w.go_(id, 500, "enroute", "on_scene", "transporting")
	w.go_(id, 530, "arrived", "completed")
	if m := w.trip(id).MilesLoaded; m == nil || *m != 21+30 {
		t.Fatalf("loaded miles across both vehicles: %v, want 51 tenths", m)
	}
}

func TestClockChange(t *testing.T) {
	// Clocks go forward at 02:00 on Sunday 2027-03-14.
	w := setup(t, "2027-03-12 08:00")
	_, err := w.AddPattern(w.ctx, ag, dsp, Pattern{VehicleID: "V1", Crew: []string{"E1", "E2"}, Weekdays: []int{0, 1, 2, 3, 4, 5, 6}, StartLocal: "19:00", Hours: 12, StartDate: "2027-03-12"})
	w.ok(err)
	_, err = w.AddPattern(w.ctx, ag, dsp, Pattern{VehicleID: "V1", Crew: []string{"E3", "E4"}, Weekdays: []int{0, 1, 2, 3, 4, 5, 6}, StartLocal: "07:00", Hours: 12, StartDate: "2027-03-13"})
	w.ok(err)
	back := "11:00"
	_, err = w.AddRepeat(w.ctx, ag, dsp, Repeat{PatientID: "PT", OriginID: "N", DestinationID: "D", Level: "BLS", Weekdays: []int{0, 6}, PickupLocal: "05:30", AppointmentLocal: "06:30", ReturnLocal: &back, Reason: "Dialysis for kidney failure", WhyAmbulance: "Cannot sit", StartDate: "2027-03-12"})
	w.ok(err)
	w.tick()
	got := w.one(`SELECT string_agg(to_char(pickup_at AT TIME ZONE 'America/Chicago','MM-DD HH24:MI'), ' ' ORDER BY pickup_at) FROM trips WHERE leg='out'`)
	if got != "03-13 05:30 03-14 05:30 03-20 05:30 03-21 05:30" {
		t.Fatal(got)
	}
	if h := w.one(`SELECT extract(epoch FROM end_at-start_at)/3600 || '' FROM shifts WHERE service_date='2027-03-13' AND to_char(start_at AT TIME ZONE 'America/Chicago','HH24')='19'`); !strings.HasPrefix(h, "11.0") {
		t.Fatalf("night of the clock change is %s hours, want 11 so it meets the 07:00 crew", h)
	}
	if n := w.one(`SELECT count(*)::text FROM alerts WHERE kind='crew_problem' AND message LIKE '%not created%'`); n != "0" {
		t.Fatal("shifts clashed on the clock change")
	}
}

func TestManyAtOnceMakeNoDuplicates(t *testing.T) {
	w := setup(t, "2027-03-01 06:00")
	sh := w.shift("V1", 12, "E1", "E2")
	_, err := w.AddRepeat(w.ctx, ag, dsp, Repeat{PatientID: "PT", OriginID: "N", DestinationID: "D", Level: "BLS", Weekdays: []int{1, 3, 5}, PickupLocal: "09:00", AppointmentLocal: "10:00", Reason: "Dialysis for kidney failure", WhyAmbulance: "Cannot sit", StartDate: "2027-03-01"})
	w.ok(err)
	w.sql(`DELETE FROM trips`)
	id := w.book(Booking{Priority: "emergency", Reason: "Chest pain"}).TripID
	var wg sync.WaitGroup
	errs := make([]error, 24)
	pick := w.now.Add(5 * time.Hour)
	for i := range errs {
		wg.Go(func() {
			switch i % 3 {
			case 0:
				_, errs[i] = w.Tick(w.ctx, ag)
			case 1:
				errs[i] = w.Assign(w.ctx, ag, dsp, id, sh)
			default:
				_, errs[i] = w.Book(w.ctx, ag, dsp, Booking{Priority: "scheduled", Level: "BLS", PatientID: "PT2", OriginID: "N", DestinationID: "H", PickupAt: &pick, Reason: "Wound care"})
			}
		})
	}
	wg.Wait()
	booked := 0
	for i, err := range errs {
		if i%3 == 2 && err == nil {
			booked++
		} else if i%3 == 2 {
			w.refuse(err, "possible_duplicate")
		} else {
			w.ok(err)
		}
	}
	if booked != 1 {
		t.Fatalf("the same ride was booked %d times", booked)
	}
	if n := w.one(`SELECT count(*)::text FROM trips WHERE repeat_id IS NOT NULL`); n != "7" { // Mar 1,3,5,8,10,12,15
		t.Fatalf("%s repeat trips, want 7", n)
	}
}

func TestAgenciesAreSeparate(t *testing.T) {
	w := setup(t, "2027-03-01 10:00")
	id := w.book(Booking{Priority: "emergency", Reason: "Chest pain"}).TripID
	_, err := w.Trip(w.ctx, "AGY-OTHER", id)
	w.refuse(err, "not_found")
	w.refuse(w.Cancel(w.ctx, "AGY-OTHER", "DSP-X", id, "x", ""), "not_found")
	_, err = w.Book(w.ctx, ag, dsp, Booking{Priority: "emergency", Level: "BLS", OriginID: "X", DestinationID: "H"})
	w.refuse(err, "unknown_place")
	_, err = w.Tick(w.ctx, "AGY-NONE")
	w.refuse(err, "not_found")
}

// Two agencies in one city list the same hospital under the same number, each with its own name and spot for it.
// An ambulance that stands by at an event gets no trips. An emergency may take it away, but only last, and only by a person.
func TestStandingByAtAnEvent(t *testing.T) {
	w := setup(t, "2027-03-01 10:00")
	held, err := w.AddShift(w.ctx, ag, dsp, NewShift{VehicleID: "V2", Crew: []string{"P1", "E3"}, StartAt: w.now, EndAt: w.now.Add(6 * time.Hour), HeldFor: "the rodeo"})
	w.ok(err)
	at := w.now.Add(time.Hour)
	x := w.book(Booking{Priority: "scheduled", PatientID: "PT", PickupAt: &at, Reason: "Wound care", WhyAmbulance: "Cannot sit"})
	w.tick()
	if got := w.trip(x.TripID); got.ShiftID != nil {
		t.Fatal("a planned trip was given to the ambulance at the rodeo")
	}
	w.refuse(w.Assign(w.ctx, ag, dsp, x.TripID, held), "unit_cannot")
	w.sql(`INSERT INTO places (place_id,agency_id,name,kind,lat,lon) VALUES ('FAR','AGY-T','Far','base',31.15,-98)`)
	w.sql(`UPDATE vehicles SET base_id='FAR' WHERE vehicle_id='V1'`) // the free one stands further away
	free := w.shift("V1", 8, "E1", "E2")
	w.tick()
	if got := w.trip(x.TripID); got.ShiftID == nil || *got.ShiftID != free {
		t.Fatal("the free crew did not get the trip")
	}
	e := w.book(Booking{Priority: "emergency", Reason: "Chest pain"})
	d, err := w.Suggest(w.ctx, ag, e.TripID)
	w.ok(err)
	if n := len(d); n != 2 || d[0].ShiftID != free || !d[1].OK || !strings.Contains(strings.Join(d[1].Reasons, " "), "stands by at the rodeo, which would be left without it") {
		t.Fatalf("%+v", d)
	}
	w.ok(w.Assign(w.ctx, ag, dsp, e.TripID, held))
	w.tick()
	if got := w.trip(e.TripID); got.ShiftID == nil || *got.ShiftID != held {
		t.Fatal("the autopilot undid what the dispatcher decided")
	}
}

func TestTwoAgenciesListOneHospital(t *testing.T) {
	w := setup(t, "2027-03-01 10:00")
	w.sql(`ALTER TABLE places ADD CONSTRAINT places_pkey PRIMARY KEY (place_id)`) // as databases had it before
	w.ok(w.Migrate(w.ctx))
	for _, id := range []string{"N", "H", "B"} {
		w.sql(`INSERT INTO places (place_id,agency_id,name,kind,lat,lon) VALUES ($1,'AGY-OTHER','Other '||$1,'hospital',39,-104+random())`, id)
	}
	w.sql(`INSERT INTO rates VALUES ('AGY-OTHER','BLS',1,1)`)
	w.shift("V1", 8, "E1", "E2")
	w.book(Booking{Priority: "emergency", Reason: "Chest pain"})
	r, err := w.Book(w.ctx, "AGY-OTHER", "DSP-X", Booking{Priority: "emergency", Level: "BLS", OriginID: "N", DestinationID: "H"})
	w.ok(err)
	_, err = w.AddRepeat(w.ctx, ag, dsp, Repeat{PatientID: "PT", OriginID: "N", DestinationID: "H", Level: "BLS", Weekdays: []int{0, 1, 2, 3, 4, 5, 6}, PickupLocal: "14:00", AppointmentLocal: "15:00", Reason: "dialysis", WhyAmbulance: "Cannot sit", StartDate: "2027-03-02"})
	w.ok(err)
	if r.Trips[0].OriginName != "Other N" || r.Trips[0].DestName != "Other H" {
		t.Error(r.Trips[0].OriginName, r.Trips[0].DestName)
	}
	if x := r.Trips[0]; x.SceneLat != 39 || x.SceneLon > -103 {
		t.Error("the place of the call is", x.SceneLat, x.SceneLon)
	}
	mine, err := w.Billing(w.ctx, ag, "2027-03-01", "2027-03-01")
	w.ok(err)
	theirs, err := w.Billing(w.ctx, "AGY-OTHER", "2027-03-01", "2027-03-01")
	w.ok(err)
	if len(mine.Trips) != 1 || len(theirs.Trips) != 1 || mine.Trips[0].OriginName != "Nursing" {
		t.Errorf("%d and %d trips", len(mine.Trips), len(theirs.Trips))
	}
	list, err := w.Repeats(w.ctx, ag)
	w.ok(err)
	b, err := w.Board(w.ctx, ag, "2027-03-01")
	w.ok(err)
	if len(list) != 1 || len(b.Units) != 1 {
		t.Errorf("%d repeat rides and %d shifts, one each was made", len(list), len(b.Units))
	}
	if _, err := w.DB.Exec(w.ctx, `INSERT INTO places (place_id,agency_id,name,kind,lat,lon) VALUES ('H','AGY-T','Twice','hospital',31,-98)`); err == nil {
		t.Error("one agency has two places with one number")
	}
}

func TestFindingAPatient(t *testing.T) {
	w := setup(t, "2026-03-02 09:00")
	w.sql(`INSERT INTO patients (patient_id,agency_id,name,birth_date) SELECT 'M'||n, 'AGY-T', 'Muestra, Rosa '||lpad(n::text,3,'0'), '1950-01-01'::date+n FROM generate_series(1,200) n`)
	w.sql(`INSERT INTO patients (patient_id,agency_id,name) VALUES ('Z','AGY-T','Rosales, 100% Real'),('O','AGY-OTHER','Muestra, Olga')`)
	for q, want := range map[string]int{"": 30, "muestra": 30, "ROSA 042": 1, "muestra 1950-02-12": 1, "olga": 0, "%": 1, "_": 0, "' OR true": 0, "rosales": 1} {
		list, err := w.Patients(w.ctx, ag, q)
		if err != nil || len(list) != want {
			t.Errorf("%q: %d, want %d (%v)", q, len(list), want, err)
		}
	}
	if list, _ := w.Patients(w.ctx, ag, "rosa"); list[0].ID != "Z" { // names that begin so come first
		t.Error(list[0])
	}
	all, err := w.Setup(w.ctx, ag, true)
	few, err2 := w.Setup(w.ctx, ag, false)
	if err != nil || err2 != nil || len(all.Patients) != 203 || few.Patients == nil || len(few.Patients) != 0 || len(few.Places) != len(all.Places) {
		t.Error(len(all.Patients), len(few.Patients), err, err2)
	}
}

func TestEndingAPattern(t *testing.T) {
	w := setup(t, "2027-03-01 06:00")
	id, err := w.AddPattern(w.ctx, ag, dsp, Pattern{VehicleID: "V1", Crew: []string{"E1", "E2"}, Weekdays: []int{0, 1, 2, 3, 4, 5, 6}, StartLocal: "07:00", Hours: 12, StartDate: "2027-03-01"})
	w.ok(err)
	w.refuse(w.EndPattern(w.ctx, ag, dsp, "PTN-NO", "2027-03-02"), "not_found")
	w.refuse(w.EndPattern(w.ctx, ag, dsp, id, "soon"), "bad_range")
	w.refuse(w.EndPattern(w.ctx, ag, "E1", id, "2027-03-02"), "not_a_dispatcher")
	w.refuse(w.EndPattern(w.ctx, "AGY-OTHER", dsp, id, "2027-03-02"), "not_a_dispatcher")
	w.ok(w.EndPattern(w.ctx, ag, dsp, id, "2027-03-02"))
	_, err = w.Tick(w.ctx, ag)
	w.ok(err)
	if got := w.one(`SELECT max(service_date)::text FROM shifts WHERE pattern_id IS NOT NULL`); got != "2027-03-02" {
		t.Error("the last shift is on", got)
	}
	if list, err := w.Shifts(w.ctx, ag, "2027-03-02", "2027-03-02"); err != nil || len(list) != 1 || list[0].PatternID == nil || *list[0].PatternID != id {
		t.Error(list, err)
	}
}

func TestPastShifts(t *testing.T) {
	w := setup(t, "2027-03-01 06:00")
	w.shift("V1", 12, "E1", "E2")
	w.sql(`INSERT INTO shifts (shift_id,agency_id,vehicle_id,service_date,start_at,end_at,status,drop_reason) VALUES ('OLD','AGY-T','V1','2027-01-05','2027-01-05 13:00Z','2027-01-06 01:00Z','dropped','Crew sick')`)
	list, err := w.Shifts(w.ctx, ag, "2027-01-05", "2027-03-01")
	w.ok(err)
	if len(list) != 2 || list[0].ShiftID != "OLD" || list[0].Status != "dropped" || list[0].DropReason != "Crew sick" || list[0].Vehicle == "" || list[0].BaseID == "" || list[1].Status != "ready" || strings.Join(list[1].Crew, " ") != "E1 E2" || list[0].Crew == nil || len(list[0].Crew) != 0 || list[1].End.Sub(list[1].Start) != 12*time.Hour {
		t.Errorf("%+v", list)
	}
	if list, err = w.Shifts(w.ctx, ag, "2027-01-06", "2027-02-28"); err != nil || list == nil || len(list) != 0 {
		t.Error(list, err)
	}
	if list, err = w.Shifts(w.ctx, "AGY-OTHER", "2027-01-01", "2027-03-01"); err != nil || len(list) != 0 {
		t.Error(list, err)
	}
	w.sql(`UPDATE staff SET cert_expires='2027-05-01' WHERE staff_id='E1'`)
	w.sql(`UPDATE staff SET active=false WHERE staff_id='E2'`)
	staff, err := w.Staff(w.ctx, ag)
	w.ok(err)
	seen := map[string]Member{}
	for _, m := range staff {
		seen[m.StaffID] = m
	}
	if m := seen["E1"]; m.Cert != "EMT" || m.Until == nil || *m.Until != "2027-05-01" || seen["E2"].Name != "" || seen[dsp].Role != "dispatcher" {
		t.Errorf("%+v", staff)
	}
	_, err = w.Shifts(w.ctx, ag, "2027-03-02", "2027-03-01")
	w.refuse(err, "bad_range")
}

func TestPaperwork(t *testing.T) {
	w := setup(t, "2027-03-01 06:00")
	w.shift("V1", 12, "E1", "E2")
	_, err := w.AddRepeat(w.ctx, ag, dsp, Repeat{PatientID: "PT", OriginID: "N", DestinationID: "D", Level: "BLS", Weekdays: []int{0, 1, 2, 3, 4, 5, 6}, PickupLocal: "09:00", AppointmentLocal: "10:00", Reason: "dialysis", WhyAmbulance: "Cannot sit", StartDate: "2027-03-01"})
	w.ok(err)
	_, err = w.RecordPCS(w.ctx, ag, dsp, PCS{PatientID: "PT", SignerRole: "MD", SignedDate: "2027-02-01", ExpiresDate: "2027-03-05", RepeatUse: true})
	w.refuse(err, "not_signed")
	_, err = w.RecordPCS(w.ctx, ag, dsp, PCS{PatientID: "PT", SignerName: "Dr. T", SignerRole: "MD", SignedDate: "2027-02-01", ExpiresDate: "2027-05-05", RepeatUse: true})
	w.refuse(err, "invalid_value") // more than 60 days
	_, err = w.RecordPCS(w.ctx, ag, dsp, PCS{PatientID: "PT", SignerName: "Nurse T", SignerRole: "RN", SignedDate: "2027-02-20", ExpiresDate: "2027-03-20", RepeatUse: true})
	w.refuse(err, "invalid_value") // repeat rides need a physician
	_, err = w.RecordPCS(w.ctx, ag, dsp, PCS{PatientID: "PT", SignerName: "Dr. T", SignerRole: "MD", SignedDate: "2027-02-01", ExpiresDate: "2027-03-05", RepeatUse: true})
	w.ok(err)
	_, err = w.RecordAuth(w.ctx, ag, dsp, Authorization{"PT", "MCR", "PA-1", "2027-03-01", "2027-04-01", 3})
	w.ok(err)
	if got := w.one(`SELECT string_agg(service_date::text, ' ' ORDER BY service_date) FROM trips WHERE pcs_id IS NOT NULL`); got != "2027-03-01 2027-03-02 2027-03-03 2027-03-04 2027-03-05" {
		t.Fatal("PCS covers ", got)
	}
	if got := w.one(`SELECT string_agg(service_date::text, ' ' ORDER BY service_date) FROM trips WHERE auth_id IS NOT NULL`); got != "2027-03-01 2027-03-02 2027-03-03" {
		t.Fatal("authorization covers ", got)
	}
	// The claim of every ride it covers needs the plan's number, not only ours.
	feed, err := w.Billing(w.ctx, ag, "2027-03-01", "2027-03-04")
	w.ok(err)
	for i, x := range feed.Trips {
		if got := x.AuthNumber != nil && *x.AuthNumber == "PA-1" && *x.AuthFrom == "2027-03-01" && *x.AuthTo == "2027-04-01"; got != (i < 3) || (x.AuthID == nil) != (x.AuthNumber == nil) {
			t.Errorf("ride %d of 4, approval for three: %v", i+1, x.AuthNumber)
		}
	}
	if len(feed.Trips) != 4 {
		t.Fatal(len(feed.Trips))
	}
	// Cancelling a covered day gives its authorized trip to the next day.
	w.ok(w.Cancel(w.ctx, ag, dsp, w.one(`SELECT trip_id FROM trips WHERE service_date='2027-03-02'`), "Patient ill", ""))
	w.tick()
	if got := w.one(`SELECT string_agg(service_date::text, ' ' ORDER BY service_date) FROM trips WHERE auth_id IS NOT NULL`); got != "2027-03-01 2027-03-03 2027-03-04" {
		t.Fatal("authorization covers ", got)
	}
	if x := w.trip(w.one(`SELECT trip_id FROM trips WHERE service_date='2027-03-01'`)); len(x.BillingGaps) != 1 || x.BillingGaps[0].Code != "reason_missing" {
		t.Fatalf("a one-word reason should be the only gap: %v", x.BillingGaps)
	}
	if n := w.one(`SELECT count(*)::text FROM alerts WHERE kind='paperwork' AND closed_at IS NULL`); n != "1" {
		t.Fatalf("%s paperwork alerts, want one for the whole standing ride", n)
	}
}

func TestStepsAndBilling(t *testing.T) {
	w := setup(t, "2027-03-01 10:00")
	w.shift("V1", 8, "E1", "E2")
	pick := w.now.Add(30 * time.Minute)
	x := w.book(Booking{Priority: "scheduled", PatientID: "PT", PickupAt: &pick, Reason: "Wound care", WhyAmbulance: "Cannot sit", Return: &ReturnRide{PickupAt: pick.Add(2 * time.Hour), WillCall: true}})
	w.tick()
	if want := 42500 + (1185*int64(x.MilesEstimated)+5)/10; x.QuoteCents != want {
		t.Fatalf("quote %d, want %d", x.QuoteCents, want)
	}
	w.refuse(w.Advance(w.ctx, ag, dsp, x.TripID, Progress{Status: "completed"}), "wrong_step")
	w.refuse(w.Advance(w.ctx, ag, "E3", x.TripID, Progress{Status: "enroute"}), "not_on_this_trip")
	w.refuse(w.SetClaim(w.ctx, ag, x.TripID, "CLM-1"), "not_completed")
	back := w.one(`SELECT trip_id FROM trips WHERE leg='return'`)
	w.refuse(w.Advance(w.ctx, ag, dsp, back, Progress{Status: "enroute"}), "not_ready")
	w.ok(w.Advance(w.ctx, ag, "E1", x.TripID, Progress{Status: "enroute"}))
	w.go_(x.TripID, 100, "on_scene", "transporting")
	low := int64(90)
	w.refuse(w.Advance(w.ctx, ag, dsp, x.TripID, Progress{"arrived", &low}), "invalid_value")
	w.go_(x.TripID, 150, "arrived", "completed")
	w.ok(w.SetClaim(w.ctx, ag, x.TripID, "CLM-1"))
	w.ok(w.SetClaim(w.ctx, ag, x.TripID, "CLM-1"))
	w.refuse(w.SetClaim(w.ctx, ag, x.TripID, "CLM-2"), "already_billed")
	w.ok(w.Ready(w.ctx, ag, dsp, back))
	w.ok(w.Cancel(w.ctx, ag, dsp, back, "Family drove", ""))
	f, err := w.Billing(w.ctx, ag, "2027-03-01", "2027-03-01")
	w.ok(err)
	if len(f.Trips) != 2 || f.Counts["billed"] != 1 || f.Counts["cancelled"] != 1 {
		t.Fatalf("billing feed %v", f.Counts)
	}
}

func TestCrewLevel(t *testing.T) {
	old := "2027-03-01"
	emt, medic := Crew{Cert: "EMT"}, Crew{Cert: "PARAMEDIC", CertExpires: &old}
	for _, c := range []struct {
		crew []Crew
		date string
		want string
	}{{[]Crew{emt, medic}, "2027-03-01", "ALS"}, {[]Crew{emt, medic}, "2027-03-02", "WC"}, {[]Crew{emt, emt}, "2027-03-02", "BLS"}, {[]Crew{medic}, "2027-03-02", ""}, {nil, old, ""}} {
		if got := CrewLevel(c.crew, c.date); got != c.want {
			t.Errorf("%v on %s: %q, want %q", c.crew, c.date, got, c.want)
		}
	}
}

func TestAdviceAsksForHelp(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	basic := &Unit{ShiftID: "S1", VehicleName: "Basic-1", Vehicle: "BLS", Level: "BLS", MaxWeight: 500, Status: "ready", Start: now.Add(-time.Hour), End: now.Add(8 * time.Hour), Pos: Point{31, -98}}
	j := &Job{TripID: "T", Priority: "emergency", Level: "ALS", Pickup: now, From: Point{31.02, -98}, To: Point{31.1, -98}, Status: "booked"}
	got := advice(Suggest([]*Unit{basic}, j, now))
	if !strings.Contains(got, "Basic-1") || !strings.Contains(got, "outside help") {
		t.Fatal(got)
	}
	if got := advice(nil); !strings.Contains(got, "outside help") {
		t.Fatal(got)
	}
}
