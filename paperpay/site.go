package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/paperpay/door"
)

const look, work = "bills.look", "bills.work" // the words of the shared sign-in

func answer(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // the reader has gone away
}

var errNotAllowed = errors.New("you may look at this and not change it")

// codeFor turns our own errors into an answer: whose fault it is, and the words.
func codeFor(err error) (int, string) {
	var no *notReady
	switch {
	case errors.As(err, &no):
		return 422, "not_ready"
	case errors.Is(err, errNoSuch):
		return 404, "not_found"
	case errors.Is(err, errOld):
		return 409, "changed_meanwhile"
	case errors.Is(err, errNotAllowed):
		return 403, "not_allowed"
	}
	return 503, "try_again"
}

// cents reads an amount as people type it. Empty is nothing.
func cents(s string) (int64, bool) {
	s = strings.NewReplacer("$", "", ",", "", " ", "").Replace(s)
	if s == "" {
		return 0, true
	}
	whole, part, dot := strings.Cut(s, ".")
	if len(whole) > 9 || dot && len(part) != 2 && len(part) != 0 || whole == "" && part == "" {
		return 0, false
	}
	n, err := strconv.ParseUint("0"+whole+(part + "00")[:2], 10, 63)
	return int64(n), err == nil
}

// Deposit is a slip in the shape the payments part takes deposits.
type Deposit struct {
	ID       string   `json:"deposit_id"`
	AgencyID string   `json:"agency_id"`
	Date     string   `json:"date"`
	Cents    int64    `json:"amount_cents"`
	Traces   []string `json:"traces"`
}

