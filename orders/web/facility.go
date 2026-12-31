package web

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/orders/desk"
	"loadedmile/orders/need"
)

// ---- What facilities see ----

func (w *server) home(r http.ResponseWriter, q *http.Request) {
	p, err := w.s.Who(q.Context(), w.token(q))
	if err == nil && p == nil {
		w.show(r, 200, "signin", page{Title: "Sign in", Narrow: true})
		return
	}
	x := &visit{r: r, q: q, p: p}
	w.run(x, func(x *visit) error {
		if err != nil {
			return err
		}
		h, err := w.s.Home(q.Context(), p)
		if err != nil {
			return err
		}
		return w.put(x, "home", "Rides", h.Agency.Name, h)
	})
}

func (w *server) signIn(r http.ResponseWriter, q *http.Request) {
	err := readForm(r, q)
	token := ""
	if err == nil {
		token, err = w.s.SignIn(q.Context(), q.PostForm.Get("email"), q.PostForm.Get("password"), q.PostForm.Get("code"))
	}
	if err != nil {
		pr := problem(q, err)
		w.show(r, pr.Status, "signin", page{Title: "Sign in", Narrow: true, Err: pr.Text, Form: url.Values{"email": {q.PostForm.Get("email")}}})
		return
	}
	w.setCookie(r, token, 10*60*60)
	http.Redirect(r, q, "/", http.StatusSeeOther)
}

func (w *server) signOut(r http.ResponseWriter, q *http.Request) {
	if t := w.token(q); t != "" {
		if err := w.s.SignOut(q.Context(), t); err != nil {
			problem(q, err)
		}
	}
	w.setCookie(r, "", -1)
	http.Redirect(r, q, "/", http.StatusSeeOther)
}

type formPage struct {
	C       *desk.Choices
	F       url.Values
	ID      string
	Version int
}

func (w *server) blank(x *visit) error {
	c, err := w.s.Choices(x.q.Context(), x.p)
	if err != nil {
		return err
	}
	return w.put(x, "form", "Order a ride", c.Agency.Name, formPage{C: c, F: url.Values{}})
}

func (w *server) edit(x *visit) error {
	f, err := w.s.One(x.q.Context(), x.p, x.id())
	if err != nil {
		return err
	}
	c, err := w.s.Choices(x.q.Context(), x.p)
	if err != nil {
		return err
	}
	o := &f.Order
	v := url.Values{"patient": {o.Patient}, "day": {o.Pickup.Format(time.DateOnly)}, "pickup": {o.Pickup.Format("15:04")}, "reason": {o.Reason}, "sit": {o.Answers.Sit}, "up": {o.Answers.Up}, "walk": {o.Answers.Walk}, "need": o.Answers.Needs, "why": {o.Answers.Why}, "lives": {o.Answers.Lives}, "way": {"out"}, "place": {o.Destination}}
	if o.Destination == f.Fac.PlaceID {
		v["way"], v["place"] = []string{"in"}, []string{o.Origin}
	}
	if o.Appointment != nil {
		v.Set("appointment", o.Appointment.Format("15:04"))
	}
	switch {
	case o.WillCall:
		v.Set("back", "call")
	case o.Return != nil:
		v.Set("back", "time")
		v.Set("return", o.Return.Format("15:04"))
	}
	for _, d := range o.Weekdays {
		v.Add("weekday", strconv.Itoa(d))
	}
	if o.Until != nil {
		v.Set("until", *o.Until)
	}
	if o.Answers.Weight > 0 {
		v.Set("weight", strconv.Itoa(o.Answers.Weight))
	}
	if o.Answers.Inpatient {
		v.Set("inpatient", "yes")
	}
	return w.put(x, "form", "Change the draft", f.Agency.Name, formPage{C: c, F: v, ID: o.ID, Version: o.Version})
}

