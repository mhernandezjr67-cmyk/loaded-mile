package api

import (
	"crypto/subtle"
	"log"
	"net/http"
	"strings"

	"loadedmile/dispatch/pass"
)

const look, work, step = "dispatch.look", "dispatch.work", "dispatch.step"

// door decides who gets in. Without keys, everyone on this computer does.
type door struct {
	keys pass.Keys
	key  string // what another program, such as the crew part, says instead of a pass
}

// doorFrom reads two settings. LM_ACCESS_KEYS names the gate's public.txt: from then on
// a request needs a pass the gate signed. LM_DISPATCH_KEY is for programs, which have
// none: they send it as a password, in the address http://crew:KEY@127.0.0.1:8090.
func doorFrom(getenv func(string) string) door {
	file := getenv("LM_ACCESS_KEYS")
	if file == "" {
		return door{}
	}
	k, err := pass.ReadKeys(file)
	if err != nil {
		log.Printf("nothing is shown until the gate's keys can be read: %v", err)
		k = pass.Keys{}
	}
	key := getenv("LM_DISPATCH_KEY")
	if key != "" && len(key) < 24 {
		log.Print("LM_DISPATCH_KEY is shorter than 24 letters, so it is not used")
		key = ""
	}
	return door{k, key}
}

func (d door) guard(next http.Handler) http.Handler {
	if d.keys == nil {
		return next
	}
	people := pass.Guard("dispatch", d.keys, []string{"/healthz"}, next)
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
