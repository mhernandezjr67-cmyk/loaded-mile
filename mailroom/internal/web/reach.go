package web

import (
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"

	"loadedmile/mailroom/internal/pass"
	"loadedmile/mailroom/internal/room"
)

const look, work = "mail.look", "mail.work"

var errNotYours = errors.New("not allowed")

// reach keeps people to the papers of their own agencies.
type reach struct {
	r     *room.Room
	keys  pass.Keys           // nil when the program stands alone
	trips map[string][]string // trip or claim to the agencies that have one by that name
}

func newReach(r *room.Room) *reach {
	x := &reach{r: r}
	file := os.Getenv("LM_ACCESS_KEYS")
	if file == "" {
		return x
	}
	k, err := pass.ReadKeys(file)
	if err != nil {
		log.Printf("nothing is shown until the gate's keys can be read: %v", err)
		k = pass.Keys{}
	}
	x.keys, x.trips = k, map[string][]string{}
	for _, t := range r.Book.Trips {
		for _, id := range []string{t.TripID, t.ClaimID} {
			if id != "" && !slices.Contains(x.trips[id], t.AgencyID) {
				x.trips[id] = append(x.trips[id], t.AgencyID)
			}
		}
	}
	return x
}

func (x *reach) guard(next http.Handler) http.Handler {
	if x.keys == nil {
		return next
	}
	return pass.Guard("mailroom", x.keys, []string{"/healthz"}, next)
}

// may gives the agencies a request may reach. No agency, "", needs all of them: nobody
// knows yet whose patient that paper is about.
func (x *reach) may(q *http.Request, what string) func(agencyID string) bool {
	if x.keys == nil {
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
	for _, id := range names {
		if in := x.trips[id]; len(in) > 0 && !slices.ContainsFunc(in, may) {
			return false
		}
	}
	return true
}

func (x *reach) only(q *http.Request, what string, ds []*room.Document) []*room.Document {
	if x.keys == nil {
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
	if err == nil && x.keys != nil && !x.covers(x.may(q, what), d) {
		return nil, fs.ErrNotExist
	}
	return d, err
}

// decide checks a decision before it is taken, and fills in who made it.
func (x *reach) decide(q *http.Request, id string, in *room.Decision) error {
	if x.keys == nil {
		return nil
	}
	if _, err := x.get(q, look, id); err != nil {
		return err
	}
	if _, err := x.get(q, work, id); err != nil {
		return errNotYours
	}
	may := x.may(q, work)
	for _, a := range x.trips[in.TripID] {
		if !may(a) {
			return errNotYours
		}
	}
	p := pass.From(q.Context())
	in.By = p.Name + " (" + p.UserID + ")"
	return nil
}
