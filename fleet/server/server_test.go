package server_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/fleet/server"
	"loadedmile/quality/measure"
	made "loadedmile/quality/sample"
	"loadedmile/state/pass"
	parts "loadedmile/state/server"
)

type rig struct {
	*testing.T
	s   *server.Server
	web *httptest.Server
	now time.Time
}

type j = map[string]any

func start(t *testing.T) *rig {
	r := &rig{T: t, s: open(t), now: time.Date(2026, 6, 15, 17, 0, 0, 0, time.UTC)} // noon in Texas
	r.s.Now = func() time.Time { return r.now }
	r.ok(r.s.AddAgency(t.Context(), "A", "Agency A"))
	r.ok(r.s.AddAgency(t.Context(), "B", "Agency B"))
	r.web = httptest.NewServer(r.s.Handler())
	t.Cleanup(r.web.Close)
	return r
}

func (r *rig) ok(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

// want asks at agency A and checks the status and a word of the answer.
func (r *rig) want(method, path string, in any, status int, word string) j {
	r.Helper()
	b, _ := json.Marshal(in)
	if in == nil {
		b = nil
	}
	q, _ := http.NewRequest(method, r.web.URL+"/api/agencies/A"+path, bytes.NewReader(b))
	res, err := http.DefaultClient.Do(q)
	r.ok(err)
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	if res.StatusCode != status || !strings.Contains(string(out), word) {
		r.Fatalf("%s %s: %d %.400s, wanted %d with %q", method, path, res.StatusCode, out, status, word)
	}
	v := j{}
	json.Unmarshal(out, &v) //nolint:errcheck // a file is not JSON
	return v
}

func (r *rig) count(q string, a ...any) (n int64) {
	r.Helper()
	r.ok(r.s.DB.QueryRow(r.Context(), q, a...).Scan(&n))
	return n
}

func (r *rig) truck(name string, miles int64) string {
	id := r.want("POST", "/vehicles", j{"name": name, "level": "ALS", "call_sign": name, "active": true}, 200, "")["vehicle_id"].(string)
	r.want("POST", "/vehicles/"+id+"/reading", j{"odometer_tenths": miles * 10}, 200, "")
	return id
}

func check(seq int64, vehicle string, at time.Time, odo int64, state map[string]string) server.Note {
	n := server.Note{Seq: seq, NoteID: fmt.Sprint("N", seq), Kind: "check", AgencyID: "A", VehicleID: vehicle, StaffID: "C1", At: at, Odometer: &odo}
	for _, k := range []struct {
		key  string
		must bool
	}{{"brakes", true}, {"suction", false}} {
		s := state[k.key]
		if s == "" {
			s = "ok"
		}
		n.Items = append(n.Items, server.CheckItem{Key: k.key, Label: strings.ToUpper(k.key), Must: k.must, State: s, Note: map[string]string{"problem": "Bad " + k.key}[s]})
	}
	return n
}

func TestFaultToRoad(t *testing.T) {
	r := start(t)
	v := r.truck("M1", 50000)
	svc := r.want("POST", "/services", j{"name": "Oil", "every_miles": 5000, "every_days": 180, "warn_miles": 500, "warn_days": 14}, 200, "")["service_id"].(string)
	at := r.now
	// Three crews say the same thing.
	for i := range 3 {
		at = at.Add(12 * time.Hour)
		r.now = at
		r.ok(r.s.TakeNote(t.Context(), check(int64(i+1), v, at, 500000+int64(i)*600, map[string]string{"brakes": "problem"})))
	}
	r.ok(r.s.TakeNote(t.Context(), check(3, v, at, 501200, map[string]string{"brakes": "problem"}))) // the same note again
	if n := r.count(`SELECT times FROM fleet.faults WHERE status='open'`); n != 3 || r.count(`SELECT count(*) FROM fleet.faults`) != 1 {
		t.Fatalf("times %d", n)
	}
	today := r.want("GET", "/today", nil, 200, `"unsafe_on_road":["`+v)
	fault := today["faults"].([]any)[0].(j)["fault_id"].(string)
	// A crew that finds nothing does not close it.
	at = at.Add(12 * time.Hour)
	r.now = at
	r.ok(r.s.TakeNote(t.Context(), check(4, v, at, 502000, nil)))
	if r.count(`SELECT count(*) FROM fleet.faults WHERE status='open' AND ok_since IS NOT NULL`) != 1 {
		t.Fatal("the fault should stay open and say that a crew found nothing")
	}
	r.want("POST", "/vehicles/"+v+"/status", j{"status": "out_of_service"}, 400, "no_note")
	r.want("POST", "/vehicles/"+v+"/status", j{"status": "out_of_service", "note": "Brakes"}, 200, "")
	r.want("POST", "/vehicles/"+v+"/status", j{"status": "in_service"}, 409, "BRAKES")
	job := r.want("POST", "/vehicles/"+v+"/work", j{"shop": "Shop", "faults": []string{fault}, "off_road": true}, 200, "")["work_id"].(string)
	fin := j{"done_on": "2026-06-17", "signed_by": "", "odometer_tenths": 502100, "parts_cents": 12000, "labor_cents": 30050, "fixed": []string{}, "services": []string{svc}, "back_on_road": true}
	r.want("POST", "/work/"+job+"/finish", fin, 400, "not_signed")
	fin["signed_by"] = "Pat"
	r.want("POST", "/work/"+job+"/finish", fin, 409, "unsafe") // the fault was not ticked as fixed
	if r.count(`SELECT count(*) FROM fleet.done`)+r.count(`SELECT count(*) FROM fleet.costs`) != 0 {
		t.Fatal("a refused finish left something behind")
	}
	fin["fixed"] = []string{fault}
	r.want("POST", "/work/"+job+"/finish", fin, 200, "")
	r.want("POST", "/work/"+job+"/finish", fin, 409, "closed")
	page := r.want("GET", "/vehicles/"+v, nil, 200, "")
	if page["vehicle"].(j)["status"] != "in_service" || page["services"].([]any)[0].(j)["due_odometer_tenths"].(float64) != 552100 {
		t.Fatalf("%v", page)
	}
	costs := r.want("GET", "/costs?from=2026-06-01&to=2026-06-30", nil, 200, "")
	if tot := costs["total"].(j); tot["cents"].(float64) != 42050 || tot["miles_tenths"].(float64) != 2100 || tot["per_mile_hundredths"].(float64) != 20024 {
		t.Fatalf("%v", tot)
	}
	// The same fault two weeks later says what it repeats.
	r.now = at.AddDate(0, 0, 14)
	r.ok(r.s.TakeNote(t.Context(), check(9, v, r.now, 520000, map[string]string{"brakes": "problem", "suction": "problem"})))
	r.want("GET", "/today", nil, 200, `"again":"`+fault)
	// Something that is not unsafe does not keep it off the road, and a person may say nothing is wrong.
	for _, f := range r.want("GET", "/today", nil, 200, "")["faults"].([]any) {
		r.want("POST", "/faults/"+f.(j)["fault_id"].(string)+"/none", j{"note": ""}, 400, "no_note")
		if f.(j)["key"] == "brakes" {
			r.want("POST", "/faults/"+f.(j)["fault_id"].(string)+"/none", j{"note": "Dust"}, 200, "")
		}
	}
	r.want("POST", "/vehicles/"+v+"/status", j{"status": "out_of_service", "note": "Wash"}, 200, "")
	r.want("POST", "/vehicles/"+v+"/status", j{"status": "in_service"}, 200, "")
	// Agency B sees none of it.
	res, err := http.Get(r.web.URL + "/api/agencies/B/vehicles/" + v)
	r.ok(err)
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatal(res.StatusCode)
	}
}

