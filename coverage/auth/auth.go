// Package auth asks a payer to approve planned ambulance rides (278). It sends
// only what the records say, only with a signed physician certification on file,
// and never opens a second request for rides already asked about.
package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"loadedmile/coverage/check"
	"loadedmile/coverage/x12"
)

type Place struct {
	Letter string `json:"letter"` // the modifier letter, such as R or J
	Name   string `json:"name"`
	Street string `json:"street"`
	City   string `json:"city"`
	State  string `json:"state"`
	Zip    string `json:"zip"`
}

type Certification struct {
	DocumentID string `json:"document_id"`
	SignerName string `json:"signer_name"`
	SignedOn   string `json:"signed_on"`
	Certifies  bool   `json:"certifies_necessity"`
}

// Request is what we ask for. Yes/no facts are left out when nobody wrote them down.
type Request struct {
	RequestID     string        `json:"request_id"`
	AgencyID      string        `json:"agency_id"`
	TripID        string        `json:"trip_id"` // the first ride
	PayerID       string        `json:"payer_id"`
	LastName      string        `json:"last_name"`
	FirstName     string        `json:"first_name"`
	BirthDate     string        `json:"birth_date"`
	Sex           string        `json:"sex"`
	MemberID      string        `json:"member_id"`
	Code          string        `json:"code"` // A0426, A0428, A0433 or A0434
	From          string        `json:"from"`
	To            string        `json:"to"`
	Rides         int           `json:"rides"` // each way counts as one
	RoundTrip     bool          `json:"round_trip"`
	Repetitive    bool          `json:"repetitive"`
	MilesTenths   int64         `json:"loaded_miles_tenths"`
	Diagnoses     []string      `json:"diagnoses"`
	Reason        string        `json:"reason"` // the chart's own words
	Stretcher     bool          `json:"moved_by_stretcher,omitempty"`
	BedConfined   bool          `json:"bed_confined,omitempty"`
	Restrained    bool          `json:"physically_restrained,omitempty"`
	Origin        Place         `json:"origin"`
	Destination   Place         `json:"destination"`
	Certification Certification `json:"certification"`
}

// Result is where a request stands.
type Result struct {
	RequestID string   `json:"request_id"`
	Status    string   `json:"status"` // approved, denied, pending, not_needed, needs_person, unsure
	Why       string   `json:"why"`
	Number    string   `json:"number"`     // to put on the claim
	PayerRef  string   `json:"payer_file"` // the payer's own number for a request it has not approved
	ValidFrom string   `json:"valid_from"`
	ValidTo   string   `json:"valid_to"`
	Codes     []string `json:"codes"`
	DecidedBy string   `json:"decided_by"` // the payer, or the person who entered its decision
	AskedOn   string   `json:"asked_on"`
	Trace     string   `json:"trace"`

	LookedAt    string `json:"looked_at,omitempty"`    // when we last asked where it stands
	LookedTrace string `json:"looked_trace,omitempty"` // the name of that question's files
	Looked      string `json:"looked,omitempty"`       // what came of it
}

// Decision is what a person read in a letter or heard on the phone.
type Decision struct {
	RequestID string `json:"request_id"`
	Decision  string `json:"decision"` // approved, denied, or never_arrived
	Number    string `json:"number"`
	ValidFrom string `json:"valid_from"`
	ValidTo   string `json:"valid_to"`
	Person    string `json:"person"`
	Date      string `json:"date"`
	Reason    string `json:"reason"`
}

// Entry is one line of the log. The line is on disk before anything is sent.
type Entry struct {
	At      string   `json:"at"`
	Event   string   `json:"event"` // asking, answer, again, person
	Request *Request `json:"request,omitempty"`
	Result  *Result  `json:"result,omitempty"`
	Person  string   `json:"person,omitempty"`
}

// ErrBad marks a request that cannot be sent as it is. ErrConflict marks one that
// does not fit what is on file.
var ErrBad, ErrConflict = errors.New("bad"), errors.New("conflict")

type Desk struct {
	Config  *check.Config
	Carrier check.AuthCarrier
	Now     func() time.Time
	Keep    func(trace string, question, answer []byte) error
	Log     func(Entry) error
	Trace   func() (string, int)

	mu    sync.Mutex // one at a time, so two calls cannot both open a request
	asked map[string]*file
	order []string
}

type file struct {
	req  Request
	res  Result
	hash string
}

