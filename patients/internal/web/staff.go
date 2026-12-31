package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"loadedmile/patients/internal/bill"
)

// What the gate's permissions mean here. Approving a write-off gives up money, so
// it takes someone who may also read the log: a billing company owner.
const mayLook, mayWork, mayLog = "bills.look", "bills.work", "log.look"

type staffPage struct {
	Title, Err, Done string
	Who              bill.Staff
	Agencies         []bill.StaffAgency
	Agency           bill.StaffAgency
	Work             []bill.WorkItem
	H                *bill.History
	Requests         []bill.WorkItem // what is waiting on this trip
	Kinds            []bill.WorkKind
	Kind, Q          string
	Found            []bill.Found
	Offers           []bill.Offer
	Reasons          []string // for a dispute
	Here             string
	Email            string
	Owner            bool // may add agencies
	Set              *bill.Settings
	F                url.Values
	Link, Key        string // shown once
	For              string // whose link, or which program's key
	Join             *bill.Joining
	Gate             bool // signed in at the gate, which has its own way out
}

// CanWork is false for people who may only read.
func (p staffPage) CanWork() bool { return p.Who.Role != "viewer" }

func (w *Server) staffRoutes(m *http.ServeMux) {
	if w.gate == nil { // behind the gate there is one sign-in, and it is not here
		m.HandleFunc("GET /staff/signin", func(rw http.ResponseWriter, r *http.Request) {
			p := staffPage{Title: "Staff sign in"}
			if r.URL.Query().Has("joined") {
				p.Done = "Your sign-in is ready. Use your new password, and the next code from the app."
			}
			w.render(rw, 200, "staff_signin", p)
		})
		m.HandleFunc("POST /staff/signin", func(rw http.ResponseWriter, r *http.Request) {
			token, err := w.S.StaffSignIn(r.Context(), r.FormValue("email"), r.FormValue("password"), r.FormValue("code"))
			if err != nil {
				status, msg := staffProblem(err)
				w.render(rw, status, "staff_signin", staffPage{Title: "Staff sign in", Err: msg, Email: r.FormValue("email")})
				return
			}
			w.setCookie(rw, "staff", token, "/", 8*time.Hour)
			http.Redirect(rw, r, "/staff", http.StatusSeeOther)
		})
	}
	w.settingsRoutes(m)
	m.HandleFunc("GET /staff", w.staff(func(rw http.ResponseWriter, r *http.Request, p staffPage) {
		if len(p.Agencies) == 0 {
			w.nowhere(rw, r, p)
			return
		}
		http.Redirect(rw, r, "/staff/"+p.Agencies[0].ID, http.StatusSeeOther)
	}))
	m.HandleFunc("GET /staff/{agency}", w.staff(func(rw http.ResponseWriter, r *http.Request, p staffPage) { w.work(rw, r, p, 200) }))
	m.HandleFunc("GET /staff/{agency}/find", w.staff(w.find))
	m.HandleFunc("GET /staff/{agency}/trip/{trip}", w.staff(func(rw http.ResponseWriter, r *http.Request, p staffPage) { w.trip(rw, r, p, 200) }))
	m.HandleFunc("GET /staff/{agency}/trip/{trip}/letter/{id}", w.staff(func(rw http.ResponseWriter, r *http.Request, p staffPage) {
		body, err := w.S.Letter(r.Context(), p.Agency.ID, r.PathValue("trip"), r.PathValue("id"))
		if err != nil {
			http.NotFound(rw, r)
			return
		}
		writeLetter(rw, body)
	}))
	m.HandleFunc("GET /staff/{agency}/trip/{trip}/photo/{id}", w.staff(w.staffPhoto))
	m.HandleFunc("POST /staff/{agency}/decide/{id}", w.worker(func(rw http.ResponseWriter, r *http.Request, p staffPage) {
		decide := w.S.Decide
		answer, all := strings.CutSuffix(r.FormValue("answer"), "_all")
		if all {
			decide = w.S.DecideAll
		}
		err := decide(r.Context(), p.Agency.ID, r.PathValue("id"), p.Who, answer == "approve", r.FormValue("words"))
		if err != nil {
			status, msg := staffProblem(err)
			p.Err = msg
			w.work(rw, r, p, status)
			return
		}
		http.Redirect(rw, r, "/staff/"+p.Agency.ID+"?done", http.StatusSeeOther)
	}))
	m.HandleFunc("POST /staff/{agency}/trip/{trip}/{action}", w.worker(w.act))
}