func (d *Desk) site(g *door.Door, mail *Mailroom, lacks string) http.Handler {
	m := http.NewServeMux()
	may := func(r *http.Request) func(string) bool {
		return func(agency string) bool {
			return door.Program(r.Context()) || door.Person(r.Context(), agency, look)
		}
	}
	// get finds a notice the reader may see. Another agency's looks like none at all.
	get := func(r *http.Request) (*Notice, error) {
		if n := d.Get(r.PathValue("id")); n != nil && may(r)(n.AgencyID) {
			return n, nil
		}
		return nil, errNoSuch
	}
	who := func(r *http.Request, agency, typed string) (string, error) {
		if !door.Person(r.Context(), agency, work) {
			return "", errNotAllowed
		}
		name := strings.TrimSpace(door.Name(r.Context(), typed))
		if len(name) > 100 {
			name = ""
		}
		return name, nil
	}
	fail := func(w http.ResponseWriter, err error) {
		code, name := codeFor(err)
		if code == 503 {
			slog.Error("request", "error", err)
		}
		out := map[string]any{"code": name, "message": err.Error()}
		var no *notReady
		if errors.As(err, &no) {
			out["problems"] = no.list
		}
		answer(w, code, out)
	}
	take := func(w http.ResponseWriter, r *http.Request, v any) bool {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(v); err != nil {
			answer(w, 400, map[string]string{"code": "bad_json", "message": "This is not JSON we can read: " + err.Error()})
			return false
		}
		return true
	}
	whole := func(r *http.Request, n *Notice) (map[string]any, error) {
		out := map[string]any{"notice": n, "problems": []string{}, "claims": []*Claim{}, "entered_cents": n.sum()}
		if n.Status == "cancelled" {
			return out, nil
		}
		bad, claims, err := d.Trouble(r.Context(), n)
		if err != nil {
			return nil, err
		}
		if n.Status == "draft" && bad != nil {
			out["problems"] = bad
		}
		list := []*Claim{}
		for _, c := range claims {
			list = append(list, c)
		}
		slices.SortFunc(list, func(a, b *Claim) int { return strings.Compare(a.ID, b.ID) })
		out["claims"] = list
		return out, nil
	}
	give := func(w http.ResponseWriter, r *http.Request, n *Notice, err error) {
		if err == nil {
			var v map[string]any
			if v, err = whole(r, n); err == nil {
				answer(w, 200, v)
				return
			}
		}
		fail(w, err)
	}

	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, 200, map[string]bool{"ok": true, "test": true})
	})
	m.HandleFunc("GET /v1/notices", func(w http.ResponseWriter, r *http.Request) {
		n, _ := d.List(may(r))
		answer(w, 200, map[string]any{"notices": n})
	})
	m.HandleFunc("GET /v1/notices/{id}", func(w http.ResponseWriter, r *http.Request) {
		n, err := get(r)
		give(w, r, n, err)
	})
	type act struct {
		By      string `json:"by"`
		Version int    `json:"version"`
	}
	m.HandleFunc("POST /v1/notices", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			By     string `json:"by"`
			Notice Notice `json:"notice"`
		}
		if !take(w, r, &in) {
			return
		}
		by, err := who(r, in.Notice.AgencyID, in.By)
		var n *Notice
		if err == nil {
			n, err = d.Start(in.Notice, by)
		}
		give(w, r, n, err)
	})
	m.HandleFunc("PUT /v1/notices/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in Notice
		if !take(w, r, &in) {
			return
		}
		n, err := get(r)
		if err == nil {
			if _, err = who(r, n.AgencyID, ""); err == nil {
				in.ID = n.ID
				n, err = d.Save(in)
			}
		}
		give(w, r, n, err)
	})
	m.HandleFunc("POST /v1/notices/{id}/{act}", func(w http.ResponseWriter, r *http.Request) {
		var in act
		if !take(w, r, &in) {
			return
		}
		n, err := get(r)
		if err != nil {
			fail(w, err)
			return
		}
		by, err := who(r, n.AgencyID, in.By)
		if err != nil {
			fail(w, err)
			return
		}
		switch r.PathValue("act") {
		case "finish":
			n, err = d.Finish(r.Context(), n.ID, in.Version, by)
		case "cancel":
			if err = d.Cancel(n.ID, in.Version); err == nil {
				n = d.Get(n.ID)
			}
		case "fix":
			n, err = d.Fix(n.ID, by)
		default:
			err = errNoSuch
		}
		give(w, r, n, err)
	})
	m.HandleFunc("GET /v1/claims", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if !may(r)(q.Get("agency_id")) {
			fail(w, errNoSuch)
			return
		}
		list, err := d.books.Claims(r.Context(), q.Get("agency_id"), q.Get("payer_id"), nil, q.Get("q"))
		if err != nil {
			fail(w, err)
			return
		}
		answer(w, 200, map[string]any{"claims": list})
	})
	scans := func(r *http.Request) ([]Scan, error) {
		set, err := d.set()
		if err != nil {
			return nil, err
		}
		list, err := mail.Scans(r.Context(), set)
		if err != nil {
			return nil, err
		}
		done := map[string]bool{}
		n, _ := d.List(func(string) bool { return true })
		for _, x := range n {
			done[x.Doc] = done[x.Doc] || x.Status != "cancelled"
		}
		out := []Scan{}
		for _, s := range list {
			if !done[s.Doc] && may(r)(s.AgencyID) {
				out = append(out, s)
			}
		}
		return out, nil
	}
	m.HandleFunc("GET /v1/scans", func(w http.ResponseWriter, r *http.Request) {
		list, err := scans(r)
		if err != nil {
			fail(w, err)
			return
		}
		answer(w, 200, map[string]any{"scans": list})
	})
	m.HandleFunc("GET /v1/files", func(w http.ResponseWriter, r *http.Request) {
		type file struct {
			Name     string `json:"file_name"`
			AgencyID string `json:"agency_id"`
			Notice   string `json:"notice_id"`
			On       string `json:"made_on"`
		}
		out := []file{}
		list, _ := d.List(may(r))
		for _, n := range slices.Backward(list) { // the oldest first: a notice comes before the one that puts it right
			if n.Status == "done" && (r.FormValue("agency_id") == "" || r.FormValue("agency_id") == n.AgencyID) {
				out = append(out, file{n.File, n.AgencyID, n.ID, n.DoneOn})
			}
		}
		slices.SortStableFunc(out, func(a, b file) int { return strings.Compare(a.On, b.On) })
		answer(w, 200, map[string]any{"files": out})
	})
	m.HandleFunc("GET /v1/files/{name}", func(w http.ResponseWriter, r *http.Request) {
		list, _ := d.List(may(r))
		i := slices.IndexFunc(list, func(n *Notice) bool { return n.Status == "done" && n.File == r.PathValue("name") })
		if i < 0 {
			fail(w, errNoSuch)
			return
		}
		raw, err := os.ReadFile(filepath.Join(d.dir, "files", list[i].File))
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+list[i].File+`"`)
		w.Write(raw) //nolint:errcheck // the reader has gone away
	})
	m.HandleFunc("GET /v1/deposits", func(w http.ResponseWriter, r *http.Request) {
		_, slips := d.List(may(r))
		out := []Deposit{}
		for _, s := range slices.Backward(slips) {
			if r.FormValue("agency_id") == "" || r.FormValue("agency_id") == s.AgencyID {
				out = append(out, Deposit{s.ID, s.AgencyID, s.Date, s.Cents, s.Checks})
			}
		}
		answer(w, 200, map[string]any{"deposits": out})
	})
	m.HandleFunc("POST /v1/deposits", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			By       string   `json:"by"`
			AgencyID string   `json:"agency_id"`
			Date     string   `json:"date"`
			Notices  []string `json:"notice_ids"`
		}
		if !take(w, r, &in) {
			return
		}
		by, err := who(r, in.AgencyID, in.By)
		var s *Slip
		if err == nil {
			s, err = d.Bank(in.AgencyID, in.Date, in.Notices, by)
		}
		if err != nil {
			fail(w, err)
			return
		}
		answer(w, 200, Deposit{s.ID, s.AgencyID, s.Date, s.Cents, s.Checks})
	})

	// ---- pages ----

	show := func(w http.ResponseWriter, code int, name string, v any) {
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.WriteHeader(code)
		if err := pages.ExecuteTemplate(w, name, v); err != nil {
			slog.Error("page", "error", err)
		}
	}
	oops := func(w http.ResponseWriter, err error) {
		code, _ := codeFor(err)
		if code == 503 {
			slog.Error("page", "error", err)
		}
		show(w, code, "oops", err.Error())
	}
	home := func(w http.ResponseWriter, r *http.Request, code int, wrong string) {
		v := map[string]any{"Lacks": lacks, "Wrong": wrong, "Signed": door.Signed(r.Context()), "Today": d.now().Format(time.DateOnly)}
		names, who := map[string]string{}, map[string]string{}
		var mine []parts.Agency
		if set, err := d.set(); lacks == "" && err != nil {
			v["Lacks"] = err.Error()
		} else if lacks == "" {
			for _, a := range set.Agencies {
				names[a.AgencyID] = a.Billing.Name
				if door.Person(r.Context(), a.AgencyID, work) {
					mine = append(mine, a)
				}
				for _, p := range a.Payers {
					who[a.AgencyID+" "+p.PayerID] = p.Name
				}
			}
			list, err := scans(r)
			if err != nil {
				v["Mail"] = err.Error()
			}
			v["Scans"] = list
		}
		n, s := d.List(may(r))
		drafts, checks, done := []*Notice{}, []*Notice{}, []*Notice{}
		for _, x := range n {
			switch {
			case x.Status == "draft":
				drafts = append(drafts, x)
			case x.Status == "done" && len(done) < 50:
				done = append(done, x)
			}
			if x.Kind == "check" && x.Slip == "" && x.Status != "cancelled" {
				checks = append(checks, x)
			}
		}
		v["Drafts"], v["Checks"], v["Done"], v["Slips"], v["Names"], v["Payers"], v["Mine"] = drafts, checks, done, s[:min(len(s), 20)], names, who, mine
		show(w, code, "home", v)
	}
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { home(w, r, 200, "") })
	m.HandleFunc("POST /start", func(w http.ResponseWriter, r *http.Request) {
		agency, payer, _ := strings.Cut(r.FormValue("payer"), " ")
		n := Notice{AgencyID: agency, PayerID: payer, Kind: r.FormValue("kind"), Number: r.FormValue("number"), Date: r.FormValue("date")}
		ok := false
		if n.Total, ok = cents(r.FormValue("total")); !ok {
			n.Total = -1
		}
		if doc := r.FormValue("doc"); doc != "" {
			list, err := scans(r)
			if err != nil {
				oops(w, err)
				return
			}
			i := slices.IndexFunc(list, func(s Scan) bool { return s.Doc == doc })
			if i < 0 {
				home(w, r, 409, "That scan is not waiting any more.")
				return
			}
			n.Doc, n.Hints = doc, list[i].Hints
		}
		by, err := who(r, agency, r.FormValue("by"))
		var x *Notice
		if err == nil {
			x, err = d.Start(n, by)
		}
		var no *notReady
		if errors.As(err, &no) {
			home(w, r, 422, no.Error())
			return
		} else if err != nil {
			oops(w, err)
			return
		}
		http.Redirect(w, r, "/notices/"+x.ID, http.StatusSeeOther)
	})
	m.HandleFunc("POST /bank", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "That form could not be read.", 400)
			return
		}
		agency := r.FormValue("agency")
		by, err := who(r, agency, r.FormValue("by"))
		if err == nil {
			_, err = d.Bank(agency, r.FormValue("date"), r.Form["check"], by)
		}
		var no *notReady
		if errors.As(err, &no) {
			home(w, r, 422, no.Error())
			return
		} else if err != nil {
			oops(w, err)
			return
		}
		http.Redirect(w, r, "/#bank", http.StatusSeeOther)
	})
	page := func(w http.ResponseWriter, r *http.Request, code int, n *Notice, wrong []string) {
		v := map[string]any{"N": n, "Wrong": wrong, "Signed": door.Signed(r.Context()), "May": door.Person(r.Context(), n.AgencyID, work), "Reasons": reasons[4:], "Entered": n.sum(), "Left": n.Total - n.sum(), "Q": r.FormValue("q"), "Blank": Line{}, "Kept": n.kept()}
		a, err := d.agency(n.AgencyID)
		if err != nil {
			oops(w, err)
			return
		}
		v["Agency"], v["Payer"] = a.Billing.Name, n.PayerID
		if p := payerOf(a, n.PayerID); p != nil {
			v["Payer"] = p.Name
		}
		if n.Status != "cancelled" {
			bad, claims, err := d.Trouble(r.Context(), n)
			if err != nil {
				oops(w, err)
				return
			}
			v["Bad"], v["Claims"] = bad, claims
			if q := r.URL.Query(); n.Status == "draft" && q.Has("q") {
				list, err := d.books.Claims(r.Context(), n.AgencyID, n.PayerID, nil, q.Get("q"))
				if err != nil {
					oops(w, err)
					return
				}
				list = slices.DeleteFunc(list, func(c Claim) bool {
					return slices.ContainsFunc(n.Entries, func(e Entry) bool { return e.ClaimID == c.ID && !e.Back })
				})
				v["Found"], v["Searched"] = list, true
			}
		}
		show(w, code, "notice", v)
	}
	m.HandleFunc("GET /notices/{id}", func(w http.ResponseWriter, r *http.Request) {
		n, err := get(r)
		if err != nil {
			oops(w, err)
			return
		}
		page(w, r, 200, n, nil)
	})
	m.HandleFunc("POST /notices/{id}", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "That form could not be read.", 400)
			return
		}
		n, err := get(r)
		if err != nil {
			oops(w, err)
			return
		}
		by, err := who(r, n.AgencyID, r.FormValue("by"))
		if err != nil {
			oops(w, err)
			return
		}
		version, _ := strconv.Atoi(r.FormValue("version"))
		wrong := []string{}
		if version != n.Version && r.FormValue("do") != "finish" {
			page(w, r, 409, n, []string{"Somebody else changed this meanwhile. This is how it stands now."})
			return
		}
		to := "/notices/" + n.ID
		switch do := r.FormValue("do"); do {
		case "finish":
			_, err = d.Finish(r.Context(), n.ID, version, by)
		case "cancel":
			err, to = d.Cancel(n.ID, version), "/"
		case "fix":
			var x *Notice
			if x, err = d.Fix(n.ID, by); err == nil {
				to = "/notices/" + x.ID
			}
		default:
			_, claims, e := d.Trouble(r.Context(), n)
			if e != nil {
				oops(w, e)
				return
			}
			wrong = d.edit(r, n, claims, do)
			if len(wrong) == 0 {
				_, err = d.Save(*n)
			}
			if c := r.FormValue("claim"); c != "" && do != "remove" {
				to += "#" + c
			}
		}
		var no *notReady
		switch {
		case errors.As(err, &no):
			wrong = no.list
		case errors.Is(err, errOld):
			wrong = []string{"Somebody else changed this meanwhile. This is how it stands now."}
		case err != nil:
			oops(w, err)
			return
		}
		if len(wrong) > 0 {
			if err != nil {
				n = d.Get(n.ID)
			}
			page(w, r, 422, n, wrong)
			return
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
	})

	in := g.Guard([]string{"/healthz"}, m)
	cross := http.NewCrossOriginProtection()
	return cross.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); !door.Signed(r.Context()) && host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			answer(w, 403, map[string]string{"code": "wrong_name", "message": "This program answers this computer only."})
			return
		}
		in.ServeHTTP(w, r)
	}))
}

