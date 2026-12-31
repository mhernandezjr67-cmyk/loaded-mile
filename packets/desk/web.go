package desk

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
)

//go:embed web
var web embed.FS

// Handler serves the JSON interface and one page. There is no sign-in yet, so it answers only on this computer.
func (d *Desk) Handler() http.Handler {
	mux := http.NewServeMux()
	on := func(route string, f func(r *http.Request) (any, error)) {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			out, err := f(r)
			reply(w, r, out, err)
		})
	}
	pdf := func(route string, f func(r *http.Request) ([]byte, error)) {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			raw, err := f(r)
			if err != nil {
				reply(w, r, nil, err)
				return
			}
			w.Header().Set("Content-Type", "application/pdf")
			w.Write(raw)
		})
	}
	q := func(r *http.Request, k string) string { return r.URL.Query().Get(k) }

	// What the gateway calls before a letter leaves.
	on("POST /enclosures", func(r *http.Request) (any, error) {
		l, err := body[Letter](r)
		if err != nil {
			return nil, err
		}
		p, raw, err := d.Enclose(r.Context(), l)
		if err != nil {
			return nil, err
		}
		if p.Status == "waiting" {
			return nil, no(422, "papers_missing", "%s", p.Need())
		}
		return map[string]any{"packet_id": p.PacketID, "pages": p.Pages, "sha256": p.SHA256, "items": p.Items, "pdf": base64.StdEncoding.EncodeToString(raw)}, nil
	})

	on("GET /packets", func(r *http.Request) (any, error) {
		list, err := d.List(r.Context(), q(r, "agency_id"), q(r, "status"))
		return map[string]any{"packets": list}, err
	})
	on("GET /packets/{letter_id}", func(r *http.Request) (any, error) {
		p, _, err := d.Get(r.Context(), q(r, "agency_id"), r.PathValue("letter_id"))
		return p, err
	})
	pdf("GET /packets/{letter_id}/document", func(r *http.Request) ([]byte, error) {
		p, raw, err := d.Get(r.Context(), q(r, "agency_id"), r.PathValue("letter_id"))
		if err == nil && p.Status != "ready" {
			err = no(404, "not_ready", "The papers of this letter are not bound.")
		}
		return raw, err
	})
	on("POST /packets/{letter_id}/decide", func(r *http.Request) (any, error) {
		in, err := body[struct {
			AgencyID string   `json:"agency_id"`
			By       string   `json:"by"`
			Action   string   `json:"action"`
			Doubt    string   `json:"doubt_id"`
			TripID   string   `json:"trip_id"`
			Kinds    []string `json:"kinds"`
			Note     string   `json:"note"`
		}](r)
		if err != nil {
			return nil, err
		}
		return d.Decide(r.Context(), in.AgencyID, r.PathValue("letter_id"), in.By, in.Action, in.Doubt, in.TripID, in.Kinds, in.Note)
	})
	on("POST /records", func(r *http.Request) (any, error) {
		in, err := body[Answer](r)
		if err != nil {
			return nil, err
		}
		id, err := d.Send(r.Context(), in)
		return map[string]string{"letter_id": id}, err
	})

	on("GET /documents", func(r *http.Request) (any, error) {
		list, err := d.Docs(r.Context(), q(r, "agency_id"), q(r, "trip_id"))
		return map[string]any{"documents": list}, err
	})
	pdf("GET /documents/{id}/file", func(r *http.Request) ([]byte, error) {
		return d.DocFile(r.Context(), q(r, "agency_id"), r.PathValue("id"))
	})
	mux.HandleFunc("POST /documents", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-File-Name") == "" { // a page on another site cannot send this header
			reply(w, r, nil, no(400, "missing", "Name the file in the header X-File-Name."))
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 40<<20))
		if err != nil {
			reply(w, r, nil, no(413, "too_big", "The file is larger than 40 MB."))
			return
		}
		out, err := d.Add(r.Context(), Doc{AgencyID: q(r, "agency_id"), TripID: q(r, "trip_id"), Kind: q(r, "kind"), Reference: q(r, "reference"), Title: q(r, "title"), Date: q(r, "date"), Signer: q(r, "signer"), AddedBy: q(r, "by"), FileName: r.Header.Get("X-File-Name")}, raw)
		reply(w, r, out, err)
	})
	on("POST /documents/{id}/remove", func(r *http.Request) (any, error) {
		in, err := body[struct {
			AgencyID string `json:"agency_id"`
			By       string `json:"by"`
			Why      string `json:"why"`
		}](r)
		if err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, d.Remove(r.Context(), in.AgencyID, r.PathValue("id"), in.By, in.Why)
	})
	pdf("GET /print/{kind}", func(r *http.Request) ([]byte, error) {
		return d.Print(r.Context(), q(r, "agency_id"), q(r, "trip_id"), r.PathValue("kind"))
	})
	on("GET /releases", func(r *http.Request) (any, error) {
		after, err := strconv.ParseInt(or(q(r, "after"), "0"), 10, 64)
		if err != nil {
			return nil, no(400, "bad_number", "after must be a whole number.")
		}
		list, err := d.Releases(r.Context(), q(r, "agency_id"), q(r, "trip_id"), after)
		return map[string]any{"releases": list}, err
	})
	on("GET /agencies", func(r *http.Request) (any, error) {
		type agency struct {
			ID   string `json:"agency_id"`
			Name string `json:"name"`
		}
		out := []agency{}
		for _, a := range d.Set.Agencies {
			out = append(out, agency{a.AgencyID, a.Name})
		}
		return map[string]any{"agencies": out, "kinds": kinds, "printable": Printable, "connected": map[string]bool{"charting": d.Set.Charting != "", "dispatch": d.Set.Dispatch != "", "gateway": d.Set.Gateway != ""}}, nil
	})
	on("GET /healthz", func(r *http.Request) (any, error) {
		var n int
		return map[string]bool{"ok": true}, d.DB.QueryRow(r.Context(), `SELECT count(*) FROM packets WHERE status='waiting'`).Scan(&n)
	})
	files, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(files))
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
		mux.ServeHTTP(w, r)
	})
}

// Need says in one breath what a letter still waits for.
func (p *Packet) Need() string {
	var out []string
	for _, m := range p.Missing {
		if m.Kind == "" {
			out = append(out, m.Why)
			continue
		}
		out = append(out, "The letter promises the "+words(m.Kind)+". "+m.Why)
	}
	if n := len(p.Doubts); n == 1 {
		out = append(out, "One thing has to be compared by a person.")
	} else if n > 1 {
		out = append(out, strconv.Itoa(n)+" things have to be compared by a person.")
	}
	return strings.Join(out, " ")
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
	switch {
	case errors.As(err, &n):
		status, out = n.Status, map[string]string{"code": n.Code, "message": n.Text}
	case errors.Is(err, ErrLater):
		status, out = 503, map[string]string{"code": "try_later", "message": "The chart or the dispatch record cannot be reached right now. Nothing was decided."}
	case err != nil:
		slog.Error("request", "path", r.URL.Path, "error", err)
		status, out = 500, map[string]string{"code": "internal", "message": "Something went wrong here. Nothing was changed."}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(out)
}
