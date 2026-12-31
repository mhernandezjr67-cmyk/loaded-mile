package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"loadedmile/patients/internal/bill"
)

var roleNames = [][2]string{{"biller", "Biller: works on bills, and asks for write-offs"}, {"approver", "Approver: decides on them, and changes these settings"}}

var zoneNames = [][2]string{{"America/Chicago", "Central"}, {"America/Denver", "Mountain"}, {"America/New_York", "Eastern"}, {"America/Los_Angeles", "Pacific"},
	{"America/Phoenix", "Arizona"}, {"America/Anchorage", "Alaska"}, {"Pacific/Honolulu", "Hawaii"}, {"America/Puerto_Rico", "Puerto Rico"}}

// changed says in words what one entry of the settings' log changed.
func changed(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	say := func(v any) string {
		switch v := v.(type) {
		case []any:
			var out []string
			for _, x := range v {
				out = append(out, fmt.Sprint(x))
			}
			return strings.Join(out, ", ")
		case map[string]any:
			other, _ := m["before"].(map[string]any)
			if after, _ := m["after"].(map[string]any); fmt.Sprint(other) == fmt.Sprint(v) {
				other = after
			}
			var out []string
			for _, k := range slices.Sorted(maps.Keys(v)) {
				if v[k] != other[k] { // only what is different
					out = append(out, fmt.Sprint(k, " ", v[k]))
				}
			}
			return strings.Join(out, ", ")
		}
		return fmt.Sprint(v)
	}
	var out []string
	for _, k := range []string{"person", "role", "label", "name"} {
		if v, ok := m[k].(string); ok {
			out = append(out, v)
		}
	}
	if after, ok := m["after"]; ok {
		out = append(out, "Before: "+say(m["before"]), "Now: "+say(after))
	}
	return strings.Join(out, ". ")
}

// otp is what an authenticator app takes. It is made only from our own secret.
func otp(email, secret string) template.URL {
	return template.URL("otpauth://totp/" + url.PathEscape("Patient billing:"+email) + "?secret=" + secret + "&issuer=" + url.PathEscape("Patient billing"))
}

func (w *Server) settingsRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /staff/{agency}/settings", w.staff(func(rw http.ResponseWriter, r *http.Request, p staffPage) { w.settings(rw, r, p, 200) }))
	m.HandleFunc("POST /staff/{agency}/settings/{what}", w.worker(w.change))
	m.HandleFunc("GET /new-agency", w.staff(w.newAgency))
	m.HandleFunc("POST /new-agency", w.staff(w.newAgency))
	if w.gate == nil {
		m.HandleFunc("GET /join", w.join)
		m.HandleFunc("POST /join", w.join)
	}
}

func (w *Server) settings(rw http.ResponseWriter, r *http.Request, p staffPage, status int) {
	set, err := w.S.Settings(r.Context(), p.Agency.ID, p.Who)
	if err != nil {
		if s, _ := staffProblem(err); s == http.StatusForbidden {
			http.NotFound(rw, r)
			return
		}
		status, p.Err = staffProblem(err)
		p.Title = "Settings"
		w.render(rw, status, "staff_message", p)
		return
	}
	if p.F == nil {
		p.F = url.Values{}
	}
	if done := saved[r.URL.Query().Get("saved")]; done != "" && p.Err == "" && p.Done == "" {
		p.Done = done
	}
	p.Title, p.Here, p.Set, p.Agency.Name = "Settings", "settings", set, set.Name
	w.render(rw, status, "staff_settings", p)
}

var saved = map[string]string{"agency": "Saved. New letters use it from now on.", "terms": "Saved. It counts for bills from their next statement on.",
	"role": "What this person may do is changed.", "remove": "This person can no longer work here.", "end-key": "That key no longer works.",
	"new": "The agency is added. Look at how it bills patients before its first bill."}

func number(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return -1
	}
	return n
}

