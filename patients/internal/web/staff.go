package web

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"loadedmile/patients/internal/bill"
)

type staffPage struct {
	Title, Err, Done string
	Who              bill.Staff
	Agencies         []bill.StaffAgency
	Agency           bill.StaffAgency
	Work             []bill.WorkItem
	H                *bill.History
	Requests         []bill.WorkItem // what is waiting on this trip
	Email            string
}

func (w *Server) staffRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /staff/signin", func(rw http.ResponseWriter, r *http.Request) {
		w.render(rw, 200, "staff_signin", staffPage{Title: "Staff sign in"})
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
	m.HandleFunc("GET /staff", w.staff(func(rw http.ResponseWriter, r *http.Request, p staffPage) {
		http.Redirect(rw, r, "/staff/"+p.Agencies[0].ID, http.StatusSeeOther)
	}))
	m.HandleFunc("GET /staff/{agency}", w.staff(func(rw http.ResponseWriter, r *http.Request, p staffPage) { w.work(rw, r, p, 200) }))
	m.HandleFunc("GET /staff/{agency}/trip/{trip}", w.staff(func(rw http.ResponseWriter, r *http.Request, p staffPage) { w.trip(rw, r, p, 200) }))
	m.HandleFunc("GET /staff/{agency}/trip/{trip}/letter/{id}", w.staff(func(rw http.ResponseWriter, r *http.Request, p staffPage) {
		body, err := w.S.Letter(r.Context(), p.Agency.ID, r.PathValue("trip"), r.PathValue("id"))
		if err != nil {
			http.NotFound(rw, r)
			return
		}
		writeLetter(rw, body)
	}))
	m.HandleFunc("POST /staff/{agency}/decide/{id}", w.staff(func(rw http.ResponseWriter, r *http.Request, p staffPage) {
		err := w.S.Decide(r.Context(), p.Agency.ID, r.PathValue("id"), p.Who, r.FormValue("answer") == "approve", r.FormValue("words"))
		if err != nil {
			status, msg := staffProblem(err)
			p.Err = msg
			w.work(rw, r, p, status)
			return
		}
		http.Redirect(rw, r, "/staff/"+p.Agency.ID+"?done", http.StatusSeeOther)
	}))
	m.HandleFunc("POST /staff/{agency}/trip/{trip}/{action}", w.staff(w.act))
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
		who, agencies, err := w.S.StaffSession(r.Context(), cookie(r, "staff"))
		if err != nil || len(agencies) == 0 {
			if err != nil && !errors.Is(err, bill.ErrSignIn) {
				slog.Error("staff", "error", err)
			}
			http.Redirect(rw, r, "/staff/signin", http.StatusSeeOther)
			return
		}
		p := staffPage{Who: who, Agencies: agencies}
		if id := r.PathValue("agency"); id != "" {
			for _, a := range agencies {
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
}

func (w *Server) work(rw http.ResponseWriter, r *http.Request, p staffPage, status int) {
	items, err := w.S.Work(r.Context(), p.Agency.ID)
	if err != nil {
		_, p.Err = staffProblem(err)
	}
	p.Title, p.Work = "Waiting for a person", items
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
	items, err := w.S.Work(r.Context(), p.Agency.ID)
	if err != nil {
		_, p.Err = staffProblem(err)
	}
	for _, i := range items {
		if i.TripID == trip {
			p.Requests = append(p.Requests, i)
		}
	}
	p.Title, p.H = "Trip "+trip, &h
	if r.URL.Query().Has("done") {
		p.Done = "Saved."
	}
	w.render(rw, status, "staff_trip", p)
}

func (w *Server) act(rw http.ResponseWriter, r *http.Request, p staffPage) {
	ctx, agency, trip, words := r.Context(), p.Agency.ID, r.PathValue("trip"), r.FormValue("words")
	cents, ok := Cents(r.FormValue("amount"))
	if !ok {
		cents = -1
	}
	var err error
	switch r.PathValue("action") {
	case "answer":
		err = w.S.Answer(ctx, agency, trip, p.Who, r.FormValue("kind"), words)
	case "writeoff":
		err = w.S.AskWriteOff(ctx, agency, trip, p.Who, r.FormValue("kind"), cents, words)
	case "dismissed":
		err = w.S.Dismissed(ctx, agency, trip, p.Who, words)
	case "estate":
		err = w.S.BillEstate(ctx, agency, trip, p.Who, r.FormValue("rep"), bill.Address{Line1: r.FormValue("line1"), Line2: r.FormValue("line2"),
			City: r.FormValue("city"), State: r.FormValue("state"), Zip: r.FormValue("zip")})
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
