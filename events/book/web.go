package book

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"loadedmile/events/deal"
	"loadedmile/events/door"
)

//go:embed web
var web embed.FS

var looking = []string{"dispatch.look", "dispatch.work", "bills.look", "bills.work"}

// Handler serves the JSON interface and one page. It answers only requests made to this computer by its own name.
func (b *Book) Handler() http.Handler {
	mux := http.NewServeMux()
	on := func(route string, f func(r *http.Request) (any, error)) {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			out, err := f(r)
			reply(w, r, out, err)
		})
	}
	q := func(r *http.Request, k string) string { return r.URL.Query().Get(k) }
	refused := no(403, "not_allowed", "You are not allowed to do this here.")
	look := func(r *http.Request) error {
		if a := q(r, "agency_id"); door.Program(r.Context()) || a != "" && door.Person(r.Context(), a, looking...) {
			return nil
		}
		return refused
	}

	on("GET /v1/agencies", func(r *http.Request) (any, error) {
		type agency struct {
			ID       string       `json:"agency_id"`
			Name     string       `json:"name"`
			Prices   []deal.Price `json:"prices"`
			Guides   []deal.Guide `json:"guides"`
			Terms    deal.Terms   `json:"terms"`
			Zone     string       `json:"time_zone"`
			Work     bool         `json:"may_work"`
			Money    bool         `json:"may_bill"`
			Dispatch bool         `json:"dispatch"`
		}
		out := []agency{}
		for _, a := range b.Set.Agencies {
			if door.Program(r.Context()) || door.Person(r.Context(), a.AgencyID, looking...) {
				out = append(out, agency{a.AgencyID, a.Name, a.Prices, a.Guides, a.Terms, a.TimeZone, door.Person(r.Context(), a.AgencyID, "dispatch.work"), door.Person(r.Context(), a.AgencyID, "bills.work"), b.Set.Dispatch != ""})
			}
		}
		you := ""
		if door.Signed(r.Context()) {
			you = door.Name(r.Context(), "")
		}
		return map[string]any{"agencies": out, "you": you}, nil
	})
	on("GET /v1/events", func(r *http.Request) (any, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		list, err := b.List(r.Context(), q(r, "agency_id"), q(r, "all") == "yes")
		return map[string]any{"events": list}, err
	})
	on("GET /v1/events/{id}", func(r *http.Request) (any, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		return b.Get(r.Context(), q(r, "agency_id"), r.PathValue("id"))
	})
	on("GET /v1/dispatch", func(r *http.Request) (any, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		return b.Choices(r.Context(), q(r, "agency_id"))
	})
	on("POST /v1/orders", func(r *http.Request) (any, error) {
		in, err := body[Order](r)
		if err != nil {
			return nil, err
		}
		need := "dispatch.work"
		if in.Do == "invoice" || in.Do == "credit" || in.Do == "pay" {
			need = "bills.work"
		}
		if in.AgencyID == "" || !door.Person(r.Context(), in.AgencyID, need) {
			return nil, refused
		}
		in.By = door.Name(r.Context(), in.By)
		return b.Do(r.Context(), in)
	})
	mux.HandleFunc("GET /v1/papers/{number}", func(w http.ResponseWriter, r *http.Request) {
		err := look(r)
		var raw []byte
		if err == nil {
			raw, err = b.PDF(r.Context(), q(r, "agency_id"), r.PathValue("number"))
		}
		if err != nil {
			reply(w, r, nil, err)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `inline; filename="`+r.PathValue("number")+`.pdf"`)
		w.Write(raw)
	})
	on("GET /healthz", func(r *http.Request) (any, error) {
		var n int
		return map[string]bool{"ok": true}, b.DB.QueryRow(r.Context(), `SELECT count(*) FROM events`).Scan(&n)
	})
	files, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(files))
	inside := b.Door.Guard([]string{"/healthz"}, mux)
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
		if err := badText(r, 4<<20); errors.Is(err, errBadText) {
			reply(w, r, nil, no(400, "bad_text", "%s", err))
			return
		}
		inside.ServeHTTP(w, r)
	})
}

func body[T any](r *http.Request) (T, error) {
	var in T
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return in, no(415, "not_json", "Send JSON.")
	}
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return in, no(400, "bad_json", "The message cannot be read: %s", err)
	}
	return in, nil
}

func reply(w http.ResponseWriter, r *http.Request, out any, err error) {
	status := 200
	var n *No
	if errors.As(err, &n) {
		status, out = n.Status, map[string]string{"code": n.Code, "message": n.Text}
	} else if err != nil {
		slog.Error("request", "path", r.URL.Path, "error", err)
		status, out = 500, map[string]string{"code": "internal", "message": "Something went wrong here. Nothing was changed."}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(out)
}
