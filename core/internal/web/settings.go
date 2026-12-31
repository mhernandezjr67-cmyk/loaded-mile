package web

import (
	"errors"
	"html/template"
	"net/http"
	"net/url"

	"loadedmile/core/internal/flow"
)

var roleNames = [][2]string{{"biller", "Biller: does the work"}, {"reviewer", "Reviewer: only the questions about charts and codes"}, {"viewer", "Viewer: looks, changes nothing"}, {"manager", "Manager: all of it, the audit log and these settings"}}

var zoneNames = [][2]string{{"America/Chicago", "Central"}, {"America/Denver", "Mountain"}, {"America/New_York", "Eastern"}, {"America/Los_Angeles", "Pacific"},
	{"America/Phoenix", "Arizona"}, {"America/Anchorage", "Alaska"}, {"Pacific/Honolulu", "Hawaii"}, {"America/Puerto_Rico", "Puerto Rico"}}

// otp is what an authenticator app takes. It is made only from our own secret.
func otp(email, secret string) template.URL {
	return template.URL("otpauth://totp/" + url.PathEscape("Ambulance billing:"+email) + "?secret=" + secret + "&issuer=" + url.PathEscape("Ambulance billing"))
}

// settings shows what a manager can change.
func (w *server) settings(rw http.ResponseWriter, r *http.Request, p page, status int) {
	set, err := w.s.Settings(r.Context(), p.Place.ID, p.Who)
	if err != nil {
		if s, _ := problem(err); s == http.StatusForbidden { // like the audit log
			http.NotFound(rw, r)
			return
		}
		status, p.Err = problem(err)
		w.render(rw, status, "message", p)
		return
	}
	p.Title, p.Here, p.Set, p.Place.Name = "Settings", "settings", set, set.Name
	w.render(rw, status, "settings", p)
}

var saved = map[string]string{"agency": "The agency is saved.", "prices": "The prices are saved. Claims already made keep theirs.",
	"skills": "Both lists are saved.", "role": "What this person may do is changed.", "remove": "This person can no longer work here.", "plan": "The contract is saved. It counts from now on, for trips on file too.", "end-plan": "The contract is taken away. The ordinary rules count again.", "end-key": "That key no longer works."}

func (w *server) change(rw http.ResponseWriter, r *http.Request, p page) {
	if err := r.ParseForm(); err != nil {
		http.Error(rw, "That form could not be read.", http.StatusBadRequest)
		return
	}
	ctx, id, f, what := r.Context(), p.Place.ID, r.PostForm, r.PathValue("what")
	if w.gate != nil && (what == "invite" || what == "role" || what == "remove" || what == "link") {
		http.NotFound(rw, r) // people belong to the gate
		return
	}
	var err error
	switch what {
	case "agency":
		err = w.s.SaveAgency(ctx, id, p.Who, f.Get("seen"), f.Get("name"), f.Get("zone"), f.Get("npi"))
	case "prices":
		prices := map[string]string{}
		for _, c := range flow.Codes {
			if f.Has(c) {
				prices[c] = f.Get(c)
			}
		}
		err = w.s.SavePrices(ctx, id, p.Who, f.Get("seen"), prices)
	case "skills":
		err = w.s.SaveSkills(ctx, id, p.Who, f.Get("seen"), f.Get("als"), f.Get("bls"))
	case "plan":
		form := flow.Form{}
		for k := range f {
			form[k] = f.Get(k)
		}
		err = w.s.SavePlan(ctx, id, p.Who, f.Get("seen"), f.Get("plan"), form)
	case "end-plan":
		err = w.s.EndPlan(ctx, id, p.Who, f.Get("seen"), f.Get("plan"))
	case "invite":
		if p.Link, err = w.s.Invite(ctx, id, p.Who, f.Get("email"), f.Get("person"), f.Get("role")); err == nil {
			if p.Link == "" {
				p.Done = f.Get("email") + " can work here now, with the sign-in they have."
			}
		}
		p.For = f.Get("person")
	case "role":
		err = w.s.SetRole(ctx, id, p.Who, f.Get("who"), f.Get("role"))
	case "remove":
		err = w.s.SetRole(ctx, id, p.Who, f.Get("who"), "")
	case "link":
		p.Link, err = w.s.NewLink(ctx, id, p.Who, f.Get("who"))
		p.For = f.Get("person")
	case "key":
		p.Key, err = w.s.NewKey(ctx, id, p.Who, f.Get("label"))
		p.For = f.Get("label")
	case "end-key":
		err = w.s.EndKey(ctx, id, p.Who, f.Get("key"))
	default:
		http.NotFound(rw, r)
		return
	}
	switch {
	case err != nil:
		var status int
		status, p.Err = problem(err)
		var known *flow.Problem
		if p.F = f; errors.As(err, &known) && known.Code == "changed_since" {
			p.F = nil // show what is there now
		}
		w.settings(rw, r, p, status)
	case saved[what] != "":
		http.Redirect(rw, r, "/a/"+id+"/settings?saved="+what, http.StatusSeeOther)
	default: // a link or a key, shown this once
		if p.Link != "" {
			scheme := "http://"
			if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
				scheme = "https://"
			}
			p.Link = scheme + r.Host + "/join?link=" + p.Link
		}
		w.settings(rw, r, p, http.StatusOK)
	}
}