func staffProblem(err error) (int, string) {
	var p *bill.Problem
	if errors.As(err, &p) {
		return p.Status, p.Text
	}
	slog.Error("staff", "error", err)
	return 500, "Something went wrong. Nothing was saved. Try again."
}

// staff lets signed-in staff through, and only to agencies they work for.
func (w *Server) staff(f func(http.ResponseWriter, *http.Request, staffPage)) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		if w.gate != nil {
			w.fromGate(rw, r, f)
			return
		}
		who, agencies, err := w.S.StaffSession(r.Context(), cookie(r, "staff"))
		if err != nil || len(agencies) == 0 {
			if err != nil && !errors.Is(err, bill.ErrSignIn) {
				slog.Error("staff", "error", err)
			}
			http.Redirect(rw, r, "/staff/signin", http.StatusSeeOther)
			return
		}
		w.enter(rw, r, staffPage{Who: who, Agencies: agencies}, f)
	}
}

// fromGate believes the signed pass and nothing else the browser sends.
func (w *Server) fromGate(rw http.ResponseWriter, r *http.Request, f func(http.ResponseWriter, *http.Request, staffPage)) {
	p, err := w.gate.Who(r)
	if err != nil {
		writeJSON(rw, http.StatusUnauthorized, map[string]string{"code": "no_pass", "error": err.Error()})
		return
	}
	who := bill.Staff{ID: "acc_" + p.UserID, Name: p.Name}
	if who.Name == "" {
		who.Name = p.UserID
	}
	all, err := w.S.Agencies(r.Context())
	if err == nil {
		err = w.S.Guest(r.Context(), who.ID, who.Name)
	}
	if err != nil {
		status, msg := staffProblem(err)
		http.Error(rw, msg, status)
		return
	}
	in := staffPage{Who: who, Gate: true}
	for _, a := range all {
		if !p.Can(mayLook, a.ID) {
			continue
		}
		a.Role = "viewer"
		if p.Can(mayWork, a.ID) {
			if a.Role = "biller"; p.Can(mayLog, a.ID) {
				a.Role = "approver"
			}
		}
		in.Agencies = append(in.Agencies, a)
	}
	in.Owner = p.Can(mayLog, "*") && p.Can(mayWork, "*")
	if len(in.Agencies) == 0 && r.PathValue("agency") != "" {
		http.NotFound(rw, r)
		return
	}
	w.enter(rw, r, in, f)
}

// enter opens one agency, if it is one of the person's own.
func (w *Server) enter(rw http.ResponseWriter, r *http.Request, p staffPage, f func(http.ResponseWriter, *http.Request, staffPage)) {
	if id := r.PathValue("agency"); id != "" {
		for _, a := range p.Agencies {
			if a.ID == id {
				p.Agency, p.Who.Role = a, a.Role
			}
		}
		if p.Agency.ID == "" {
			http.NotFound(rw, r)
			return
		}
	}
	f(rw, r, p)
}

// worker lets only people through who may change things.
func (w *Server) worker(f func(http.ResponseWriter, *http.Request, staffPage)) http.HandlerFunc {
	return w.staff(func(rw http.ResponseWriter, r *http.Request, p staffPage) {
		if !p.CanWork() {
			p.Err = "Your job lets you read this, not change it."
			w.work(rw, r, p, http.StatusForbidden)
			return
		}
		f(rw, r, p)
	})
}

func (w *Server) work(rw http.ResponseWriter, r *http.Request, p staffPage, status int) {
	kinds, err := w.S.WorkKinds(r.Context(), p.Agency.ID)
	for _, k := range kinds {
		if k.Kind == r.URL.Query().Get("kind") {
			p.Kind = k.Kind
		}
	}
	var items []bill.WorkItem
	if err == nil {
		items, err = w.S.WorkPart(r.Context(), p.Agency.ID, p.Kind, "", 200)
	}
	if err != nil {
		_, p.Err = staffProblem(err)
	}
	p.Title, p.Work, p.Kinds, p.Here = "Waiting for a person", items, kinds, "work"
	if r.URL.Query().Has("done") {
		p.Done = "Saved."
	}
	w.render(rw, status, "staff_work", p)
}