func hash(r Request) string {
	b, _ := json.Marshal(r)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Load takes the log back in after a restart. A request with no answer in the
// log may or may not have reached the payer, and it is treated that way.
func (d *Desk) Load(list []Entry) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked, d.order = map[string]*file{}, nil
	for _, e := range list {
		if e.Request != nil {
			if d.asked[e.Request.RequestID] == nil {
				d.order = append(d.order, e.Request.RequestID)
			}
			d.asked[e.Request.RequestID] = &file{req: *e.Request, hash: hash(*e.Request)}
		}
		if e.Result != nil && d.asked[e.Result.RequestID] != nil {
			d.asked[e.Result.RequestID].res = *e.Result
			if e.Result.Status == "not_sent" {
				d.forget(e.Result.RequestID)
			}
		}
	}
	for id, f := range d.asked {
		if f.res.Status == "" {
			f.res = unsure(id, "the program stopped while it was asking")
		}
	}
}

func unsure(id, why string) Result {
	return Result{RequestID: id, Status: "unsure", Codes: []string{}, Why: why + ". The payer may have the request. Ask them before anything is sent again"}
}

func isDay(s string) bool { _, err := time.Parse(time.DateOnly, s); return err == nil }

func after(day string, n int) string {
	d, _ := time.Parse(time.DateOnly, day)
	return d.AddDate(0, 0, n).Format(time.DateOnly)
}

func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBad, fmt.Sprintf(format, a...))
}

func (r *Request) check(today string) error {
	for _, x := range [][2]string{{"request_id", r.RequestID}, {"agency_id", r.AgencyID}, {"trip_id", r.TripID}, {"payer_id", r.PayerID}, {"last_name", x12.Clean(r.LastName)}, {"first_name", x12.Clean(r.FirstName)}, {"member_id", r.MemberID}, {"reason", x12.Clean(r.Reason)}} {
		if x[1] == "" {
			return bad("%s is empty", x[0])
		}
	}
	for _, x := range [][2]string{{"birth_date", r.BirthDate}, {"from", r.From}, {"to", r.To}} {
		if !isDay(x[1]) {
			return bad("%s must be written YYYY-MM-DD", x[0])
		}
	}
	switch {
	case r.To < r.From:
		return bad("the rides end before they start")
	case r.Code != "A0426" && r.Code != "A0428" && r.Code != "A0433" && r.Code != "A0434":
		return bad("%q is not a planned ambulance ride; an emergency is never asked about first", r.Code)
	case r.Rides < 1 || r.Rides > 400:
		return bad("rides must be 1 to 400")
	case len(r.Origin.Letter) != 1 || len(r.Destination.Letter) != 1 || !strings.Contains("DEGHIJNPRSX", r.Origin.Letter) || !strings.Contains("DEGHIJNPRSX", r.Destination.Letter):
		return bad("each end of the ride needs its modifier letter")
	}
	c := r.Certification
	switch {
	case c.DocumentID == "" || x12.Clean(c.SignerName) == "" || !isDay(c.SignedOn) || c.SignedOn > today:
		return bad("there is no signed physician certification on file, so nothing may be asked")
	case !c.Certifies:
		return bad("the certification does not say an ambulance was needed")
	case r.Repetitive && c.SignedOn < after(r.From, -60):
		return bad("the certification was signed more than 60 days before the first ride")
	}
	return nil
}