func (w *Server) change(rw http.ResponseWriter, r *http.Request, p staffPage) {
	if err := r.ParseForm(); err != nil {
		http.Error(rw, "That form could not be read.", http.StatusBadRequest)
		return
	}
	ctx, id, f, what := r.Context(), p.Agency.ID, r.PostForm, r.PathValue("what")
	if w.gate != nil && (what == "invite" || what == "role" || what == "remove" || what == "link") {
		http.NotFound(rw, r) // people belong to the gate
		return
	}
	var err error
	switch what {
	case "agency":
		err = w.S.SaveAgency(ctx, id, p.Who, f.Get("seen"), f.Get("name"), f.Get("phone"), f.Get("address"), f.Get("zone"))
	case "terms":
		least, ok := Cents(f.Get("plan_min"))
		if !ok {
			least = -1
		}
		err = w.S.SaveTerms(ctx, id, p.Who, f.Get("seen"), bill.Terms{EveryDays: number(f.Get("every")), BeforeFinal: number(f.Get("count")),
			CollectionsAfter: number(f.Get("collections")), PlanMinCents: least, PlanMaxMonths: number(f.Get("plan_months"))})
	case "invite":
		if p.Link, err = w.S.Invite(ctx, id, p.Who, f.Get("email"), f.Get("person"), f.Get("role")); err == nil && p.Link == "" {
			p.Done = f.Get("email") + " can work here now, with the sign-in they have."
		}
		p.For = f.Get("person")
	case "role":
		err = w.S.SetRole(ctx, id, p.Who, f.Get("who"), f.Get("role"))
	case "remove":
		err = w.S.SetRole(ctx, id, p.Who, f.Get("who"), "")
	case "link":
		p.Link, err = w.S.NewLink(ctx, id, p.Who, f.Get("who"))
		p.For = f.Get("person")
	case "key":
		p.Key, err = w.S.NewKey(ctx, id, p.Who, f.Get("label"))
		p.For = f.Get("label")
	case "end-key":
		err = w.S.EndKey(ctx, id, p.Who, f.Get("key"))
	default:
		http.NotFound(rw, r)
		return
	}
	switch {
	case err != nil:
		var status int
		status, p.Err = staffProblem(err)
		var known *bill.Problem
		if p.F = f; errors.As(err, &known) && known.Code == "changed_since" {
			p.F = nil // show what is there now
		}
		w.settings(rw, r, p, status)
	case saved[what] != "":
		http.Redirect(rw, r, "/staff/"+id+"/settings?saved="+what, http.StatusSeeOther)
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
func (w *Server) nowhere(rw http.ResponseWriter, r *http.Request, p staffPage) {
	all, err := w.S.Agencies(r.Context())
	if err != nil {
		slog.Error("staff", "error", err)
		http.Error(rw, "Something went wrong. Try again.", http.StatusInternalServerError)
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
	w.render(rw, http.StatusNotFound, "staff_message", p)
}

func (w *Server) newAgency(rw http.ResponseWriter, r *http.Request, p staffPage) {
	if !p.Owner {
		http.NotFound(rw, r)
		return
	}
	p.Title, p.F = "Add an agency", url.Values{}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		id := strings.TrimSpace(r.PostFormValue("id"))
		err := w.S.StartAgency(r.Context(), p.Who, id, r.PostFormValue("name"), r.PostFormValue("phone"), r.PostFormValue("address"), r.PostFormValue("zone"))
		if err == nil {
			http.Redirect(rw, r, "/staff/"+url.PathEscape(id)+"/settings?saved=new", http.StatusSeeOther)
			return
		}
		status, p.Err = staffProblem(err)
		p.F = r.PostForm
	}
	w.render(rw, status, "staff_agency", p)
}

// join is behind the link an approver hands over.
func (w *Server) join(rw http.ResponseWriter, r *http.Request) {
	link, status := r.FormValue("link"), http.StatusOK
	p := staffPage{Title: "Set up your sign-in", Link: link}
	if r.Method == http.MethodPost {
		if r.PostFormValue("password") != r.PostFormValue("again") {
			status, p.Err = http.StatusBadRequest, "The two passwords are not the same. Type them again."
		} else if err := w.S.Join(r.Context(), link, r.PostFormValue("password"), r.PostFormValue("code")); err == nil {
			http.Redirect(rw, r, "/staff/signin?joined", http.StatusSeeOther)
			return
		} else {
			status, p.Err = staffProblem(err)
		}
	}
	j, err := w.S.Joining(r.Context(), link)
	if err != nil {
		status, p.Err = staffProblem(err)
		w.render(rw, status, "staff_message", p)
		return
	}
	p.Join = &j
	w.render(rw, status, "staff_join", p)
}