// nowhere is the first page of somebody who has no agency to open.
func (w *server) nowhere(rw http.ResponseWriter, r *http.Request, p page) {
	all, err := w.s.Agencies(r.Context())
	if err != nil {
		status, msg := problem(err)
		http.Error(rw, msg, status)
		return
	}
	if len(all) == 0 && p.Owner {
		http.Redirect(rw, r, "/new-agency", http.StatusSeeOther)
		return
	}
	p.Title, p.Err = "Nothing to open yet", "None of the agencies here is open to you. Ask your manager to add you."
	if len(all) == 0 {
		p.Err = "There is no agency here yet. A company owner adds the first one on this page, after signing in."
	}
	w.render(rw, http.StatusNotFound, "message", p)
}

func (w *server) newAgency(rw http.ResponseWriter, r *http.Request, p page) {
	if !p.Owner {
		http.NotFound(rw, r)
		return
	}
	p.Title, p.Here = "Add an agency", "new"
	status := http.StatusOK
	if r.Method == http.MethodPost {
		id := r.PostFormValue("id")
		err := w.s.StartAgency(r.Context(), p.Who, id, r.PostFormValue("name"), r.PostFormValue("zone"), r.PostFormValue("npi"))
		if err == nil {
			http.Redirect(rw, r, "/a/"+url.PathEscape(id)+"/settings?saved=new", http.StatusSeeOther)
			return
		}
		status, p.Err = problem(err)
		p.F = r.PostForm
	}
	w.render(rw, status, "agency", p)
}

// join is behind the link a manager hands over.
func (w *server) join(rw http.ResponseWriter, r *http.Request) {
	link, status := r.FormValue("link"), http.StatusOK
	p := page{Title: "Set up your sign-in", Link: link}
	if r.Method == http.MethodPost {
		var err error
		if r.PostFormValue("password") != r.PostFormValue("again") {
			status, p.Err = http.StatusBadRequest, "The two passwords are not the same. Type them again."
		} else if err = w.s.Join(r.Context(), link, r.PostFormValue("password"), r.PostFormValue("code")); err == nil {
			http.Redirect(rw, r, "/signin?joined", http.StatusSeeOther)
			return
		} else {
			status, p.Err = problem(err)
		}
	}
	j, err := w.s.Joining(r.Context(), link)
	if err != nil {
		status, p.Err = problem(err)
		w.render(rw, status, "message", p)
		return
	}
	p.Join = &j
	w.render(rw, status, "join", p)
}