// kept names the fields for money kept back: one for each that is there, and one more.
func (n *Notice) kept() (names []string) {
	names = []string{"kept1"}
	for _, o := range n.Others {
		if o.Kind != "interest" {
			names = append(names, fmt.Sprintf("kept%d", len(names)+1))
		}
	}
	return
}

// edit lays one form over a notice and says what could not be read.
func (d *Desk) edit(r *http.Request, n *Notice, claims map[string]*Claim, do string) (bad []string) {
	amount := func(name, what string) int64 {
		c, ok := cents(r.FormValue(name))
		if !ok {
			bad = append(bad, fmt.Sprintf("%s: %q is no amount. Write it like 1234.50.", what, r.FormValue(name)))
		}
		return c
	}
	id := r.FormValue("claim")
	i := slices.IndexFunc(n.Entries, func(e Entry) bool { return e.ClaimID == id && !e.Back })
	switch do {
	case "head":
		n.Number, n.Date, n.Total = r.FormValue("number"), r.FormValue("date"), amount("total", "Total")
	case "add":
		list, err := d.books.Claims(r.Context(), n.AgencyID, n.PayerID, []string{id}, "")
		if err != nil || len(list) == 0 {
			return []string{"This payer has no such claim from this agency."}
		}
		if i < 0 {
			e := Entry{ClaimID: id, Lines: []Line{}}
			for _, l := range list[0].Lines {
				e.Lines = append(e.Lines, Line{LineID: l.LineID, Why: []Why{}})
			}
			n.Entries = append(n.Entries, e)
		}
	case "remove":
		if i >= 0 {
			n.Entries = slices.Delete(n.Entries, i, i+1)
		}
	case "save", "rest", "split":
		if i < 0 || claims[id] == nil {
			return []string{"That trip is not on this notice any more."}
		}
		e, c := &n.Entries[i], claims[id]
		e.PayerClaim, e.Again = r.FormValue("payer_claim"), r.FormValue("again") != ""
		read := func(p, what string) (paid int64, why []Why) {
			why = []Why{}
			paid = amount(p+"paid", what)
			for _, k := range reasons[:4] {
				if x := amount(p+k.Kind, what); x != 0 {
					why = append(why, Why{Kind: k.Kind, Cents: x})
				}
			}
			for _, o := range []string{"other", "more"} {
				if x := amount(p+o, what); x != 0 {
					w := Why{Kind: r.FormValue(p + o + "_why"), Code: r.FormValue(p + o + "_code"), Cents: x}
					if w.Code != "" {
						w.Kind = "code"
					}
					if w.Kind == "" {
						bad = append(bad, what+": say why "+money(x)+" was not paid.")
					}
					why = append(why, w)
				}
			}
			return
		}
		if do == "split" {
			paid, why := read("all_", "The whole trip")
			if len(bad) == 0 {
				e.Lines, e.Split = spread(c, paid, why), true
			}
			return bad
		}
		for j := range e.Lines {
			l := &e.Lines[j]
			l.Paid, l.Why = read(fmt.Sprintf("l%d_", j), c.Lines[j].Code)
			if do == "rest" {
				rest := c.Lines[j].Cents - l.Paid
				for _, w := range l.Why {
					rest -= w.Cents
				}
				if k := slices.IndexFunc(l.Why, func(w Why) bool { return w.Kind == "contract" }); k >= 0 {
					l.Why[k].Cents += rest
				} else if rest > 0 {
					l.Why = append([]Why{{Kind: "contract", Cents: rest}}, l.Why...)
				}
				l.Why = slices.DeleteFunc(l.Why, func(w Why) bool { return w.Cents == 0 })
			}
		}
		e.Split = false
	case "others":
		kept := n.kept()
		n.Others = []Other{}
		if x := amount("interest", "Interest"); x != 0 {
			n.Others = append(n.Others, Other{Kind: "interest", Cents: x})
		}
		for _, k := range kept {
			x, id, kind := amount(k, "Kept back"), strings.ToUpper(strings.TrimSpace(r.FormValue(k+"_claim"))), "kept_back"
			if x == 0 {
				continue
			}
			if r.FormValue(k+"_way") == "given_back" {
				kind = "given_back"
			}
			// The paper has the payer's own number. When it can mean only one claim, it is that one.
			if list, err := d.books.Claims(r.Context(), n.AgencyID, n.PayerID, nil, id); id != "" && err == nil && len(list) == 1 {
				id = list[0].ID
			}
			n.Others = append(n.Others, Other{Kind: kind, ClaimID: id, Cents: x})
		}
	default:
		return []string{"That button does nothing."}
	}
	return bad
}

