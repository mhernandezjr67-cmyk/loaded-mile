// Package web serves the pages billing staff use, and the JSON interface the other parts use.
package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"loadedmile/facilities/internal/desk"
	"loadedmile/facilities/internal/owes"
	"loadedmile/facilities/internal/pass"
)

//go:embed templates/*.html static/*
var files embed.FS

// Part is this part's name at the gate.
const Part = "facilities"

type server struct {
	s     *desk.Service
	keys  pass.Keys
	demo  []*desk.Who
	pages map[string]*template.Template
}

type page struct {
	W      *desk.Who
	Agency *desk.Agency
	At     string
	Title  string
	Err    string
	Done   string
	D      any
	Q      url.Values
	Many   bool // the person has more than one agency
	Demo   []*desk.Who
}

// Path is the start of every address of the agency on the page.
func (p page) Path() string { return "/a/" + p.Agency.ID }

// Can says what the reader may do at the agency on the page.
func (p page) Can(what string) bool { return p.Agency != nil && p.W.Can(p.Agency.ID, what) }

func day(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return "Not known"
	}
	return t.Format("Jan 2, 2006")
}

func plain(c int64) string { return strings.NewReplacer("$", "", ",", "").Replace(desk.Dollars(c)) }

var purposeWords = map[string]string{"admission": "To be admitted", "transfer": "Moved to another facility", "going_home": "Left for home", "dialysis": "Dialysis", "emergency_care": "Emergency care at a hospital",
	"excluded_hospital_service": "Hospital service Medicare leaves out: MRI, CT, heart catheter, radiation, surgery in an operating room", "hospital_outpatient": "Other hospital outpatient care", "doctor_visit": "Doctor's office",
	"outside_site": "Imaging or treatment center outside a hospital", "test_during_stay": "A test or treatment elsewhere during a hospital stay, then back", "other": "Something else"}
var payerWords = map[string]string{"medicare": "Medicare", "medicare_advantage": "Medicare Advantage", "medicaid": "Texas Medicaid", "medicare_and_medicaid": "Medicare and Medicaid", "commercial": "Commercial plan", "other": "Other insurance", "none": "No insurance"}
var stayWords = map[string]string{"hospital_inpatient": "Hospital inpatient", "snf_part_a": "Nursing home, paid by Medicare Part A", "nursing_home": "Nursing home, lives there", "hospice": "Hospice care"}
var placeWords = map[string]string{"hospital": "Hospital", "nursing_home": "Nursing home", "hospice": "Hospice", "dialysis_center": "Dialysis center", "doctor_office": "Doctor's office", "outside_site": "Imaging or treatment center", "home": "Home", "scene": "Scene of the call", "other": "Another place"}
var docWords = map[string]string{"stay_record": "Facility's record of the stay (face sheet)", "eligibility": "Coverage check that shows the stay", "payer_denial": "The insurance's refusal", "denied_bill": "Copy of the refused bill", "agreement": "Signed agreement to pay", "other": "Other"}
var fieldWords = map[string]string{"purpose": "What the ride was for", "back_by_midnight": "Back by the next midnight", "medically_necessary": "Needed an ambulance", "severely_disabled": "Severely disabled", "requested_by": "Who asked for the ride", "stays": "Stays", "agreement": "Agreement to pay", "documents": "Papers", "decision": "Decision", "released": "Bill taken back"}

func words(m map[string]string) func(string) string {
	return func(k string) string {
		if w := m[k]; w != "" {
			return w
		}
		return k
	}
}