// Ask opens a request, or tells where it stands when it was opened before.
func (d *Desk) Ask(ctx context.Context, r Request) (*Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	today := d.Now().Format(time.DateOnly)
	if f := d.asked[r.RequestID]; f != nil {
		if f.hash != hash(r) {
			return nil, fmt.Errorf("%w: request_id %s was used for something else", ErrConflict, r.RequestID)
		}
		out := f.res
		return &out, nil
	}
	if err := r.check(today); err != nil {
		return nil, err
	}
	var ag *check.Agency
	for i := range d.Config.Agencies {
		if d.Config.Agencies[i].AgencyID == r.AgencyID {
			ag = &d.Config.Agencies[i]
		}
	}
	var p *check.Payer
	for i := range d.Config.Payers {
		if d.Config.Payers[i].PayerID == r.PayerID {
			p = &d.Config.Payers[i]
		}
	}
	switch {
	case ag == nil || p == nil:
		return nil, bad("agency_id %q or payer_id %q is not in the setup", r.AgencyID, r.PayerID)
	case p.Auth == nil:
		return nil, bad("%s does not take these requests from a computer; use its form", p.Name)
	}
	for _, id := range d.order {
		if o := d.asked[id]; overlaps(&o.req, &r) && (o.res.Status == "approved" || o.res.Status == "pending" || o.res.Status == "unsure" || o.res.Status == "needs_person") {
			return nil, fmt.Errorf("%w: request %s already asks %s about these rides and is %s", ErrConflict, id, p.Name, o.res.Status)
		}
	}
	next := d.Trace
	if next == nil {
		next = check.NewTrace
	}
	trace, control := next()
	sex := ""
	if r.Sex == "M" || r.Sex == "F" {
		sex = r.Sex
	}
	conditions := []string{"09"} // medically necessary: the certification says so, and check() made sure of it
	for _, x := range []struct {
		yes  bool
		code string
	}{{r.Stretcher, "04"}, {r.Restrained, "07"}, {r.BedConfined, "12"}} {
		if x.yes {
			conditions = append(conditions, x.code)
		}
	}
	stop := func(p Place) x12.Stop {
		return x12.Stop{Letter: p.Letter, Name: p.Name, Street: p.Street, City: p.City, State: p.State, Zip: p.Zip}
	}
	raw, err := x12.AuthRequest{Envelope: x12.Envelope{Test: d.Config.Test, SenderID: d.Config.SenderID, ReceiverID: p.Auth.ReceiverID, Control: control, Now: d.Now(), Separators: p.Separators},
		PayerName: p.Name, PayerNumber: p.Auth.AskAs, ProviderName: ag.Name, NPI: ag.NPI, Trace: trace, LastName: r.LastName, FirstName: r.FirstName, MemberID: r.MemberID, BirthDate: r.BirthDate, Sex: sex, TripRef: r.TripID,
		DateCode: p.Auth.DateCode, From: r.From, To: r.To, Diagnoses: r.Diagnoses, Conditions: conditions, RoundTrip: r.RoundTrip, Miles: r.MilesTenths, Reason: r.Reason, Origin: stop(r.Origin), Destination: stop(r.Destination), Code: r.Code, Rides: r.Rides}.Write()
	if err != nil {
		return nil, bad("%v", err)
	}
	if d.Keep != nil {
		if err := d.Keep(trace, raw, nil); err != nil {
			return nil, fmt.Errorf("nothing was sent, because it could not be saved first: %v", err)
		}
	}
	if err := d.Log(Entry{At: d.stamp(), Event: "asking", Request: &r}); err != nil {
		return nil, fmt.Errorf("nothing was sent, because it could not be saved first: %v", err)
	}
	if d.asked == nil {
		d.asked = map[string]*file{}
	}
	f := &file{req: r, hash: hash(r), res: unsure(r.RequestID, "the answer has not come")}
	d.asked[r.RequestID], d.order = f, append(d.order, r.RequestID)

	got, err := d.Carrier.ExchangeAuth(ctx, p, raw)
	if len(got) > 0 && d.Keep != nil {
		if e := d.Keep(trace, raw, got); e != nil {
			err = fmt.Errorf("the answer could not be saved: %v", e)
		}
	}
	res := Result{}
	if err != nil {
		if errors.Is(err, check.ErrNotSent) || errors.Is(err, check.ErrSetup) { // it certainly never left, so the same request may go again
			d.forget(r.RequestID)
			if e := d.Log(Entry{At: d.stamp(), Event: "answer", Result: &Result{RequestID: r.RequestID, Status: "not_sent", Why: err.Error(), Codes: []string{}, AskedOn: today, Trace: trace}}); e != nil {
				return nil, e
			}
			return nil, err
		}
		res = unsure(r.RequestID, err.Error())
	} else if a, e := x12.ReadAuth(got); e != nil {
		res = unsure(r.RequestID, "the answer could not be read: "+e.Error())
	} else {
		res = decide(&r, p, a, trace)
	}
	res.RequestID, res.AskedOn, res.Trace = r.RequestID, today, trace
	if res.DecidedBy == "" && res.Status != "unsure" {
		res.DecidedBy = p.Name
	}
	if err := d.Log(Entry{At: d.stamp(), Event: "answer", Result: &res}); err != nil {
		return nil, fmt.Errorf("the answer came and could not be saved, so it does not count yet: %v", err)
	}
	f.res = res
	out := res
	return &out, nil
}

func (d *Desk) stamp() string { return d.Now().UTC().Format(time.RFC3339) }

