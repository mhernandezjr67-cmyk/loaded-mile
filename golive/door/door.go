// Package door decides who gets in. It is a copy of safeguards/door/door.go.
//
// Alone on one computer, everyone does. With LM_ACCESS_KEYS set, only two kinds of request get in: people, with a pass
// that the sign-in in the access folder signed, and other programs, with a key of their own.
package door

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"loadedmile/golive/pass"
)

type Door struct {
	gate *pass.File
	key  string
}

// FromEnv reads LM_ACCESS_KEYS, and the setting that holds the key for programs. They send it as the password in the
// address, such as http://app:KEY@127.0.0.1:8960.
func FromEnv(part, keyName string) *Door {
	d := &Door{gate: pass.FromEnv(part), key: os.Getenv(keyName)}
	if d.key != "" && len(d.key) < 24 {
		slog.Error("the key for programs is shorter than 24 letters, so it is not used", "setting", keyName)
		d.key = ""
	}
	if d.gate != nil && d.key == "" {
		slog.Warn("no key for programs is set, so the other parts cannot get in", "setting", keyName)
	}
	return d
}

type who struct {
	open, program bool
	pass          *pass.Pass
}

type inContext struct{}

// Guard lets people and programs in and remembers who they are. paths in open need nobody.
func (d *Door) Guard(open []string, next http.Handler) http.Handler {
	in := func(w http.ResponseWriter, r *http.Request, x who) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), inContext{}, x)))
	}
	if d == nil || d.gate == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { in(w, r, who{open: true}) })
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, p := range open {
			if r.URL.Path == p {
				in(w, r, who{})
				return
			}
		}
		if _, key, ok := r.BasicAuth(); ok && d.key != "" && r.Header.Get(pass.Header) == "" && subtle.ConstantTimeCompare([]byte(key), []byte(d.key)) == 1 {
			in(w, r, who{program: true})
			return
		}
		p, err := d.gate.Who(r)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"code": "no_pass", "message": "Sign in first."})
			return
		}
		in(w, r, who{pass: p})
	})
}

func from(ctx context.Context) who { x, _ := ctx.Value(inContext{}).(who); return x }

// Person says whether the one who asks may do any of these things at an agency. An empty agency means what belongs to
// the billing company itself, which needs the right at every agency. A request that no Guard has seen may do nothing.
func Person(ctx context.Context, agency string, what ...string) bool {
	x := from(ctx)
	if x.open {
		return true
	}
	if agency == "" {
		agency = "*"
	}
	for _, w := range what {
		if x.pass.Can(w, agency) {
			return true
		}
	}
	return false
}

// Program says whether another part of Loaded Mile is asking.
func Program(ctx context.Context) bool { x := from(ctx); return x.open || x.program }

// Name is who is signed in. Without a gate it is what the person typed. With one, a typed name is worth nothing.
func Name(ctx context.Context, typed string) string {
	x := from(ctx)
	switch {
	case x.pass != nil && strings.TrimSpace(x.pass.Name) != "":
		return x.pass.Name
	case x.pass != nil:
		return x.pass.UserID
	case x.program:
		return "another program"
	case x.open:
		return typed
	}
	return ""
}

// Signed says whether names come from the sign-in, so that a page need not ask for one.
func Signed(ctx context.Context) bool { return from(ctx).pass != nil }

// Where lists the agencies out of all at which the one who asks may do this.
func Where(ctx context.Context, all []string, what ...string) []string {
	out := []string{}
	for _, a := range all {
		if Person(ctx, a, what...) {
			out = append(out, a)
		}
	}
	return out
}

// User is the ID of who is signed in, or nothing.
func User(ctx context.Context) string {
	if x := from(ctx); x.pass != nil {
		return x.pass.UserID
	}
	return ""
}
