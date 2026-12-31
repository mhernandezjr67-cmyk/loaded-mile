package world

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"loadedmile/accidents/internal/desk"
	"loadedmile/accidents/internal/pays"
)

// Report is what the proof found.
type Report struct {
	Trips, Messages, Repeats, Answers, Letters, Kills, Retries int
	Bills                                                      map[string]int
	Paid                                                       map[string]int64
	Offers, Liens, LiensEnded, Decisions                       int
	LetGo                                                      int64
	Stories                                                    map[string]int
	Faults                                                     []string
}

// ride is this proof's own account of one trip.
type ride struct {
	x      *Truth
	ver    int64
	t      desk.Trip
	cid    string
	state  string
	n      int // the number of the last decision we heard
	path   []string
	billed map[string]string // the last day each payer got the bill
	tell   bool
	dirty  bool
}

// town is one agency's insurers, patients, lawyers, clerk and office, acting on what the program says.
type town struct {
	d       *driver
	s       *desk.Service
	agency  desk.Agency
	r       *mrand.Rand
	rides   map[string]*ride
	later   map[string][]func(day string) error
	msg     int
	sent    [][]byte // earlier messages, to repeat
	liens   map[string]map[string]string
	faults  []string
	rep     Report
	mailed  []desk.Mail
	letters map[string]int
}

func (w *town) fault(x *Truth, f string, a ...any) {
	w.faults = append(w.faults, fmt.Sprintf("%s %s (%s): ", w.agency.ID, x.Trip.TripID, x.Story)+fmt.Sprintf(f, a...))
}

func (w *town) on(day string, f func(day string) error) { w.later[day] = append(w.later[day], f) }