func (w *Server) trip(rw http.ResponseWriter, r *http.Request, p staffPage, status int) {
	trip := r.PathValue("trip")
	h, err := w.S.History(r.Context(), p.Agency.ID, trip)
	if err != nil {
		var pr *bill.Problem
		if errors.As(err, &pr) && pr.Status == 404 {
			http.NotFound(rw, r)
			return
		}
		status, p.Err = staffProblem(err)
		w.work(rw, r, p, status)
		return
	}
	if p.Requests, err = w.S.WorkPart(r.Context(), p.Agency.ID, "", trip, 50); err == nil && p.CanWork() {
		p.Offers, err = w.S.OfficeOffers(r.Context(), p.Agency.ID, trip)
	}
	if err != nil {
		_, p.Err = staffProblem(err)
	}
	p.Title, p.H, p.Reasons = "Trip "+trip, &h, bill.DisputeReasons
	if r.URL.Query().Has("done") {
		p.Done = "Saved."
	}
	w.render(rw, status, "staff_trip", p)
}

func (w *Server) find(rw http.ResponseWriter, r *http.Request, p staffPage) {
	p.Title, p.Here, p.Q = "Find a patient", "find", strings.TrimSpace(r.URL.Query().Get("q"))
	var err error
	if p.Found, err = w.S.Find(r.Context(), p.Agency.ID, p.Q); err != nil {
		_, p.Err = staffProblem(err)
	}
	w.render(rw, 200, "staff_find", p)
}

func (w *Server) act(rw http.ResponseWriter, r *http.Request, p staffPage) {
	ctx, agency, trip, words := r.Context(), p.Agency.ID, r.PathValue("trip"), r.FormValue("words")
	cents, ok := Cents(r.FormValue("amount"))
	if !ok {
		cents = -1
	}
	var err error
	all := r.FormValue("all") != ""
	phone := bill.As(ctx, p.Who) // what a patient says on the phone, in the name of who typed it
	switch r.PathValue("action") {
	case "note":
		err = w.S.Note(ctx, agency, trip, p.Who, words)
	case "address":
		err = w.S.SetAddress(phone, agency, trip, addressOf(r), true)
	case "returned":
		err = w.S.MailCameBack(ctx, agency, trip, p.Who.ID, words)
	case "copy":
		err = w.S.Copy(ctx, agency, trip, p.Who)
	case "say_insurance":
		if all {
			_, err = w.S.AddInsuranceToAll(phone, agency, trip, insuranceOf(r))
		} else {
			_, err = w.S.AddInsurance(phone, agency, trip, insuranceOf(r))
		}
	case "say_dispute":
		err = w.S.Dispute(phone, agency, trip, bill.Dispute{Reason: r.FormValue("reason"), Text: words})
	case "say_help":
		if all {
			_, err = w.S.AskForHelpWithAll(phone, agency, trip, helpOf(r))
		} else {
			err = w.S.AskForHelp(phone, agency, trip, helpOf(r))
		}
	case "say_plan":
		months, _ := strconv.Atoi(r.FormValue("months"))
		err = w.S.StartPlan(phone, agency, trip, months)
	case "say_contact":
		err = w.S.SetContact(phone, agency, trip, r.FormValue("language"), r.FormValue("email") != "", r.FormValue("text") != "")
	case "answer":
		if all {
			err = w.S.AnswerAll(ctx, agency, trip, p.Who, r.FormValue("kind"), words)
		} else {
			err = w.S.Answer(ctx, agency, trip, p.Who, r.FormValue("kind"), words)
		}
	case "forgive":
		err = w.S.ForgiveAll(ctx, agency, trip, p.Who, number(r.FormValue("percent")), words)
	case "writeoff":
		err = w.S.AskWriteOff(ctx, agency, trip, p.Who, r.FormValue("kind"), cents, words)
	case "dismissed":
		err = w.S.Dismissed(ctx, agency, trip, p.Who, words)
	case "estate":
		err = w.S.BillEstate(ctx, agency, trip, p.Who, r.FormValue("rep"), addressOf(r))
	case "review":
		err = w.S.Review(ctx, agency, trip, p.Who, cents, r.FormValue("guardian"), words)
	case "notice":
		err = w.S.TakeNotice(ctx, agency, p.Who.ID, bill.Notice{TripID: trip, Type: r.FormValue("what"), Date: r.FormValue("date"), Detail: words})
	default:
		http.NotFound(rw, r)
		return
	}
	if err != nil {
		status, msg := staffProblem(err)
		p.Err = msg
		w.trip(rw, r, p, status)
		return
	}
	http.Redirect(rw, r, "/staff/"+agency+"/trip/"+trip+"?done", http.StatusSeeOther)
}
