package api

import (
	"crypto/subtle"
	"log"
	"net/http"
	"os"
	"strings"

	"loadedmile/dispatch/pass"
)

const look, work, step = "dispatch.look", "dispatch.work", "dispatch.step"

// door decides who gets in. Without the gate, everyone on this computer does.
type door struct {
	gate *pass.File
	key  string // what another program, such as the crew part, says instead of a pass
}

// doorFrom reads two settings. LM_ACCESS_KEYS names the gate's public.txt: from then on
// a request needs a pass the gate signed. LM_DISPATCH_KEY is for programs, which have
// none: they send it as a password, in the address http://crew:KEY@127.0.0.1:8090.
func doorFrom() door {
	d := door{gate: pass.FromEnv("dispatch"), key: os.Getenv("LM_DISPATCH_KEY")}
	if d.key != "" && len(d.key) < 24 {
		log.Print("LM_DISPATCH_KEY is shorter than 24 letters, so it is not used")
		d.key = ""
	}
	return d
}

func (d door) guard(next http.Handler) http.Handler {
	if d.gate == nil {
		return next
	}
	people := d.gate.Guard([]string{"/healthz"}, next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, key, ok := r.BasicAuth()
		if ok && d.key != "" && r.Header.Get(pass.Header) == "" && subtle.ConstantTimeCompare([]byte(key), []byte(d.key)) == 1 {
			next.ServeHTTP(w, r)
			return
		}
		people.ServeHTTP(w, r)
	})
}

// may says whether a person may use a route at an agency. The gate asks the same
// before it lets a request through; this is the second lock. A route nobody thought
// about needs the right to change things.
func may(p *pass.Pass, route, agency string) bool {
	switch _, path, _ := strings.Cut(route, "/api/agencies/{agency_id}"); {
	case path == "/trips/{trip_id}/claim":
		return false // only the billing program sends this
	case path == "/billing":
		return p.Can(look, agency) || p.Can("trips.look", agency)
	case path == "/trips/{trip_id}/status":
		return p.Can(work, agency) || p.Can(step, agency)
	case strings.HasPrefix(route, "GET ") && path != "/trips/{trip_id}/suggestions":
		return p.Can(look, agency)
	}
	return p.Can(work, agency)
}
