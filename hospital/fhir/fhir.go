package fhir

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"loadedmile/hospital/match"
	"loadedmile/hospital/visit"
)

// Scope is what is asked for when the hospital names nothing else.
const Scope = "system/Patient.rs system/Encounter.rs system/Coverage.rs"

// Busy is a server that wants to be left alone for a while.
type Busy struct{ Wait time.Duration }

func (b Busy) Error() string {
	return fmt.Sprintf("the hospital's server is busy. It asks to wait %v", b.Wait)
}

// Rest is how long to leave it alone.
func (b Busy) Rest() time.Duration { return b.Wait }

// Client asks hospitals.
type Client struct {
	Key *Key
	Now func() time.Time
	web *http.Client

	mu     sync.Mutex
	tokens map[string]token
}

type token struct {
	value string
	until time.Time
}

// New makes a client.
func New(k *Key) *Client {
	return &Client{Key: k, Now: time.Now, tokens: map[string]token{}, web: &http.Client{Timeout: 40 * time.Second,
		// A server that sends us elsewhere would get the token there.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

const longest = 8 << 20

func (c *Client) do(req *http.Request, into any) error {
	res, err := c.web.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) { // the address holds the patient's name
			err = u.Err
		}
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, longest+1))
	if err != nil {
		return err
	}
	if len(b) > longest {
		return errors.New("the answer is too long")
	}
	switch {
	case res.StatusCode == 429 || res.StatusCode == 503:
		wait := 5 * time.Minute
		if n, err := time.ParseDuration(res.Header.Get("Retry-After") + "s"); err == nil && n > 0 && n < 24*time.Hour {
			wait = n
		}
		return Busy{wait}
	case res.StatusCode != 200:
		return status{res.StatusCode, reason(b)}
	}
	if err := json.Unmarshal(b, into); err != nil {
		return errors.New("the answer is not JSON")
	}
	return nil
}

type status struct {
	code int
	why  string
}

func (s status) Error() string {
	return strings.TrimSpace(fmt.Sprintf("the hospital's server answers %d. %s", s.code, s.why))
}

// reason finds what an error says, without anything the server repeats from the question.
func reason(b []byte) string {
	var o struct {
		Error string
		Issue []struct{ Code string }
	}
	if json.Unmarshal(b, &o) != nil {
		return ""
	}
	if len(o.Issue) > 0 {
		o.Error = o.Issue[0].Code
	}
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r == '_' || r == '-' {
			return r
		}
		return -1
	}, o.Error[:min(40, len(o.Error))])
}

func (c *Client) token(ctx context.Context, f *visit.FHIR) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := f.URL + " " + f.ClientID
	if t := c.tokens[k]; t.until.After(c.Now()) {
		return t.value, nil
	}
	req, err := http.NewRequestWithContext(ctx, "GET", f.URL+"/.well-known/smart-configuration", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	var conf struct {
		Token string   `json:"token_endpoint"`
		Algs  []string `json:"token_endpoint_auth_signing_alg_values_supported"`
	}
	if err := c.do(req, &conf); err != nil {
		return "", fmt.Errorf("asking how to sign in: %w", err)
	}
	u, err := url.Parse(conf.Token)
	if err != nil || u.Host == "" || u.Scheme != "https" && !here(u) {
		return "", errors.New("the hospital names no safe address to sign in at")
	}
	if len(conf.Algs) > 0 && !slices.Contains(conf.Algs, "ES384") {
		return "", errors.New("the hospital does not take ES384 signatures")
	}
	note, err := c.Key.ticket(f.ClientID, conf.Token, c.Now())
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {cmp.Or(f.Scope, Scope)}, "client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"}, "client_assertion": {note}}
	req, err = http.NewRequestWithContext(ctx, "POST", conf.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var t struct {
		Token string `json:"access_token"`
		Type  string `json:"token_type"`
		In    int    `json:"expires_in"`
	}
	if err := c.do(req, &t); err != nil {
		return "", fmt.Errorf("signing in: %w", err)
	}
	if t.Token == "" || !strings.EqualFold(t.Type, "bearer") {
		return "", errors.New("signing in gave no token")
	}
	c.tokens[k] = token{t.Token, c.Now().Add(time.Duration(max(t.In, 60)-30) * time.Second)}
	return t.Token, nil
}