// send hands over what changed, sometimes in several messages, sometimes twice, sometimes with an old message once more.
func (w *town) send(ctx context.Context) error {
	var list []desk.Trip
	for _, id := range keys(w.rides) {
		if r := w.rides[id]; r.dirty {
			r.dirty = false
			c := r.t
			c.Version = r.ver
			c.Bill.Bills = slices.Clone(c.Bill.Bills)
			list = append(list, c)
		}
	}
	w.r.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
	for len(list) > 0 || len(w.mailed) > 0 {
		n := 0
		if len(list) > 0 {
			n = 1 + w.r.IntN(len(list))
		}
		w.msg++
		f := desk.Feed{MessageID: fmt.Sprintf("m%d", w.msg), AgencyID: w.agency.ID, Trips: list[:n], Mailed: w.mailed}
		list, w.mailed = list[n:], nil
		w.rep.Messages++
		if err := w.d.deliver(ctx, f); err != nil {
			return err
		}
		b, _ := json.Marshal(f)
		w.sent = append(w.sent, b)
		if w.r.IntN(4) == 0 { // the same message again, or an old one under a new name
			old := desk.Feed{}
			_ = json.Unmarshal(w.sent[w.r.IntN(len(w.sent))], &old)
			if w.r.IntN(2) == 0 {
				w.msg++
				old.MessageID = fmt.Sprintf("m%d", w.msg)
			}
			w.rep.Repeats++
			if err := w.d.deliver(ctx, old); err != nil {
				return err
			}
		}
	}
	return nil
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (r *ride) touch() { r.ver++; r.dirty = true }

func (r *ride) last(kind string) *pays.Bill {
	for i := len(r.t.Bill.Bills) - 1; i >= 0; i-- {
		if r.t.Bill.Bills[i].Kind == kind {
			return &r.t.Bill.Bills[i]
		}
	}
	return nil
}

func (w *town) post(ctx context.Context, who, path string, f url.Values, fine ...string) error {
	return w.d.post(ctx, who, "/a/"+w.agency.ID+path, f, fine...)
}

func usd(c int64) string { return fmt.Sprintf("%d.%02d", c/100, c%100) }

// patientBy is this proof's own reading of the law: the first day of the 11th month after the trip.
func patientBy(service string) string {
	y, _ := strconv.Atoi(service[:4])
	m, _ := strconv.Atoi(service[5:7])
	if m += 11; m > 12 {
		y, m = y+1, m-12
	}
	return fmt.Sprintf("%04d-%02d-01", y, m)
}

// bill sends one bill, checks that it may go, and plans what the payer does with it.
func (w *town) bill(ctx context.Context, r *ride, kind, today string) {
	x := r.x
	if b := r.last(kind); b != nil && b.Status != "withdrawn" {
		return // it is there already
	}
	r.path = append(r.path, kind)
	r.billed[kind] = today
	w.rep.Bills[kind]++
	service, h := r.t.Bill.ServiceDate, r.t.Bill.Health.Kind
	if h == "medicare_and_medicaid" {
		h = "medicare" // Medicare's days count
	}
	switch kind {
	case "patient":
		if h == "medicaid" || x.Poor {
			w.fault(x, "a Medicaid patient got a bill")
		}
		if b := r.last("workers_comp"); b != nil && b.Reason != "not_work" {
			w.fault(x, "an injured worker got a bill")
		}
		if by := patientBy(service); today > by {
			w.fault(x, "the patient's first bill went out on %s, after %s", today, by)
		}
	case "workers_comp":
		if today > add(service, 95) {
			w.fault(x, "workers' compensation was billed on %s, after 95 days", today)
		}
	case "health":
		if l := r.last("liability"); l != nil {
			if h == "medicare" && l.Status == "sent" && today <= add(service, 120) {
				w.fault(x, "Medicare was billed on %s, inside the other side's 120 days", today)
			}
			if l.Status == "sent" {
				l.Status = "withdrawn"
			}
		}
		limit := map[string]string{"medicare": add(service, 365), "medicaid": add(service, 95), "commercial": add(service, 180)}[h]
		if limit != "" && today > limit && (h != "medicaid" || r.billed["liability"] == "") {
			w.fault(x, "%s was billed on %s, after %s", h, today, limit)
		}
		if h == "medicare" && w.standing(ctx, r.cid) {
			w.fault(x, "Medicare was billed while our lien stood")
		}
	}
	r.t.Bill.Bills = append(r.t.Bill.Bills, pays.Bill{Kind: kind, Status: "sent", On: today})
	r.touch()
	reply, ok := x.Pay[kind]
	if kind == "liability" && len(slices.DeleteFunc(slices.Clone(r.path), func(k string) bool { return k != kind })) > 1 {
		reply, ok = x.Pay["liability2"]
	}
	if ok && reply.After > 0 {
		w.on(add(today, reply.After), func(day string) error { w.reply(r, kind, reply, day); return nil })
	}
	if kind == "liability" && x.OfferAt > 0 {
		w.on(add(today, x.OfferAt), func(day string) error {
			cents := r.t.Bill.OpenCents * x.OfferPercent / 100
			w.rep.Offers++
			f := url.Values{"from": {"Other Side Mutual"}, "amount": {usd(cents)}, "rest": {"forgive"}, "why": {"Their limit is used up by the hospital"}}
			if err := w.post(ctx, "u1", "/cases/"+r.cid+"/offers", f, "Another offer is still open"); err != nil {
				return err
			}
			w.on(add(day, 1+w.r.IntN(4)), func(string) error { return w.decide(ctx, r) })
			return nil
		})
	}
}

func (w *town) decide(ctx context.Context, r *ride) error {
	var id string
	// The question to the database ends before the program is asked: when it starts again it may need the tables for itself.
	if err := w.s.In(ctx, w.agency.ID, func(t *desk.Tx) error {
		return t.QueryRow(ctx, "SELECT offer_id FROM offers WHERE case_id=$1 AND approved_at IS NULL AND refused_at IS NULL", r.cid).Scan(&id)
	}); err != nil {
		return fmt.Errorf("the offer for %s: %w", r.x.Trip.TripID, err)
	}
	if err := w.post(ctx, "u1", "/offers/"+id, url.Values{"do": {"approve"}}); err == nil {
		w.fault(r.x, "one person wrote down and approved an offer")
	}
	return w.post(ctx, "u2", "/offers/"+id, url.Values{"do": {"approve"}}, "decided already")
}

// reply is a payer's answer: money, or a refusal.
func (w *town) reply(r *ride, kind string, p Reply, day string) {
	b := r.last(kind)
	if b == nil || b.Status != "sent" {
		return
	}
	b.Status, b.Reason, b.Answered = p.Status, p.Reason, day
	if p.Status == "paid" {
		n := r.t.Bill.OpenCents * p.Percent / 100
		if p.Cents > 0 {
			n = min(p.Cents, r.t.Bill.OpenCents)
		}
		w.take(r, b, n)
		r.t.Bill.OpenCents -= r.t.Bill.OpenCents * p.Off / 100
	}
	r.touch()
	if p.OffLater > 0 {
		w.on(add(day, p.OffLater), func(string) error { r.t.Bill.OpenCents = 0; r.touch(); return nil })
	}
}

func (w *town) take(r *ride, b *pays.Bill, cents int64) {
	b.PaidCents += cents
	r.t.Bill.OpenCents -= cents
	w.rep.Paid[b.Kind] += cents
	if r.t.Bill.OpenCents < 0 {
		w.fault(r.x, "more was paid than owed")
	}
}

func (w *town) standing(ctx context.Context, cid string) (yes bool) {
	_ = w.s.In(ctx, w.agency.ID, func(t *desk.Tx) error {
		return t.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM liens WHERE case_id=$1 AND filed_on IS NOT NULL AND ended_on IS NULL)", cid).Scan(&yes)
	})
	return
}

