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
	"slices"
	"strconv"
	"strings"

	"loadedmile/gateway/door"
)

//go:embed web
var web embed.FS

// Handler serves the three addresses the app part calls, the rest of the JSON interface and one page.
// It answers only requests made to this computer by its own name. Who may do what is in the door package.
func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	on := func(route string, f func(r *http.Request) (any, error)) {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			out, err := f(r)
			reply(w, r, out, err)
		})
	}
	ok := func(err error) (any, error) { return map[string]bool{"ok": true}, err }
	refused := no(403, "not_allowed", "You are not allowed to do this here.")
	const mail, mailWork, bills, billsWork = "mail.look", "mail.work", "bills.look", "bills.work"

	// What the app part calls.
	mux.HandleFunc("POST /eligibility", h.passOn)
	on("GET /bank/deposits", func(r *http.Request) (any, error) {
		if !door.Program(r.Context()) {
			return nil, refused
		}
		after, err := number(r, "after")
		if err != nil {
			return nil, err
		}
		list, err := h.Deposits(r.Context(), r.URL.Query().Get("agency_id"), after)
		return map[string]any{"deposits": list}, err
	})
	on("POST /letters", func(r *http.Request) (any, error) {
		if !door.Program(r.Context()) {
			return nil, refused
		}
		l, err := body[Letter](r)
		if err != nil {
			return nil, err
		}
		return map[string]bool{"received": true}, h.TakeLetter(r.Context(), l)
	})

	// The bank.
	on("GET /bank/files", func(r *http.Request) (any, error) { // a file can hold the accounts of several agencies
		if !door.Person(r.Context(), "", bills) {
			return map[string]any{"files": []BankFile{}}, nil
		}
		list, err := h.BankFiles(r.Context())
		return map[string]any{"files": list}, err
	})
	mux.HandleFunc("POST /bank/files", func(w http.ResponseWriter, r *http.Request) {
		if !door.Person(r.Context(), "", billsWork) {
			reply(w, r, nil, refused)
			return
		}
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
		if !door.Person(r.Context(), r.URL.Query().Get("agency_id"), mail) {
			return nil, refused
		}
		list, err := h.Letters(r.Context(), r.URL.Query().Get("agency_id"), r.URL.Query().Get("status"))
		return map[string]any{"letters": list}, err
	})
	on("GET /letters/{id}", func(r *http.Request) (any, error) {
		if !door.Person(r.Context(), r.URL.Query().Get("agency_id"), mail) {
			return nil, refused
		}
		v, _, err := h.OneLetter(r.Context(), r.URL.Query().Get("agency_id"), r.PathValue("id"))
		return v, err
	})
	mux.HandleFunc("GET /letters/{id}/document", func(w http.ResponseWriter, r *http.Request) {
		if !door.Person(r.Context(), r.URL.Query().Get("agency_id"), mail) {
			reply(w, r, nil, refused)
			return
		}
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
		if !door.Person(r.Context(), in.AgencyID, mailWork) {
			return nil, refused
		}
		return ok(h.Resolve(r.Context(), in.AgencyID, r.PathValue("id"), door.Name(r.Context(), in.By), in.Action, in.Note, in.Fax, in.Mail))
	})

	// What waits for a person.
	on("GET /questions", func(r *http.Request) (any, error) {
		agency := r.URL.Query().Get("agency_id")
		letters, money := door.Person(r.Context(), agency, mail), door.Person(r.Context(), agency, bills)
		if !letters && !money {
			if agency == "" { // the page asks for these too, and most people have none
				return map[string]any{"questions": []Question{}}, nil
			}
			return nil, refused
		}
		list, err := h.Questions(r.Context(), agency)
		list = slices.DeleteFunc(list, func(q Question) bool { return q.Kind == "letter" && !letters || q.Kind == "bank" && !money })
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
		if !door.Person(r.Context(), in.AgencyID, billsWork) {
			return nil, refused
		}
		return ok(h.CloseQuestion(r.Context(), in.AgencyID, id, door.Name(r.Context(), in.By), in.Note))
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
			if !door.Person(r.Context(), a.AgencyID, mail, bills) {
				continue
			}
			x := agency{a.AgencyID, a.Name, []payer{}}
			for _, p := range a.Payers {
				x.Payers = append(x.Payers, payer{p.OfficeAllyID, p.Name})
			}
			out = append(out, x)
		}
		return map[string]any{"agencies": out, "connected": map[string]bool{"coverage": h.Set.Coverage != "", "mail_and_fax": h.Set.Carrier != "", "papers": h.Set.Packets != ""}, "trial": h.Quiet, "you": signed(r)}, nil
	})
	on("GET /healthz", func(r *http.Request) (any, error) {
		var n int
		return map[string]bool{"ok": true}, h.DB.QueryRow(r.Context(), `SELECT count(*) FROM questions WHERE closed_at IS NULL`).Scan(&n)
	})
	files, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(files))
	inside := h.Door.Guard([]string{"/healthz"}, mux)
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

// signed is the name from the sign-in, or empty when people type it.
func signed(r *http.Request) string {
	if door.Signed(r.Context()) {
		return door.Name(r.Context(), "")
	}
	return ""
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

// passOn hands a coverage question to the coverage part and its answer back, word for word.
func (h *Hub) passOn(w http.ResponseWriter, r *http.Request) {
	if !door.Program(r.Context()) {
		reply(w, r, nil, no(403, "not_allowed", "Only the billing program asks this."))
		return
	}
	if h.Set.Coverage == "" || h.Quiet {
		reply(w, r, nil, no(503, "not_connected", "The coverage part is not connected yet."))
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		reply(w, r, nil, no(415, "not_json", "Send JSON."))
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), "POST", strings.TrimSuffix(h.Set.Coverage, "/")+"/eligibility", http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		reply(w, r, nil, err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		reply(w, r, nil, no(503, "try_later", "The coverage part did not answer."))
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil { // half an answer must never look like "no coverage"
		reply(w, r, nil, no(503, "try_later", "The coverage part stopped in the middle of its answer."))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	w.Write(raw)
}