// A new kind of service starts to count when it is added, not when the vehicle came.
func TestNewServiceIsNotLate(t *testing.T) {
	r := start(t)
	v := r.truck("M1", 50000)
	r.now = r.now.AddDate(0, 0, 100)
	r.want("POST", "/vehicles/"+v+"/reading", j{"odometer_tenths": 600000}, 200, "")
	r.want("POST", "/services", j{"name": "Wash", "every_miles": 3000, "every_days": 30, "warn_miles": 100, "warn_days": 3}, 200, "")
	r.want("GET", "/vehicles/"+v, nil, 200, `"state":"ok","last_on":"","last_odometer_tenths":null,"never":true,"due_odometer_tenths":630000,"left_tenths":30000,"due_on":"2026-10-23"`)
	v2 := r.truck("M2", 100)
	r.now = r.now.AddDate(0, 0, 31)
	r.want("GET", "/vehicles/"+v2, nil, 200, `"state":"late"`)
}

func TestOdometer(t *testing.T) {
	r := start(t)
	v := r.truck("M1", 50000)
	r.now = r.now.Add(24 * time.Hour)
	r.want("POST", "/vehicles/"+v+"/reading", j{"odometer_tenths": 5001000}, 409, "may_insist")
	r.want("POST", "/vehicles/"+v+"/reading", j{"odometer_tenths": 490000}, 409, "doubt")
	r.want("POST", "/vehicles/"+v+"/reading", j{"odometer_tenths": 501000}, 200, "")
	r.want("POST", "/vehicles/"+v+"/reading", j{"odometer_tenths": 120, "sure": true}, 200, "") // a new odometer
	if n := r.count(`SELECT odometer_tenths FROM fleet.vehicles WHERE vehicle_id=$1`, v); n != 120 {
		t.Fatal(n)
	}
	for vin, status := range map[string]int{"1M8GDM9AXKP042788": 200, "1M8GDM9A1KP042788": 400, "1M8GDM9AXKPO42788": 400, "": 200} { // the first is the public example of a right VIN
		r.want("PUT", "/vehicles/"+v, j{"name": "M1", "vin": vin, "active": true}, status, "")
	}
}

