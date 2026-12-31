package web

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"loadedmile/orders/desk"
	"loadedmile/orders/need"
)

// ---- What the office sees ----

func (w *server) pickOffice(r http.ResponseWriter, q *http.Request) {
	if w.keys != nil || len(w.demo) == 0 {
		http.NotFound(r, q)
		return
	}
	http.SetCookie(r, &http.Cookie{Name: demoCookie, Value: url.QueryEscape(q.PostFormValue("id")), Path: "/office", HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(r, q, "/office", http.StatusSeeOther)
}

func (w *server) offices(r http.ResponseWriter, q *http.Request) {
	o := w.who(q)
	if o == nil {
		if len(w.demo) > 0 {
			w.show(r, 200, "who", page{Title: "Who are you?", Narrow: true})
			return
		}
		w.show(r, 403, "thanks", page{Title: "Sign in first", Narrow: true, D: "Open this from the Loaded Mile start page, where you sign in."})
		return
	}
	w.run(&visit{r: r, q: q, o: o}, func(x *visit) error {
		all, err := w.s.Agencies(q.Context())
		if err != nil {
			return err
		}
		var l []*desk.Agency
		for _, a := range all {
			if o.Can(a.ID, "look") {
				l = append(l, a)
			}
		}
		return w.put(x, "offices", "Online orders", "", l)
	})
}

func (w *server) board(x *visit) error {
	b, err := w.s.Board(x.q.Context(), x.o, x.agency())
	if err != nil {
		return err
	}
	return w.put(x, "board", b.Agency.Name, "", b)
}

func (w *server) officeOrder(x *visit) error {
	f, err := w.s.OfficeOne(x.q.Context(), x.o, x.agency(), x.id())
	if err != nil {
		return err
	}
	return w.put(x, "officeorder", "Ride for "+f.Patient, "", f)
}

func (w *server) officeAct(x *visit, err error, done string) error {
	path := "/office/" + url.PathEscape(x.agency()) + "/orders/" + url.PathEscape(x.id())
	var pr *desk.Problem
	switch {
	case err == nil:
		return x.to(path, done)
	case !errors.As(err, &pr) || pr.Status == 404 || pr.Status == 403:
		return err
	}
	f, e := w.s.OfficeOne(x.q.Context(), x.o, x.agency(), x.id())
	if e != nil {
		return e
	}
	w.show(x.r, pr.Status, "officeorder", page{O: x.o, Title: "That did not work", Err: pr.Text, D: f, Form: x.q.PostForm})
	return nil
}

func (w *server) officeMine(x *visit) error {
	f, err := w.s.OfficeOne(x.q.Context(), x.o, x.agency(), x.id())
	if err != nil {
		return err
	}
	if f.Cert == nil || f.Cert.ID != x.form("statement") {
		return &desk.Problem{Status: 409, Code: "changed", Text: "This is not the certification of this ride anymore. Open the page again."}
	}
	return nil
}

func (w *server) paper(x *visit) error {
	err := w.officeMine(x)
	if err == nil {
		err = w.s.PaperCame(x.q.Context(), x.o, x.agency(), x.form("statement"), need.Signer{Name: x.form("name"), Credential: x.form("credential"), Employer: x.form("employer"), FirstHand: x.form("firsthand") == "yes", WhyNot: x.form("whynot"), Physician: x.form("physician")}, x.form("on"))
	}
	return w.officeAct(x, err, "paper")
}

func (w *server) try(x *visit) error {
	err := w.officeMine(x)
	if err == nil {
		err = w.s.AddTry(x.q.Context(), x.o, x.agency(), x.form("statement"), x.form("how"), x.form("whom"), x.form("note"))
	}
	return w.officeAct(x, err, "try")
}

func (w *server) freePlaces(x *visit) error {
	if !x.o.Can(x.agency(), "manage") {
		return desk.ErrNotFound
	}
	l, a, err := w.s.FreePlaces(x.q.Context(), x.o, x.agency())
	if err != nil {
		return err
	}
	return w.put(x, "addfacility", "Add a facility", "", map[string]any{"Agency": a, "Places": l})
}

func (w *server) addFacility(x *visit) error {
	id, err := w.s.AddFacility(x.q.Context(), x.o, x.agency(), x.form("place"), x.form("phone"))
	if err != nil {
		return err
	}
	return x.to("/office/"+url.PathEscape(x.agency())+"/facilities/"+url.PathEscape(id), "saved")
}

type officeFacility struct {
	*desk.FacilityPage
	New *desk.Login
}

func (w *server) facility(x *visit) error {
	f, err := w.s.Facility(x.q.Context(), x.o, x.agency(), x.q.PathValue("facility"))
	if err != nil {
		return err
	}
	return w.put(x, "officefacility", f.Facility.Name, "", officeFacility{FacilityPage: f})
}

func (w *server) officePerson(x *visit) error {
	p := personOf(x)
	p.Agency, p.Facility = x.agency(), x.q.PathValue("facility")
	l, err := w.s.AddPerson(x.q.Context(), x.o, nil, p)
	var pr *desk.Problem
	if err != nil && (!errors.As(err, &pr) || pr.Status == 403 || pr.Status == 404) {
		return err
	}
	f, e := w.s.Facility(x.q.Context(), x.o, p.Agency, p.Facility)
	if e != nil {
		return e
	}
	if pr != nil {
		w.show(x.r, pr.Status, "officefacility", page{O: x.o, Title: "That did not work", Err: pr.Text, D: officeFacility{FacilityPage: f}, Form: x.q.PostForm})
		return nil
	}
	return w.put(x, "officefacility", f.Facility.Name, "", officeFacility{f, l})
}

func (w *server) officeRemove(x *visit) error {
	if err := w.s.RemovePerson(x.q.Context(), x.o, nil, x.agency(), x.form("id")); err != nil {
		return err
	}
	return x.to("/office/"+url.PathEscape(x.agency())+"/facilities/"+url.PathEscape(x.q.PathValue("facility")), "removed")
}

func (w *server) active(x *visit) error {
	if err := w.s.SetFacility(x.q.Context(), x.o, x.agency(), x.q.PathValue("facility"), x.form("active") == "yes"); err != nil {
		return err
	}
	return x.to("/office/"+url.PathEscape(x.agency())+"/facilities/"+url.PathEscape(x.q.PathValue("facility")), "saved")
}

func (w *server) settings(x *visit) error {
	if !x.o.Can(x.agency(), "manage") {
		return desk.ErrNotFound
	}
	a, err := w.s.Agency(x.q.Context(), x.agency())
	if err != nil {
		return err
	}
	return w.put(x, "settings", "Settings", "", a)
}

func (w *server) saveSettings(x *visit) error {
	if !x.o.Can(x.agency(), "manage") {
		return desk.ErrNotFound
	}
	a, err := w.s.Agency(x.q.Context(), x.agency())
	if err != nil {
		return err
	}
	a.Phone, a.Dispatcher, a.DispatchID = x.form("phone"), x.form("dispatcher"), x.form("dispatch_id")
	if a.Notice, err = strconv.Atoi(x.form("notice")); err == nil {
		err = w.s.PutAgency(x.q.Context(), *a)
	} else {
		err = wrong("The minutes must be a whole number.")
	}
	var pr *desk.Problem
	if errors.As(err, &pr) {
		w.show(x.r, pr.Status, "settings", page{O: x.o, Title: "Settings", Err: pr.Text, D: a})
		return nil
	}
	if err != nil {
		return err
	}
	return x.to("/office/"+url.PathEscape(a.ID)+"/settings", "saved")
}

// ---- JSON for the other parts ----

func answer(r http.ResponseWriter, status int, v any) {
	r.Header().Set("Content-Type", "application/json")
	r.WriteHeader(status)
	json.NewEncoder(r).Encode(v) //nolint:errcheck // the reader has gone away
}

func (w *server) api(m *http.ServeMux, key string) {
	m.HandleFunc("GET /healthz", func(r http.ResponseWriter, q *http.Request) {
		if _, err := w.s.DB.Exec(q.Context(), "SELECT 1 FROM agencies LIMIT 1"); err != nil {
			answer(r, 503, map[string]any{"ok": false})
			return
		}
		out := map[string]any{"ok": true, "part": Part, "mode": "test"}
		if t := w.s.Rounded.Load(); t != nil {
			out["last_round_at"] = *t
		}
		answer(r, 200, out)
	})
	want := sha256.Sum256([]byte(key))
	keyed := func(f func(q *http.Request) (any, error)) http.HandlerFunc {
		return func(r http.ResponseWriter, q *http.Request) {
			t, _ := strings.CutPrefix(q.Header.Get("Authorization"), "Bearer ")
			got := sha256.Sum256([]byte(t))
			var out any
			err := error(&desk.Problem{Status: 401, Code: "bad_key", Text: "This key does not open anything."})
			if len(key) >= 24 && subtle.ConstantTimeCompare(want[:], got[:]) == 1 {
				q.Body = http.MaxBytesReader(r, q.Body, 1<<16)
				out, err = f(q)
			}
			if err != nil {
				pr := problem(q, err)
				answer(r, pr.Status, map[string]string{"code": pr.Code, "message": pr.Text})
				return
			}
			answer(r, 200, out)
		}
	}
	m.HandleFunc("GET /v1/agencies/{id}", keyed(func(q *http.Request) (any, error) { return w.s.Agency(q.Context(), q.PathValue("id")) }))
	m.HandleFunc("PUT /v1/agencies/{id}", keyed(func(q *http.Request) (any, error) {
		a := desk.Agency{}
		d := json.NewDecoder(q.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(&a); err != nil || a.ID != q.PathValue("id") {
			return nil, &desk.Problem{Status: 400, Code: "bad_json", Text: "Send the agency as JSON, with the same agency_id as in the address."}
		}
		if err := w.s.PutAgency(q.Context(), a); err != nil {
			return nil, err
		}
		return w.s.Agency(q.Context(), a.ID)
	}))
	m.HandleFunc("GET /v1/events", keyed(func(q *http.Request) (any, error) {
		n, err := strconv.Atoi(q.URL.Query().Get("limit"))
		if err != nil || n < 1 || n > 1000 {
			n = 100
		}
		l, err := w.s.Events(q.Context(), n)
		return map[string]any{"events": l}, err
	}))
	m.HandleFunc("POST /v1/agencies/{id}/events/{event}/ack", keyed(func(q *http.Request) (any, error) {
		return map[string]bool{"done": true}, w.s.Ack(q.Context(), q.PathValue("id"), q.PathValue("event"))
	}))
}
