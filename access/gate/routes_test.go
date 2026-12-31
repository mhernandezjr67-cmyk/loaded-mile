package gate

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// same says whether a part's own gate.json is what we have, apart from its place and a group we chose.
func same(p *Part, own json.RawMessage) bool {
	var x Part
	if json.Unmarshal(own, &x) != nil {
		return false
	}
	x.ID, x.Place = p.ID, p.Place
	if x.Group == "" {
		x.Group = p.Group
	}
	for _, r := range x.Routes {
		if r.Act != "open" && r.Agency == "" && !strings.Contains(r.On, "{agency_id}") && !strings.Contains(r.On, "{agency}") {
			r.Agency = "all"
		}
	}
	return reflect.DeepEqual(&x, p)
}

// Every address a part has must be on the list, as a route or as one that stays shut.
// When someone adds an address to a part, this fails until a person decides.
func TestEveryRouteOfEveryPartIsDecided(t *testing.T) {
	built, err := Parts()
	if err != nil {
		t.Fatal(err)
	}
	all, _, err := Now("../..", 1000) // as the program sees it
	if all == nil || err != nil {
		t.Fatal(err)
	}
	sources := map[string][]string{
		"workspace": {"../../workspace/api/api.go"}, "dispatch": {"../../dispatch/api/api.go"}, "mailroom": {"../../mailroom/internal/web/web.go"},
		"core": {"../../core/internal/web/web.go"}, "patients": {"../../patients/internal/web/web.go", "../../patients/internal/web/staff.go"}, "app": {"../../app/join/web.go"}, "ops": {"../../ops/run/page.go"},
		"gateway": {"../../gateway/hub/web.go"}, "clients": {"../../clients/internal/web/web.go"}, "claims": {"../../claims/desk/api.go"},
		"audits": {"../../audits/web/web.go"}, "collections": {"../../collections/book/web.go"}, "packets": {"../../packets/desk/web.go"}, "reports": {"../../reports/site/site.go"}, "rounds": {"../../rounds/site.go"},
		"intake": {"../../intake/web/web.go"}, "facilities": {"../../facilities/internal/web/web.go"}, "quality": {"../../quality/server/http.go"}, "state": {"../../state/server/http.go"}, "privacy": {"../../privacy/web/web.go"}, "migrate": {"../../migrate/internal/web/web.go"},
		"members": {"../../members/web/web.go"}, "enroll": {"../../enroll/desk/web.go"}, "series": {"../../series/desk/web.go"}, "drugs": {"../../drugs/book/web.go"}, "fleet": {"../../fleet/server/http.go"},
		"approvals": {"../../approvals/site.go"}, "salestax": {"../../salestax/web/web.go"}, "hospital": {"../../hospital/web/web.go"}, "response": {"../../response/book/web.go"},
	}
	// A part with a gate.json of its own is read whole.
	own, err := Own("../..")
	if err != nil {
		t.Error(err)
	}
	for id := range own {
		if built[id] == nil || !same(built[id], own[id]) {
			fmt.Printf("::warning title=%s has a new door::%s/gate.json says something else than access/gate/parts.json. The program takes the new one. Run `go run . take-doors` in access and commit what it changes\n", id, id)
		}
		filepath.WalkDir("../../"+id, func(p string, d fs.DirEntry, _ error) error {
			if d != nil && d.IsDir() && (d.Name() == "pass" || d.Name() == "door" || d.Name() == "test") {
				return filepath.SkipDir
			}
			if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
				sources[id] = append(sources[id], p)
			}
			return nil
		})
	}
	// The first argument of m.HandleFunc(...) or on(...), which may be put together from pieces.
	call := regexp.MustCompile(`(?:\bHandleFunc|\bHandle|\bon|\bagency|\bfile|\breading|\bpdf|\ball)\(((?:"[^"]*"|\w+)(?:\s*\+\s*(?:"[^"]*"|\w+))*),`)
	inMap := regexp.MustCompile(`("(?:GET|POST|PUT|PATCH|DELETE) /[^"]*"):`) // {"GET /a": f}
	constant := regexp.MustCompile(`(?m)^\s*(?:const )?(\w+)\s+= ((?:"[^"]*"|\w+)(?:\s*\+\s*(?:"[^"]*"|\w+))*)$`)
	piece := regexp.MustCompile(`"([^"]*)"|(\w+)`)
	name := regexp.MustCompile(`\{[^}]*\}`)
	plain := func(s string) string { return name.ReplaceAllString(strings.ReplaceAll(s, "/{$}", "/"), "{}") }
	for id := range all {
		if len(sources[id]) == 0 {
			t.Errorf("%s is on the list, and this test does not know where its routes are", id)
		}
	}
	for id, files := range sources {
		found := 0
		for _, f := range files {
			b, err := os.ReadFile(f)
			if os.IsNotExist(err) {
				t.Logf("%s is not here, so its routes were not compared", id)
				found = -1
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			src, known := string(b), map[string]string{}
			join := func(expr string) (string, bool) {
				out := ""
				for _, m := range piece.FindAllStringSubmatch(expr, -1) {
					if m[2] != "" {
						v, ok := known[m[2]]
						if !ok {
							return "", false
						}
						out += v
					} else {
						out += m[1]
					}
				}
				return out, true
			}
			for _, m := range constant.FindAllStringSubmatch(src, -1) {
				if v, ok := join(m[2]); ok {
					known[m[1]] = v
				}
			}
			if id == "migrate" { // get("/api/state", f)
				for _, m := range regexp.MustCompile(`\b(get|post)\("(/[^"]+)"`).FindAllStringSubmatch(src, -1) {
					src += "\non(\"" + strings.ToUpper(m[1]) + " " + m[2] + "\","
				}
			}
			for _, m := range append(call.FindAllStringSubmatch(src, -1), inMap.FindAllStringSubmatch(src, -1)...) {
				route, ok := join(m[1])
				if !ok || !strings.HasPrefix(route, "/") && !strings.Contains(route, " /") {
					continue
				}
				found++
				if method, rest, ok := strings.Cut(route, " "); ok && id == "fleet" && !strings.HasPrefix(rest, "/api/") && rest != "/" && rest != "/healthz" {
					route = method + " /api/agencies/{agency_id}" + rest // its on() puts this in front
				}
				if route == "/" || route == "/api/" { // a catch-all: the files are named one by one, the rest is a 404
					continue
				}
				_, path, hasMethod := strings.Cut(route, " ")
				if !hasMethod {
					path = route
				}
				listed := slices.ContainsFunc(all[id].Routes, func(r *Route) bool { return plain(r.On) == plain(route) })
				for shut := range all[id].Closed {
					_, p, ok := strings.Cut(shut, " ")
					if !ok {
						p = shut
					}
					if plain(shut) == plain(route) || !ok && (plain(p) == plain(path) || strings.HasSuffix(p, "/") && strings.HasPrefix(path, p)) {
						listed = true
					}
				}
				if !listed {
					act, need := "look", all[id].Opens
					if !strings.HasPrefix(route, "GET ") {
						act, need = "change", strings.Replace(all[id].Opens, ".look", ".work", 1)
					}
					// A part that brings its own door says itself what may pass. The gate refuses the rest, so nothing is open by mistake.
					if _, err := os.Stat(filepath.Join("..", "..", id, "gate.json")); err == nil {
						fmt.Printf("::warning title=%s has an address without a door::%s is refused. Add it in %s/gate.json, under routes or closed, and run take-doors in access\n", id, route, id)
						continue
					}
					t.Errorf("%s has %q, and gate/parts.json says nothing about it, so the gate refuses it. Whoever added it may add its line there, such as\n\t{\"on\": %q, \"act\": %q, \"need\": %q, \"say\": \"what the log should say\"}", id, route, route, act, need)
				}
			}
		}
		if found == 0 {
			t.Errorf("no routes were found in %s, so this test is not looking in the right place", id)
		}
	}
}

func TestPageRulesOpenOnlyForTheKeeper(t *testing.T) {
	const at = "http://x:1"
	for in, out := range map[string]string{
		"default-src 'self'; img-src data:":                                 "default-src 'self'; img-src data:",
		"default-src 'none'; script-src 'self'; connect-src 'self'":         "default-src 'none'; script-src 'self'; connect-src 'self'",
		"default-src 'none'; script-src 'unsafe-inline'":                    "default-src 'none'; script-src 'unsafe-inline' http://x:1/_access/keeper.js; connect-src http://x:1/_access/ping http://x:1/_access/out",
		"default-src 'none'; style-src 'self'; frame-ancestors 'none'":      "default-src 'none'; style-src 'self'; frame-ancestors 'none'; script-src http://x:1/_access/keeper.js; connect-src http://x:1/_access/ping http://x:1/_access/out",
		"default-src 'none'; connect-src 'none'; upgrade-insecure-requests": "default-src 'none'; connect-src http://x:1/_access/ping http://x:1/_access/out; upgrade-insecure-requests; script-src http://x:1/_access/keeper.js",
	} {
		if got := Let(in, at); got != out {
			t.Errorf("%s\n gives %s\n  want %s", in, got, out)
		}
	}
}
