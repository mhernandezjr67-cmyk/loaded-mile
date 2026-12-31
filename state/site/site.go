// Package site is what every part's web server here needs: its screens from memory,
// text the database can keep, and no answers to other web pages.
package site

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
)

type asset struct {
	body, small []byte
	kind, tag   string
}

// Files serves a program's screens from memory.
type Files struct{ all map[string]asset }

// Read readies the screens.
func Read(web fs.FS) (*Files, error) {
	s := &Files{all: map[string]asset{}}
	return s, fs.WalkDir(web, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(web, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		a := asset{body: b, kind: mime.TypeByExtension(path.Ext(p)), tag: `"` + hex.EncodeToString(sum[:8]) + `"`}
		if a.kind == "" {
			a.kind = "application/octet-stream"
		}
		var z bytes.Buffer
		g := gzip.NewWriter(&z)
		g.Write(b) //nolint:errcheck // a Buffer never fails
		g.Close()  //nolint:errcheck // same
		if z.Len() < len(b)*9/10 {
			a.small = z.Bytes()
		}
		s.all["/"+p] = a
		return nil
	})
}

func (s *Files) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/" {
		p = "/index.html"
	}
	a, ok := s.all[p]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", a.kind)
	h.Set("ETag", a.tag)
	h.Set("Cache-Control", "no-cache")
	h.Set("Vary", "Accept-Encoding")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	if r.Header.Get("If-None-Match") == a.tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	b := a.body
	if a.small != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		b = a.small
	}
	h.Set("Content-Length", strconv.Itoa(len(b)))
	if r.Method != "HEAD" {
		w.Write(b) //nolint:errcheck // the reader has gone away
	}
}

// Refused says why a request must not be answered: a code and words, or nothing.
// gated is whether the shared sign-in is in front.
func Refused(r *http.Request, gated bool) (status int, code, words string) {
	if !Plain(r) {
		return 400, "bad_letters", "The address has letters that cannot be read."
	}
	if from := r.Header.Get("Sec-Fetch-Site"); from != "" && from != "same-origin" && from != "none" && strings.HasPrefix(r.URL.Path, "/api/") {
		return 403, "other_site", "Another web page asked for this."
	}
	if o := r.Header.Get("Origin"); o != "" && r.Method != "GET" {
		if u, err := url.Parse(o); err != nil || u.Host != r.Host {
			return 403, "other_site", "Another web page asked for this."
		}
	}
	if !gated {
		h, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			h = r.Host
		}
		ip := net.ParseIP(strings.Trim(h, "[]"))
		if h != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return 403, "not_home", "Without the shared sign-in, this program answers this computer only."
		}
	}
	return 0, "", ""
}