// New builds the handler. With keys, only requests with a pass from the sign-in in front get in.
// demo, only for a computer of one's own, lists made-up people to pick from instead.
func New(s *desk.Service, keys pass.Keys, demo []*desk.Who) http.Handler {
	w := &server{s: s, keys: keys, demo: demo, pages: map[string]*template.Template{}}
	funcs := template.FuncMap{
		"money": desk.Dollars, "plain": plain, "day": day,
		"state": words(desk.StateWords), "level": words(desk.Levels), "fkind": words(desk.FacilityKinds), "purpose": words(purposeWords), "payer": words(payerWords), "stay": words(stayWords), "place": words(placeWords), "doc": words(docWords), "field": words(fieldWords), "reason": words(desk.DisputeReasons),
		"purposes": func() []string { return owes.Purposes }, "stays": func() []string { return owes.StayKinds }, "docs": func() []string { return owes.DocumentKinds }, "levels": func() []string { return desk.LevelList },
		"reasons": func() []string {
			return []string{"stay_not_covered", "insurance_pays", "not_our_patient", "not_ordered", "wrong_price", "already_paid", "duplicate", "other"}
		},
		"states": func() []string {
			return []string{"question", "proof", "price", "pay_back", "changed", "ready", "billed", "insurer"}
		},
		"stages": func(n int) string {
			return []string{"", "First reminder", "Second reminder", "Last reminder", "90 days late"}[n]
		},
		"many": func(n int, one, more string) string {
			if n == 1 {
				return "1 " + one
			}
			return strconv.Itoa(n) + " " + more
		},
		"minus": func(a, b int) int { return a - b },
		"pct": func(bps int) string {
			return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%d.%02d", bps/100, bps%100), "0"), ".") + "%"
		},
		"miles": func(t int64) string { return fmt.Sprintf("%d.%d", t/10, t%10) },
		"sub":   func(a, b int64) int64 { return a - b },
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
		"concerns": func(c desk.Contract, list *desk.Contract) []string {
			if list == nil || c.FacilityID == "" {
				return nil
			}
			return desk.Concerns(&c.Terms, &list.Terms)
		},
	}
	for _, name := range []string{"people", "agencies", "home", "trips", "trip", "facilities", "account", "invoice", "prices", "log", "problem"} {
		w.pages[name] = template.Must(template.New("layout.html").Funcs(funcs).ParseFS(files, "templates/layout.html", "templates/"+name+".html"))
	}
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", w.home)
	m.HandleFunc("POST /person", w.pickPerson)
	for path, f := range map[string]func(*visit) error{
		"GET /a/{agency}/{$}": w.agency, "GET /a/{agency}/trips": w.trips, "GET /a/{agency}/trips/{id}": w.trip, "POST /a/{agency}/trips/{id}": w.answerTrip,
		"GET /a/{agency}/facilities": w.facilities, "GET /a/{agency}/facilities/{id}": w.account, "POST /a/{agency}/facilities/{id}/payments": w.pay, "POST /a/{agency}/payments/{id}": w.payment,
		"GET /a/{agency}/invoices/{id}": w.invoice, "POST /a/{agency}/invoices/{id}": w.actInvoice, "GET /a/{agency}/invoices/{id}/csv": w.invoiceCSV, "POST /a/{agency}/charges/{id}": w.charge, "POST /a/{agency}/credits/{id}": w.credit,
		"GET /a/{agency}/prices": w.prices, "GET /a/{agency}/facilities/{id}/contract": w.prices, "POST /a/{agency}/contracts": w.propose, "POST /a/{agency}/contracts/{id}": w.decide,
		"GET /a/{agency}/log": w.log,
	} {
		m.HandleFunc(path, w.agencyPage(f))
	}
	outer := http.NewServeMux()
	outer.HandleFunc("GET /static/site.css", func(r http.ResponseWriter, _ *http.Request) {
		b, _ := files.ReadFile("static/site.css")
		r.Header().Set("Content-Type", "text/css; charset=utf-8")
		r.Header().Set("Cache-Control", "max-age=300")
		r.Write(b) //nolint:errcheck // the reader has gone away
	})
	w.api(outer)
	if keys != nil {
		outer.Handle("/", pass.Guard(Part, keys, nil, m))
	} else {
		outer.Handle("/", m)
	}
	return headers(http.NewCrossOriginProtection().Handler(outer))
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if !keepable(url.Values{"": {r.URL.Path}}) || !keepable(r.URL.Query()) {
			http.Error(w, "That address has characters in it that nobody types.", 400)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// keepable says whether text can be kept: the database takes no zero bytes and no broken letters.
func keepable(v url.Values) bool {
	for k, l := range v {
		if t := k + strings.Join(l, ""); !utf8.ValidString(t) || strings.Contains(t, "\x00") {
			return false
		}
	}
	return true
}

// from turns what the sign-in lets a person do into what this part knows. Nobody has a
// "may approve" of their own there yet, so it takes both working bills and managing people.
func from(p *pass.Pass) *desk.Who {
	if p == nil {
		return nil
	}
	who := &desk.Who{ID: p.UserID, Name: p.Name, May: map[string][]string{}}
	for agency, may := range p.May {
		if slices.Contains(may, "bills.look") {
			who.May[agency] = append(who.May[agency], desk.Look)
		}
		if slices.Contains(may, "bills.work") {
			who.May[agency] = append(who.May[agency], desk.Work)
			if slices.Contains(may, "people.manage") {
				who.May[agency] = append(who.May[agency], desk.Approve)
			}
		}
	}
	return who
}

const demoCookie = "lm_facilities_demo"

func (w *server) who(q *http.Request) *desk.Who {
	if w.keys != nil {
		return from(pass.From(q.Context()))
	}
	if c, err := q.Cookie(demoCookie); err == nil {
		for _, d := range w.demo {
			if d.ID == c.Value {
				return d
			}
		}
	}
	return nil
}

func (w *server) pickPerson(r http.ResponseWriter, q *http.Request) {
	if w.keys != nil || len(w.demo) == 0 {
		http.NotFound(r, q)
		return
	}
	http.SetCookie(r, &http.Cookie{Name: demoCookie, Value: q.PostFormValue("id"), Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(r, q, "/", http.StatusSeeOther)
}

func (w *server) show(r http.ResponseWriter, status int, name string, p page) {
	var b bytes.Buffer
	if err := w.pages[name].Execute(&b, p); err != nil {
		slog.Error("page", "name", name, "error", err)
		http.Error(r, "This page could not be made. Nothing was changed.", 500)
		return
	}
	r.Header().Set("Content-Type", "text/html; charset=utf-8")
	r.WriteHeader(status)
	r.Write(b.Bytes()) //nolint:errcheck // the reader has gone away
}

func (w *server) fail(r http.ResponseWriter, q *http.Request, who *desk.Who, a *desk.Agency, err error) {
	var pr *desk.Problem
	if !errors.As(err, &pr) {
		if q.Context().Err() == nil {
			slog.Error("request", "path", q.URL.Path, "error", err)
		}
		pr = &desk.Problem{Status: 503, Text: "The system did not answer. Nothing was changed. Try again in a minute."}
	}
	w.show(r, pr.Status, "problem", page{W: who, Agency: a, Title: "That did not work", Err: pr.Text, Demo: w.demo})
}

// agencies lists the agencies a person may open.
func (w *server) agencies(ctx context.Context, who *desk.Who) (out []*desk.Agency, err error) {
	l, err := w.s.Agencies(ctx)
	for _, a := range l {
		if who.Can(a.ID, desk.Look) {
			out = append(out, a)
		}
	}
	return out, err
}

func (w *server) home(r http.ResponseWriter, q *http.Request) {
	who := w.who(q)
	if who == nil {
		if len(w.demo) == 0 {
			w.fail(r, q, nil, nil, &desk.Problem{Status: 401, Text: "Open this through the Loaded Mile sign-in."})
			return
		}
		w.show(r, 200, "people", page{Title: "Pick a person", Demo: w.demo})
		return
	}
	l, err := w.agencies(q.Context(), who)
	if err != nil {
		w.fail(r, q, who, nil, err)
		return
	}
	if len(l) == 1 {
		http.Redirect(r, q, "/a/"+l[0].ID+"/", http.StatusSeeOther)
		return
	}
	var rows []*desk.Home
	for _, a := range l {
		h, err := w.s.Home(q.Context(), who, a.ID)
		if err != nil {
			w.fail(r, q, who, nil, err)
			return
		}
		rows = append(rows, h)
	}
	slices.SortStableFunc(rows, func(a, b *desk.Home) int { return b.Todo() - a.Todo() })
	w.show(r, 200, "agencies", page{W: who, Title: "Agencies", D: rows, Many: true, Demo: w.demo})
}

// visit is one person opening one page of one agency.
type visit struct {
	r http.ResponseWriter
	q *http.Request
	w *desk.Who
	a *desk.Agency
}

func (x *visit) ctx() context.Context { return x.q.Context() }
func (x *visit) id() string           { return x.q.PathValue("id") }
func (x *visit) form(k string) string { return strings.TrimSpace(x.q.PostForm.Get(k)) }

func (w *server) agencyPage(f func(*visit) error) http.HandlerFunc {
	return func(r http.ResponseWriter, q *http.Request) {
		who := w.who(q)
		if who == nil {
			http.Redirect(r, q, "/", http.StatusSeeOther)
			return
		}
		x := &visit{r: r, q: q, w: who}
		id := q.PathValue("agency")
		if !who.Can(id, desk.Look) {
			w.fail(r, q, who, nil, desk.ErrNotFound)
			return
		}
		var err error
		if x.a, err = w.s.Agency(q.Context(), id); err != nil {
			w.fail(r, q, who, nil, err)
			return
		}
		if q.Method == http.MethodPost {
			q.Body = http.MaxBytesReader(r, q.Body, 1<<20)
			if err := q.ParseForm(); err != nil {
				w.fail(r, q, who, x.a, &desk.Problem{Status: 400, Text: "That form could not be read. Try again."})
				return
			}
			if !keepable(q.PostForm) {
				w.fail(r, q, who, x.a, &desk.Problem{Status: 400, Text: "That form has characters in it that cannot be saved. Take them out and try again."})
				return
			}
		}
		if err := f(x); err != nil {
			w.fail(r, q, who, x.a, err)
		}
	}
}

var doneWords = map[string]string{"answered": "Saved, and the trip was decided again.", "sent": "The invoice is out.", "saved": "Saved.", "proposed": "Saved. Someone else has to approve it.", "approved": "Approved.", "dropped": "Dropped.",
	"paid": "Payment saved and matched.", "waits": "Payment saved. It does not fit one invoice exactly, so pick below what it is for.", "interest": "The interest goes on the next invoice."}

func (w *server) put(x *visit, name, at, title string, d any) error {
	l, err := w.agencies(x.ctx(), x.w)
	if err != nil {
		return err
	}
	w.show(x.r, 200, name, page{W: x.w, Agency: x.a, At: at, Title: title, D: d, Q: x.q.URL.Query(), Done: doneWords[x.q.URL.Query().Get("done")], Many: len(l) > 1, Demo: w.demo})
	return nil
}

func (x *visit) back(path, done string) error {
	http.Redirect(x.r, x.q, "/a/"+x.a.ID+path+"?done="+done, http.StatusSeeOther)
	return nil
}

func (w *server) agency(x *visit) error {
	h, err := w.s.Home(x.ctx(), x.w, x.a.ID)
	if err != nil {
		return err
	}
	return w.put(x, "home", "home", x.a.Name, h)
}

func (w *server) trips(x *visit) error {
	f := x.q.URL.Query()
	l, err := w.s.Trips(x.ctx(), x.w, x.a.ID, f.Get("state"), f.Get("q"))
	if err != nil {
		return err
	}
	return w.put(x, "trips", "trips", "Trips", l)
}

func (w *server) trip(x *visit) error {
	p, err := w.s.Trip(x.ctx(), x.w, x.a.ID, x.id())
	if err != nil {
		return err
	}
	return w.put(x, "trip", "trips", p.Trip.Patient, p)
}

func wrong(text string) error { return &desk.Problem{Status: 400, Code: "bad_form", Text: text} }

func (w *server) answerTrip(x *visit) error {
	field := x.form("field")
	var v any
	switch field {
	case "purpose", "requested_by":
		if v = x.form("value"); v == "" {
			return wrong("Pick an answer.")
		}
	case "back_by_midnight", "medically_necessary", "severely_disabled":
		if x.form("value") != "yes" && x.form("value") != "no" {
			return wrong("Pick yes or no.")
		}
		v = x.form("value") == "yes"
	case "stays", "related":
		p, err := w.s.Trip(x.ctx(), x.w, x.a.ID, x.id())
		if err != nil {
			return err
		}
		l := slices.Clone(p.Facts.Stays)
		if field == "related" {
			if x.form("value") != "yes" && x.form("value") != "no" {
				return wrong("Pick yes or no.")
			}
			yes := x.form("value") == "yes"
			for i := range l {
				if l[i].Kind == "hospice" {
					l[i].Related = &yes
				}
			}
			field = "stays"
		} else {
			l = slices.DeleteFunc(l, func(s owes.Stay) bool { return s.Kind == x.form("kind") && s.From == x.form("from") }) // the same stay again corrects it
			l = append(l, owes.Stay{Kind: x.form("kind"), FacilityID: x.form("facility"), From: x.form("from"), To: x.form("to")})
		}
		v = l
	case "agreement":
		v = owes.Agreement{FacilityID: x.form("facility"), SignedBy: x.form("signed_by"), SignedOn: x.form("signed_on")}
	case "documents":
		v = []owes.Document{{DocumentID: x.form("document"), Kind: x.form("kind")}}
	case "decision":
		d := map[string]string{"who": "facility", "facility_id": x.form("value")}
		if x.form("value") == "insurance" {
			d = map[string]string{"who": "insurer", "facility_id": ""}
		}
		v = d
	default:
		return wrong("That question is not known.")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := w.s.AnswerTrip(x.ctx(), x.w, x.a.ID, x.id(), desk.Answer{Field: field, Value: raw, Why: x.form("why")}); err != nil {
		return err
	}
	return x.back("/trips/"+url.PathEscape(x.id()), "answered")
}

func (w *server) facilities(x *visit) error {
	h, err := w.s.Home(x.ctx(), x.w, x.a.ID)
	if err != nil {
		return err
	}
	return w.put(x, "facilities", "facilities", "Facilities", h)
}

func (w *server) account(x *visit) error {
	p, err := w.s.Account(x.ctx(), x.w, x.a.ID, x.id())
	if err != nil {
		return err
	}
	return w.put(x, "account", "facilities", p.Account.Facility.Name, p)
}

// cents reads an amount a person typed, such as 1,250.5 or $12.
func cents(s string) (int64, error) {
	s = strings.NewReplacer("$", "", ",", "", " ", "").Replace(s)
	a, b, _ := strings.Cut(s, ".")
	n, err := strconv.ParseUint(a, 10, 40)
	if err != nil || len(b) > 2 {
		return 0, wrong("Write the amount in dollars, such as 125.50.")
	}
	c, err := strconv.ParseUint((b + "00")[:2], 10, 8)
	if err != nil {
		return 0, wrong("Write the amount in dollars, such as 125.50.")
	}
	return int64(n)*100 + int64(c), nil
}

// picks reads the ticked invoices and lines, in the order of the page.
func (x *visit) picks() (out []desk.Pick) {
	for _, n := range x.q.PostForm["invoice"] {
		if i, err := strconv.ParseInt(n, 10, 64); err == nil {
			out = append(out, desk.Pick{Invoice: i})
		}
	}
	for _, c := range x.q.PostForm["charge"] {
		out = append(out, desk.Pick{ChargeID: c})
	}
	return
}

func (w *server) pay(x *visit) error {
	n, err := cents(x.form("amount"))
	if err != nil {
		return err
	}
	_, left, err := w.s.Pay(x.ctx(), x.w, x.a.ID, x.id(), x.form("date"), n, x.form("reference"), x.picks())
	if err != nil {
		return err
	}
	if left > 0 {
		return x.back("/facilities/"+url.PathEscape(x.id()), "waits")
	}
	return x.back("/facilities/"+url.PathEscape(x.id()), "paid")
}

func (w *server) payment(x *visit) (err error) {
	switch x.form("do") {
	case "match":
		if len(x.picks()) == 0 {
			return wrong("Tick at least one invoice.")
		}
		err = w.s.Match(x.ctx(), x.w, x.a.ID, x.id(), x.picks())
	case "return":
		err = w.s.Return(x.ctx(), x.w, x.a.ID, x.id(), x.form("why"))
	case "refund":
		var n int64
		if n, err = cents(x.form("amount")); err == nil {
			err = w.s.Refund(x.ctx(), x.w, x.a.ID, x.id(), n, x.form("reference"))
		}
	default:
		err = wrong("Pick what to do.")
	}
	if err != nil {
		return err
	}
	return x.back("/facilities/"+url.PathEscape(x.form("facility")), "saved")
}

func (w *server) invoice(x *visit) error {
	p, err := w.s.Invoice(x.ctx(), x.w, x.a.ID, x.id())
	if err != nil {
		return err
	}
	title := "Draft invoice"
	if p.Invoice.Number > 0 {
		title = fmt.Sprintf("Invoice %d", p.Invoice.Number)
	}
	return w.put(x, "invoice", "facilities", title, p)
}

// safeCell keeps a spreadsheet from running text that starts like a formula.
func safeCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func (w *server) invoiceCSV(x *visit) error {
	p, err := w.s.Invoice(x.ctx(), x.w, x.a.ID, x.id())
	if err != nil {
		return err
	}
	var b bytes.Buffer
	c := csv.NewWriter(&b)
	c.Write([]string{"Trip date", "Patient", "Trip", "What", "How", "Amount"}) //nolint:errcheck // a buffer
	for _, h := range p.Invoice.Charges {
		for _, l := range h.Lines {
			c.Write([]string{h.ServiceDate, safeCell(h.Patient), safeCell(h.TripID), safeCell(l.What), safeCell(l.How), plain(l.Cents)}) //nolint:errcheck // a buffer
		}
	}
	c.Flush()
	x.r.Header().Set("Content-Type", "text/csv; charset=utf-8")
	x.r.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": x.id() + ".csv"}))
	x.r.Write(b.Bytes()) //nolint:errcheck // the reader has gone away
	return nil
}

func (w *server) actInvoice(x *visit) (err error) {
	done := "saved"
	switch x.form("do") {
	case "send":
		_, err = w.s.Send(x.ctx(), x.w, x.a.ID, x.id())
		done = "sent"
	case "received":
		err = w.s.Received(x.ctx(), x.w, x.a.ID, x.id(), x.form("date"))
	case "interest":
		_, err = w.s.BookInterest(x.ctx(), x.w, x.a.ID, x.id())
		done = "interest"
	default:
		err = wrong("Pick what to do.")
	}
	if err != nil {
		return err
	}
	return x.back("/invoices/"+url.PathEscape(x.id()), done)
}

func (w *server) charge(x *visit) (err error) {
	done := "saved"
	switch do := x.form("do"); do {
	case "dispute":
		err = w.s.Dispute(x.ctx(), x.w, x.a.ID, x.id(), x.form("reason"), x.form("says"), x.form("date"))
	case "stand":
		err = w.s.Stand(x.ctx(), x.w, x.a.ID, x.id(), x.form("why"))
	case desk.Reduce, desk.Release, desk.Replace:
		var n int64
		if do == desk.Reduce {
			if n, err = cents(x.form("amount")); err != nil {
				return err
			}
		}
		err = w.s.Credit(x.ctx(), x.w, x.a.ID, x.id(), do, n, x.form("why"))
		done = "proposed"
	default:
		err = wrong("Pick what to do.")
	}
	if err != nil {
		return err
	}
	return x.back("/invoices/"+url.PathEscape(x.form("invoice")), done)
}

func (w *server) credit(x *visit) error {
	yes := x.form("do") == "approve"
	if !yes && x.form("do") != "drop" {
		return wrong("Pick what to do.")
	}
	if err := w.s.DecideCredit(x.ctx(), x.w, x.a.ID, x.id(), yes); err != nil {
		return err
	}
	return x.back("/", map[bool]string{true: "approved", false: "dropped"}[yes])
}

type prices struct {
	Facility *desk.Facility // nil for the price list
	List     []desk.Contract
	Ours     *desk.Contract // the price list a contract is checked against, with the higher of both costs
	Measured *desk.Measured // what the books say a trip costs; nil when they were not read
	Higher   []string       // where they say more than the price list
}

func (w *server) prices(x *visit) error {
	d := prices{}
	if id := x.id(); id != "" {
		p, err := w.s.Account(x.ctx(), x.w, x.a.ID, id)
		if err != nil {
			return err
		}
		d.Facility = &p.Account.Facility
	}
	var err error
	if d.List, err = w.s.Contracts(x.ctx(), x.w, x.a.ID, x.id()); err != nil {
		return err
	}
	ours, err := w.s.Contracts(x.ctx(), x.w, x.a.ID, "")
	if err != nil {
		return err
	}
	for i := range ours {
		if ours[i].ApprovedBy != "" {
			d.Ours = &ours[i]
			break
		}
	}
	if d.Measured, err = w.s.Measured(x.ctx(), x.w, x.a.ID); err != nil {
		return err
	}
	if d.Ours != nil {
		d.Higher = d.Measured.Higher(&d.Ours.Terms)
		c := *d.Ours
		c.Terms = d.Measured.Against(c.Terms)
		d.Ours = &c
	}
	if d.Facility != nil {
		return w.put(x, "prices", "facilities", "Contract with "+d.Facility.Name, d)
	}
	return w.put(x, "prices", "prices", "Price list", d)
}

func (w *server) propose(x *visit) error {
	c := desk.Contract{FacilityID: x.form("facility"), StartsOn: x.form("starts"), EndsOn: x.form("ends"), Terms: desk.Terms{LevelCents: map[string]int64{}}}
	t := &c.Terms
	read := func(k string, to *int64) error {
		if x.form(k) == "" {
			return nil
		}
		n, err := cents(x.form(k))
		*to = n
		return err
	}
	for _, k := range desk.LevelList {
		var price, cost int64
		if err := errors.Join(read("price_"+k, &price), read("cost_"+k, &cost)); err != nil {
			return wrong("Write each price in dollars, such as 450.00, or leave it empty.")
		}
		if price > 0 {
			t.LevelCents[k] = price
		}
		if cost > 0 {
			if t.CostCents == nil {
				t.CostCents = map[string]int64{}
			}
			t.CostCents[k] = cost
		}
	}
	if err := errors.Join(read("mile", &t.MileCents), read("cost_mile", &t.CostMileCents)); err != nil {
		return wrong("Write the price for a mile in dollars, such as 12.50.")
	}
	var err error
	if t.DueDays, err = strconv.Atoi(x.form("due_days")); err != nil {
		return wrong("Write the time to pay as a number of days.")
	}
	var bps int64
	if err := read("interest", &bps); err != nil {
		return wrong("Write the interest as a percentage, such as 6 or 7.5.")
	}
	t.InterestBps = int(bps) // 7.5 percent is 750 hundredths of a percent
	if x.form("lawyer") != "" {
		t.Review = &desk.Review{By: x.form("lawyer"), On: x.form("lawyer_on"), Note: x.form("lawyer_note")}
	}
	if _, err := w.s.Propose(x.ctx(), x.w, x.a.ID, c); err != nil {
		return err
	}
	if c.FacilityID == "" {
		return x.back("/prices", "proposed")
	}
	return x.back("/facilities/"+url.PathEscape(c.FacilityID)+"/contract", "proposed")
}

func (w *server) decide(x *visit) error {
	yes := x.form("do") == "approve"
	if !yes && x.form("do") != "drop" {
		return wrong("Pick what to do.")
	}
	if err := w.s.DecideContract(x.ctx(), x.w, x.a.ID, x.id(), yes); err != nil {
		return err
	}
	return x.back("/", map[bool]string{true: "approved", false: "dropped"}[yes])
}

func (w *server) log(x *visit) error {
	l, err := w.s.Log(x.ctx(), x.w, x.a.ID)
	if err != nil {
		return err
	}
	return w.put(x, "log", "log", "Who did what", l)
}

// ---- JSON for the other parts ----

func answer(r http.ResponseWriter, status int, v any) {
	r.Header().Set("Content-Type", "application/json")
	r.WriteHeader(status)
	json.NewEncoder(r).Encode(v) //nolint:errcheck // the reader has gone away
}

func (w *server) api(m *http.ServeMux) {
	m.HandleFunc("GET /healthz", func(r http.ResponseWriter, q *http.Request) {
		var n int
		if err := w.s.DB.QueryRow(q.Context(), "SELECT count(*) FROM agencies").Scan(&n); err != nil {
			answer(r, 503, map[string]any{"ok": false})
			return
		}
		answer(r, 200, map[string]any{"ok": true, "part": Part, "mode": "test"})
	})
	keyed := func(f func(q *http.Request, agency string) (any, error)) http.HandlerFunc {
		return func(r http.ResponseWriter, q *http.Request) {
			key, _ := strings.CutPrefix(q.Header.Get("Authorization"), "Bearer ")
			agency, err := w.s.KeyAgency(q.Context(), key)
			var out any
			if err == nil {
				q.Body = http.MaxBytesReader(r, q.Body, 32<<20)
				out, err = f(q, agency)
			}
			var pr *desk.Problem
			switch {
			case err == nil:
				answer(r, 200, out)
			case errors.As(err, &pr):
				answer(r, pr.Status, map[string]string{"code": pr.Code, "message": pr.Text})
			default:
				if q.Context().Err() == nil {
					slog.Error("request", "path", q.URL.Path, "error", err)
				}
				answer(r, 503, map[string]string{"code": "try_again", "message": "Nothing was changed. Send it again."})
			}
		}
	}
	m.HandleFunc("POST /v1/feed", keyed(func(q *http.Request, agency string) (any, error) {
		raw, err := io.ReadAll(q.Body)
		if err != nil {
			return nil, &desk.Problem{Status: 400, Code: "too_big", Text: "The message could not be read, or it is over 32 MB."}
		}
		f, err := desk.ReadFeed(raw)
		if err != nil {
			return nil, err
		}
		if f.AgencyID != agency {
			return nil, &desk.Problem{Status: 403, Code: "wrong_agency", Text: "This key belongs to another agency."}
		}
		return w.s.Take(q.Context(), f)
	}))
	// Ask without storing anything: who owes for a trip with these facts?
	m.HandleFunc("POST /v1/decide", keyed(func(q *http.Request, _ string) (any, error) {
		f := &owes.Facts{}
		d := json.NewDecoder(q.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(f); err != nil {
			return nil, &desk.Problem{Status: 400, Code: "bad_json", Text: "This is not JSON we can read: " + err.Error()}
		}
		if err := desk.CheckFacts(f); err != nil {
			return nil, err
		}
		return owes.Decide(f), nil
	}))
	m.HandleFunc("GET /v1/events", keyed(func(q *http.Request, agency string) (any, error) {
		n, err := strconv.Atoi(q.URL.Query().Get("limit"))
		if err != nil || n < 1 || n > 1000 {
			n = 100
		}
		l, err := w.s.Events(q.Context(), agency, n)
		return map[string]any{"events": l}, err
	}))
	m.HandleFunc("POST /v1/events/{id}/ack", keyed(func(q *http.Request, agency string) (any, error) {
		return map[string]bool{"done": true}, w.s.Ack(q.Context(), agency, q.PathValue("id"))
	}))
}
