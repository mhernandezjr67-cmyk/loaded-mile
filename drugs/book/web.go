package book

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"

	"loadedmile/drugs/door"
)

//go:embed web
var web embed.FS

// What a person needs at the sign-in: to look, to handle drugs, and to receive, send away, take out records and settle
// what is missing.
const (
	look   = "trips.look"
	handle = "trips.work"
	manage = "people.manage"
)

var byManager = map[string]bool{"receive": true, "send": true, "finding": true, "void": true}

// Handler serves the JSON interface and one page. It answers only requests made to this computer by its own name.
func (b *Book) Handler() http.Handler {
	mux := http.NewServeMux()
	on := func(route string, f func(r *http.Request) (any, error)) {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			out, err := f(r)
			reply(w, r, out, err)
		})
	}
	refused := no(403, "not_allowed", "You are not allowed to do this here.")
	may := func(r *http.Request, agency string, what ...string) bool {
		return agency != "" && (door.Program(r.Context()) || door.Person(r.Context(), agency, what...))
	}
	reading := func(route string, f func(r *http.Request, agency string) (any, error)) {
		on(route, func(r *http.Request) (any, error) {
			agency := r.URL.Query().Get("agency_id")
			if !may(r, agency, look, handle, manage) {
				return nil, refused
			}
			return f(r, agency)
		})
	}

	on("POST /v1/records", func(r *http.Request) (any, error) {
		in, err := body[Record](r)
		if err != nil {
			return nil, err
		}
		need := []string{handle, manage}
		if byManager[in.Type] && !(in.Type == "receive" && in.Outside != nil && in.Outside.Kind == "hospital") { // a crew restocks at a hospital
			need = []string{manage}
		}
		if !may(r, in.AgencyID, need...) {
			return nil, refused
		}
		if door.Signed(r.Context()) { // who signed in is who did it, whatever the page says
			a := b.Set.agency(in.AgencyID)
			var me *Person
			if a != nil {
				me = find(a.People, func(p *Person) bool { return p.AccessID != "" && p.AccessID == door.UserID(r.Context()) })
			}
			if me == nil {
				return nil, no(403, "not_in_the_list", "You are not in this agency's list of people who handle drugs.")
			}
			in.By = me.PersonID
		}
		return b.Take(r.Context(), in)
	})
	reading("GET /v1/stock", func(r *http.Request, agency string) (any, error) {
		list, err := b.Stock(r.Context(), agency)
		return map[string]any{"stock": list}, err
	})
	reading("GET /v1/vials/{id}", func(r *http.Request, agency string) (any, error) {
		return b.Life(r.Context(), agency, r.PathValue("id"))
	})
	reading("GET /v1/questions", func(r *http.Request, agency string) (any, error) {
		var out []Question
		err := b.do(r.Context(), agency, func(t *tx) (err error) { out, err = t.open(""); return })
		return map[string]any{"questions": out}, err
	})
	on("POST /v1/questions/{id}/close", func(r *http.Request) (any, error) {
		in, err := body[struct {
			AgencyID string `json:"agency_id"`
			By       string `json:"by"`
			Note     string `json:"note"`
		}](r)
		if err != nil {
			return nil, err
		}
		if !door.Person(r.Context(), in.AgencyID, manage) {
			return nil, refused
		}
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		return map[string]bool{"closed": true}, b.Close(r.Context(), in.AgencyID, id, door.Name(r.Context(), in.By), in.Note)
	})
	on("GET /v1/people", func(r *http.Request) (any, error) {
		q := r.URL.Query()
		if !may(r, q.Get("agency_id"), manage) {
			return nil, refused
		}
		list, err := b.Hands(r.Context(), q.Get("agency_id"), q.Get("from"), q.Get("to"))
		return map[string]any{"people": list}, err
	})

	// For an inspector.
	mux.HandleFunc("GET /v1/inspection", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if !may(r, q.Get("agency_id"), manage) {
			reply(w, r, nil, refused)
			return
		}
		rec, err := b.Records(r.Context(), q.Get("agency_id"), q.Get("place_id"), q.Get("from"), q.Get("to"))
		if err != nil {
			reply(w, r, nil, err)
			return
		}
		name := "drug-records_" + q.Get("place_id") + "_" + rec.From + "_" + rec.To
		switch q.Get("format") {
		case "pdf":
			raw, err := rec.PDF(b.Now().In(b.Set.agency(q.Get("agency_id")).zone))
			send(w, r, "application/pdf", name+".pdf", raw, err)
		case "csv":
			for _, t := range rec.Tables {
				if t.Key == q.Get("table") {
					send(w, r, "text/csv; charset=utf-8", name+"_"+t.Key+".csv", t.CSV(), nil)
					return
				}
			}
			reply(w, r, nil, no(400, "bad_table", "table is doses, received, moved, sent, missing or taken_out."))
		default:
			reply(w, r, rec, nil)
		}
	})
	on("GET /v1/inventories", func(r *http.Request) (any, error) {
		agency := r.URL.Query().Get("agency_id")
		if !may(r, agency, manage) {
			return nil, refused
		}
		list, err := b.Inventories(r.Context(), agency)
		return map[string]any{"inventories": list}, err
	})
	on("POST /v1/inventories", func(r *http.Request) (any, error) {
		in, err := body[struct {
			AgencyID string `json:"agency_id"`
			Date     string `json:"date"`
			Hour     string `json:"hour"`
			By       string `json:"by"`
		}](r)
		if err != nil {
			return nil, err
		}
		if !door.Person(r.Context(), in.AgencyID, manage) {
			return nil, refused
		}
		return b.TakeInventory(r.Context(), in.AgencyID, in.Date, in.Hour, door.Name(r.Context(), in.By))
	})
	mux.HandleFunc("GET /v1/inventories/{date}/document", func(w http.ResponseWriter, r *http.Request) {
		agency := r.URL.Query().Get("agency_id")
		if !may(r, agency, manage) {
			reply(w, r, nil, refused)
			return
		}
		list, err := b.Inventories(r.Context(), agency)
		if err != nil {
			reply(w, r, nil, err)
			return
		}
		for _, v := range list {
			if v.Date == r.PathValue("date") {
				raw, err := v.PDF(b.Set.agency(agency))
				send(w, r, "application/pdf", "drug-inventory_"+v.Date+".pdf", raw, err)
				return
			}
		}
		reply(w, r, nil, no(404, "not_found", "There is no inventory of that day."))
	})

	on("GET /v1/agencies", func(r *http.Request) (any, error) {
		type agency struct {
			ID     string   `json:"agency_id"`
			Name   string   `json:"name"`
			Manage bool     `json:"may_manage"`
			Work   bool     `json:"may_handle"`
			Me     string   `json:"you"`
			Places []Place  `json:"places"`
			People []Person `json:"people"`
			Items  []Item   `json:"items"`
		}
		out := []agency{}
		for _, a := range b.Set.Agencies {
			if !may(r, a.AgencyID, look, handle, manage) {
				continue
			}
			x := agency{a.AgencyID, a.Name, may(r, a.AgencyID, manage), may(r, a.AgencyID, handle, manage), "", a.Places, a.People, a.Items}
			if p := find(a.People, func(p *Person) bool { return p.AccessID != "" && p.AccessID == door.UserID(r.Context()) }); p != nil {
				x.Me = p.PersonID
			}
			out = append(out, x)
		}
		return map[string]any{"agencies": out, "signed": door.Signed(r.Context()), "trial": b.Quiet, "charts": b.Set.Charting != ""}, nil
	})
	on("GET /healthz", func(r *http.Request) (any, error) {
		var n int
		return map[string]bool{"ok": true}, b.DB.QueryRow(r.Context(), `SELECT count(*) FROM questions WHERE closed_at IS NULL`).Scan(&n)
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
		if err := badText(r, 32<<20); errors.Is(err, errBadText) {
			reply(w, r, nil, no(400, "bad_text", "%s", err))
			return
		}
		inside.ServeHTTP(w, r)
	})
}

func send(w http.ResponseWriter, r *http.Request, kind, name string, raw []byte, err error) {
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Disposition", `inline; filename="`+name+`"`)
	w.Write(raw)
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
