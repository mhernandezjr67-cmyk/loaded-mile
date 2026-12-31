package desk

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"loadedmile/staffing/door"
)

//go:embed web
var web embed.FS

// No is an answer for the person who asked.
type No struct {
	Status int
	Code   string
	Text   string
}

func (n *No) Error() string { return n.Text }

func no(status int, code, format string, a ...any) error {
	return &No{status, code, fmt.Sprintf(format, a...)}
}

// Handler serves the JSON interface and one page. It answers only requests made to this computer by its own name.
func (d *Desk) Handler(guard *door.Door) http.Handler {
	mux := http.NewServeMux()
	may := func(r *http.Request, agency string) bool {
		return door.Program(r.Context()) || agency != "" && door.Person(r.Context(), agency, "dispatch.look", "dispatch.work")
	}
	plan := func(r *http.Request) (*Plan, error) {
		q := r.URL.Query()
		if !may(r, q.Get("agency_id")) {
			return nil, no(403, "not_allowed", "You are not allowed to do this here.")
		}
		rules, err := d.rules(q)
		if err != nil {
			return nil, err
		}
		return d.Make(r.Context(), q.Get("agency_id"), q.Get("fleet_id"), rules, q.Get("again") == "yes")
	}
	mux.HandleFunc("GET /v1/fleets", func(w http.ResponseWriter, r *http.Request) {
		out := []Agency{}
		for _, a := range d.Set.Agencies {
			if may(r, a.AgencyID) {
				a.DispatchID = ""
				out = append(out, a)
			}
		}
		reply(w, r, map[string]any{"agencies": out, "made_up": d.Set.Dispatch == ""}, nil)
	})
	mux.HandleFunc("GET /v1/plan", func(w http.ResponseWriter, r *http.Request) {
		p, err := plan(r)
		reply(w, r, p, err)
	})
	mux.HandleFunc("GET /v1/plan.csv", func(w http.ResponseWriter, r *http.Request) {
		p, err := plan(r)
		if err != nil {
			reply(w, r, nil, err)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="shifts-`+p.FleetID+`.csv"`)
		w.Write([]byte(p.File()))
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { reply(w, r, map[string]bool{"ok": true}, nil) })
	files, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(files))
	inside := guard.Guard([]string{"/healthz"}, mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "This program answers only on this computer.", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		inside.ServeHTTP(w, r)
	})
}

// rules takes the rules of the setup and what the address says differently. nil: nothing is different.
func (d *Desk) rules(q url.Values) (*Rules, error) {
	_, f, err := d.Set.fleet(q.Get("agency_id"), q.Get("fleet_id"))
	if err != nil {
		return nil, err
	}
	r, changed := f.Rules, false
	number := func(name string, into *int) {
		if s := q.Get(name); s != "" && err == nil {
			n, e := strconv.Atoi(s)
			if e != nil {
				err = no(400, "bad_rules", "%s needs a whole number.", name)
			}
			*into, changed = n, true
		}
	}
	list := func(name string, into *[]int) {
		if s := q.Get(name); s != "" && err == nil {
			var out []int
			for _, x := range strings.Split(s, ",") {
				n, e := strconv.Atoi(strings.TrimSpace(x))
				if e != nil {
					err = no(400, "bad_rules", "%s needs whole numbers with commas between them.", name)
					return
				}
				out = append(out, n)
			}
			*into, changed = out, true
		}
	}
	list("shift_starts", &r.Starts)
	list("shift_hours", &r.Long)
	number("different_shifts", &r.Kinds)
	number("at_least", &r.Least)
	number("wait_percent", &r.Wait)
	number("ready_minutes", &r.Ready)
	number("weeks", &r.Weeks)
	number("try_weeks", &r.Try)
	if err != nil || !changed {
		return nil, err
	}
	return &r, nil
}

func reply(w http.ResponseWriter, r *http.Request, out any, err error) {
	status := 200
	var n *No
	if errors.As(err, &n) {
		status, out = n.Status, map[string]string{"code": n.Code, "message": n.Text}
	} else if err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Error("request", "path", r.URL.Path, "error", err)
		}
		status, out = 500, map[string]string{"code": "internal", "message": "Something went wrong here."}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(out)
}
