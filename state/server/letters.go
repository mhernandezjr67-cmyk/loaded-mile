package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// clean takes out what PostgreSQL cannot keep: zero bytes and broken letters. They are
// never part of a word.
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
