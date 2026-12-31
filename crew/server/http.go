package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type asset struct {
	body, zipped []byte
	kind, tag    string
}

// Files loads the web app. Every page and script is kept in memory, zipped once.
func (s *Server) Files(web fs.FS) error {
	s.files = map[string]asset{}
	kinds := map[string]string{".html": "text/html; charset=utf-8", ".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".svg": "image/svg+xml", ".woff2": "font/woff2", ".webmanifest": "application/manifest+json", ".txt": "text/plain; charset=utf-8"}
	all := sha256.New()
	var names []string
	err := fs.WalkDir(web, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || kinds[path.Ext(p)] == "" {
			return err
		}
		b, err := fs.ReadFile(web, p)
		if err != nil {
			return err
		}
		if p != "sw.js" {
			fmt.Fprintf(all, "%s %d ", p, len(b))
			all.Write(b)
			if !strings.HasPrefix(p, "desk") { // the desk is for a computer with a connection
				names = append(names, "/"+p)
			}
		}
		s.files["/"+p] = asset{body: b, kind: kinds[path.Ext(p)]}
		return nil
	})
	if err != nil {
		return err
	}
	slices.Sort(names)
	list, _ := json.Marshal(names)
	sw := s.files["/sw.js"]
	sw.body = bytes.Replace(bytes.Replace(sw.body, []byte("__VERSION__"), fmt.Appendf(nil, "%x", all.Sum(nil)[:8]), 1), []byte("__FILES__"), list, 1)
	s.files["/sw.js"] = sw
	for p, a := range s.files {
		if !strings.HasSuffix(p, ".woff2") {
			var b bytes.Buffer
			z, _ := gzip.NewWriterLevel(&b, 9)
			z.Write(a.body)
			z.Close()
			a.zipped = b.Bytes()
		}
		a.tag = fmt.Sprintf(`"%x"`, sha256.Sum256(a.body))[:20] + `"`
		s.files[p] = a
	}
	return nil
}

type problem struct {
	status    int
	code, msg string
}

func (p problem) Error() string { return p.msg }

