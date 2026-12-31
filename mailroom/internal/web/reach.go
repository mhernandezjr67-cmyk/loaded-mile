package web

import (
	"errors"
	"io/fs"
	"net/http"
	"regexp"
	"slices"
	"sync/atomic"

	"loadedmile/mailroom/internal/match"
	"loadedmile/mailroom/internal/pass"
	"loadedmile/mailroom/internal/room"
)

const look, work = "mail.look", "mail.work"

var errNotYours = errors.New("not allowed")

// reach keeps people to the papers of their own agencies.
type reach struct {
	r    *room.Room
	gate *pass.File // nil when the program stands alone
	have atomic.Pointer[owners]
}

// owners gives the agencies that have a trip or claim by a name, for one trip list.
type owners struct {
	book *match.Book
	of   map[string][]string
}

func newReach(r *room.Room) *reach {
	return &reach{r: r, gate: pass.FromEnv("mailroom")}
}

// trips is worked out anew whenever the trip list is, so that a trip that came in a
// minute ago is kept from other agencies like any other.
func (x *reach) trips() map[string][]string {
	book := x.r.Book()
	if o := x.have.Load(); o != nil && o.book == book {
		return o.of
	}
	of := map[string][]string{}
	for _, t := range book.Trips {
		for _, id := range []string{t.TripID, t.ClaimID} {
			if id != "" && !slices.Contains(of[id], t.AgencyID) {
				of[id] = append(of[id], t.AgencyID)
			}
		}
	}
	x.have.Store(&owners{book, of})
	return of
}

func (x *reach) guard(next http.Handler) http.Handler {
	if x.gate == nil {
		return next
	}
	return x.gate.Guard([]string{"/healthz"}, next)
}

// may gives the agencies a request may reach. No agency, "", needs all of them: nobody
// knows yet whose patient that paper is about.
func (x *reach) may(q *http.Request, what string) func(agencyID string) bool {
	if x.gate == nil {
		return func(string) bool { return true }
	}
	p := pass.From(q.Context())
	return func(id string) bool { return p.Can(what, "*") || id != "*" && p.Can(what, id) }
}

var word = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9_.-]*[A-Za-z0-9]`)

// covers says whether everything a paper names belongs to those agencies. A payment
// list with one line about another agency's patient is not shown at all.
func (x *reach) covers(may func(string) bool, d *room.Document) bool {
	if !may(d.Match.AgencyID) {
		return false
	}
	names := append([]string{d.Match.TripID, d.Match.ClaimID}, d.Match.TripIDs...)
	for _, l := range d.PaymentLines {
		if l.Matched && !may(l.AgencyID) || !l.Matched && !may("") {
			return false
		}
		names = append(names, l.TripID, l.ClaimID)
	}
	// The reasons are sentences, and may name a trip that also came close.
	for _, r := range d.Reasons {
		names = append(names, word.FindAllString(r.Message, -1)...)
	}
	trips := x.trips()
	for _, id := range names {
		if in := trips[id]; len(in) > 0 && !slices.ContainsFunc(in, may) {
			return false
		}
	}
	return true
}

func (x *reach) only(q *http.Request, what string, ds []*room.Document) []*room.Document {
	if x.gate == nil {
		return ds
	}
	may, out := x.may(q, what), []*room.Document{}
	for _, d := range ds {
		if x.covers(may, d) {
			out = append(out, d)
		}
	}
	return out
}

// get reads one paper. Someone else's looks exactly like one that does not exist.
func (x *reach) get(q *http.Request, what, id string) (*room.Document, error) {
	d, err := x.r.Store.Get(id)
	if err == nil && x.gate != nil && !x.covers(x.may(q, what), d) {
		return nil, fs.ErrNotExist
	}
	return d, err
}

// decide checks a decision before it is taken, and fills in who made it.
func (x *reach) decide(q *http.Request, id string, in *room.Decision) error {
	if x.gate == nil {
		return nil
	}
	if _, err := x.get(q, look, id); err != nil {
		return err
	}
	if _, err := x.get(q, work, id); err != nil {
		return errNotYours
	}
	may := x.may(q, work)
	for _, a := range x.trips()[in.TripID] {
		if !may(a) {
			return errNotYours
		}
	}
	p := pass.From(q.Context())
	in.By = p.Name + " (" + p.UserID + ")"
	return nil
}
