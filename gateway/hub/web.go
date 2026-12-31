package hub

import (
	"embed"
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

// Handler serves the three addresses the app part calls, the rest of the JSON interface and one page.
// There is no sign-in yet, so it answers only requests made to this computer by its own name.
func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	on := func(route string, f func(r *http.Request) (any, error)) {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			out, err := f(r)
			reply(w, r, out, err)
		})
	}
	ok := func(err error) (any, error) { return map[string]bool{"ok": true}, err }

	// What the app part calls.
	on("POST /eligibility", func(r *http.Request) (any, error) {
		q, err := body[CoverageQuestion](r)
		if err != nil {
			return nil, err
		}
		return h.Check(r.Context(), q)
	})
	on("GET /bank/deposits", func(r *http.Request) (any, error) {
		after, err := number(r, "after")
		if err != nil {
			return nil, err
		}
		list, err := h.Deposits(r.Context(), r.URL.Query().Get("agency_id"), after)
		return map[string]any{"deposits": list}, err
	})
	on("POST /letters", func(r *http.Request) (any, error) {
		l, err := body[Letter](r)
		if err != nil {
			return nil, err
		}
		return map[string]bool{"received": true}, h.TakeLetter(r.Context(), l)
	})

	// Coverage.
	on("GET /eligibility/changes", func(r *http.Request) (any, error) {
		after, err := number(r, "after")
		if err != nil {
			return nil, err
		}
		list, err := h.Changes(r.Context(), r.URL.Query().Get("agency_id"), after)
		return map[string]any{"changes": list}, err
	})
	on("POST /eligibility/decisions", func(r *http.Request) (any, error) {
		in, err := body[struct {
			AgencyID string  `json:"agency_id"`
			TripID   string  `json:"trip_id"`
			By       string  `json:"by"`
			Note     string  `json:"note"`
			Covers   []Cover `json:"covers"`
		}](r)
		if err != nil {
			return nil, err
		}
		return ok(h.Decide(r.Context(), in.AgencyID, in.TripID, in.By, in.Note, in.Covers))
	})
	on("POST /authorizations", func(r *http.Request) (any, error) {
		in, err := body[struct {
			AgencyID string `json:"agency_id"`
			TripID   string `json:"trip_id"`
			PayerID  string `json:"office_ally_payer_id"`
			By       string `json:"by"`
			Approval
		}](r)
		if err != nil {
			return nil, err
		}
		return ok(h.Approve(r.Context(), in.AgencyID, in.TripID, in.PayerID, in.By, in.Approval))
	})

	// The bank.
	on("GET /bank/files", func(r *http.Request) (any, error) {
		list, err := h.BankFiles(r.Context())
		return map[string]any{"files": list}, err
	})
	mux.HandleFunc("POST /bank/files", func(w http.ResponseWriter, r *http.Request) {
		name := r.Header.Get("X-File-Name") // a browser on another site cannot send this header
		if name == "" {
			reply(w, r, nil, no(400, "missing", "Name the file in the header X-File-Name."))
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<20))
		if err != nil {
			reply(w, r, nil, no(413, "too_big", "The file is larger than 64 MB."))
			return
		}
		out, err := h.LoadBank(r.Context(), name, raw, r.URL.Query().Get("account"))
		reply(w, r, out, err)
	})

	// Letters.
	on("GET /letters", func(r *http.Request) (any, error) {
		list, err := h.Letters(r.Context(), r.URL.Query().Get("agency_id"), r.URL.Query().Get("status"))
		return map[string]any{"letters": list}, err
	})
	on("GET /letters/{id}", func(r *http.Request) (any, error) {
		v, _, err := h.OneLetter(r.Context(), r.URL.Query().Get("agency_id"), r.PathValue("id"))
		return v, err
	})
	mux.HandleFunc("GET /letters/{id}/document", func(w http.ResponseWriter, r *http.Request) {
		_, doc, err := h.OneLetter(r.Context(), r.URL.Query().Get("agency_id"), r.PathValue("id"))
		if err == nil && len(doc) == 0 {
			err = no(404, "not_printed", "This letter has not been printed yet.")
		}
		if err != nil {
			reply(w, r, nil, err)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Write(doc)
	})
	on("POST /letters/{id}/resolve", func(r *http.Request) (any, error) {
		in, err := body[struct {
			AgencyID string   `json:"agency_id"`
			By       string   `json:"by"`
			Action   string   `json:"action"`
			Note     string   `json:"note"`
			Fax      string   `json:"fax"`
			Mail     []string `json:"mail"`
		}](r)
		if err != nil {
			return nil, err
		}
		return ok(h.Resolve(r.Context(), in.AgencyID, r.PathValue("id"), in.By, in.Action, in.Note, in.Fax, in.Mail))
	})

	// What waits for a person.
	on("GET /questions", func(r *http.Request) (any, error) {
		list, err := h.Questions(r.Context(), r.URL.Query().Get("agency_id"))
		return map[string]any{"questions": list}, err
	})
	on("POST /questions/{id}/close", func(r *http.Request) (any, error) {
		in, err := body[struct {
			AgencyID string `json:"agency_id"`
			By       string `json:"by"`
			Note     string `json:"note"`
		}](r)
		if err != nil {
			return nil, err
		}
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		return ok(h.CloseQuestion(r.Context(), in.AgencyID, id, in.By, in.Note))
	})
	on("GET /agencies", func(r *http.Request) (any, error) {
		type payer struct {
			ID   string `json:"office_ally_payer_id"`
			Name string `json:"name"`
		}
		type agency struct {
			ID     string  `json:"agency_id"`
			Name   string  `json:"name"`
			Payers []payer `json:"payers"`
		}
		out := []agency{}
		for _, a := range h.Set.Agencies {
			x := agency{a.AgencyID, a.Name, []payer{}}
			for _, p := range a.Payers {
				x.Payers = append(x.Payers, payer{p.OfficeAllyID, p.Name})
			}
			out = append(out, x)
		}
		return map[string]any{"agencies": out, "connected": map[string]bool{"payers": len(h.Set.Routes) > 0, "mail_and_fax": h.Set.Carrier != ""}, "trial": h.Quiet}, nil
	})
	on("GET /healthz", func(r *http.Request) (any, error) {
		var n int
		return map[string]bool{"ok": true}, h.DB.QueryRow(r.Context(), `SELECT count(*) FROM questions WHERE closed_at IS NULL`).Scan(&n)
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

func number(r *http.Request, name string) (int64, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, no(400, "bad_number", "%s must be a whole number.", name)
	}
	return n, nil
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