type event struct {
	EventID string          `json:"event_id"`
	Type    string          `json:"type"`
	Body    json.RawMessage `json:"body"`
}

// listen takes every new event, does what it says, and only then says that it was taken.
func (w *town) listen(ctx context.Context, today string) (n int, err error) {
	get := func(method, path string) ([]byte, error) {
		code, b, err := w.d.ask(ctx, func() *http.Request {
			r, _ := http.NewRequest(method, "http://"+w.d.addr+path, nil)
			r.Header.Set("Authorization", "Bearer "+w.d.keys[w.agency.ID])
			return r
		})
		if err == nil && code != 200 {
			err = fmt.Errorf("%s: %d %s", path, code, b)
		}
		return b, err
	}
	b, err := get("GET", "/v1/events?limit=1000")
	if err != nil {
		return 0, err
	}
	var l struct{ Events []event }
	if err := json.Unmarshal(b, &l); err != nil {
		return 0, err
	}
	for _, e := range l.Events {
		if err := w.hear(ctx, e, today); err != nil {
			return n, err
		}
		if _, err := get("POST", "/v1/events/"+url.PathEscape(e.EventID)+"/ack"); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (w *town) hear(ctx context.Context, e event, today string) error {
	switch e.Type {
	case "who_pays":
		v := struct {
			TripID string `json:"trip_id"`
			Number int    `json:"number"`
			CaseID string `json:"case_id"`
			State  string `json:"state"`
			Next   []pays.Next
			Tell   bool `json:"tell_medicaid"`
		}{}
		if err := json.Unmarshal(e.Body, &v); err != nil {
			return err
		}
		r := w.rides[v.TripID]
		if v.Number != r.n+1 {
			w.fault(r.x, "decision %d came after decision %d", v.Number, r.n)
		}
		w.rep.Decisions++
		r.n, r.state, r.cid, r.tell = v.Number, v.State, v.CaseID, r.tell || v.Tell
		var newest int
		if err := w.s.In(ctx, w.agency.ID, func(t *desk.Tx) error {
			return t.QueryRow(ctx, "SELECT told FROM trips WHERE trip_id=$1", v.TripID).Scan(&newest)
		}); err != nil || newest > v.Number {
			return err // only the newest decision counts
		}
		for _, n := range v.Next {
			w.bill(ctx, r, n.Kind, today)
		}
		if v.State == "choice" {
			if s := r.t.Bill.ServiceDate; today <= add(s, 120) || today > add(s, 126) {
				w.fault(r.x, "the choice came on %s, and the 120 days end on %s", today, add(s, 120))
			}
			w.on(add(today, w.r.IntN(6)), func(string) error {
				return w.post(ctx, "u3", "/trips/"+v.TripID, url.Values{"field": {"choice"}, "value": {r.x.Choice}, "why": {"The owner decided today"}})
			})
		}
	case "letter":
		v := struct {
			LetterID string `json:"letter_id"`
			CaseID   string `json:"case_id"`
			Kind     string `json:"kind"`
			Stage    int    `json:"stage"`
			Name     string `json:"to_name"`
			Address  string `json:"to_address"`
			Body     struct {
				Questions []struct{ Field string }
				MailBy    string `json:"mail_by"`
			}
		}{}
		if err := json.Unmarshal(e.Body, &v); err != nil {
			return err
		}
		w.rep.Letters++
		var mine []*ride
		for _, id := range keys(w.rides) {
			if r := w.rides[id]; r.cid == v.CaseID {
				mine = append(mine, r)
			}
		}
		if len(mine) == 0 {
			return nil // the case under the wrong patient is empty by now
		}
		x := mine[0].x
		if x.Quiet {
			w.fault(x, "a letter went out")
		}
		if v.Address == "" || v.Name == "" {
			w.fault(x, "a letter without an address")
		}
		switch v.Kind {
		case "lien_patient":
			when := add(today, w.r.IntN(2))
			if w.r.IntN(3) == 0 {
				when = v.Body.MailBy // the last day the program gives
			}
			if when > v.Body.MailBy {
				when = today
			}
			w.on(when, func(day string) error {
				w.mailed = append(w.mailed, desk.Mail{LetterID: v.LetterID, On: day})
				return nil
			})
		case "questions":
			w.letters[v.CaseID]++
			for _, r := range mine {
				if r.x.Stage == 0 || v.Stage < r.x.Stage {
					continue
				}
				said := map[string]any{}
				for _, q := range v.Body.Questions {
					if a, ok := r.x.Say[q.Field]; ok {
						said[q.Field] = a
					}
				}
				w.on(add(today, 2+w.r.IntN(8)), func(string) error {
					for _, f := range []string{"happened", "date", "kind", "at_work", "comp", "auto", "place", "fault", "liable"} {
						if a, ok := said[f]; ok {
							w.rep.Answers++
							if err := w.post(ctx, "u3", "/trips/"+r.x.Trip.TripID, form(f, a)); err != nil {
								return err
							}
						}
					}
					return nil
				})
			}
		}
	case "settlement":
		v := struct {
			Trips []struct {
				TripID string `json:"trip_id"`
				Cents  int64  `json:"amount_cents"`
			}
			Cents int64 `json:"amount_cents"`
		}{}
		if err := json.Unmarshal(e.Body, &v); err != nil {
			return err
		}
		var sum int64
		for _, p := range v.Trips {
			sum += p.Cents
			w.on(add(today, 10), func(day string) error {
				r := w.rides[p.TripID]
				b := r.last("liability")
				b.Status, b.Answered = "paid", day
				w.take(r, b, p.Cents)
				r.touch()
				return nil
			})
		}
		if sum != v.Cents {
			w.fault(w.rides[v.Trips[0].TripID].x, "the parts of a settlement come to %d, not %d", sum, v.Cents)
		}
	case "write_off":
		v := struct {
			Trips []struct {
				TripID string `json:"trip_id"`
				Cents  int64  `json:"amount_cents"`
			}
		}{}
		if err := json.Unmarshal(e.Body, &v); err != nil {
			return err
		}
		for _, p := range v.Trips {
			r := w.rides[p.TripID]
			if p.Cents != r.t.Bill.OpenCents {
				w.fault(r.x, "let go of %d, and %d was open", p.Cents, r.t.Bill.OpenCents)
			}
			w.rep.LetGo += p.Cents
			r.t.Bill.OpenCents -= p.Cents
			r.touch()
		}
	default:
		w.faults = append(w.faults, "an event nobody knows: "+e.Type)
	}
	return nil
}

func form(field string, a any) url.Values {
	f := url.Values{"field": {field}, "why": {"The patient wrote it on our letter"}}
	switch v := a.(type) {
	case string:
		f.Set("value", v)
	case pays.Cover:
		f.Set("value", v.Has)
		f.Set("name", v.Name)
		f.Set("claim", v.Claim)
		f.Set("address", v.Address)
	}
	return f
}

type lienRow struct {
	id, cid, made, signed, filed, heard, told, endSigned, ended, dropped, why string
	cents                                                                     int64
}

func (w *town) readLiens(ctx context.Context) (out []lienRow, err error) {
	err = w.s.In(ctx, w.agency.ID, func(t *desk.Tx) error {
		rows, err := t.Query(ctx, `SELECT lien_id, case_id, (l.made_at AT TIME ZONE 'America/Chicago')::date::text, coalesce(signed_on::text,''), coalesce(filed_on::text,''), coalesce(clerk_told_us::text,''), coalesce(patient_told::text,''), coalesce(end_signed_on::text,''),
			coalesce(ended_on::text,''), coalesce(dropped_at::text,''), c.lien->>'end_why', (c.lien->'view'->>'amount_cents')::bigint FROM liens l JOIN cases c USING (agency_id, case_id) ORDER BY 3, 1`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r lienRow
			if err := rows.Scan(&r.id, &r.cid, &r.made, &r.signed, &r.filed, &r.heard, &r.told, &r.endSigned, &r.ended, &r.dropped, &r.why, &r.cents); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return
}

func (w *town) byCase(cid string) *ride {
	for _, id := range keys(w.rides) {
		if w.rides[id].cid == cid {
			return w.rides[id]
		}
	}
	return nil
}

// clerk is what the owner and the county clerk do about liens on one day.
func (w *town) clerk(ctx context.Context, today string) error {
	l, err := w.readLiens(ctx)
	if err != nil {
		return err
	}
	for _, x := range l {
		if x.ended != "" || x.dropped != "" {
			continue
		}
		path, r := "/liens/"+x.id, w.byCase(x.cid)
		if r != nil && !r.x.Lien && !r.x.Draft {
			w.fault(r.x, "a lien was drafted that the law does not give")
			continue
		}
		if r != nil && x.signed == "" { // this proof's own sum
			var open int64
			for _, o := range w.rides {
				if s := o.t.Bill.ServiceDate; o.cid == x.cid && s <= add(r.x.Trip.Bill.ServiceDate, 2) {
					open += o.t.Bill.OpenCents
				}
			}
			if want := min(open, 100000); x.cents != want {
				w.fault(r.x, "the lien is for %d cents, and should be for %d", x.cents, want)
			}
		}
		if w.liens[x.id] == nil {
			w.liens[x.id] = map[string]string{"sign": add(today, 1+w.r.IntN(4)), "file": strconv.Itoa(3 + w.r.IntN(9)), "end": strconv.Itoa(w.r.IntN(4))}
		}
		plan := w.liens[x.id]
		wait := func(k string) int { n, _ := strconv.Atoi(plan[k]); return n }
		var err error
		switch {
		case x.signed == "":
			if r == nil || !r.x.Lien || today < plan["sign"] {
				continue
			}
			err = w.post(ctx, "u1", path, url.Values{"do": {"sign"}}, "signed it on")
		case x.filed == "" && x.why != "":
			err = w.post(ctx, "u3", path, url.Values{"do": {"drop"}, "why": {"The clerk never got it"}}, "closed already")
		case x.filed == "":
			if today < add(x.signed, wait("file")) {
				continue
			}
			filed := add(today, -w.r.IntN(3))
			if filed < x.signed {
				filed = today
			}
			w.rep.Liens++
			err = w.post(ctx, "u3", path, url.Values{"do": {"record"}, "filed": {filed}, "number": {"2026-" + x.id[5:12]}, "heard": {today}}, "is already here")
		case x.endSigned == "" && x.why != "":
			err = w.post(ctx, "u2", path, url.Values{"do": {"end"}}, "signed its end on")
		case x.endSigned != "" && today >= add(x.endSigned, wait("end")):
			w.rep.LiensEnded++
			err = w.post(ctx, "u3", path, url.Values{"do": {"ended"}, "on": {today}}, "closed already")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// day plays one day at the agency until nothing more happens.
func (w *town) day(ctx context.Context, today string) error {
	do := w.later[today]
	delete(w.later, today)
	for _, f := range do {
		if err := f(today); err != nil {
			return err
		}
	}
	for round := 0; ; round++ {
		if round > 60 {
			return errors.New(w.agency.ID + ": the day never ends, because the decisions go back and forth")
		}
		if err := w.send(ctx); err != nil {
			return err
		}
		if round == 0 {
			if err := w.clerk(ctx, today); err != nil {
				return err
			}
		}
		n, err := w.listen(ctx, today)
		if err != nil {
			return err
		}
		if l := w.later[today]; len(l) > 0 {
			delete(w.later, today)
			for _, f := range l {
				if err := f(today); err != nil {
					return err
				}
			}
			continue
		}
		if n == 0 {
			return nil
		}
	}
}

// settled waits until the program has looked at every open accident today.
func (w *town) settled(ctx context.Context, today string) error {
	for range 3000 {
		var n int
		err := w.s.In(ctx, w.agency.ID, func(t *desk.Tx) error {
			return t.QueryRow(ctx, "SELECT count(*)::int FROM trips WHERE state NOT IN ('none','done') AND decided_on < $1", today).Scan(&n)
		})
		if err != nil || n == 0 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	return errors.New("the program does not do its daily work")
}

// audit holds the end of every story against what was written down before.
func (w *town) audit(ctx context.Context, last string) error {
	liens, err := w.readLiens(ctx)
	if err != nil {
		return err
	}
	filed, live, drafts := map[string]int{}, map[string]int{}, map[string]int{}
	for _, l := range liens {
		if l.dropped == "" {
			drafts[l.cid]++
		}
		if l.filed != "" {
			filed[l.cid]++
			if l.ended == "" {
				live[l.cid]++
			}
			// This proof's own count of five business days, holidays not left out.
			day, n := l.heard, 0
			for n < 5 {
				day = add(day, 1)
				if d, _ := time.Parse(time.DateOnly, day); d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
					n++
				}
			}
			if l.told == "" || l.told > day {
				w.faults = append(w.faults, fmt.Sprintf("%s: the patient heard of lien %s on %q, after %s", w.agency.ID, l.id, l.told, day))
			}
		}
	}
	members := map[string][]string{} // accident to trips, as the program sees it
	for _, id := range keys(w.rides) {
		r := w.rides[id]
		x := r.x
		w.rep.Trips++
		w.rep.Stories[x.Story]++
		var state, cid string
		var open, version int64
		if err := w.s.In(ctx, w.agency.ID, func(t *desk.Tx) error {
			return t.QueryRow(ctx, "SELECT state, coalesce(case_id,''), (body->'bill'->>'open_cents')::bigint, version FROM trips WHERE trip_id=$1", id).Scan(&state, &cid, &open, &version)
		}); err != nil {
			return err
		}
		members[cid] = append(members[cid], id)
		if state != x.End || state != r.state {
			w.fault(x, "ends as %q (we heard %q), and should end as %q", state, r.state, x.End)
		}
		if x.End == "done" && open != 0 && !x.Poor || x.Poor && open == 0 || open != r.t.Bill.OpenCents || version != r.ver {
			w.fault(x, "%d cents are open there and %d here", open, r.t.Bill.OpenCents)
		}
		if !slices.Equal(r.path, x.Path) {
			w.fault(x, "bills went to %v, and should go to %v", r.path, x.Path)
		}
		if x.Tell != r.tell {
			w.fault(x, "telling Medicaid: %v, should be %v", r.tell, x.Tell)
		}
		switch {
		case x.Lien && filed[cid] == 0:
			w.fault(x, "no lien was filed")
		case !x.Lien && filed[cid] > 0, !x.Lien && !x.Draft && drafts[cid] > 0:
			w.fault(x, "a lien that should not be")
		case live[cid] > 0 && open == 0:
			w.fault(x, "a lien still stands, and nothing is owed")
		case live[cid] > 1:
			w.fault(x, "two liens stand at once")
		}
		if n := w.letters[cid]; n > 6 {
			w.fault(x, "%d letters to one patient", n)
		}
	}
	for cid, l := range members {
		for _, id := range l {
			if a, b := w.rides[id].x.Case, w.rides[l[0]].x.Case; cid != "" && a != b {
				w.fault(w.rides[id].x, "is mixed up with another patient's accident")
			}
		}
	}
	for _, id := range keys(w.rides) { // rides that belong together are together
		if o, ok := w.rides[id+"-2"]; ok && o.cid != w.rides[id].cid {
			w.fault(o.x, "the second ride is not with the first")
		}
	}
	return nil
}

// Prove plays the whole town through the running program, kills it again and again, and
// compares every ending with the world's own.
func Prove(ctx context.Context, wd *World, r Rough) (*Report, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := desk.Migrate(ctx, r.DSN); err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	d := &driver{r: r, addr: l.Addr().String(), keys: map[string]string{}}
	l.Close() //nolint:errcheck // only its number was needed
	pub, sign, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	d.sign = sign
	if err := os.WriteFile(filepath.Join(r.Dir, "keys.txt"), []byte("k1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		return nil, err
	}
	if err := d.setClock(wd.First, 1); err != nil {
		return nil, err
	}
	// The proof reads as the program does, one agency at a time, with the same limited role.
	s, err := desk.Open(ctx, r.DSN, d.now)
	if err != nil {
		return nil, err
	}
	defer s.DB.Close()
	towns := []*town{}
	for i, a := range wd.Agencies {
		if err := s.AddAgency(ctx, a); err != nil {
			return nil, err
		}
		if d.keys[a.ID], err = s.AddKey(ctx, a.ID, "proof"); err != nil {
			return nil, err
		}
		towns = append(towns, &town{d: d, s: s, agency: a, r: mrand.New(mrand.NewPCG(wd.Plan.Seed, uint64(100+i))), rides: map[string]*ride{}, later: map[string][]func(string) error{}, liens: map[string]map[string]string{}, letters: map[string]int{},
			rep: Report{Bills: map[string]int{}, Paid: map[string]int64{}, Stories: map[string]int{}}})
	}
	if err := d.start(); err != nil {
		return nil, err
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	defer func() { d.mu.Lock(); d.stop = true; d.mu.Unlock(); d.kill(); cancel() }()
	if r.KillEvery > 0 {
		wg.Go(func() {
			for ctx.Err() == nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Duration(float64(r.KillEvery) * (0.3 + 1.4*mrand.Float64()))):
				}
				d.kill()
				d.kills.Add(1)
				if err := d.start(); err != nil {
					r.Say("start: %v", err)
				}
			}
		})
	}
	for _, x := range wd.Truths {
		var w *town
		for _, t := range towns {
			if t.agency.ID == x.Agency {
				w = t
			}
		}
		if x.Wrong != nil {
			w.on(add(x.Arrives, -1), func(string) error {
				w.rides[x.Trip.TripID] = &ride{x: x, t: *x.Wrong, billed: map[string]string{}}
				w.rides[x.Trip.TripID].touch()
				return nil
			})
		}
		w.on(x.Arrives, func(string) error {
			if x.Wrong != nil { // the right patient
				q := w.rides[x.Trip.TripID]
				q.t.PatientID = x.Trip.PatientID
				q.touch()
				return nil
			}
			w.rides[x.Trip.TripID] = &ride{x: x, t: x.Trip, billed: map[string]string{}}
			w.rides[x.Trip.TripID].touch()
			return nil
		})
		if x.SettledAt > 0 {
			w.on(add(x.Trip.Bill.ServiceDate, x.SettledAt), func(day string) error {
				return w.post(ctx, "u3", "/trips/"+x.Trip.TripID, url.Values{"field": {"settled_on"}, "value": {add(day, -2)}, "why": {"The other side's insurer told us"}})
			})
		}
	}
	begun := time.Now()
	for day := wd.First; day <= wd.LastDay; day = add(day, 1) {
		if err := d.setClock(day, 3); err != nil {
			return nil, err
		}
		errs := make([]error, len(towns))
		var all sync.WaitGroup
		for i, w := range towns {
			all.Go(func() {
				if errs[i] = w.settled(ctx, day); errs[i] == nil {
					errs[i] = w.day(ctx, day)
				}
			})
		}
		all.Wait()
		if err := errors.Join(errs...); err != nil {
			return nil, fmt.Errorf("on %s: %w", day, err)
		}
		if strings.HasSuffix(day, "-01") {
			r.Say("%s  %4.0fs  %d deaths so far", day, time.Since(begun).Seconds(), d.kills.Load())
		}
	}
	rep := &Report{Bills: map[string]int{}, Paid: map[string]int64{}, Stories: map[string]int{}, Kills: int(d.kills.Load()), Retries: int(d.retries.Load())}
	if r.Demo {
		return rep, nil
	}
	for _, w := range towns {
		if err := w.audit(ctx, wd.LastDay); err != nil {
			return nil, err
		}
		o := w.rep
		rep.Trips, rep.Messages, rep.Repeats, rep.Answers, rep.Letters = rep.Trips+o.Trips, rep.Messages+o.Messages, rep.Repeats+o.Repeats, rep.Answers+o.Answers, rep.Letters+o.Letters
		rep.Offers, rep.Liens, rep.LiensEnded, rep.Decisions, rep.LetGo = rep.Offers+o.Offers, rep.Liens+o.Liens, rep.LiensEnded+o.LiensEnded, rep.Decisions+o.Decisions, rep.LetGo+o.LetGo
		for k, v := range o.Bills {
			rep.Bills[k] += v
		}
		for k, v := range o.Paid {
			rep.Paid[k] += v
		}
		for k, v := range o.Stories {
			rep.Stories[k] += v
		}
		rep.Faults = append(rep.Faults, w.faults...)
	}
	return rep, nil
}
