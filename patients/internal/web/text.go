package web

import (
	"bytes"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"loadedmile/patients/internal/bill"
)

// The database cannot keep a zero byte or broken letters. Whoever sent one would
// be told to send it again, for ever, so it is refused at the door, in the
// address, a form or JSON alike.

// zeroInJSON is \u0000 with an even number of backslashes before it. With an odd
// number the last one belongs to the backslash before, and it is plain text.
var zeroInJSON = regexp.MustCompile(`(?:^|[^\\])(?:\\\\)*\\u0000`)

func badText(s string) bool { return strings.IndexByte(s, 0) >= 0 || !utf8.ValidString(s) }

func cleanText(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if isPhoto(r) {
			next.ServeHTTP(rw, r)
			return
		}
		var body []byte
		if r.Body != nil {
			var err error
			if body, err = io.ReadAll(r.Body); err != nil { // safeHeaders limits how much
				refuse(rw, r, 413, "too_big", "Send less than 1 MB.")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		bad := badText(r.URL.Path) || badText(string(body))
		fields := r.URL.Query()
		if isAPI(r) {
			bad = bad || zeroInJSON.Match(body)
		} else if r.ParseForm() == nil { // one that cannot be read is for the page to answer
			fields = r.Form
		}
		for name, values := range fields {
			bad = bad || badText(name) || badText(strings.Join(values, ""))
		}
		if bad {
			refuse(rw, r, 400, "bad_text", "The request holds a zero byte or broken letters. Take them out and send it again.")
			return
		}
		r.Body, r.Form, r.PostForm = io.NopCloser(bytes.NewReader(body)), nil, nil // as if nobody had looked
		next.ServeHTTP(rw, r)
	})
}

func isAPI(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/v1/") }

func refuse(rw http.ResponseWriter, r *http.Request, status int, code, text string) {
	if isAPI(r) {
		jsonError(rw, &bill.Problem{Status: status, Code: code, Text: text})
		return
	}
	http.Error(rw, text, status)
}
