package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"loadedmile/access/door"
	"loadedmile/access/pass"
)

// Wait says how to ask a part how much waits for a person. The first page shows the number.
type Wait struct {
	Get   string   `json:"get"`   // with {agency_id} in it, it is asked once for each agency
	Count []string `json:"count"` // where the numbers are: "work[]" is how long a list is, "work[] without closed" leaves out some, "total.items" is a number
}

const agencyMark = "{agency_id}"

// MostAgencies is for how many agencies one part is asked. With more, no number is shown.
const MostAgencies = 300

// check holds a Wait against the routes: it may only ask what the page itself asks.
func (w *Wait) check(p *Part) error {
	path, _, _ := strings.Cut(w.Get, "?")
	i := slices.IndexFunc(p.Routes, func(r *Route) bool { return r.On == "GET "+path })
	switch {
	case i < 0:
		return fmt.Errorf("%s: it counts what waits at %s, which is not on its list", p.ID, path)
	case p.Routes[i].Act != "look":
		return fmt.Errorf("%s: %s is not something to look at", p.ID, path)
	case p.Routes[i].Agency != "pass" && !strings.Contains(path, agencyMark):
		return fmt.Errorf("%s: %s does not keep agencies apart", p.ID, path)
	case p.Keys:
		return fmt.Errorf("%s: it wants each person's own key, so nothing can be counted for them", p.ID)
	case p.Knows != "" && !slices.ContainsFunc(p.Routes, func(r *Route) bool { return r.On == "GET "+p.Knows }):
		return fmt.Errorf("%s: %s is not on its list", p.ID, p.Knows)
	case len(w.Count) == 0:
		return fmt.Errorf("%s: nothing says what to count at %s", p.ID, path)
	}
	return nil
}

// errNoCount means that nobody can say. The page then shows no number, never a zero.
var errNoCount = errors.New("the part did not say")

// errNotHere: the part does not know the agency (parts say so with 400, 403 or 404), or has nothing there for this person.
var errNotHere = errors.New("the part has nothing at this agency for this person")

// Waiting counts what waits in this part for one person, at the agencies of their own jobs. ask limits how
// many questions are under way at once, over all parts. ok is false when any answer is missing.
func (g *Gate) Waiting(ctx context.Context, who *door.Who, agencies []string, ask chan struct{}) (n int, ok bool) {
	if len(g.Part.Waits) == 0 {
		return 0, false
	}
	// Emergency access opens one record at a time and is written down. It counts for nothing here.
	self := *who
	self.Emergencies = nil
	var wg sync.WaitGroup
	var mu sync.Mutex
	heard := 0
	ok = true
	one := func(w *Wait, agency string) {
		wg.Go(func() {
			ask <- struct{}{}
			defer func() { <-ask }()
			k, err := g.count(ctx, &self, w, agency)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				n += k
				heard++
			case !errors.Is(err, errNotHere):
				slog.Warn("what waits was not counted", "part", g.Part.ID, "agency", agency, "error", err)
				ok = false
			}
		})
	}
	if g.Part.Knows != "" {
		// A part that says which agencies it knows is asked about those, and not about the others.
		known, err := g.known(ctx, &self)
		if err != nil {
			slog.Warn("a part did not say which agencies it knows", "part", g.Part.ID, "error", err)
			return 0, false
		}
		agencies, heard = known, 1
	}
	for _, w := range g.Part.Waits {
		path, _, _ := strings.Cut(w.Get, "?")
		route := g.routes["GET "+path]
		if !strings.Contains(w.Get, agencyMark) {
			if g.allowed(&asking{who: &self, route: route}) {
				one(w, "")
			}
			continue
		}
		for _, id := range agencies {
			if g.allowed(&asking{who: &self, route: route, agency: id}) {
				one(w, id)
			}
		}
	}
	wg.Wait()
	return n, ok && heard > 0
}

func (g *Gate) known(ctx context.Context, who *door.Who) ([]string, error) {
	body, err := g.fetch(ctx, who, g.Part.Knows, "")
	if err != nil {
		return nil, err
	}
	m, _ := body.(map[string]any)
	list, ok := m["agencies"].([]any)
	if !ok && m["agencies"] != nil {
		return nil, fmt.Errorf("%w: agencies is no list", errNoCount)
	}
	out := []string{}
	for _, x := range list {
		a, _ := x.(map[string]any)
		if id, _ := a["agency_id"].(string); goodValue.MatchString(id) {
			out = append(out, id)
		}
	}
	if len(out) > MostAgencies {
		return nil, fmt.Errorf("%w: %d agencies are too many to ask one by one", errNoCount, len(out))
	}
	return out, nil
}

func (g *Gate) count(ctx context.Context, who *door.Who, w *Wait, agency string) (int, error) {
	body, err := g.fetch(ctx, who, strings.ReplaceAll(w.Get, agencyMark, url.QueryEscape(agency)), agency)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, at := range w.Count {
		k, err := number(body, at)
		if err != nil {
			return 0, err
		}
		n += k
	}
	return n, nil
}

// fetch asks a part something in the name of a person, as the gate does for their browser.
func (g *Gate) fetch(ctx context.Context, who *door.Who, to, agency string) (body any, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	u, err := g.To.Parse(to)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	their := who.UserID
	if g.Part.Names != "" {
		id, err := g.Door.TheirID(ctx, who.UserID, g.Part.ID, map[bool]string{true: door.Everywhere, false: agency}[agency == ""])
		if err != nil {
			return nil, err
		}
		if id != "" {
			their = id
		}
		r.Header.Set(g.Part.Names, id)
	}
	r.Header.Set("Accept", "application/json")
	r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: g.Part.ID, UserID: their, Name: who.Name, SessionID: who.SessionID, May: who.May(), Method: r.Method, Path: r.URL.EscapedPath(), Expires: g.Door.Now().Add(pass.Life).Unix()}, g.Door.Keys.ID, g.Door.Keys.Sign))
	res, err := g.proxy.Transport.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if agency != "" && (res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusBadRequest) {
		return nil, errNotHere
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d", errNoCount, res.StatusCode)
	}
	d := json.NewDecoder(io.LimitReader(res.Body, most))
	d.UseNumber()
	return body, d.Decode(&body)
}

// number reads one count out of an answer.
func number(v any, at string) (int, error) {
	at, lack, _ := strings.Cut(at, " without ")
	at, list := strings.CutSuffix(at, "[]")
	for name := range strings.SplitSeq(at, ".") {
		m, _ := v.(map[string]any)
		var there bool
		if v, there = m[name]; !there {
			return 0, fmt.Errorf("%w: there is no %s", errNoCount, at)
		}
	}
	if list {
		if v == nil { // an empty list, as some parts write it
			return 0, nil
		}
		l, ok := v.([]any)
		if !ok {
			return 0, fmt.Errorf("%w: %s is no list", errNoCount, at)
		}
		if lack == "" {
			return len(l), nil
		}
		n := 0
		for _, x := range l {
			m, ok := x.(map[string]any)
			if !ok {
				return 0, fmt.Errorf("%w: %s holds something odd", errNoCount, at)
			}
			if v := m[lack]; v == nil || v == "" || v == false {
				n++
			}
		}
		return n, nil
	}
	x, ok := v.(json.Number)
	n, err := strconv.Atoi(x.String())
	if !ok || err != nil || n < 0 {
		return 0, fmt.Errorf("%w: %s is no count", errNoCount, at)
	}
	return n, nil
}