func here(u *url.URL) bool {
	return u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost")
}

func (c *Client) get(ctx context.Context, f *visit.FHIR, address string, into any) error {
	for try := range 2 {
		t, err := c.token(ctx, f)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
		if err != nil {
			return errors.New("the address can not be used")
		}
		req.Header.Set("Authorization", "Bearer "+t)
		req.Header.Set("Accept", "application/fhir+json")
		err = c.do(req, into)
		var s status
		if errors.As(err, &s) && s.code == 401 && try == 0 { // the token was taken back early
			c.mu.Lock()
			delete(c.tokens, f.URL+" "+f.ClientID)
			c.mu.Unlock()
			continue
		}
		return err
	}
	return nil
}

type bundle struct {
	Link []struct {
		Relation string
		URL      string `json:"url"`
	}
	Entry []struct {
		Resource json.RawMessage
		Search   struct{ Mode string }
	}
}

// all reads a search to its end. A next page has to be at the same server.
func (c *Client) all(ctx context.Context, f *visit.FHIR, kind string, q url.Values, each func(json.RawMessage) error) error {
	next := f.URL + "/" + kind + "?" + q.Encode()
	home, err := url.Parse(f.URL)
	if err != nil {
		return err
	}
	for range 20 {
		var b bundle
		if err := c.get(ctx, f, next, &b); err != nil {
			return err
		}
		for _, e := range b.Entry {
			if e.Search.Mode == "outcome" {
				continue
			}
			if err := each(e.Resource); err != nil {
				return err
			}
		}
		next = ""
		for _, l := range b.Link {
			if l.Relation == "next" {
				u, err := home.Parse(l.URL)
				if err != nil || u.Host != home.Host || u.Scheme != home.Scheme {
					return errors.New("the next page is at another server")
				}
				next = u.String()
			}
		}
		if next == "" {
			return nil
		}
	}
	return nil
}

