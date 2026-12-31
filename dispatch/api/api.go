// Package api serves the dispatch JSON API and the browser screen.
package api

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"slices"
	"strings"

	"loadedmile/dispatch/core"
	"loadedmile/dispatch/pass"
)

//go:embed web
var web embed.FS

type handler func(r *http.Request, agency, user string) (any, error)

// Handler wires every route. Alone, it takes the person's word for who they are, in
// X-User-Id. With LM_ACCESS_KEYS it believes only the gate in the access folder.
func Handler(s *core.Service) http.Handler {
	mux := http.NewServeMux()
	door := doorFrom()
	on := func(route string, h handler) {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			user := r.Header.Get("X-User-Id")
			if p := pass.From(r.Context()); p != nil {
				user = p.UserID
				if id := r.PathValue("agency_id"); id != "" && !may(p, route, id) {
					reply(w, r, nil, &core.Problem{Status: 403, Code: "not_allowed", Message: "Your job does not include that at this agency."})
					return
				}
			}
			out, err := h(r, r.PathValue("agency_id"), user)
			if err == nil && r.Method != http.MethodGet && r.PathValue("agency_id") != "" {
				// Let the autopilot react to the change now instead of at its next turn.
				if _, tickErr := s.Tick(context.WithoutCancel(r.Context()), r.PathValue("agency_id")); tickErr != nil {
					log.Print("autopilot after change: ", tickErr)
				}
			}
			reply(w, r, out, err)
		})
	}
	const a = "/api/agencies/{agency_id}"
	on("GET /api/agencies", func(r *http.Request, _, _ string) (any, error) {
		list, err := s.Agencies(r.Context())
		out := map[string]any{"agencies": list}
		if p := pass.From(r.Context()); p != nil {
			out["agencies"] = slices.DeleteFunc(list, func(a core.Agency) bool { return !p.Can(look, a.AgencyID) })
			out["you"] = map[string]string{"user_id": p.UserID, "name": p.Name}
		}
		return out, err
	})
	on("GET "+a+"/setup", func(r *http.Request, id, _ string) (any, error) {
		return s.Setup(r.Context(), id, r.URL.Query().Get("patients") != "no")
	})
	on("GET "+a+"/patients", func(r *http.Request, id, _ string) (any, error) {
		list, err := s.Patients(r.Context(), id, r.URL.Query().Get("q"))
		return map[string]any{"patients": list}, err
	})
	on("GET "+a+"/board", func(r *http.Request, id, _ string) (any, error) {
		return s.Board(r.Context(), id, r.URL.Query().Get("date"))
	})
	on("POST "+a+"/autopilot", func(r *http.Request, id, user string) (any, error) {
		in, err := body[struct {
			On bool `json:"on"`
		}](r)
		if err != nil {
			return nil, err
		}
		return done(s.SetAutopilot(r.Context(), id, user, in.On))
	})
	on("POST "+a+"/openings", func(r *http.Request, id, _ string) (any, error) {
		in, err := body[core.OpeningQuery](r)
		if err != nil {
			return nil, err
		}
		return s.Openings(r.Context(), id, in)
	})
	on("POST "+a+"/trips", func(r *http.Request, id, user string) (any, error) {
		in, err := body[core.Booking](r)
		if err != nil {
			return nil, err
		}
		return s.Book(r.Context(), id, user, in)
	})
	const t = a + "/trips/{trip_id}"
	on("GET "+t, func(r *http.Request, id, _ string) (any, error) {
		return s.Trip(r.Context(), id, r.PathValue("trip_id"))
	})
	on("PATCH "+t, func(r *http.Request, id, user string) (any, error) {
		in, err := body[core.Edit](r)
		if err != nil {
			return nil, err
		}
		return done(s.EditTrip(r.Context(), id, user, r.PathValue("trip_id"), in))
	})
	on("GET "+t+"/suggestions", func(r *http.Request, id, _ string) (any, error) {
		list, err := s.Suggest(r.Context(), id, r.PathValue("trip_id"))
		return map[string]any{"suggestions": list}, err
	})
	on("POST "+t+"/assign", func(r *http.Request, id, user string) (any, error) {
		in, err := body[struct {
			ShiftID string `json:"shift_id"`
		}](r)
		if err != nil {
			return nil, err
		}
		return done(s.Assign(r.Context(), id, user, r.PathValue("trip_id"), in.ShiftID))
	})
	on("POST "+t+"/unassign", func(r *http.Request, id, user string) (any, error) {
		return done(s.Unassign(r.Context(), id, user, r.PathValue("trip_id")))
	})
	on("POST "+t+"/status", func(r *http.Request, id, user string) (any, error) {
		in, err := body[core.Progress](r)
		if err != nil {
			return nil, err
		}
		return done(s.Advance(r.Context(), id, user, r.PathValue("trip_id"), in))
	})
	on("POST "+t+"/ready", func(r *http.Request, id, user string) (any, error) {
		return done(s.Ready(r.Context(), id, user, r.PathValue("trip_id")))
	})
	on("POST "+t+"/cancel", func(r *http.Request, id, user string) (any, error) {
		in, err := body[struct {
			Reason   string `json:"reason"`
			HandedTo string `json:"handed_to"`
		}](r)
		if err != nil {
			return nil, err
		}
		return done(s.Cancel(r.Context(), id, user, r.PathValue("trip_id"), in.Reason, in.HandedTo))
	})
	on("POST "+t+"/claim", func(r *http.Request, id, _ string) (any, error) {
		in, err := body[struct {
			ClaimID string `json:"claim_id"`
		}](r)
		if err != nil {
			return nil, err
		}
		return done(s.SetClaim(r.Context(), id, r.PathValue("trip_id"), in.ClaimID))
	})
	on("GET "+a+"/repeats", func(r *http.Request, id, _ string) (any, error) {
		list, err := s.Repeats(r.Context(), id)
		return map[string]any{"repeats": list}, err
	})
	on("POST "+a+"/repeats", func(r *http.Request, id, user string) (any, error) {
		in, err := body[core.Repeat](r)
		if err != nil {
			return nil, err
		}
		return made("repeat_id")(s.AddRepeat(r.Context(), id, user, in))
	})
	on("POST "+a+"/repeats/{repeat_id}/skip", func(r *http.Request, id, user string) (any, error) {
		in, err := body[dated](r)
		if err != nil {
			return nil, err
		}
		return done(s.SkipRepeat(r.Context(), id, user, r.PathValue("repeat_id"), in.Date, in.Reason))
	})
	on("POST "+a+"/repeats/{repeat_id}/end", func(r *http.Request, id, user string) (any, error) {
		in, err := body[dated](r)
		if err != nil {
			return nil, err
		}
		return done(s.EndRepeat(r.Context(), id, user, r.PathValue("repeat_id"), in.Date, in.Reason))
	})
	on("POST "+a+"/pcs", func(r *http.Request, id, user string) (any, error) {
		in, err := body[core.PCS](r)
		if err != nil {
			return nil, err
		}
		return made("pcs_id")(s.RecordPCS(r.Context(), id, user, in))
	})
	on("POST "+a+"/authorizations", func(r *http.Request, id, user string) (any, error) {
		in, err := body[core.Authorization](r)
		if err != nil {
			return nil, err
		}
		return made("auth_id")(s.RecordAuth(r.Context(), id, user, in))
	})
	on("POST "+a+"/shift-patterns", func(r *http.Request, id, user string) (any, error) {
		in, err := body[core.Pattern](r)
		if err != nil {
			return nil, err
		}
		return made("pattern_id")(s.AddPattern(r.Context(), id, user, in))
	})
	on("POST "+a+"/shift-patterns/{pattern_id}/end", func(r *http.Request, id, user string) (any, error) {
		in, err := body[struct {
			End string `json:"end_date"`
		}](r)
		if err != nil {
			return nil, err
		}
		return done(s.EndPattern(r.Context(), id, user, r.PathValue("pattern_id"), in.End))
	})
	on("POST "+a+"/shifts", func(r *http.Request, id, user string) (any, error) {
		in, err := body[core.NewShift](r)
		if err != nil {
			return nil, err
		}
		return made("shift_id")(s.AddShift(r.Context(), id, user, in))
	})
	on("POST "+a+"/shifts/{shift_id}/drop", func(r *http.Request, id, user string) (any, error) {
		in, err := body[dated](r)
		if err != nil {
			return nil, err
		}
		return s.DropShift(r.Context(), id, user, r.PathValue("shift_id"), in.Reason)
	})
	on("POST "+a+"/shifts/{shift_id}/crew", func(r *http.Request, id, user string) (any, error) {
		in, err := body[struct {
			Off    string `json:"off_staff_id"`
			On     string `json:"on_staff_id"`
			Reason string `json:"reason"`
		}](r)
		if err != nil {
			return nil, err
		}
		return s.ChangeCrew(r.Context(), id, user, r.PathValue("shift_id"), in.Off, in.On, in.Reason)
	})
	on("POST "+a+"/shifts/{shift_id}/vehicle", func(r *http.Request, id, user string) (any, error) {
		in, err := body[struct {
			VehicleID string `json:"vehicle_id"`
		}](r)
		if err != nil {
			return nil, err
		}
		return s.SwapVehicle(r.Context(), id, user, r.PathValue("shift_id"), in.VehicleID)
	})
	on("POST "+a+"/vehicles/{vehicle_id}/status", func(r *http.Request, id, user string) (any, error) {
		in, err := body[core.VehicleStatus](r)
		if err != nil {
			return nil, err
		}
		return s.SetVehicle(r.Context(), id, user, r.PathValue("vehicle_id"), in)
	})
	on("GET "+a+"/billing", func(r *http.Request, id, _ string) (any, error) {
		q := r.URL.Query()
		return s.Billing(r.Context(), id, q.Get("from"), q.Get("to"))
	})
	on("GET "+a+"/staff", func(r *http.Request, id, _ string) (any, error) {
		list, err := s.Staff(r.Context(), id)
		return map[string]any{"agency_id": id, "staff": list}, err
	})
	on("GET "+a+"/shifts", func(r *http.Request, id, _ string) (any, error) {
		q := r.URL.Query()
		list, err := s.Shifts(r.Context(), id, q.Get("from"), q.Get("to"))
		return map[string]any{"agency_id": id, "shifts": list}, err
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		reply(w, r, map[string]bool{"ok": true}, s.DB.Ping(r.Context()))
	})
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		reply(w, r, nil, &core.Problem{Status: 404, Code: "not_found", Message: "No such address or method."})
	})
	files, _ := fs.Sub(web, "web")
	mux.Handle("/", http.FileServerFS(files))
	inner := door.guard(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		// Without passes, a web page elsewhere could give its own name the address of this computer and read the board
		// from the dispatcher's browser. A name is needed for that, so only numbers and localhost are answered.
		if door.gate == nil {
			host, _, err := net.SplitHostPort(r.Host)
			if err != nil {
				host = r.Host
			}
			if host != "localhost" && net.ParseIP(strings.Trim(host, "[]")) == nil {
				reply(w, r, nil, &core.Problem{Status: 403, Code: "wrong_name", Message: "Open this program at its number, such as 127.0.0.1, or as localhost."})
				return
			}
		}
		if err := badText(r, 1<<20); errors.Is(err, errBadText) {
			reply(w, r, nil, &core.Problem{Status: 400, Code: "bad_text", Message: err.Error()})
			return
		}
		inner.ServeHTTP(w, r)
	})
}

type dated struct {
	Date   string `json:"date"`
	Reason string `json:"reason"`
}

func done(err error) (any, error) { return map[string]bool{"ok": err == nil}, err }

func made(key string) func(string, error) (any, error) {
	return func(id string, err error) (any, error) { return map[string]string{key: id}, err }
}

// body reads JSON and refuses unknown fields, so a misspelled field is an error and not silently lost.
func body[T any](r *http.Request) (T, error) {
	var in T
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		if errors.Is(err, io.EOF) {
			return in, &core.Problem{Status: 400, Code: "bad_json", Message: "The request needs a JSON body."}
		}
		return in, &core.Problem{Status: 400, Code: "bad_json", Message: "The request is not valid: " + err.Error()}
	}
	return in, nil
}

func reply(w http.ResponseWriter, r *http.Request, out any, err error) {
	status := http.StatusOK
	var p *core.Problem
	if errors.As(err, &p) {
		status, out = p.Status, map[string]any{"error": p}
	} else if err != nil {
		if !errors.Is(err, context.Canceled) {
			log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
		}
		status, out = 500, map[string]any{"error": core.Problem{Code: "internal", Message: "Something went wrong here. The change was not saved."}}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(out)
}