func (r *rig) item(name string, dated bool, vehicle, shelf, least int, codes ...string) string {
	return r.want("POST", "/items", j{"name": name, "unit": "each", "dated": dated, "want_vehicle": vehicle, "want_shelf": shelf, "least_shelf": least, "codes": codes, "cents": 100}, 200, "")["item_id"].(string)
}

func TestSupplies(t *testing.T) {
	r := start(t)
	v := r.truck("M1", 50000)
	on := "PLC-" + strings.TrimPrefix(v, "VEH-")
	shelf := r.want("POST", "/places", j{"name": "Shelf"}, 200, "")["place_id"].(string)
	saline := r.item("Saline", true, 4, 10, 3, "313002")
	mask := r.item("Mask", false, 2, 10, 3, "371908008")
	r.want("POST", "/items", j{"name": "Other saline", "unit": "bag", "codes": []string{"313002"}}, 409, "Saline")
	r.want("POST", "/places/"+shelf+"/receive", j{"item_id": saline, "n": 5}, 400, "no_lot")
	r.want("POST", "/places/"+shelf+"/receive", j{"item_id": saline, "n": 5, "lot": "old1", "expires": "2026-06-14"}, 400, "expired")
	r.want("POST", "/places/"+shelf+"/receive", j{"item_id": saline, "n": 3, "lot": "s-late", "expires": "2027-06-01"}, 200, "")
	r.want("POST", "/places/"+shelf+"/receive", j{"item_id": saline, "n": 2, "lot": "s-soon", "expires": "2026-07-01"}, 200, "")
	r.want("POST", "/places/"+shelf+"/receive", j{"item_id": mask, "n": 1}, 200, "")
	got := r.want("POST", "/places/"+on+"/restock", j{"from_place": shelf}, 200, "")
	if m := got["moved"].([]any); len(m) != 3 || m[0].(j)["lot"] != "" && m[0].(j)["lot"] != "S-SOON" && len(got["short"].([]any)) != 1 {
		t.Fatalf("%v", got)
	}
	if n := r.count(`SELECT n FROM fleet.stock JOIN fleet.lots USING (lot_id) WHERE lot='S-SOON' AND place_id=$1`, on); n != 2 {
		t.Fatal("the lot that expires first goes first")
	}
	// What to order: 1 good on the shelf, a mask short on the vehicle.
	sup := r.want("GET", "/supplies", nil, 200, "")
	o := sup["order"].([]any)
	if len(o) != 2 {
		t.Fatalf("%v", o)
	}
	for _, l := range o {
		want := map[string]float64{saline: 9, mask: 11}[l.(j)["item_id"].(string)]
		if l.(j)["order"].(float64) != want {
			t.Errorf("%v, wanted %v", l, want)
		}
	}
	r.want("POST", "/orders", j{"items": j{saline: 9, mask: 11}}, 200, "")
	if o := r.want("GET", "/supplies", nil, 200, "")["order"].([]any); len(o) != 0 {
		t.Fatalf("what is on the way is ordered again: %v", o)
	}
	r.want("POST", "/places/"+shelf+"/receive", j{"item_id": saline, "n": 4, "lot": "s3", "expires": "2027-08-01"}, 200, "")
	c := r.want("GET", "/supplies", nil, 200, "")["coming"].([]any)
	for _, x := range c {
		if x.(j)["item_id"] == saline && x.(j)["left"].(float64) != 5 {
			t.Fatalf("%v", c)
		}
	}
	r.want("POST", "/orders/"+c[0].(j)["order_id"].(string)+"/close", nil, 200, "")
	r.want("POST", "/orders/"+c[0].(j)["order_id"].(string)+"/close", nil, 409, "closed")

	// A chart uses two; corrected to one; then it was another vehicle's.
	ctx := t.Context()
	have := func(p string) int64 {
		return r.count(`SELECT coalesce(sum(n),0)::bigint FROM fleet.stock WHERE place_id=$1`, p)
	}
	r.ok(r.s.Use(ctx, "A", "T1", on, r.now, map[string]int64{saline: 2}))
	r.ok(r.s.Use(ctx, "A", "T1", on, r.now, map[string]int64{saline: 2}))
	if have(on) != 3 || r.count(`SELECT count(*) FROM fleet.stock JOIN fleet.lots USING (lot_id) WHERE lot='S-SOON'`) != 0 {
		t.Fatal(have(on))
	}
	r.ok(r.s.Use(ctx, "A", "T1", on, r.now, map[string]int64{saline: 1}))
	if have(on) != 4 {
		t.Fatal(have(on))
	}
	r.want("GET", "/lots?q=s-soon", nil, 200, `"trip_id":"T1"`)
	v2 := r.truck("M2", 10)
	on2 := "PLC-" + strings.TrimPrefix(v2, "VEH-")
	r.ok(r.s.Use(ctx, "A", "T1", on2, r.now, map[string]int64{saline: 1}))
	if have(on) != 5 || r.count(`SELECT count(*) FROM fleet.moves WHERE why='not_on_books' AND from_place=$1`, on2) != 1 {
		t.Fatal(have(on))
	}
	r.want("GET", "/places/"+on2, nil, 200, `"not_on_books":[{`)

	// A count puts the books right, and a chart from before it changes nothing more.
	before := r.now
	r.now = r.now.Add(time.Hour)
	r.want("POST", "/places/"+on+"/count", j{"items": []string{saline}, "lines": []j{{"item_id": mask, "n": 1}}}, 400, "bad_count")
	got = r.want("POST", "/places/"+on+"/count", j{"items": []string{saline}, "lines": []j{{"item_id": saline, "lot": "s-late", "expires": "2027-06-01", "n": 1}, {"item_id": saline, "lot": "new", "expires": "2027-01-01", "n": 2}}}, 200, "")
	if got["changes"].(float64) != 3 || have(on) != 4 { // 3 saline, and the mask that was not counted
		t.Fatalf("%v %d", got, have(on))
	}
	r.ok(r.s.Use(ctx, "A", "T0", on, before, map[string]int64{saline: 2}))
	r.ok(r.s.Use(ctx, "A", "T0", on, before, map[string]int64{saline: 1}))
	if have(on) != 4 {
		t.Fatal("a chart from before the count took from the counted stock")
	}
	r.want("POST", "/places/"+on2+"/count", j{"items": []string{saline}, "lines": []j{}}, 200, `"changes":0`)
	r.want("GET", "/places/"+on2, nil, 200, `"not_on_books":[]`)

	// A bar code belongs to one item, and is known after the first delivery.
	r.want("POST", "/places/"+shelf+"/receive", j{"item_id": mask, "n": 1, "gtin": "00614141007349"}, 200, "")
	r.want("POST", "/places/"+shelf+"/receive", j{"item_id": saline, "n": 1, "lot": "x1", "expires": "2027-01-01", "gtin": "614141007349"}, 409, "gtin_taken")
	r.want("POST", "/places/"+shelf+"/receive", j{"item_id": mask, "n": 1, "gtin": "00614141007348"}, 400, "bad_gtin")
	r.want("GET", "/setup", nil, 200, `"gtins":["00614141007349"]`)

	// Waste, and more than there is.
	lot := r.want("GET", "/places/"+on, nil, 200, "")["lines"].([]any)[1].(j)["lots"].([]any)[0].(j)
	r.want("POST", "/places/"+on+"/move", j{"lot_id": lot["lot_id"], "n": 9, "why": "damaged"}, 409, "not_there")
	r.want("POST", "/places/"+on+"/move", j{"lot_id": lot["lot_id"], "n": 1, "why": "sold"}, 400, "bad_why")
	r.want("POST", "/places/"+on+"/move", j{"lot_id": lot["lot_id"], "n": 1, "why": "damaged"}, 200, "")
	r.want("PUT", "/places/"+on+"/want/"+mask, j{"want": 0}, 200, "")
	r.want("PUT", "/places/"+shelf, j{"name": "Shelf", "active": false}, 409, "not_empty")

	// Ten people take the last ones at the same moment.
	r.want("POST", "/places/"+shelf+"/receive", j{"item_id": mask, "n": 4}, 200, "")
	id := ""
	r.ok(r.s.DB.QueryRow(ctx, `SELECT lot_id FROM fleet.lots WHERE item_id=$1`, mask).Scan(&id))
	var wg sync.WaitGroup
	var mu sync.Mutex
	took := 0
	for range 10 {
		wg.Go(func() {
			if r.s.Move(ctx, "A", "x", shelf, on2, id, 1, "", "") == nil {
				mu.Lock()
				took++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if took != 5 {
		t.Errorf("%d of 5 were taken", took)
	}
}

func TestUsualLists(t *testing.T) {
	r := start(t)
	r.want("POST", "/usual", j{"services": true, "items": true}, 200, `"added":35`)
	r.want("POST", "/usual", j{"items": true}, 409, "not_empty")
	r.want("PUT", "/settings", j{"version": 0, "settings": j{"lead_days": 5, "expire_warn": 45, "paper_warn": 30, "again_days": 30}}, 200, "")
	r.want("PUT", "/settings", j{"version": 0, "settings": j{"lead_days": 5, "expire_warn": 45, "paper_warn": 30, "again_days": 30}}, 409, "changed")
	r.want("POST", "/papers", j{"what": "Permit", "ends": "2026-07-01", "warn_days": 30}, 200, "")
	r.want("GET", "/today", nil, 200, `"state":"soon"`)
	r.want("GET", "/today", nil, 200, `"days_left":16`)
}

// The other parts, played by small servers.
func TestOtherParts(t *testing.T) {
	r := start(t)
	ctx := t.Context()
	status := map[string]j{"V1": {"id": "V1", "name": "Medic 1", "kind": "ALS", "status": "in_service", "note": ""}, "V2": {"id": "V2", "name": "Medic 2", "kind": "BLS", "status": "out_of_service", "note": "Flat tire"}}
	var mu sync.Mutex
	down, posts := false, 0
	dispatch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_, key, _ := q.BasicAuth()
		if down || key != "k1" {
			w.WriteHeader(503)
			return
		}
		switch {
		case q.URL.Path == "/api/agencies":
			io.WriteString(w, `{"agencies":[{"agency_id":"A","name":"Agency A","time_zone":"America/Chicago"}]}`)
		case strings.HasSuffix(q.URL.Path, "/setup"):
			list := []j{}
			for _, id := range []string{"V1", "V2"} {
				if status[id] != nil {
					list = append(list, status[id])
				}
			}
			json.NewEncoder(w).Encode(j{"vehicles": list, "staff": []j{{"id": "D1", "name": "Dee", "kind": "dispatcher"}, {"id": "E1", "name": "Eve", "kind": "EMT"}}}) //nolint:errcheck // a test
		case strings.HasSuffix(q.URL.Path, "/status"):
			var in j
			json.NewDecoder(q.Body).Decode(&in) //nolint:errcheck // a test
			if q.Header.Get("X-User-Id") != "D1" {
				w.WriteHeader(403)
				return
			}
			posts++
			v := status[strings.Split(q.URL.Path, "/")[5]]
			v["status"], v["note"] = in["status"], ""
			if in["note"] != nil {
				v["note"] = in["note"]
			}
			io.WriteString(w, `{}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer dispatch.Close()
	r.s.Dispatch = &server.Part{Name: "Dispatch", URL: dispatch.URL, Key: "k1"}
	r.ok(r.s.Work(ctx))
	where := func(id string) string {
		var s string
		r.ok(r.s.DB.QueryRow(ctx, `SELECT status||' '||status_note||CASE WHEN to_say THEN ' unsaid' ELSE '' END FROM fleet.vehicles WHERE vehicle_id=$1`, id).Scan(&s))
		return s
	}
	if where("V1") != "in_service " || where("V2") != "out_of_service Flat tire" {
		t.Fatal(where("V1"), where("V2"))
	}
	// Taken off the road here while dispatch does not answer: told later, and not undone.
	down = true
	r.want("POST", "/vehicles/V1/status", j{"status": "out_of_service", "note": "Brakes"}, 200, "")
	if err := r.s.Work(ctx); err == nil || !strings.Contains(err.Error(), "Dispatch") {
		t.Fatal(err)
	}
	r.want("GET", "/today", nil, 200, `"trouble":"Dispatch answered with status 503`)
	down = false
	if where("V1") != "out_of_service Brakes unsaid" {
		t.Fatal(where("V1"))
	}
	// Dispatch takes a change only from a dispatcher, so one has to be chosen.
	if err := r.s.Work(ctx); err == nil || !strings.Contains(err.Error(), "Choose one under Setup") || posts != 0 {
		t.Fatal(err, posts)
	}
	r.want("GET", "/setup", nil, 200, `"dispatchers":[{"id":"D1"`)
	r.want("PUT", "/settings", j{"version": 0, "settings": j{"lead_days": 5, "expire_warn": 45, "paper_warn": 30, "again_days": 30, "tell_as": "D1"}}, 200, "")
	r.ok(r.s.Work(ctx))
	if where("V1") != "out_of_service Brakes" || status["V1"]["note"] != "Brakes (from the vehicle program, by this computer)" || posts != 1 {
		t.Fatal(where("V1"), status, posts)
	}
	// A dispatcher changes it on their own board, and we follow.
	status["V1"]["status"], status["V1"]["note"] = "in_service", ""
	r.ok(r.s.Work(ctx))
	if where("V1") != "in_service " || posts != 1 {
		t.Fatal(where("V1"), posts)
	}
	// In a trial nothing is told.
	r.s.Trial = true
	r.want("POST", "/vehicles/V1/status", j{"status": "out_of_service", "note": "Wash"}, 200, "")
	r.ok(r.s.Work(ctx))
	if where("V1") != "out_of_service Wash unsaid" || posts != 1 {
		t.Fatal(where("V1"), posts)
	}
	r.s.Trial = false
	r.want("POST", "/vehicles/V1/status", j{"status": "in_service"}, 200, "")
	// A vehicle that dispatch no longer has.
	delete(status, "V2")
	r.ok(r.s.Work(ctx))
	if r.count(`SELECT count(*) FROM fleet.vehicles WHERE active`) != 1 {
		t.Fatal("V2 should be gone from the lists")
	}

	// The crews' log, in two parts, with a note for a vehicle nobody knows.
	notes := []server.Note{}
	for i := range int64(501) {
		n := check(i+1, "V1", r.now.Add(time.Duration(i)*time.Minute), 100000+i, nil)
		if i == 7 {
			n.VehicleID = "V-GONE"
		}
		notes = append(notes, n)
	}
	notes[500].Kind, notes[500].Items, notes[500].What = "breakdown", nil, "Will not start"
	crew := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		var after int
		fmt.Sscan(q.URL.Query().Get("after"), &after)
		json.NewEncoder(w).Encode(j{"notes": notes[after:min(after+500, len(notes))], "odometers": []j{{"agency_id": "A", "vehicle_id": "V1", "odometer_tenths": 101234, "at": r.now.Add(10 * time.Hour)}, {"agency_id": "A", "vehicle_id": "V9", "odometer_tenths": 1, "at": r.now}}}) //nolint:errcheck // a test
	}))
	defer crew.Close()
	r.s.Crews = &server.Part{Name: "Crew", URL: crew.URL}
	r.ok(r.s.Work(ctx))
	r.ok(r.s.Work(ctx))
	if n := r.count(`SELECT count(*) FROM fleet.reports`); n != 500 {
		t.Fatal(n)
	}
	if n := r.count(`SELECT odometer_tenths FROM fleet.vehicles WHERE vehicle_id='V1'`); n != 101234 {
		t.Fatal(n)
	}
	r.want("GET", "/today", nil, 200, `"label":"Breakdown: Will not start"`)
	r.want("GET", "/today", nil, 200, `"unsafe_on_road":["V1"]`)

	// A finished chart, from the real shape of file, uses supplies.
	line, ecg := r.item("IV start", false, 5, 0, 0, "392230005"), r.item("Electrodes", false, 5, 0, 0, "268400002")
	oxygen := r.item("Cannula", false, 5, 0, 0, "371907003")
	three := 3.0
	when := r.now.Add(-time.Hour)
	f := &measure.Facts{UUID: "0b1f1a3e-8f43-4f0b-9b47-2f3c1f0f1a11", Number: "1", Agency: "000101", Unit: "Medic 1", Start: when, Crew: []string{"C1"}, Service: "2205001", Contact: "4227001", Eval: "4228001", Transport: "4230001", Arrest: "3001001", Injured: "no", Times: map[string]time.Time{},
		Procs: []measure.Proc{{At: when, Code: "392230005", Attempts: &three, Success: "yes", By: "C1"}, {At: when, Code: "268400002", Success: "yes", By: "C1"}, {At: when, Code: "371907003", Before: true, By: "C1"}}}
	file, _, err := made.File(f, made.Extra{Narrative: "Made up.", First: "Quentin", Last: "Zebrowski"})
	r.ok(err)
	charting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch {
		case q.Method == "POST":
			io.WriteString(w, `{"token":"t","agencies":[{"agency_id":"A","name":"Agency A"}]}`)
		case strings.HasSuffix(q.URL.Path, "/nemsis"):
			w.Write(file) //nolint:errcheck // a test
		default:
			if q.URL.Query().Get("after_seq") == "0" {
				io.WriteString(w, `{"trips":[{"trip_id":"T7","service_date":"2026-06-15","status":"finished","run_number":"1","last_seq":44}]}`)
			} else {
				io.WriteString(w, `{"trips":[]}`)
			}
		}
	}))
	defer charting.Close()
	r.s.Charts = &parts.Charting{URL: charting.URL, UserID: "BILL-1", PIN: "123456", Device: "fleet"}
	r.ok(r.s.Work(ctx))
	uses := func(item string) int64 {
		return r.count(`SELECT coalesce((SELECT n FROM fleet.uses WHERE item_id=$1),0)`, item)
	}
	if uses(line) != 3 || uses(ecg) != 1 || uses(oxygen) != 0 || r.count(`SELECT chart_seq FROM fleet.agencies WHERE agency_id='A'`) != 44 {
		t.Fatal(uses(line), uses(ecg), uses(oxygen))
	}
	// Nothing about the patient is kept.
	var text string
	r.ok(r.s.DB.QueryRow(ctx, `SELECT coalesce(string_agg(m::text,''),'')||(SELECT coalesce(string_agg(e::text,''),'') FROM fleet.events e) FROM fleet.moves m`).Scan(&text))
	if strings.Contains(text, "Zebrowski") {
		t.Fatal("a patient's name is in the books")
	}
}

