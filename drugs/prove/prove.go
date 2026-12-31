// Package prove lets a made-up agency work for months, hands its papers to the real program late, twice and in the wrong
// order, stops the program in the middle of its work, and then compares what the log says with what really happened.
package prove

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/drugs/book"
	"loadedmile/drugs/pretend"
)

type Plan struct {
	Seed uint64
	Days int
	Calm bool
}

type Report struct {
	Seed      uint64         `json:"seed"`
	Days      int            `json:"days"`
	Calm      bool           `json:"calm"`
	Records   int            `json:"records"`
	Late      int            `json:"records_that_came_hours_late"`
	Twice     int            `json:"records_sent_twice"`
	Charts    int            `json:"charts"`
	Vials     int            `json:"containers"`
	Used      int            `json:"containers_used"`
	Missing   int            `json:"containers_that_vanished"`
	Crashes   int            `json:"crashes"`
	Questions map[string]int `json:"questions_open_at_the_end"`
	Early     int            `json:"questions_that_later_records_answered"`
	Checked   int            `json:"comparisons"`
	Wrong     []string       `json:"wrong"`
}

type crash struct{ where string }

func Run(ctx context.Context, db *pgxpool.Pool, p Plan, say func(string)) (*Report, error) {
	zone, _ := time.LoadLocation("America/Chicago")
	w := pretend.New(p.Seed, zone, p.Calm)
	begin := time.Date(2026, 3, 2, 0, 0, 0, 0, zone)
	for d := range p.Days {
		w.Day(begin.AddDate(0, 0, d))
	}
	rep := &Report{Seed: p.Seed, Days: p.Days, Calm: p.Calm, Charts: len(w.Charts), Questions: map[string]int{}}
	wrong := func(f string, a ...any) {
		if len(rep.Wrong) < 60 {
			rep.Wrong = append(rep.Wrong, fmt.Sprintf(f, a...))
		}
	}
	same := func(what string, a, b any) {
		if rep.Checked++; a != b {
			wrong("%s: the log says %v, the truth is %v", what, a, b)
		}
	}

	now := begin
	charts := httptest.NewServer(charting(w, &now))
	defer charts.Close()
	set, err := book.Parse([]byte(Setup(charts.URL)))
	if err != nil {
		return nil, err
	}
	set.User, set.PIN = "BILL-1", "135791"
	r := rand.New(rand.NewPCG(p.Seed, 4))
	b := &book.Book{DB: db, Set: set, Now: func() time.Time { return now }}
	quiet := p.Calm
	b.Crash = func(where string) {
		if !quiet && r.Float64() < 0.004 {
			panic(crash{where})
		}
	}
	web := httptest.NewUnstartedServer(b.Handler())
	web.Config.ErrorLog = log.New(io.Discard, "", 0) // it would print every time we stop the program on purpose
	web.Start()
	defer web.Close()
	work := func() {
		for again := true; again; {
			again = false
			func() {
				defer func() {
					if x := recover(); x != nil {
						if _, ok := x.(crash); !ok {
							panic(x)
						}
						rep.Crashes++
						again = true
					}
				}()
				if err := b.Work(ctx); err != nil {
					wrong("work on %s: %v", now.Format(time.DateOnly), err)
				}
			}()
		}
	}
	post := func(body map[string]any) {
		raw, _ := json.Marshal(body)
		for range 20 {
			res, err := http.Post(web.URL+"/v1/records", "application/json", bytes.NewReader(raw))
			if err != nil { // the program stopped in the middle, and the phone tries again
				rep.Crashes++
				continue
			}
			out, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != 200 {
				wrong("%s was refused: %s", raw, out)
			}
			return
		}
		wrong("%s never went through", raw)
	}

	slices.SortStableFunc(w.Papers, func(a, b pretend.Paper) int { return a.Comes.Compare(b.Comes) })
	next := begin.Add(7 * time.Hour)
	for i, x := range w.Papers {
		for now = x.Comes; !now.Before(next); next = next.Add(8 * time.Hour) {
			work()
		}
		post(x.Body)
		rep.Records++
		at, _ := time.Parse(time.RFC3339, x.Body["at"].(string))
		if x.Comes.Sub(at) > 50*time.Minute {
			rep.Late++
		}
		if !p.Calm && r.Float64() < 0.03 {
			rep.Twice++
			post(x.Body)
		}
		if i%5000 == 4999 {
			say(fmt.Sprintf("%s: %d records, %d crashes", now.Format(time.DateOnly), i+1, rep.Crashes))
		}
	}
	quiet = true
	now = begin.AddDate(0, 0, p.Days+2)
	work()

	// Compare. First each container.
	open := map[string][]string{} // by container or trip
	var qs struct {
		Questions []book.Question `json:"questions"`
	}
	if err := get(web.URL+"/v1/questions?agency_id=AG1", &qs); err != nil {
		return nil, err
	}
	for _, q := range qs.Questions {
		rep.Questions[q.Kind]++
		key := q.VialID
		if t, ok := strings.CutPrefix(q.Subject, "trip:"); ok {
			key, _, _ = strings.Cut(t, "|")
		}
		if key != "" && !slices.Contains(open[key], q.Kind) {
			open[key] = append(open[key], q.Kind)
		}
	}
	truths := w.Truths()
	rep.Vials = len(truths)
	for id, t := range truths {
		var l book.Life
		if err := get(web.URL+"/v1/vials/"+id+"?agency_id=AG1", &l); err != nil {
			return nil, err
		}
		same(id+" is", l.Status, t.Status)
		same(id+" lies in", l.Place, t.Place)
		if t.Status == "stock" || t.Status == "open" || t.Status == "used" {
			left, _ := strconv.ParseFloat(l.Left, 64)
			same(id+" still holds", int64(left*1000+0.5), t.Left)
		}
		slices.Sort(open[id])
		same(id+" has the questions", strings.Join(open[id], " "), strings.Join(slices.Compact(t.Wrong), " "))
		switch t.Status {
		case "used":
			rep.Used++
		case "missing":
			rep.Missing++
		}
	}
	// Then each trip.
	for _, c := range w.Charts {
		want := slices.Clone(w.Trips[c.Trip])
		slices.Sort(want)
		slices.Sort(open[c.Trip])
		same(c.Trip+" has the questions", strings.Join(open[c.Trip], " "), strings.Join(want, " "))
	}
	// The lists for an inspector hold every dose, every waste and every container once.
	var rec book.Records
	if err := get(web.URL+"/v1/inspection?agency_id=AG1&place_id=SAFE&from=2026-01-01&to=2030-01-01", &rec); err != nil {
		return nil, err
	}
	sum := map[string]int{}
	for _, x := range w.Papers {
		switch kind := x.Body["type"].(string); kind {
		case "give", "waste":
			sum["doses"]++
		case "receive":
			sum["received"] += len(x.Body["vials"].([]any))
		case "move":
			sum["moved"] += len(x.Body["vials"].([]any))
		case "send":
			sum["sent"] += len(x.Body["vials"].([]any))
		}
	}
	for _, t := range rec.Tables {
		n := 0
		for _, row := range t.Rows {
			if t.Key == "doses" {
				n++
			} else if t.Key != "missing" && t.Key != "taken_out" {
				k, _ := strconv.Atoi(row[4])
				n += k
			}
		}
		same("the inspector's list "+t.Key, n, sum[t.Key])
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM questions WHERE closed_by='the program'`).Scan(&rep.Early); err != nil {
		return nil, err
	}
	return rep, nil
}

func get(u string, out any) error {
	res, err := http.Get(u)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		raw, _ := io.ReadAll(res.Body)
		return fmt.Errorf("%s: %s", u, raw)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// charting answers as the charting part does, with the charts that are finished by now.
func charting(w *pretend.World, now *time.Time) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/sign-in", func(rw http.ResponseWriter, r *http.Request) {
		json.NewEncoder(rw).Encode(map[string]string{"token": "t"})
	})
	mux.HandleFunc("GET /api/v1/agencies/AG1/trips", func(rw http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after_seq"), 10, 64)
		out := []any{}
		for _, c := range w.Charts {
			if c.Seq <= after {
				continue
			}
			if c.Ready.After(*now) {
				break // charts get their numbers in the order they are finished
			}
			out = append(out, map[string]any{"trip_id": c.Trip, "service_date": c.Date, "last_seq": c.Seq, "needs_review": []string{}})
		}
		json.NewEncoder(rw).Encode(map[string]any{"trips": out})
	})
	mux.HandleFunc("GET /api/v1/agencies/AG1/trips/{id}", func(rw http.ResponseWriter, r *http.Request) {
		for _, c := range w.Charts {
			if c.Trip != r.PathValue("id") {
				continue
			}
			meds := []any{}
			for _, d := range c.Doses {
				m := map[string]any{"time": c.Date, "medication": map[string]string{"code": d.RxNorm, "label": "x"}, "dose": json.Number(d.Amount), "dose_unit": map[string]string{"code": d.Unit, "label": d.UnitLabel}, "by": nil, "before_arrival": nil}
				if d.By != "" {
					m["by"] = d.By
				}
				if d.Before {
					m["before_arrival"] = map[string]string{"code": "9923003", "label": "Yes"}
				}
				meds = append(meds, m)
			}
			json.NewEncoder(rw).Encode(map[string]any{"trip_id": c.Trip, "medications": meds})
			return
		}
		http.NotFound(rw, r)
	})
	return mux
}

// Setup is the agency of the proof and of the demo.
func Setup(charting string) string {
	var places, people []map[string]any
	places = append(places, map[string]any{"place_id": "SAFE", "name": "Main safe", "kind": "registered", "address": "100 Sample Street, Houston, TX 77001", "dea_number": "MB1234563", "registration_until": "2029-02-28"})
	for i := 1; i <= 5; i++ {
		places = append(places, map[string]any{"place_id": fmt.Sprintf("M%d", i), "name": fmt.Sprintf("Medic %d", i), "kind": "vehicle", "base": "SAFE"})
	}
	people = append(people, map[string]any{"person_id": "BOSS", "name": "Maya Salinas", "title": "Drug officer", "may_give": true})
	for i, n := range []string{"Jude Okafor", "Tilda Lindqvist", "Ana Prueba", "Sam Muestra", "Lee Example", "Kim Specimen"} {
		people = append(people, map[string]any{"person_id": fmt.Sprintf("P%d", i+1), "name": n, "title": "Paramedic", "may_give": true})
	}
	people = append(people, map[string]any{"person_id": "E1", "name": "Bo Placeholder", "title": "EMT"}, map[string]any{"person_id": "E2", "name": "Joe Pretend", "title": "EMT"})
	items := []map[string]any{
		{"item_id": "FENT", "name": "Fentanyl citrate", "form": "50 mcg/mL, 2 mL vial", "schedule": "II", "holds": "100", "unit": "mcg", "rxnorm": "4337"},
		{"item_id": "KETA", "name": "Ketamine", "form": "50 mg/mL, 10 mL vial", "schedule": "III", "holds": "500", "unit": "mg", "rxnorm": "6130"},
		{"item_id": "MIDA", "name": "Midazolam", "form": "5 mg/mL, 2 mL vial", "schedule": "IV", "holds": "10", "unit": "mg", "rxnorm": "6960"},
		{"item_id": "MORP", "name": "Morphine sulfate", "form": "10 mg/mL, 1 mL vial", "schedule": "II", "holds": "10", "unit": "mg", "rxnorm": "7052"}}
	var orders []map[string]any
	for _, x := range items {
		orders = append(orders, map[string]any{"item_id": x["item_id"], "by": "Dr. Ines Sample", "from": "2026-01-01"})
	}
	raw, _ := json.MarshalIndent(map[string]any{"made_up_data": true, "charting_url": charting, "agencies": []any{map[string]any{"agency_id": "AG1", "name": "Bayou Sample EMS", "count_every_hours": 24, "places": places, "people": people, "items": items, "standing_orders": orders}}}, "", "  ")
	return string(raw)
}