// read turns the form into an order. loc is the agency's time zone.
func read(f url.Values, loc *time.Location) (in desk.Input, err error) {
	get := func(k string) string { return strings.TrimSpace(f.Get(k)) }
	at := func(k string) (*time.Time, error) {
		v := get(k)
		if v == "" {
			return nil, nil
		}
		t, err := time.ParseInLocation("2006-01-02 15:04", get("day")+" "+v, loc)
		if err != nil {
			return nil, wrong("Write the day and the times, such as 2:30 PM.")
		}
		if t.Format("15:04") != v {
			return nil, wrong("The clocks are changed at that hour, so this time does not exist. Pick another.")
		}
		return &t, nil
	}
	in = desk.Input{Once: get("once"), PatientID: get("patient"), Name: get("name"), Born: get("born"), Payer: get("payer"), Member: get("member"), Destination: get("place"), FromThere: get("way") == "in", Reason: get("reason"), WillCall: get("back") == "call",
		Answers: need.Answers{Sit: get("sit"), Up: get("up"), Walk: get("walk"), Needs: append([]string{}, f["need"]...), Why: get("why"), Lives: cmp.Or(get("lives"), "here"), Inpatient: get("inpatient") == "yes"}}
	p, err := at("pickup")
	if err != nil {
		return in, err
	}
	if p == nil {
		return in, wrong("Write the day and the time of the pickup.")
	}
	in.Pickup = *p
	if in.Appointment, err = at("appointment"); err != nil {
		return in, err
	}
	if get("back") == "time" {
		if in.Return, err = at("return"); err != nil {
			return in, err
		}
		if in.Return == nil {
			return in, wrong("Write the time of the way back, or pick \"When we call\".")
		}
		if !in.Return.After(in.Pickup) { // past midnight
			t := in.Return.AddDate(0, 0, 1)
			in.Return = &t
		}
	}
	for _, d := range f["weekday"] {
		n, err := strconv.Atoi(d)
		if err != nil {
			return in, wrong("Pick the days of the week.")
		}
		if !slices.Contains(in.Weekdays, n) {
			in.Weekdays = append(in.Weekdays, n)
		}
	}
	slices.Sort(in.Weekdays)
	in.Until = get("until")
	if v := get("weight"); v != "" {
		if in.Answers.Weight, err = strconv.Atoi(v); err != nil {
			return in, wrong("The weight must be a whole number of pounds.")
		}
	}
	if len(in.Answers.Needs) > 40 {
		return in, wrong("That form could not be read.")
	}
	slices.Sort(in.Answers.Needs)
	in.Answers.Needs = slices.Compact(in.Answers.Needs)
	return in, nil
}

func (w *server) save(x *visit) error {
	c, err := w.s.Choices(x.q.Context(), x.p)
	if err != nil {
		return err
	}
	loc, err := time.LoadLocation(c.Agency.Timezone)
	if err != nil {
		return err
	}
	version, _ := strconv.Atoi(x.form("version"))
	in, err := read(x.q.PostForm, loc)
	id := ""
	if err == nil {
		id, err = w.s.Save(x.q.Context(), x.p, x.id(), version, in)
	}
	var pr *desk.Problem
	if errors.As(err, &pr) && pr.Status != 404 {
		w.show(x.r, pr.Status, "form", page{P: x.p, Title: "Order a ride", Head: c.Agency.Name, Err: pr.Text, D: formPage{C: c, F: x.q.PostForm, ID: x.id(), Version: version}})
		return nil
	}
	if err != nil {
		return err
	}
	http.Redirect(x.r, x.q, "/orders/"+url.PathEscape(id), http.StatusSeeOther)
	return nil
}

func (w *server) order(x *visit) error {
	f, err := w.s.One(x.q.Context(), x.p, x.id())
	if err != nil {
		return err
	}
	return w.put(x, "order", "Ride for "+f.Patient, f.Agency.Name, f)
}

func (w *server) print(x *visit) error {
	f, err := w.s.One(x.q.Context(), x.p, x.id())
	if err != nil {
		return err
	}
	if f.Cert == nil || f.Cert.State() == "void" {
		return desk.ErrNotFound
	}
	return w.put(x, "print", fmt.Sprintf("Certification, order %d", f.Order.Number), f.Agency.Name, f)
}

// again shows the order with what is wrong, and with what was typed.
func (w *server) again(x *visit, err error) error {
	var pr *desk.Problem
	if !errors.As(err, &pr) || pr.Status == 404 {
		return err
	}
	f, e := w.s.One(x.q.Context(), x.p, x.id())
	if e != nil {
		return e
	}
	w.show(x.r, pr.Status, "order", page{P: x.p, Title: "That did not work", Head: f.Agency.Name, Err: pr.Text, D: f, Form: x.q.PostForm})
	return nil
}

func (w *server) act(x *visit, err error, done string) error {
	if err != nil {
		return w.again(x, err)
	}
	return x.to("/orders/"+url.PathEscape(x.id()), done)
}

func (w *server) place(x *visit) error {
	v, _ := strconv.Atoi(x.form("version"))
	return w.act(x, w.s.Order(x.q.Context(), x.p, x.id(), v), "ordered")
}

func (w *server) cancel(x *visit) error {
	return w.act(x, w.s.Cancel(x.q.Context(), x.p, x.id(), x.form("why")), "cancelled")
}

// mine says whether a certification belongs to the order in the address.
func (w *server) mine(x *visit) error {
	f, err := w.s.One(x.q.Context(), x.p, x.id())
	if err != nil {
		return err
	}
	if f.Cert == nil || f.Cert.ID != x.form("statement") {
		return &desk.Problem{Status: 409, Code: "changed", Text: "This is not the certification of this ride anymore. Open the page again."}
	}
	return nil
}