// Ask finds what the hospital knows about the patient of a trip. It asks by name and birth
// date, and only about days around the ride.
func (c *Client) Ask(ctx context.Context, h *visit.Hospital, t *match.Trip) ([]*visit.Event, error) {
	f := h.FHIR
	p := t.Patient
	who := visit.Person{Last: p.Last, First: p.First}
	if f == nil || p.DOB == "" || who.Unnamed() {
		return nil, nil
	}
	day, err := time.Parse(visit.Day, t.Date)
	if err != nil {
		return nil, err
	}
	var out []*visit.Event
	seen := map[string]bool{}
	var patients []patient
	if err := c.all(ctx, f, "Patient", url.Values{"family": {p.Last}, "birthdate": {p.DOB}}, func(b json.RawMessage) error {
		var x patient
		if json.Unmarshal(b, &x) == nil && x.Kind == "Patient" && x.ID != "" && !seen[x.ID] && len(patients) < 10 {
			seen[x.ID] = true
			patients = append(patients, x)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("asking for the patient: %w", err)
	}
	first := day.AddDate(0, 0, -1)
	if t.Way == "from" {
		first = day.AddDate(0, 0, -60)
	}
	for _, x := range patients {
		var stays []encounter
		if err := c.all(ctx, f, "Encounter", url.Values{"patient": {x.ID}, "date": {"ge" + first.Format(visit.Day), "le" + day.AddDate(0, 0, 1).Format(visit.Day)}}, func(b json.RawMessage) error {
			var e encounter
			if json.Unmarshal(b, &e) == nil && e.Kind == "Encounter" && e.ID != "" {
				stays = append(stays, e)
			}
			return nil
		}); err != nil {
			return nil, fmt.Errorf("asking for the visits: %w", err)
		}
		if len(stays) == 0 {
			continue // known there, and not on these days
		}
		var cards []visit.Card
		known := false
		if err := c.all(ctx, f, "Coverage", url.Values{"patient": {x.ID}}, func(b json.RawMessage) error {
			var v coverage
			if json.Unmarshal(b, &v) != nil || v.Kind != "Coverage" || v.Status == "cancelled" || v.Status == "entered-in-error" || v.Status == "draft" {
				return nil
			}
			known = true
			name := ""
			for _, o := range v.Payor {
				if o.Display != "" {
					name = o.Display
				} else if id, ok := strings.CutPrefix(o.Reference, "Organization/"); ok && name == "" {
					var org struct{ Name string }
					if err := c.get(ctx, f, f.URL+"/Organization/"+url.PathEscape(id), &org); err == nil {
						name = org.Name
					}
				}
			}
			cards = append(cards, v.card(h, name))
			return nil
		}); err != nil {
			return nil, fmt.Errorf("asking for the insurance: %w", err)
		}
		slices.SortStableFunc(cards, func(a, b visit.Card) int { return a.Order() - b.Order() })
		for _, e := range stays {
			out = append(out, events(h, &x, &e, cards, known, c.Now())...)
		}
	}
	return out, nil
}

type identifier struct {
	Type struct {
		Coding []struct{ Code string }
	}
	Value string
}

func number(l []identifier, kind string) string {
	for _, i := range l {
		for _, c := range i.Type.Coding {
			if c.Code == kind && i.Value != "" {
				return strings.ToUpper(i.Value)
			}
		}
	}
	return ""
}

type meta struct {
	Updated  string `json:"lastUpdated"`
	Security []struct{ Code string }
}

type patient struct {
	Kind       string `json:"resourceType"`
	ID         string
	Meta       meta
	Identifier []identifier
	Name       []struct {
		Use, Family string
		Given       []string
		Suffix      []string
	}
	Telecom []struct{ System, Value, Use string }
	Gender  string
	Birth   string `json:"birthDate"`
	Died    bool   `json:"deceasedBoolean"`
	DiedAt  string `json:"deceasedDateTime"`
	Address []struct {
		Use, Type, City, State string
		ZIP                    string `json:"postalCode"`
		Line                   []string
		Period                 period
	}
}

type period struct{ Start, End string }

type encounter struct {
	Kind       string `json:"resourceType"`
	ID         string
	Meta       meta
	Identifier []identifier
	Status     string
	Class      struct{ Code string }
	History    []struct {
		Class  struct{ Code string }
		Period period
	} `json:"classHistory"`
	Period   period
	Hospital struct {
		Left struct {
			Coding []struct{ Code string }
		} `json:"dischargeDisposition"`
	} `json:"hospitalization"`
}

type coverage struct {
	Kind         string `json:"resourceType"`
	Status       string
	Identifier   []identifier
	SubscriberID string `json:"subscriberId"`
	Relationship struct {
		Coding []struct{ Code string }
	}
	Period period
	Payor  []struct{ Reference, Display string }
	Class  []struct {
		Type struct {
			Coding []struct{ Code string }
		}
		Value, Name string
	}
	Order int
}

func (v *coverage) card(h *visit.Hospital, payer string) visit.Card {
	c := visit.Card{Payer: payer, Member: v.SubscriberID}
	if c.Member == "" {
		c.Member = number(v.Identifier, "MB")
	}
	for _, x := range v.Class {
		for _, k := range x.Type.Coding {
			switch k.Code {
			case "group":
				c.Group = x.Value
			case "plan":
				c.Plan = strings.ToUpper(x.Value)
				if c.Payer == "" {
					c.Payer = x.Name
				}
			}
		}
	}
	if p := v.Period; len(p.Start) >= 10 {
		c.From = p.Start[:10]
	}
	if p := v.Period; len(p.End) >= 10 {
		c.To = p.End[:10]
	}
	rel := ""
	if r := v.Relationship.Coding; len(r) > 0 {
		rel = r[0].Code
	}
	c.Finish(h, rel)
	c.SetOrder(cmp.Or(v.Order, 1000))
	return c
}

// classes are FHIR's words for what HL7 messages call E, I, O and P.
var classes = map[string]string{"EMER": "E", "IMP": "I", "ACUTE": "I", "NONAC": "I", "OBSENC": "OBS", "AMB": "O", "SS": "O", "PRENC": "P", "VR": "O"}

var leaves = map[string]string{"home": "01", "other-hcf": "02", "hosp": "50", "long": "63", "aadvice": "07", "exp": "20", "psy": "65", "rehab": "62", "snf": "03"}

func at(s string) (time.Time, string) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, s
	}
	if t, err := time.Parse(visit.Day, s); err == nil {
		return t, s
	}
	return time.Time{}, ""
}