func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	open := func(pattern string, h func(http.ResponseWriter, *http.Request) (any, error)) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { answer(w, r, h) })
	}
	who := func(role, pattern string, h func(*Person, http.ResponseWriter, *http.Request) (any, error)) {
		open(pattern, func(w http.ResponseWriter, r *http.Request) (any, error) {
			t, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			p, err := s.session(r.Context(), t)
			if err != nil {
				return nil, err
			}
			if p == nil {
				return nil, problem{401, "sign_in", "Sign in again."}
			}
			if role != "" && p.Role != role {
				return nil, problem{403, "not_allowed", "You do not have access to that."}
			}
			return h(p, w, r)
		})
	}
	ok := func(err error) (any, error) { return map[string]bool{"ok": err == nil}, err }

	open("GET /api/v1/hello", func(http.ResponseWriter, *http.Request) (any, error) {
		return map[string]any{"app": "loaded-mile-crew", "sample": s.Sample, "server_time": s.Now().UTC().Format(time.RFC3339Nano)}, nil
	})
	open("GET /healthz", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		if err := s.DB.Ping(r.Context()); err != nil {
			return nil, problem{503, "database_away", "The database does not answer."}
		}
		return map[string]any{"ok": true, "part": "crew"}, nil
	})
	open("GET /api/v1/vehicle-log", s.getVehicleLog)
	open("GET /api/v1/time-log", s.getTimeLog)
	open("POST /api/v1/sign-in", s.postSignIn)
	who("", "POST /api/v1/sign-out", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
		t, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		_, err := s.DB.Exec(r.Context(), `DELETE FROM crew.sessions WHERE token_hash=$1`, digest(t))
		return ok(err)
	})
	who("crew", "POST /api/v1/sync", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
		in, err := decode[struct {
			PhoneID   string     `json:"phone_id"`
			Actions   []Action   `json:"actions"`
			ShiftID   string     `json:"shift_id"`
			Positions []Position `json:"positions"`
		}](r)
		if err != nil {
			return nil, err
		}
		if len(in.Actions) > 500 || len(in.Positions) > 5000 {
			return nil, problem{413, "too_big", "That is too much at once."}
		}
		out := []Result{}
		if len(in.Actions) > 0 {
			if out, err = s.Take(r.Context(), p, clip(in.PhoneID, 80), in.Actions); err != nil {
				return nil, err
			}
		}
		if err := s.Positions(r.Context(), p, in.ShiftID, in.Positions); err != nil {
			return nil, err
		}
		day, err := s.Day(r.Context(), p)
		return map[string]any{"server_time": s.Now().UTC().Format(time.RFC3339Nano), "results": out, "day": day}, err
	})
	who("crew", "PUT /api/v1/photos/{photo_id}", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, problem{413, "too_big", "The photo is too big."}
		}
		id := r.PathValue("photo_id")
		if !uuidish(id) || len(b) < 100 || !bytes.HasPrefix(b, []byte{0xFF, 0xD8, 0xFF}) {
			return nil, problem{400, "not_a_photo", "That is not a JPEG photo."}
		}
		_, err = s.DB.Exec(r.Context(), `INSERT INTO crew.photos VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, id, p.AgencyID, p.StaffID, s.Now(), b)
		return ok(err)
	})
	who("crew", "GET /api/v1/book", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) { return s.myBook(r.Context(), p) })
	who("crew", "GET /api/v1/book/files/{version_id}", func(p *Person, w http.ResponseWriter, r *http.Request) (any, error) {
		b, err := s.pageFile(r.Context(), p, r.PathValue("version_id"))
		if err != nil {
			return nil, err
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Write(b)
		return nil, nil
	})
	who("dispatcher", "GET /api/v1/photos/{photo_id}", func(p *Person, w http.ResponseWriter, r *http.Request) (any, error) {
		var b []byte
		if s.DB.QueryRow(r.Context(), `SELECT jpeg FROM crew.photos WHERE photo_id::text=$1 AND agency_id=$2`, r.PathValue("photo_id"), p.AgencyID).Scan(&b) != nil {
			return nil, problem{404, "not_found", "That photo has not arrived from the phone."}
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(b)
		return nil, nil
	})
	who("dispatcher", "GET /api/v1/desk", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) { return s.Desk(r.Context(), p) })
	who("dispatcher", "POST /api/v1/desk/emergencies/{id}/answer", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
		return ok(s.Answer(r.Context(), p, r.PathValue("id")))
	})
	who("dispatcher", "POST /api/v1/desk/messages", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
		in, err := decode[struct {
			StaffID string `json:"staff_id"`
			Text    string `json:"text"`
		}](r)
		if err != nil {
			return nil, err
		}
		return ok(s.Say(r.Context(), p, in.StaffID, in.Text))
	})
	who("dispatcher", "POST /api/v1/desk/messages/read", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
		in, err := decode[struct {
			StaffID string `json:"staff_id"`
		}](r)
		if err != nil {
			return nil, err
		}
		return ok(s.DeskRead(r.Context(), p, in.StaffID))
	})
	who("dispatcher", "POST /api/v1/desk/items/{id}", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
		in, err := decode[struct {
			Yes  bool   `json:"yes"`
			Note string `json:"note"`
		}](r)
		if err != nil {
			return nil, err
		}
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		return ok(s.Decide(r.Context(), p, id, in.Yes, in.Note))
	})
	who("dispatcher", "GET /api/v1/hours", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Hours(r.Context(), p.AgencyID, r.URL.Query().Get("from"), r.URL.Query().Get("to"))
	})
	who("dispatcher", "GET /api/v1/live", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
		l, err := s.live(r.Context(), p.AgencyID)
		list := []*Live{}
		for _, x := range l {
			list = append(list, x)
		}
		slices.SortFunc(list, func(a, b *Live) int { return strings.Compare(a.Vehicle, b.Vehicle) })
		return map[string]any{"agency_id": p.AgencyID, "units": list}, err
	})
	who("dispatcher", "GET /api/v1/trips/{trip_id}/times", func(p *Person, _ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Times(r.Context(), p.AgencyID, r.PathValue("trip_id"))
	})
	open("/api/", func(http.ResponseWriter, *http.Request) (any, error) {
		return nil, problem{404, "not_found", "There is no such address."}
	})
	m.HandleFunc("/", s.file)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "geolocation=(self), camera=(self), microphone=()")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' blob: data:; connect-src 'self'; manifest-src 'self'; worker-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		if !plain(r) {
			answer(w, r, func(http.ResponseWriter, *http.Request) (any, error) {
				return nil, problem{400, "bad_letters", "The address has letters that cannot be read."}
			})
			return
		}
		m.ServeHTTP(w, r)
	})
}

// clean takes out what PostgreSQL cannot keep: zero bytes and broken letters. They are
// never part of a word. Refusing them would leave a phone sending the same entry for
// ever, with everything after it waiting.
func clean(b []byte) []byte {
	if utf8.Valid(b) && !bytes.Contains(b, []byte(`\u0000`)) && !bytes.Contains(b, []byte(`\ud`)) && !bytes.Contains(b, []byte(`\uD`)) {
		return b
	}
	var v any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&v) != nil { // Go puts a mark in place of each broken letter
		return b
	}
	var tidy func(any) any
	tidy = func(v any) any {
		switch v := v.(type) {
		case string:
			return strings.ReplaceAll(v, "\x00", "")
		case []any:
			for i := range v {
				v[i] = tidy(v[i])
			}
			return v
		case map[string]any:
			m := make(map[string]any, len(v))
			for k, x := range v {
				m[strings.ReplaceAll(k, "\x00", "")] = tidy(x)
			}
			return m
		}
		return v
	}
	out, err := json.Marshal(tidy(v))
	if err != nil {
		return b
	}
	return out
}

// plain says whether an address holds only whole letters.
func plain(r *http.Request) bool {
	q, err := url.QueryUnescape(r.URL.RawQuery)
	return err == nil && utf8.ValidString(r.URL.Path+q) && !strings.Contains(r.URL.Path+q, "\x00")
}

func decode[T any](r *http.Request) (T, error) {
	var v T
	b, err := io.ReadAll(r.Body)
	if err == nil {
		err = json.NewDecoder(bytes.NewReader(clean(b))).Decode(&v)
	}
	var big *http.MaxBytesError
	if errors.As(err, &big) {
		return v, problem{413, "too_big", "That is too much at once."}
	} else if err != nil {
		return v, problem{400, "bad_json", "The request is not valid JSON."}
	}
	return v, nil
}

func (s *Server) postSignIn(_ http.ResponseWriter, r *http.Request) (any, error) {
	in, err := decode[struct {
		StaffID string `json:"staff_id"`
		PIN     string `json:"pin"`
		PhoneID string `json:"phone_id"`
	}](r)
	if err != nil {
		return nil, err
	}
	in.StaffID = strings.ToUpper(strings.TrimSpace(in.StaffID))
	if in.StaffID == "" || in.PIN == "" || len(in.StaffID) > 80 || len(in.PIN) > 40 {
		return nil, problem{400, "missing", "Enter your staff ID and PIN."}
	}
	s.mu.Lock()
	now := s.Now()
	if len(s.tries) > 10000 {
		clear(s.tries)
	}
	keep := slices.DeleteFunc(s.tries[in.StaffID], func(t time.Time) bool { return now.Sub(t) > time.Minute })
	s.tries[in.StaffID] = append(keep, now)
	s.mu.Unlock()
	if len(keep) >= 5 {
		return nil, problem{429, "wait", "Too many tries. Wait one minute."}
	}
	token, p, err := s.signIn(r.Context(), in.StaffID, in.PIN, clip(in.PhoneID, 80))
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, problem{401, "wrong", "That staff ID and PIN do not match."}
	}
	s.mu.Lock()
	delete(s.tries, in.StaffID)
	s.mu.Unlock()
	return map[string]any{"token": token, "user": p, "server_time": s.Now().UTC().Format(time.RFC3339Nano)}, nil
}

func answer(w http.ResponseWriter, r *http.Request, h func(http.ResponseWriter, *http.Request) (any, error)) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	v, err := h(w, r)
	if err == nil && v == nil {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		var p problem
		if !errors.As(err, &p) {
			if !errors.Is(err, context.Canceled) {
				log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
			}
			p = problem{500, "server_error", "Something went wrong on the server. What you entered is still on your phone."}
		}
		w.WriteHeader(p.status)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": p.code, "message": p.msg}})
		return
	}
	var out io.Writer = w
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		defer z.Close()
		out = z
	}
	json.NewEncoder(out).Encode(v)
}

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/" {
		p = "/index.html"
	} else if p == "/desk" {
		p = "/desk.html"
	}
	a, ok := s.files[p]
	if !ok || r.Method != "GET" && r.Method != "HEAD" {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", a.kind)
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", a.tag)
	h.Set("Vary", "Accept-Encoding")
	body := a.body
	if a.zipped != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		body = a.zipped
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}
