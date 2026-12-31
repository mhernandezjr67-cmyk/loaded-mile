package world

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/orders/desk"
	"loadedmile/orders/need"
)

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func (r *Report) add(x *Report) {
	for _, p := range [][2]*int{{&r.Orders, &x.Orders}, {&r.Series, &x.Series}, {&r.Vans, &x.Vans}, {&r.Cancelled, &x.Cancelled}, {&r.Lost, &x.Lost}, {&r.TooLate, &x.TooLate}, {&r.Rides, &x.Rides}, {&r.Physician, &x.Physician}, {&r.Nurse, &x.Nurse}, {&r.Paper, &x.Paper},
		{&r.Said, &x.Said}, {&r.Missing, &x.Missing}, {&r.Again, &x.Again}, {&r.Changed, &x.Changed}, {&r.Refused, &x.Refused}, {&r.Mails, &x.Mails}, {&r.Events, &x.Events}} {
		*p[0] += *p[1]
	}
	r.Faults = append(r.Faults, x.Faults...)
}

// loses lets a dispatcher cancel a ride by hand now and then, before the clock moves on.
func (t *town) loses(at time.Time) error {
	if t.r.IntN(9) > 0 {
		return nil
	}
	day := at.In(t.loc).AddDate(0, 0, 1).Format(time.DateOnly)
	for _, m := range t.orders {
		if m.called || m.lost || m.series || m.days[0] <= day {
			continue
		}
		for _, x := range t.play.Rides(t.id) {
			if x.Repeat == nil && x.Leg == "out" && x.Day == m.days[0] && x.Status != "cancelled" && t.is(m, &x) && t.play.Cancel(x.ID) {
				m.lost = true
				t.rep.Lost++
				t.rep.Cancelled++
				return nil
			}
		}
	}
	return nil
}

func (t *town) person(id string) string {
	for _, p := range t.play.Patients(t.id) {
		if p.ID == id {
			return p.Name + " " + p.Born
		}
	}
	return ""
}

// is says whether a ride in dispatch is this order's, by what the people know.
func (t *town) is(m *made, x *Ride) bool {
	from, to, clock := m.from, m.to, m.clock
	if x.Leg == "return" {
		from, to, clock = m.to, m.from, m.back
	}
	return x.From == from && x.To == to && x.Pickup.In(t.loc).Format("15:04") == clock && slices.Contains(m.days, x.Day) && t.person(x.Patient) == m.p.name+" "+m.p.born
}