// events tells an encounter as the messages a hospital would have sent about it.
func events(h *visit.Hospital, x *patient, e *encounter, cards []visit.Card, known bool, now time.Time) []*visit.Event {
	zone := h.Place()
	p := visit.Person{Sex: map[string]string{"male": "M", "female": "F"}[x.Gender], DOB: x.Birth, Died: x.DiedAt}
	if x.Died && p.Died == "" {
		p.Died = "yes"
	}
	if t, s := at(p.Died); len(s) > 10 {
		p.Died = t.In(zone).Format(time.RFC3339)
	}
	for _, n := range x.Name {
		if (p.Last == "" || n.Use == "official") && n.Family != "" && n.Use != "old" && n.Use != "maiden" {
			p.Last, p.First, p.Middle, p.Suffix = n.Family, "", "", strings.Join(n.Suffix, " ")
			if len(n.Given) > 0 {
				p.First, p.Middle = n.Given[0], strings.Join(n.Given[1:], " ")
			}
		}
	}
	for _, t := range x.Telecom {
		if t.System == "phone" && t.Use != "old" && t.Use != "work" && p.Phone == "" {
			p.Phone = visit.Phone(t.Value)
		}
	}
	for _, a := range x.Address {
		if a.Use != "old" && a.Period.End == "" && len(a.Line) > 0 && a.City != "" && (p.Address == nil || a.Type == "postal") {
			p.Address = &visit.Address{Street: strings.Join(a.Line, ", "), City: a.City, State: strings.ToUpper(a.State), ZIP: a.ZIP}
		}
	}
	for _, s := range append(x.Meta.Security, e.Meta.Security...) {
		p.Private = p.Private || s.Code == "R" || s.Code == "V"
	}
	base := visit.Event{MRN: cmp.Or(number(x.Identifier, "MR"), "FHIR-"+strings.ToUpper(x.ID)), Visit: cmp.Or(number(e.Identifier, "VN"), number(e.Identifier, "AN"), "FHIR-"+strings.ToUpper(e.ID)), Person: p}
	start, admit := at(e.Period.Start)
	end, discharge := at(e.Period.End)
	if len(admit) > 10 {
		admit = start.In(zone).Format(time.RFC3339)
	}
	if len(discharge) > 10 {
		discharge = end.In(zone).Format(time.RFC3339)
	}
	var out []*visit.Event
	add := func(typ, class string, happened time.Time, n int) *visit.Event {
		v := base
		v.Type, v.Class, v.Admit = typ, class, admit
		if class == "OBS" {
			v.Class, v.Obs = "O", true
		}
		// Each step keeps its place in time. The last one is as new as the question.
		v.Sent = now.UTC().Truncate(time.Second).Add(time.Duration(n) * time.Millisecond)
		v.Happened = happened
		out = append(out, &v)
		return &v
	}
	n := 0
	for _, s := range e.History {
		if t, _ := at(s.Period.Start); classes[s.Class.Code] != "" && !t.IsZero() {
			add("A08", classes[s.Class.Code], t, n)
			n++
		}
	}
	typ, class := "A08", classes[e.Class.Code]
	switch e.Status {
	case "cancelled", "entered-in-error":
		out = nil
		typ = "A23"
	case "planned":
		typ, class = "A05", "P"
	}
	last := add(typ, class, cmp.Or(start, now), n)
	if typ == "A08" {
		last.Discharge = discharge
		for _, d := range e.Hospital.Left.Coding {
			last.Left = cmp.Or(leaves[d.Code], last.Left, strings.ToUpper(d.Code))
		}
		if e.Status == "finished" && discharge == "" {
			last.Type = "A03"
		}
	}
	last.Cards, last.HasCards = cards, known
	// The same answer to the same question is one message, however often it is asked.
	b, _ := json.Marshal(struct {
		P visit.Event
		E *encounter
		C []visit.Card
	}{base, e, cards})
	sum := sha256.Sum256(b)
	for i, v := range out {
		v.Control = fmt.Sprintf("FHIR-%s-%d", hex.EncodeToString(sum[:10]), i)
	}
	return out
}
