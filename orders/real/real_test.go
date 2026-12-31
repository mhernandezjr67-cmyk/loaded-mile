// Package real holds one test: dispatch, as it is in this repository, takes orders, loses answers and is driven.
package real

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/orders/desk"
	"loadedmile/orders/need"
	"loadedmile/orders/scratch"
	"loadedmile/orders/send"
)

const agency = "AGY-CEDAR"

func TestRealDispatch(t *testing.T) {
	admin := os.Getenv("REAL_PARTS_ADMIN_URL")
	if admin == "" {
		t.Skip("set REAL_PARTS_ADMIN_URL to a login that may create databases, to try this with the real dispatch")
	}
	ctx, dir := context.Background(), t.TempDir()
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	c, err := pgx.Connect(ctx, admin)
	ok(err)
	defer c.Close(ctx) //nolint:errcheck // the test is over
	const db = "real_dispatch_orders_test"
	for _, q := range []string{"DROP DATABASE IF EXISTS " + db + " WITH (FORCE)", "CREATE DATABASE " + db} {
		_, err := c.Exec(ctx, q)
		ok(err)
	}
	defer c.Exec(ctx, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)") //nolint:errcheck // cleaning up
	u, err := url.Parse(admin)
	ok(err)
	u.Path = "/" + db
	exe := filepath.Join(dir, "dispatch")
	build := exec.Command("go", "build", "-o", exe, ".")
	build.Dir = filepath.Join("..", "..", "dispatch")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("dispatch does not build: %v\n%s", err, out)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	ok(err)
	addr := l.Addr().String()
	l.Close() //nolint:errcheck // only its number was needed
	env := append(os.Environ(), "DATABASE_URL="+u.String(), "LM_ACCESS_KEYS=")
	var said bytes.Buffer
	run := func(args ...string) *exec.Cmd {
		x := exec.Command(exe, args...)
		x.Env, x.Stdout, x.Stderr = env, &said, &said
		return x
	}
	ok(run("seed").Run())
	serve := run("serve", "-addr", addr)
	ok(serve.Start())
	defer func() { serve.Process.Kill(); serve.Wait() }() //nolint:errcheck // stopped on purpose

	// In between sits somebody who drops answers after dispatch did the work.
	target, _ := url.Parse("http://" + addr)
	proxy := httputil.NewSingleHostReverseProxy(target)
	var bad, lost atomic.Int64
	dice := rand.New(rand.NewPCG(3, 3))
	between := httptest.NewServer(http.HandlerFunc(func(r http.ResponseWriter, q *http.Request) {
		if q.Method == "POST" && dice.Int64N(100) < bad.Load() {
			proxy.ServeHTTP(httptest.NewRecorder(), q)
			lost.Add(1)
			panic(http.ErrAbortHandler)
		}
		proxy.ServeHTTP(r, q)
	}))
	defer between.Close()

	var setup struct {
		Staff []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"staff"`
		Agency struct {
			Timezone string `json:"timezone"`
		} `json:"agency"`
	}
	dispatcher := ""
	call := func(method, path string, in, out any) (int, string) {
		t.Helper()
		b, _ := json.Marshal(in)
		q, _ := http.NewRequest(method, "http://"+addr+"/api/agencies/"+agency+path, bytes.NewReader(b))
		q.Header.Set("X-User-Id", dispatcher)
		r, err := http.DefaultClient.Do(q)
		if err != nil {
			return 0, err.Error()
		}
		defer r.Body.Close() //nolint:errcheck // read
		b, _ = io.ReadAll(r.Body)
		if out != nil {
			ok(json.Unmarshal(b, out))
		}
		return r.StatusCode, string(b)
	}
	for range 100 {
		if code, _ := call("GET", "/setup?patients=no", nil, nil); code == 200 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	call("GET", "/setup?patients=no", nil, &setup)
	for _, s := range setup.Staff {
		if strings.Contains(s.Kind, "dispatch") {
			dispatcher = s.ID
		}
	}
	if dispatcher == "" {
		t.Fatalf("no dispatcher in %+v", setup)
	}

	dsn := scratch.DB(t)
	ok(desk.Migrate(ctx, dsn))
	var ahead atomic.Int64 // minutes our own clock is ahead, so that a failed try comes again at once
	s, err := desk.Open(ctx, dsn, func() time.Time { return time.Now().Add(time.Duration(ahead.Load()) * time.Minute) })
	ok(err)
	defer s.DB.Close()
	ok(s.PutAgency(ctx, desk.Agency{ID: "CFA", Name: "Cedar Falls Sample", Phone: "555-0100", DispatchID: agency, Dispatcher: dispatcher, Timezone: setup.Agency.Timezone}))
	d := &send.Dispatch{S: s, URL: between.URL}
	ok(d.Round(ctx))
	office := &desk.Office{ID: "o", Name: "Office", Look: []string{"*"}, Work: []string{"*"}, Manage: []string{"*"}}
	places, a, err := s.FreePlaces(ctx, office, "CFA")
	ok(err)
	by := map[string]string{}
	for _, p := range places {
		if by[p.Kind] == "" {
			by[p.Kind] = p.ID
		}
	}
	if by["nursing_home"] == "" || by["hospital"] == "" || by["dialysis"] == "" {
		t.Fatalf("dispatch has only %+v", places)
	}
	f, err := s.AddFacility(ctx, office, "CFA", by["nursing_home"], "555-0101")
	ok(err)
	key, err := s.AddPerson(ctx, office, nil, desk.Person{Agency: "CFA", Facility: f, Name: "Nora Sample", Email: "nora@cedar.example", Credential: "RN"})
	ok(err)
	token, err := s.SignIn(ctx, "nora@cedar.example", key.Password, desk.Code(key.Secret, time.Now()))
	ok(err)
	nora, err := s.Who(ctx, token)
	ok(err)
	loc, _ := time.LoadLocation(a.Timezone)
	begin := time.Now().In(loc)
	at := func(days, h, m int) time.Time {
		return time.Date(begin.Year(), begin.Month(), begin.Day()+days, h, m, 0, 0, loc)
	}
	bed := need.Answers{Sit: "no", Up: "no", Walk: "no", Needs: []string{"oxygen"}, Why: "Stroke in January, cannot hold herself upright", Lives: "here", Weight: 180}
	order := func(name string, in desk.Input) string {
		t.Helper()
		in.Name, in.Born, in.Reason = name, "1940-02-03", "Dialysis"
		if in.Destination == "" {
			in.Destination = by["dialysis"]
		}
		if in.Answers.Sit == "" {
			in.Answers = bed
		}
		id, err := s.Save(ctx, nora, "", 0, in)
		ok(err)
		ok(s.Order(ctx, nora, id, 1))
		return id
	}
	one := func(id string) *desk.Full { t.Helper(); f, err := s.One(ctx, nora, id); ok(err); return f }
	rounds := func(n int) {
		for range n {
			d.Round(ctx) //nolint:errcheck // answers get lost on purpose
			ahead.Add(1)
		}
	}
	p := func(x time.Time) *time.Time { return &x }

	// Rides of every kind, while one of three answers is lost.
	bad.Store(33)
	want := map[string]int{}
	var ids []string
	add := func(id string, rides int) string { ids, want[id] = append(ids, id), rides; return id }
	soon := add(order("Ada Sample", desk.Input{Pickup: at(1, 10, 0), Appointment: p(at(1, 11, 0)), Return: p(at(1, 14, 0))}), 2)
	add(order("Ada Sample", desk.Input{Pickup: at(2, 10, 0), WillCall: true}), 2)
	add(order("Bo Sample", desk.Input{Pickup: at(2, 9, 0), Destination: by["hospital"], FromThere: true}), 1)
	add(order("Cy Sample", desk.Input{Pickup: at(3, 9, 0), Answers: need.Answers{Sit: "yes", Up: "yes", Walk: "yes", Why: "Weak after the flu, needs a hand", Lives: "here"}}), 1)
	var week []int
	for i := range 7 {
		if i%2 == 0 {
			week = append(week, int(at(2+i, 6, 0).Weekday()))
		}
	}
	series := add(order("Di Sample", desk.Input{Pickup: at(2, 6, 0), Appointment: p(at(2, 7, 0)), Return: p(at(2, 11, 30)), Weekdays: week, Until: at(12, 0, 0).Format(time.DateOnly)}), 2*7)
	if n := len(one(series).Order.Days()); n != 6 && n != 7 {
		t.Fatal("days:", n)
	} else {
		want[series] = 2 * n
	}
	gone := add(order("Ed Sample", desk.Input{Pickup: at(4, 6, 0), Appointment: p(at(4, 7, 0)), Return: p(at(4, 11, 30)), Weekdays: []int{int(at(4, 6, 0).Weekday()), int(at(6, 6, 0).Weekday())}, Until: at(13, 0, 0).Format(time.DateOnly)}), 0)
	for i := range 6 {
		add(order(fmt.Sprintf("Flo Sample %c", 'A'+i), desk.Input{Pickup: at(5, 7+i, 0), Return: p(at(5, 12+i, 0))}), 2)
	}
	// The physician and the nurse sign.
	cert := one(soon).Cert
	ok(s.Sign(ctx, nora, cert.ID, desk.Signing{Typed: "Nora Sample", Hash: cert.Hash, Agree: true, Signer: need.Signer{Employer: "facility", FirstHand: true, WhyNot: "In surgery today", Physician: "Dana Sample"}}))
	ok(s.PaperCame(ctx, office, "CFA", one(series).Cert.ID, need.Signer{Name: "Dana Sample", Credential: "MD"}, begin.Format(time.DateOnly)))
	rounds(40)
	ok(s.Cancel(ctx, nora, gone, "Moved away"))
	rounds(20)
	bad.Store(0)
	rounds(12)
	ok(d.Round(ctx))
	if lost.Load() < 5 {
		t.Error("only", lost.Load(), "answers were lost")
	}

	type trip struct {
		ID      string    `json:"trip_id"`
		Status  string    `json:"status"`
		Caller  string    `json:"caller_name"`
		Reason  string    `json:"reason"`
		Patient string    `json:"patient_name"`
		Level   string    `json:"level"`
		Pickup  time.Time `json:"pickup_at"`
		PCS     *string   `json:"pcs_id"`
		Shift   *string   `json:"shift_id"`
	}
	billing := func() (out []trip) {
		var in struct {
			Trips []trip `json:"trips"`
		}
		call("GET", "/billing?from="+begin.Format(time.DateOnly)+"&to="+at(20, 0, 0).Format(time.DateOnly), nil, &in)
		for _, x := range in.Trips {
			if strings.Contains(x.Caller, "Online order") || strings.Contains(x.Reason, "online order") {
				out = append(out, x)
			}
		}
		return out
	}
	all := billing()
	total := 0
	for _, id := range ids {
		f := one(id)
		n, live := 0, 0
		for _, x := range all {
			if strings.HasPrefix(x.Caller, desk.Marker(f.Order.Number)) || strings.HasSuffix(x.Reason, fmt.Sprintf("(online order %d)", f.Order.Number)) {
				n++
				if x.Status != "cancelled" {
					live++
				}
				if x.Patient != f.Patient || x.Level != f.Order.Advice.Level {
					t.Errorf("order %d: %+v", f.Order.Number, x)
				}
			}
		}
		total += n
		if live != want[id] || id != gone && f.Order.State != "booked" {
			t.Errorf("order %d is %s with %d rides in dispatch, should be %d. %s", f.Order.Number, f.Order.State, live, want[id], f.Order.Trouble)
		}
	}
	if f := one(gone); f.Order.State != "cancelled" || f.Cert.State() != "void" {
		t.Error("the cancelled series is", f.Order.State, f.Cert.State())
	}
	if total != len(all) {
		t.Errorf("%d rides, and %d belong to an order", len(all), total)
	}
	var known struct {
		Patients []struct {
			Name string `json:"name"`
		} `json:"patients"`
	}
	call("GET", "/patients?q=Ada+Sample", nil, &known)
	if len(known.Patients) != 1 {
		t.Errorf("dispatch knows %+v", known.Patients)
	}
	// The signed certifications are linked to their rides.
	num := map[string]int64{"soon": one(soon).Order.Number, "series": one(series).Order.Number}
	for _, x := range all {
		if strings.HasPrefix(x.Caller, desk.Marker(num["soon"])) || strings.HasPrefix(x.Caller, desk.Marker(num["series"])) || strings.HasSuffix(x.Reason, fmt.Sprintf("(online order %d)", num["series"])) {
			if x.PCS == nil {
				t.Errorf("dispatch still misses the certification of %+v", x)
			}
		}
	}

	// Now it is driven.
	i := slices.IndexFunc(all, func(x trip) bool {
		return strings.HasPrefix(x.Caller, desk.Marker(num["soon"])) && x.Pickup.Equal(at(1, 10, 0))
	})
	if i < 0 {
		t.Fatal("the ride of tomorrow is gone")
	}
	ride := all[i]
	if ride.Shift == nil {
		var offers struct {
			Suggestions []struct {
				Shift string `json:"shift_id"`
			} `json:"suggestions"`
		}
		_, body := call("GET", "/trips/"+ride.ID+"/suggestions", nil, &offers)
		if len(offers.Suggestions) == 0 {
			t.Fatal("nobody can drive it:", body)
		}
		if code, body := call("POST", "/trips/"+ride.ID+"/assign", map[string]string{"shift_id": offers.Suggestions[0].Shift}, nil); code != 200 {
			t.Fatal(body)
		}
	}
	for k, step := range []string{"enroute", "on_scene", "transporting", "arrived", "completed"} {
		in := map[string]any{"status": step}
		if step == "transporting" || step == "arrived" {
			in["odometer_tenths"] = 9000000 + 50*k
		}
		if code, body := call("POST", "/trips/"+ride.ID+"/status", in, nil); code != 200 {
			t.Fatal(step, body)
		}
		ok(d.Round(ctx))
		f := one(soon)
		if f.Rides[0].Status != step || f.Rides[0].Vehicle == "" {
			t.Errorf("after %s it says %+v", step, f.Rides[0])
		}
	}
	if f := one(soon); !f.Done || f.Order.State != "booked" {
		t.Error("the way back is still to come:", f.Order.State)
	}
	// A dispatcher cancels one. The facility hears of it.
	if code, body := call("POST", "/trips/"+one(ids[2]).Rides[0].Trip+"/cancel", map[string]string{"reason": "Road closed", "handed_to": ""}, nil); code != 200 {
		t.Fatal(body)
	}
	ok(d.Round(ctx))
	if f := one(ids[2]); f.Order.State != "cancelled" {
		t.Error(f.Order.State)
	}
	ev, err := s.Events(ctx, 1000)
	ok(err)
	if !slices.ContainsFunc(ev, func(e desk.Event) bool { return strings.HasPrefix(e.ID, "lost-") }) {
		t.Error("nobody told the facility")
	}
	t.Logf("%d rides, %d answers lost", len(all), lost.Load())
}