func (w *server) sign(x *visit) error {
	if err := w.mine(x); err != nil {
		return w.again(x, err)
	}
	return w.act(x, w.s.Sign(x.q.Context(), x.p, x.form("statement"), desk.Signing{Typed: x.form("typed"), Hash: x.form("hash"), Agree: x.form("agree") == "yes",
		Signer: need.Signer{Employer: x.form("employer"), FirstHand: x.form("firsthand") == "yes", WhyNot: x.form("whynot"), Physician: x.form("physician")}}), "signed")
}

func (w *server) refuse(x *visit) error {
	if err := w.mine(x); err != nil {
		return w.again(x, err)
	}
	return w.act(x, w.s.Refuse(x.q.Context(), x.p, x.form("statement"), x.form("why")), "refused")
}

func (w *server) ask(x *visit) error {
	if err := w.mine(x); err != nil {
		return w.again(x, err)
	}
	return w.act(x, w.s.AskPhysician(x.q.Context(), x.p, x.form("statement"), x.form("physician")), "asked")
}

func (w *server) physician(x *visit) error {
	err := w.mine(x)
	id := ""
	if err == nil {
		id, err = w.s.AddPhysician(x.q.Context(), x.p, desk.Physician{Name: x.form("name"), Credential: x.form("credential"), NPI: x.form("npi"), Email: x.form("email")})
	}
	if err == nil {
		err = w.s.AskPhysician(x.q.Context(), x.p, x.form("statement"), id)
	}
	return w.act(x, err, "asked")
}

type peoplePage struct {
	Name   string
	At     string
	People []desk.Person
	New    *desk.Login
}

func (w *server) peoplePage(x *visit, l *desk.Login) (*peoplePage, string, error) {
	if !x.p.Leads {
		return nil, "", desk.ErrNotAllowed
	}
	h, err := w.s.Choices(x.q.Context(), x.p)
	if err != nil {
		return nil, "", err
	}
	p, err := w.s.People(x.q.Context(), x.p.Agency, x.p.Facility)
	return &peoplePage{h.Facility.Name, "/people", p, l}, h.Agency.Name, err
}

func (w *server) people(x *visit) error {
	d, head, err := w.peoplePage(x, nil)
	if err != nil {
		return err
	}
	return w.put(x, "people", "People", head, d)
}

func personOf(x *visit) desk.Person {
	return desk.Person{Name: x.form("name"), Email: x.form("email"), Credential: x.form("credential"), Leads: x.form("leads") == "yes"}
}

func (w *server) addPerson(x *visit) error {
	if !x.p.Leads {
		return desk.ErrNotAllowed
	}
	l, err := w.s.AddPerson(x.q.Context(), nil, x.p, personOf(x))
	var pr *desk.Problem
	if err != nil && !errors.As(err, &pr) {
		return err
	}
	d, head, e := w.peoplePage(x, l)
	if e != nil {
		return e
	}
	if pr != nil {
		d.New = nil
		w.show(x.r, pr.Status, "people", page{P: x.p, Title: "That did not work", Head: head, Err: pr.Text, D: d, Form: x.q.PostForm})
		return nil
	}
	return w.put(x, "people", "People", head, d)
}

func (w *server) removePerson(x *visit) error {
	if err := w.s.RemovePerson(x.q.Context(), nil, x.p, "", x.form("id")); err != nil {
		return err
	}
	return x.to("/people", "removed")
}

// ---- The physician's link ----

func (w *server) linked(r http.ResponseWriter, q *http.Request) {
	l, err := w.s.Linked(q.Context(), q.PathValue("token"))
	if err != nil {
		pr := problem(q, err)
		w.show(r, pr.Status, "thanks", page{Title: "This does not open", Narrow: true, D: pr.Text})
		return
	}
	w.show(r, 200, "link", page{Title: "Certification", Head: l.Agency.Name, Narrow: true, D: l})
}

func (w *server) signLinked(r http.ResponseWriter, q *http.Request) {
	token := q.PathValue("token")
	err := readForm(r, q)
	say := "It is signed. Thank you. You can close this page."
	if err == nil && q.PostForm.Get("do") == "refuse" {
		say, err = "Thank you. The ambulance service hears that it is not right.", w.s.RefuseLinked(q.Context(), token, q.PostForm.Get("why"))
	} else if err == nil {
		err = w.s.SignLinked(q.Context(), token, desk.Signing{Typed: q.PostForm.Get("typed"), Hash: q.PostForm.Get("hash"), Agree: q.PostForm.Get("agree") == "yes"})
	}
	if err == nil {
		w.show(r, 200, "thanks", page{Title: "Thank you", Narrow: true, D: say})
		return
	}
	pr := problem(q, err)
	if l, e := w.s.Linked(q.Context(), token); e == nil {
		w.show(r, pr.Status, "link", page{Title: "Certification", Head: l.Agency.Name, Narrow: true, Err: pr.Text, D: l})
		return
	}
	w.show(r, pr.Status, "thanks", page{Title: "This does not open", Narrow: true, D: pr.Text})
}