// compare holds what the program and dispatch have against what the made-up people did.
func (t *town) compare(ctx context.Context, s *desk.Service) error {
	rides := t.play.Rides(t.id)
	filed := t.play.Certifications(t.id)
	taken := map[string]string{}            // ride to order
	known := map[*patient]map[string]bool{} // what dispatch calls a patient
	today := t.now().Format(time.DateOnly)
	for _, m := range t.orders {
		f, err := s.OfficeOne(ctx, setup, t.id, m.id)
		if err != nil {
			return fmt.Errorf("%s: %w", m.id, err)
		}
		o := &f.Order
		if _, level := truth(&m.a); o.Advice.Level != level || !need.Same(&o.Answers, &m.a) || !slices.Equal(o.Days(), m.days) || f.Patient != m.p.name || f.Born != m.p.born {
			t.fault("%s is not what was ordered: %+v, %v for %s", m.id, o.Answers, o.Days(), f.Patient)
		}
		var want, got []string
		legs := []string{"out"}
		if m.round {
			legs = append(legs, "return")
		}
		for _, d := range m.days {
			for _, l := range legs {
				want = append(want, d+" "+l)
			}
		}
		mark, tail := desk.Marker(o.Number), fmt.Sprintf(" (online order %d)", o.Number)
		waits, driven := 0, 0
		for _, x := range rides {
			if !strings.HasPrefix(x.Caller, mark) && !strings.HasSuffix(x.Reason, tail) {
				continue
			}
			if other := taken[x.ID]; other != "" {
				t.fault("ride %s belongs to %s and %s", x.ID, other, m.id)
			}
			taken[x.ID] = m.id
			got = append(got, x.Day+" "+x.Leg)
			if known[m.p] == nil {
				known[m.p] = map[string]bool{}
			}
			known[m.p][x.Patient] = true
			if !t.is(m, &x) || x.Level != m.level {
				t.fault("%s: ride %+v is not what was ordered: %s to %s at %s and %s", m.id, x, m.from, m.to, m.clock, m.back)
			}
			switch x.Status {
			case "completed":
				driven++
			case "cancelled":
			default:
				waits++
			}
			i := slices.IndexFunc(f.Rides, func(r desk.Ride) bool { return r.Trip == x.ID })
			if i < 0 && !m.called || i >= 0 && f.Rides[i].Status != x.Status {
				t.fault("%s: ride %s is %s in dispatch, and here %v", m.id, x.ID, x.Status, f.Rides)
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		t.rep.Rides += len(got)
		switch {
		case o.State == "refused" && len(got) == 0 && strings.Contains(o.Trouble, "was over"):
			t.rep.TooLate++
			if t.events["refused-"+m.id+"-0"] == "" {
				t.fault("%s was not booked, and nobody was told", m.id)
			}
			continue
		case m.called:
			if o.State != "cancelled" || waits > 0 || len(slices.Compact(slices.Clone(got))) != len(got) {
				t.fault("%s was cancelled, and is %s here with %d rides waiting: %v", m.id, o.State, waits, got)
			}
		case !slices.Equal(got, want):
			t.fault("%s has the rides %v, should have %v", m.id, got, want)
		case m.lost:
			if o.State != "cancelled" || driven > 0 {
				t.fault("%s was cancelled by dispatch, and is %s", m.id, o.State)
			}
		case o.State != "done" || waits > 0 || driven != len(want):
			t.fault("%s is %s with %d of %d driven", m.id, o.State, driven, len(want))
		}
		t.certificate(m, f, driven, today, filed, rides)
	}
	for _, x := range rides {
		if taken[x.ID] == "" {
			t.fault("nobody ordered ride %+v", x)
		}
	}
	for p, ids := range known {
		if len(ids) != 1 {
			t.fault("dispatch knows %s %d times", p.name, len(ids))
		}
	}
	return nil
}

func (t *town) certificate(m *made, f *desk.Full, driven int, today string, filed []pcs, rides []Ride) {
	o, c := &f.Order, f.Cert
	if o.Paper.Needed != m.needed || o.Paper.Physician != m.only {
		t.fault("%s: certification needed %v, only by the physician %v. Should be %v, %v", m.id, o.Paper.Needed, o.Paper.Physician, m.needed, m.only)
		return
	}
	if !m.needed {
		if c != nil {
			t.fault("%s has a certification that nobody needs", m.id)
		}
		return
	}
	if c == nil {
		t.fault("%s has no certification", m.id)
		return
	}
	if c.Order != m.id { // covered by one from before
		t.rep.Again++
		i := slices.IndexFunc(t.orders, func(x *made) bool { return x.id == c.Order })
		if old := t.orders[i]; !m.only || c.State() != "signed" || !need.Physician(c.Signer.Credential) || *c.Good < m.last() || !need.Same(&old.a, &m.a) || cmp.Or(old.from+old.to, "") != m.from+m.to && old.to+old.from != m.from+m.to || old.p != m.p {
			t.fault("%s is covered by %s, which does not fit", m.id, c.Order)
		}
		return
	}
	if sum(c.Words) != c.Hash || !strings.Contains(c.Words, m.p.name) || !strings.Contains(c.Words, m.who.name) || !strings.Contains(c.Words, strings.Join(strings.Fields(m.a.Why), " ")) {
		t.fault("%s: the words are wrong: %s", m.id, c.Words)
	}
	if m.sig != nil {
		if c.State() != "signed" || c.Signer.Name != m.sig.name || c.Signer.Credential != m.sig.credential || c.How != m.sig.how || c.Signed.Format(time.DateOnly) != m.sig.on {
			t.fault("%s: signed by %+v, and here it is %s %+v %s", m.id, *m.sig, c.State(), c.Signer, c.How)
			return
		}
		if seal := sum(strings.Join([]string{c.ID, c.Words, c.Oath, c.Signer.Name, c.Signer.Credential, c.How, c.Signed.UTC().Format(time.RFC3339)}, "\n")); seal != c.SignedHash {
			t.fault("%s: the fingerprint does not fit", m.id)
		}
		switch m.sig.how {
		case "link":
			t.rep.Physician++
		case "login":
			t.rep.Nurse++
		default:
			t.rep.Paper++
		}
		id := ""
		for _, x := range rides {
			if strings.HasPrefix(x.Caller, desk.Marker(o.Number)) {
				id = x.Patient
			}
		}
		if id != "" {
			if !slices.ContainsFunc(filed, func(p pcs) bool {
				return p.Patient == id && p.Signer == m.sig.name && p.Role == m.sig.credential && p.Signed == m.sig.on && p.Repeat == m.only
			}) {
				t.fault("%s: dispatch did not get the certification", m.id)
			}
			if t.signed[m.id] < 1 || t.signed[m.id] > 2 { // two when a stricter one had to be written
				t.fault("%s: %d messages say that it is signed", m.id, t.signed[m.id])
			}
		}
		return
	}
	switch {
	case c.State() == "signed":
		t.fault("%s is signed by %+v, and nobody did", m.id, c.Signer)
	case driven == 0:
		if c.State() != "void" {
			t.fault("%s: nobody rode, and the certification is %s", m.id, c.State())
		}
	case m.said:
		if c.State() != "refused" {
			t.fault("%s: a physician said it is not right, and it is %s", m.id, c.State())
		}
	default:
		t.rep.Missing++
		if t.missing[m.id] != 1 {
			t.fault("%s: driven until %s, no signature by %s, and %d messages say so", m.id, m.last(), today, t.missing[m.id])
		}
		ours := 0
		for _, x := range f.Tries {
			if x.By == "Loaded Mile" {
				ours++
			}
		}
		if !m.only && ours < len(need.Tries) {
			t.fault("%s: asked only %d times", m.id, ours)
		}
	}
}