var trips = map[string]string{"A0425": "Miles", "A0426": "Ride, advanced care, planned", "A0427": "Ride, advanced care, emergency", "A0428": "Ride, basic care, planned", "A0429": "Ride, basic care, emergency", "A0433": "Ride, advanced care level 2", "A0434": "Ride, critical care", "A0888": "Miles past the nearest place", "A0998": "Care without a ride"}

// cell is what stands in one field of a line: the amount for a reason, or for the
// first or second reason that has no field of its own.
func cell(l Line, what string) string {
	if what == "paid" {
		return typed(l.Paid)
	}
	rest := []Why{}
	for _, w := range l.Why {
		if w.Kind == what {
			return typed(w.Cents)
		}
		if !slices.ContainsFunc(reasons[:4], func(r Reason) bool { return r.Kind == w.Kind }) {
			rest = append(rest, w)
		}
	}
	for i, n := range []string{"other", "more"} {
		if len(rest) > i {
			switch what {
			case n:
				return typed(rest[i].Cents)
			case n + "_why":
				return rest[i].Kind
			case n + "_code":
				return rest[i].Code
			}
		}
	}
	return ""
}

func typed(c int64) string {
	if c == 0 {
		return ""
	}
	return strings.Trim(strings.ReplaceAll(money(c), ",", ""), "$")
}

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"money": money,
	"typed": typed,
	"cell":  cell,
	"date": func(s string) string {
		if len(s) > 10 {
			s = s[:10]
		}
		if t, err := time.Parse(time.DateOnly, s); err == nil {
			return t.Format("Jan 2, 2006")
		}
		return s
	},
	"join": strings.Join,
	"ride": func(code string) string { return trips[code] },
	"kind": func(k string) string {
		return map[string]string{"check": "Check", "transfer": "Transfer", "no_money": "No money"}[k]
	},
	"tenths": func(n int64) string { return strings.TrimSuffix(fmt.Sprintf("%d.%d", n/10, n%10), ".0") },
	"why": func(w Why) string {
		if w.Kind == "code" {
			return w.Code
		}
		for _, r := range reasons {
			if r.Kind == w.Kind {
				return r.Say
			}
		}
		return w.Kind
	},
	"other": func(n *Notice, kind string, i int) *Other {
		for j := range n.Others {
			if (n.Others[j].Kind == "interest") == (kind == "interest") {
				if i--; i < 0 {
					return &n.Others[j]
				}
			}
		}
		return &Other{}
	},
	"neg": func(c int64) int64 { return -c },
	"pack": func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	},
	"path": url.PathEscape,
}).Parse(page))
