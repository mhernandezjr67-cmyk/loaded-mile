package book

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

// badText finds text that the database cannot keep: a zero byte, or letters that are broken. Anyone who sent it would get
// "something went wrong" for ever, so it is refused at the door, for every address at once.
func badText(r *http.Request, most int64) error {
	bad := func(s string) bool { return strings.ContainsRune(s, 0) || !utf8.ValidString(s) }
	if bad(r.URL.Path) || bad(r.Header.Get("X-User-Id")) || bad(r.Header.Get("X-File-Name")) {
		return errBadText
	}
	for k, list := range r.URL.Query() {
		if bad(k) || bad(strings.Join(list, "")) {
			return errBadText
		}
	}
	if r.Method == http.MethodGet || r.Body == nil || r.Header.Get("X-File-Name") != "" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, most+1))
	if err != nil {
		return err
	}
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(raw), r.Body), r.Body}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return errBadText
	}
	for at := 0; ; { // \u0000 written out in JSON. An even number of backslashes before it only means a backslash
		i := bytes.Index(raw[at:], []byte(`\u0000`))
		if i < 0 {
			return nil
		}
		i += at
		n := 0
		for n < i && raw[i-1-n] == '\\' {
			n++
		}
		if n%2 == 0 {
			return errBadText
		}
		at = i + 1
	}
}

var errBadText = errors.New("The request holds a zero byte or broken letters, which cannot be kept. Take them out and send it again.")