func TestBehindTheSharedSignIn(t *testing.T) {
	r := start(t)
	pub, key, err := ed25519.GenerateKey(nil)
	r.ok(err)
	file := filepath.Join(t.TempDir(), "keys")
	r.ok(os.WriteFile(file, []byte("k1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600))
	t.Setenv("LM_ACCESS_KEYS", file)
	r.s.Gated = true
	web := httptest.NewServer(r.s.Handler())
	defer web.Close()
	call := func(may map[string][]string, method, path, body string, want int) string {
		t.Helper()
		q, _ := http.NewRequest(method, web.URL+path, strings.NewReader(body))
		q.Header.Set("X-User-Id", "SOMEONE-ELSE")
		if may != nil {
			q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "fleet", UserID: "U1", Name: "U", May: may, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", key))
		}
		res, err := http.DefaultClient.Do(q)
		r.ok(err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Errorf("%s %s: %d, wanted %d: %s", method, path, res.StatusCode, want, b)
		}
		return string(b)
	}
	looks, works, boss, bills := map[string][]string{"A": {"dispatch.look"}}, map[string][]string{"A": {"dispatch.work"}}, map[string][]string{"A": {"people.manage"}}, map[string][]string{"*": {"bills.look", "bills.work"}}
	truck := `{"name":"M1","active":true}`
	set := `{"version":0,"settings":{"lead_days":5,"expire_warn":45,"paper_warn":30,"again_days":30}}`
	call(nil, "GET", "/api/agencies/A/today", "", 401)
	call(nil, "GET", "/healthz", "", 200)
	call(bills, "GET", "/api/agencies/A/today", "", 403)
	call(looks, "GET", "/api/agencies/A/today", "", 200)
	call(looks, "GET", "/api/agencies/B/today", "", 403)
	call(looks, "POST", "/api/agencies/A/vehicles", truck, 403)
	call(works, "POST", "/api/agencies/A/vehicles", truck, 200)
	call(works, "PUT", "/api/agencies/A/settings", set, 403)
	call(boss, "PUT", "/api/agencies/A/settings", set, 200)
	call(works, "POST", "/api/agencies", `{"agency_id":"NEW","name":"N"}`, 403)
	if b := call(looks, "GET", "/api/agencies", "", 200); strings.Contains(b, `"B"`) || !strings.Contains(b, `"may_work":false`) {
		t.Error(b)
	}
	if n := r.count(`SELECT count(*) FROM fleet.events WHERE who<>'U1'`); n != 0 {
		t.Errorf("%d changes under a name that was typed in", n)
	}
}

func TestOnlyThisComputer(t *testing.T) {
	r := start(t)
	for _, c := range []struct{ host, origin string }{{"ambulance.example", ""}, {"", "http://evil.example"}} {
		q, _ := http.NewRequest("POST", r.web.URL+"/api/agencies/A/vehicles", strings.NewReader(`{"name":"X"}`))
		q.Host = c.host
		if c.origin != "" {
			q.Header.Set("Origin", c.origin)
		}
		res, err := http.DefaultClient.Do(q)
		r.ok(err)
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Errorf("%v: %d", c, res.StatusCode)
		}
	}
	r.want("POST", "/vehicles", j{"name": "M\u0000", "colour": 1}, 400, "bad_request")
	r.want("GET", "/vehicles/%00", nil, 400, "bad_letters")
	r.want("GET", "/costs?from=2026-13-01&to=x", nil, 400, "bad_date")
}
