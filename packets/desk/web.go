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

	"loadedmile/packets/bundle"
	"loadedmile/packets/door"
	"loadedmile/packets/letter"
)

//go:embed web
var web embed.FS

// Handler serves the JSON interface and one page. It answers only on this computer. Who may do what is in the door package.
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
	refused := no(403, "not_allowed", "You are not allowed to do this here.")
	// look is for reading an agency's papers, by people and by the other parts.
	look := func(r *http.Request) error {
		if door.Program(r.Context()) || door.Person(r.Context(), q(r, "agency_id"), "mail.look") {
			return nil
		}
		return refused
	}
	work := func(r *http.Request, agency string) error {
		if door.Person(r.Context(), agency, "mail.work") {
			return nil
		}
		return refused
	}

	// What the gateway calls before a letter leaves.
	on("POST /enclosures", func(r *http.Request) (any, error) {
		l, err := body[Letter](r)
		if err != nil {
			return nil, err
		}
		if !door.Program(r.Context()) && work(r, l.AgencyID) != nil {
			return nil, refused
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

	// The whole letter, printed, with its papers behind it.
	on("POST /printed", func(r *http.Request) (any, error) {
		in, err := body[struct {
			Letter Letter       `json:"letter"`
			Sheet  letter.Sheet `json:"sheet"`
		}](r)
		if err != nil {
			return nil, err
		}
		if !door.Program(r.Context()) && work(r, in.Letter.AgencyID) != nil {
			return nil, refused
		}
		p, raw, err := d.Enclose(r.Context(), in.Letter)
		if err != nil {
			return nil, err
		}
		if p.Status == "waiting" {
			return nil, no(422, "papers_missing", "%s", p.Need())
		}
		in.Sheet.Papers, in.Sheet.Enclosed = raw, nil
		for _, x := range p.Items {
			in.Sheet.Enclosed = append(in.Sheet.Enclosed, x.Title+", "+x.Date)
		}
		doc, pages, err := in.Sheet.Whole()
		if err != nil {
			return nil, err
		}
		return map[string]any{"packet_id": p.PacketID, "papers": len(p.Items), "pages": pages, "sha256": bundle.Sum(doc), "pdf": base64.StdEncoding.EncodeToString(doc)}, nil
	})

	on("GET /packets", func(r *http.Request) (any, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		list, err := d.List(r.Context(), q(r, "agency_id"), q(r, "status"))
		return map[string]any{"packets": list}, err
	})
	on("GET /packets/{letter_id}", func(r *http.Request) (any, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		p, _, err := d.Get(r.Context(), q(r, "agency_id"), r.PathValue("letter_id"))
		return p, err
	})
	pdf("GET /packets/{letter_id}/document", func(r *http.Request) ([]byte, error) {
		if err := look(r); err != nil {
			return nil, err
		}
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
		if err := work(r, in.AgencyID); err != nil {
			return nil, err
		}
		return d.Decide(r.Context(), in.AgencyID, r.PathValue("letter_id"), door.Name(r.Context(), in.By), in.Action, in.Doubt, in.TripID, in.Kinds, in.Note)
	})
	on("POST /records", func(r *http.Request) (any, error) {
		in, err := body[Answer](r)
		if err != nil {
			return nil, err
		}
		if err := work(r, in.AgencyID); err != nil {
			return nil, err
		}
		in.By = door.Name(r.Context(), in.By)
		id, err := d.Send(r.Context(), in)
		return map[string]string{"letter_id": id}, err
	})

	on("GET /documents", func(r *http.Request) (any, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		list, err := d.Docs(r.Context(), q(r, "agency_id"), q(r, "trip_id"))
		return map[string]any{"documents": list}, err
	})
	pdf("GET /documents/{id}/file", func(r *http.Request) ([]byte, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		return d.DocFile(r.Context(), q(r, "agency_id"), r.PathValue("id"))
	})
	mux.HandleFunc("POST /documents", func(w http.ResponseWriter, r *http.Request) {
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
		out, err := d.Add(r.Context(), Doc{AgencyID: q(r, "agency_id"), TripID: q(r, "trip_id"), Kind: q(r, "kind"), Reference: q(r, "reference"), Title: q(r, "title"), Date: q(r, "date"), Signer: q(r, "signer"), AddedBy: door.Name(r.Context(), q(r, "by")), FileName: r.Header.Get("X-File-Name")}, raw)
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
		if err := work(r, in.AgencyID); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, d.Remove(r.Context(), in.AgencyID, r.PathValue("id"), door.Name(r.Context(), in.By), in.Why)
	})
	pdf("GET /print/{kind}", func(r *http.Request) ([]byte, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		return d.Print(r.Context(), q(r, "agency_id"), q(r, "trip_id"), r.PathValue("kind"))
	})
	on("GET /releases", func(r *http.Request) (any, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		after, err := strconv.ParseInt(or(q(r, "after"), "0"), 10, 64)
		if err != nil {
			return nil, no(400, "bad_number", "after must be a whole number.")
		}
		list, err := d.Releases(r.Context(), q(r, "agency_id"), q(r, "trip_id"), after)
		return map[string]any{"releases": list}, err
	})
	// Electronic attachments: what payers ask for, the files that answer, and what the payer says about them.
	file := func(route string, f func(r *http.Request, by, name string, raw []byte) (any, error)) {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			if err := work(r, q(r, "agency_id")); err != nil {
				reply(w, r, nil, err)
				return
			}
			if r.Header.Get("X-File-Name") == "" { // a page on another site cannot send this header
				reply(w, r, nil, no(400, "missing", "Name the file in the header X-File-Name."))
				return
			}
			raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 10<<20))
			if err != nil {
				reply(w, r, nil, no(413, "too_big", "The file is larger than 10 MB."))
				return
			}
			out, err := f(r, door.Name(r.Context(), q(r, "by")), r.Header.Get("X-File-Name"), raw)
			reply(w, r, out, err)
		})
	}
	file("POST /requests", func(r *http.Request, by, name string, raw []byte) (any, error) {
		found, fresh, err := d.TakeRequests(r.Context(), q(r, "agency_id"), by, name, raw)
		return map[string]int{"found": found, "new": fresh}, err
	})
	file("POST /replies", func(r *http.Request, by, _ string, raw []byte) (any, error) {
		list, err := d.TakeReplies(r.Context(), q(r, "agency_id"), by, raw)
		return map[string]any{"replies": list}, err
	})
	on("GET /requests", func(r *http.Request) (any, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		list, err := d.Requests(r.Context(), q(r, "agency_id"), q(r, "all") == "yes")
		return map[string]any{"requests": list}, err
	})
	on("POST /requests/{id}/close", func(r *http.Request) (any, error) {
		in, err := body[struct {
			AgencyID string `json:"agency_id"`
			By       string `json:"by"`
			Why      string `json:"why"`
		}](r)
		if err != nil {
			return nil, err
		}
		if err := work(r, in.AgencyID); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, d.Close(r.Context(), in.AgencyID, r.PathValue("id"), door.Name(r.Context(), in.By), in.Why)
	})
	answer := func(r *http.Request) (any, error) {
		in, err := body[Attach](r)
		if err != nil {
			return nil, err
		}
		if err := work(r, in.AgencyID); err != nil {
			return nil, err
		}
		in.By = door.Name(r.Context(), in.By)
		return d.MakeFile(r.Context(), in, r.PathValue("id"))
	}
	on("POST /requests/{id}/answer", answer)
	on("POST /attachments", answer)
	on("GET /attachments", func(r *http.Request) (any, error) {
		if err := look(r); err != nil {
			return nil, err
		}
		list, err := d.Files(r.Context(), q(r, "agency_id"), q(r, "trip_id"))
		return map[string]any{"attachments": list}, err
	})
	mux.HandleFunc("GET /attachments/{id}/file", func(w http.ResponseWriter, r *http.Request) {
		err := look(r)
		var raw []byte
		if err == nil {
			raw, err = d.FileRaw(r.Context(), q(r, "agency_id"), r.PathValue("id"))
		}
		if err != nil {
			reply(w, r, nil, err)
			return
		}
		w.Header().Set("Content-Type", "application/edi-x12")
		w.Header().Set("Content-Disposition", `attachment; filename="`+r.PathValue("id")+`.x12"`)
		w.Write(raw)
	})
	on("POST /attachments/{id}/news", func(r *http.Request) (any, error) {
		in, err := body[struct {
			AgencyID string `json:"agency_id"`
			By       string `json:"by"`
			State    string `json:"state"`
			Words    string `json:"words"`
		}](r)
		if err != nil {
			return nil, err
		}
		if err := work(r, in.AgencyID); err != nil {
			return nil, err
		}
		return d.Tell(r.Context(), in.AgencyID, r.PathValue("id"), door.Name(r.Context(), in.By), in.State, in.Words)
	})
	on("GET /agencies", func(r *http.Request) (any, error) {
		type payer struct {
			ID   string `json:"payer_id"`
			Name string `json:"name"`
		}
		type agency struct {
			ID     string  `json:"agency_id"`
			Name   string  `json:"name"`
			Payers []payer `json:"attachment_payers"`
		}
		out := []agency{}
		you := ""
		if door.Signed(r.Context()) {
			you = door.Name(r.Context(), "")
		}
		for _, a := range d.Set.Agencies {
			if !door.Person(r.Context(), a.AgencyID, "mail.look") {
				continue
			}
			payers := []payer{}
			for _, p := range a.Payers {
				payers = append(payers, payer{p.PayerID, p.Name})
			}
			out = append(out, agency{a.AgencyID, a.Name, payers})
		}
		return map[string]any{"agencies": out, "you": you, "kinds": kinds, "printable": Printable, "connected": map[string]bool{"charting": d.Set.Charting != "", "dispatch": d.Set.Dispatch != "", "gateway": d.Set.Gateway != ""}}, nil
	})
	on("GET /healthz", func(r *http.Request) (any, error) {
		var n int
		return map[string]bool{"ok": true}, d.DB.QueryRow(r.Context(), `SELECT count(*) FROM packets WHERE status='waiting'`).Scan(&n)
	})
	files, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(files))
	inside := d.Door.Guard([]string{"/healthz"}, mux)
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