func (d *Desk) forget(id string) {
	delete(d.asked, id)
	for i, x := range d.order {
		if x == id {
			d.order = append(d.order[:i:i], d.order[i+1:]...)
			return
		}
	}
}

// overlaps says whether two requests ask about the same rides. Two single rides
// on one day between other addresses are not the same, such as a transfer from
// one hospital to a second and from there to a third.
func overlaps(a, b *Request) bool {
	if !alike(a, b) {
		return false
	}
	if a.Repetitive || b.Repetitive || a.RoundTrip || b.RoundTrip {
		return true
	}
	return a.Origin.spot() == b.Origin.spot() && a.Destination.spot() == b.Destination.spot()
}

// spot is an address without what people spell in many ways: "2 Example Rd" and
// "2 Example Road" are one.
func (p Place) spot() string {
	zip, _, _ := strings.Cut(p.Zip, "-")
	word, _, _ := strings.Cut(x12.Clean(p.Street), " ")
	if word == "" || word[0] < '0' || word[0] > '9' {
		word = x12.Clean(p.Street)
	}
	return word + "|" + zip[:min(5, len(zip))]
}

// alike says whether a payer that sends back only letters, code and days could
// mean either of two requests.
func alike(a, b *Request) bool {
	same := a.Origin.Letter == b.Origin.Letter && a.Destination.Letter == b.Destination.Letter
	if a.RoundTrip || b.RoundTrip { // a round trip holds both ways
		same = same || a.Origin.Letter == b.Destination.Letter && a.Destination.Letter == b.Origin.Letter
	}
	return same && a.AgencyID == b.AgencyID && a.PayerID == b.PayerID && strings.EqualFold(a.MemberID, b.MemberID) && a.Code == b.Code && a.From <= b.To && b.From <= a.To
}

// decide reads the payer's decision. An approval counts only when it has a
// number and covers every ride and every day that was asked for.
func decide(r *Request, p *check.Payer, a *x12.AuthAnswer, trace string) Result {
	out := Result{Codes: []string{}}
	set := func(status, why string) Result { out.Status, out.Why = status, why; return out }
	if a.Kind != "278" {
		return set("needs_person", p.Name+"'s system refused the request itself ("+a.Kind+")")
	}
	mine := false
	for _, t := range a.Traces {
		mine = mine || t == trace
	}
	if !mine {
		return unsure(r.RequestID, "the answer belongs to another request")
	}
	if len(a.Rejects) > 0 {
		for _, x := range a.Rejects {
			out.Codes = append(out.Codes, x.Reason)
		}
		return set("needs_person", fmt.Sprintf("%s could not take the request (%s, code %s). Correct it and ask again", p.Name, a.Rejects[0].Where, strings.Join(out.Codes, ", ")))
	}
	if n := a.Person; n.LastName != "" && x12.Clean(n.LastName) != x12.Clean(r.LastName) && (n.BirthDate == "" || n.BirthDate != r.BirthDate) {
		return set("needs_person", "the answer is about another person")
	}
	var all []*x12.Decision
	if a.Whole != nil && a.Whole.Action != "" {
		all = append(all, a.Whole)
		out.PayerRef = a.Whole.Ref
	}
	for _, l := range a.Lines {
		if l.Action != "" {
			all = append(all, l)
		}
		if out.PayerRef == "" {
			out.PayerRef = l.Ref
		}
	}
	if len(all) == 0 {
		return set("needs_person", p.Name+" answered without a decision")
	}
	seen := map[string]bool{}
	numbers := map[string]bool{}
	var words []string
	for _, x := range all {
		seen[x.Action] = true
		c := x.Action
		if x.Reason != "" {
			c += ":" + x.Reason
		}
		out.Codes = append(out.Codes, c)
		words = append(words, x.Messages...)
		if x.Number != "" && (x.Action == "A1" || x.Action == "A6" || x.Action == "A2") {
			numbers[x.Number] = true
			out.Number = x.Number
		}
	}
	said := ""
	if len(words) > 0 {
		said = ": " + strings.Join(words, "; ")
	}
	only := func(code string) bool { return seen[code] && len(seen) == 1 }
	keep := out.Number
	switch {
	case only("A4"):
		out.Number = ""
		return set("pending", p.Name+" is looking at it"+said)
	case only("A3"):
		out.Number = ""
		return set("denied", p.Name+" said no"+said)
	case only("NA"):
		out.Number = ""
		return set("not_needed", p.Name+" says these rides need no approval"+said)
	case !only("A1"):
		out.Number = ""
		note := ""
		if keep != "" {
			note = ". It gave the number " + keep
		}
		return set("needs_person", p.Name+" approved only part, changed something, or wants a call ("+strings.Join(out.Codes, ", ")+")"+said+note)
	}
	fail := func(why string) Result {
		out.Number = ""
		return set("needs_person", p.Name+" approved it, but "+why)
	}
	if len(numbers) != 1 {
		return fail("gave no number, or more than one")
	}
	out.ValidFrom, out.ValidTo = r.From, r.To // an approval in full is for what was asked
	for _, x := range all {
		if x.From != "" {
			if x.From > r.From || x.To < r.To {
				return fail(fmt.Sprintf("only for %s to %s", x.From, x.To))
			}
			out.ValidFrom, out.ValidTo = x.From, x.To
		}
	}
	want := map[string]string{r.Origin.Letter + r.Destination.Letter: fmt.Sprint(r.Rides)}
	if r.RoundTrip {
		half := fmt.Sprint(r.Rides / 2)
		want = map[string]string{r.Origin.Letter + r.Destination.Letter: half, r.Destination.Letter + r.Origin.Letter: half}
	}
	for _, l := range a.Lines {
		if l.Code != "" && l.Code != r.Code {
			return fail("for " + l.Code + ", not " + r.Code)
		}
		if w, ok := want[l.Modifiers]; l.Modifiers != "" && !ok || ok && l.Rides != "" && l.Rides != w {
			return fail(fmt.Sprintf("for other rides than we asked about (%s, %s rides)", l.Modifiers, l.Rides))
		}
	}
	return set("approved", p.Name+" approved it"+said)
}

