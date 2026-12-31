package book

import (
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"loadedmile/response/door"
	"loadedmile/response/rule"
)

//go:embed web
var web embed.FS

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
		if a := q(r, "agency_id"); door.Program(r.Context()) || a != "" && door.Person(r.Context(), a, "dispatch.look", "dispatch.work") {
			return nil
		}
		return refused
	}
	work := func(r *http.Request, agency string) error {
		if agency != "" && door.Person(r.Context(), agency, "dispatch.work") {
			return nil
		}
		return refused
	}

	on("GET /v1/contracts", func(r *http.Request) (any, error) {
		type contract struct {
			*rule.Contract
			Lines []string `json:"line_names"`
			Now   string   `json:"period_now"`
		}
		type agency struct {
			ID        string     `json:"agency_id"`
			Name      string     `json:"name"`
			Contracts []contract `json:"contracts"`
			Work      bool       `json:"may_work"`
			Link      *Link      `json:"dispatch"`
		}
		out := []agency{}
		for _, a := range b.Set.Agencies {
			if !door.Program(r.Context()) && !door.Person(r.Context(), a.AgencyID, "dispatch.look", "dispatch.work") {
				continue
			}
			x := agency{ID: a.AgencyID, Name: a.Name, Contracts: []contract{}, Work: work(r, a.AgencyID) == nil, Link: b.Link(a.AgencyID)}
			for _, c := range a.Contracts {
				k := contract{Contract: c, Now: c.PeriodOf(b.Now())}
				for i := range c.Limits {
					k.Lines = append(k.Lines, c.Line(i))
				}
				x.Contracts = append(x.Contracts, k)
			}
			out = append(out, x)
		}
		you := ""
		if door.Signed(r.Context()) {
			you = door.Name(r.Context(), "")
		}
		return map[string]any{"agencies": out, "you": you}, nil
	})
	on("GET /v1/period", func(r *http.Request) (any, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		return b.Month(r.Context(), q(r, "agency_id"), q(r, "contract_id"), q(r, "period"))
	})
	on("GET /v1/calls", func(r *http.Request) (any, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		line, err := strconv.Atoi(q(r, "line"))
		if err != nil {
			line = -1
		}
		list, err := b.Calls(r.Context(), q(r, "agency_id"), q(r, "contract_id"), q(r, "period"), q(r, "state"), line)
		return map[string]any{"calls": list}, err
	})
	on("GET /v1/calls/{id}", func(r *http.Request) (any, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		return b.Life(r.Context(), q(r, "agency_id"), q(r, "contract_id"), r.PathValue("id"))
	})
	mux.HandleFunc("POST /v1/calls", func(w http.ResponseWriter, r *http.Request) {
		if err := work(r, q(r, "agency_id")); err != nil {
			reply(w, r, nil, err)
			return
		}
		if r.Header.Get("X-File-Name") == "" { // a page on another site cannot send this header
			reply(w, r, nil, no(400, "missing", "Name the file in the header X-File-Name."))
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 40<<20))
		if err != nil {
			reply(w, r, nil, no(413, "too_big", "The file is larger than 40 MB."))
			return
		}
		name, err := url.PathUnescape(r.Header.Get("X-File-Name"))
		if err != nil {
			name = r.Header.Get("X-File-Name")
		}
		out, err := b.TakeFile(r.Context(), q(r, "agency_id"), q(r, "contract_id"), door.Name(r.Context(), q(r, "by")), name, raw)
		reply(w, r, out, err)
	})
	on("POST /v1/corrections", func(r *http.Request) (any, error) {
		in, err := body[Fix](r)
		if err != nil {
			return nil, err
		}
		if err := work(r, in.AgencyID); err != nil {
			return nil, err
		}
		in.By = door.Name(r.Context(), in.By)
		return map[string]bool{"ok": true}, b.Correct(r.Context(), in)
	})
	on("POST /v1/exemptions", func(r *http.Request) (any, error) {
		in, err := body[Plea](r)
		if err != nil {
			return nil, err
		}
		if err := work(r, in.AgencyID); err != nil {
			return nil, err
		}
		in.By = door.Name(r.Context(), in.By)
		id, err := b.Ask(r.Context(), in)
		return map[string]string{"exemption_id": id}, err
	})
	on("POST /v1/exemptions/{id}/answer", func(r *http.Request) (any, error) {
		in, err := body[Word](r)
		if err != nil {
			return nil, err
		}
		if err := work(r, in.AgencyID); err != nil {
			return nil, err
		}
		in.By = door.Name(r.Context(), in.By)
		return map[string]bool{"ok": true}, b.Answer(r.Context(), r.PathValue("id"), in)
	})
	type making struct {
		MessageID  string `json:"message_id"`
		AgencyID   string `json:"agency_id"`
		ContractID string `json:"contract_id"`
		Period     string `json:"period"`
		By         string `json:"by"`
		Note       string `json:"note"`
		How        string `json:"how"`
	}
	on("POST /v1/reports", func(r *http.Request) (any, error) {
		in, err := body[making](r)
		if err != nil {
			return nil, err
		}
		if err := work(r, in.AgencyID); err != nil {
			return nil, err
		}
		return b.Close(r.Context(), in.MessageID, in.AgencyID, in.ContractID, in.Period, door.Name(r.Context(), in.By), in.Note)
	})
	on("POST /v1/reports/{id}/sent", func(r *http.Request) (any, error) {
		in, err := body[making](r)
		if err != nil {
			return nil, err
		}
		if err := work(r, in.AgencyID); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, b.Sent(r.Context(), in.AgencyID, in.ContractID, r.PathValue("id"), door.Name(r.Context(), in.By), in.How)
	})
	mux.HandleFunc("GET /v1/reports/{id}/{kind}", func(w http.ResponseWriter, r *http.Request) {
		if err := look(r); err != nil {
			reply(w, r, nil, err)
			return
		}
		kind := r.PathValue("kind")
		raw, name, err := b.File(r.Context(), q(r, "agency_id"), q(r, "contract_id"), r.PathValue("id"), kind)
		if err != nil {
			reply(w, r, nil, err)
			return
		}
		w.Header().Set("Content-Type", map[string]string{"pdf": "application/pdf", "csv": "text/csv; charset=utf-8", "json": "application/json"}[kind])
		w.Header().Set("Content-Disposition", `inline; filename="`+name+`"`)
		w.Write(raw)
	})
	on("GET /healthz", func(r *http.Request) (any, error) {
		var n int
		return map[string]bool{"ok": true}, b.DB.QueryRow(r.Context(), `SELECT count(*) FROM reports`).Scan(&n)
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