// Decide takes a payer's later word from a person who read or heard it.
func (d *Desk) Decide(x Decision) (*Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	today := d.Now().Format(time.DateOnly)
	f := d.asked[x.RequestID]
	x.Person, x.Reason, x.Number = strings.TrimSpace(x.Person), strings.TrimSpace(x.Reason), strings.TrimSpace(x.Number)
	switch {
	case f == nil:
		return nil, fmt.Errorf("%w: no request %s is on file", ErrConflict, x.RequestID)
	case f.res.Status == "approved" || f.res.Status == "denied" && x.Decision != "approved":
		return nil, fmt.Errorf("%w: it is already %s", ErrConflict, f.res.Status)
	case x.Person == "" || x.Reason == "":
		return nil, bad("it needs the person's name, and where the decision was read or heard")
	case !isDay(x.Date) || x.Date > today:
		return nil, bad("date must be written YYYY-MM-DD and not be in the future")
	}
	res := f.res
	res.DecidedBy, res.Why, res.Codes = x.Person, x.Reason, []string{}
	switch x.Decision {
	case "approved":
		if x.Number == "" || !isDay(x.ValidFrom) || !isDay(x.ValidTo) || x.ValidTo < x.ValidFrom {
			return nil, bad("an approval needs its number and the first and last day it is good for")
		}
		res.Status, res.Number, res.ValidFrom, res.ValidTo = "approved", x.Number, x.ValidFrom, x.ValidTo
	case "denied":
		res.Status, res.Number = "denied", ""
	case "never_arrived":
		if f.res.Status != "unsure" && f.res.Status != "needs_person" {
			return nil, fmt.Errorf("%w: the payer has already answered this request", ErrConflict)
		}
		res.Status = "never_arrived" // a new request may be opened for these rides
	default:
		return nil, bad("decision must be approved, denied or never_arrived")
	}
	if err := d.Log(Entry{At: d.stamp(), Event: "person", Result: &res, Person: x.Person}); err != nil {
		return nil, err
	}
	f.res = res
	out := res
	return &out, nil
}

// For finds the payer's decision about one trip. It looks at that trip only: an
// approval of dialysis rides says nothing about another ride on the same day.
func (d *Desk) For(agency, payer, member, trip, day string) *Result {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := len(d.order) - 1; i >= 0; i-- {
		f := d.asked[d.order[i]]
		if trip == "" || f.req.TripID != trip || f.req.AgencyID != agency || f.req.PayerID != payer || !strings.EqualFold(f.req.MemberID, member) {
			continue
		}
		if f.res.Status == "approved" && day >= f.res.ValidFrom && day <= f.res.ValidTo || f.res.Status == "denied" {
			out := f.res
			return &out
		}
	}
	return nil
}
