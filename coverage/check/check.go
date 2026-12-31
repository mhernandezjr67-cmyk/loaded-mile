package check

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"

	"loadedmile/coverage/x12"
)

// Carrier takes one question to a payer and brings back the raw answer. Any
// error means no answer came, and the question may be asked again.
type Carrier interface {
	Exchange(ctx context.Context, p *Payer, question []byte) ([]byte, error)
}

// StatusCarrier does the same for questions about claims.
type StatusCarrier interface {
	ExchangeStatus(ctx context.Context, p *Payer, question []byte) ([]byte, error)
}

// AuthCarrier carries requests to approve rides. An error that wraps ErrNotSent
// means the request certainly never left. After any other error it may have.
type AuthCarrier interface {
	ExchangeAuth(ctx context.Context, p *Payer, question []byte) ([]byte, error)
	ExchangeInquiry(ctx context.Context, p *Payer, question []byte) ([]byte, error)
}

// ErrNotSent marks a request that never reached the payer.
var ErrNotSent = errors.New("not sent")

// ErrSetup marks an error that trying again will not cure.
var ErrSetup = errors.New("setup")

type Checker struct {
	Config  *Config
	Carrier Carrier
	Now     func() time.Time
	Rulings func(q *Question) map[string]Ruling               // by problem_id; may be nil
	Keep    func(trace string, question, answer []byte) error // may be nil; the raw files are the proof
	Trace   func() (string, int)                              // may be nil
}

var mbi = regexp.MustCompile(`^[1-9][AC-HJKMNP-RT-Y][AC-HJKMNP-RT-Y0-9][0-9][AC-HJKMNP-RT-Y][AC-HJKMNP-RT-Y0-9][0-9][AC-HJKMNP-RT-Y]{2}[0-9]{2}$`)

type ask struct {
	p       *Payer
	because string
	number  string // the member number, when a card gives this payer's
	card    bool   // the patient showed its card
	expect  bool   // another payer says this one covers the patient
}

type run struct {
	c        *Checker
	q        *Question
	ag       *Agency
	out      *Result
	queue    []ask
	queued   map[string]int // payer_id to its place in the queue
	results  map[string]*Asked
	covers   map[string]*Cover
	order    []string
	rules    map[string]Ruling
	replaced bool // a Medicare Advantage plan stands in for Medicare
	plan     bool
	qmb      bool
	basis    string
	people   []person // the patient as payers know them, found by member number
	noNumber string   // Medicare could not be asked: its number is not known
}

// person is the patient's name and birth date, as one side writes them.
type person struct{ last, first, birth string }

func (r *run) chart() person { return person{r.q.LastName, r.q.FirstName, r.q.BirthDate} }

// NewTrace makes a trace number no other question has, and a control number.
func NewTrace() (string, int) {
	const letters = "ABCDEFGHJKMNPQRSTVWXYZ0123456789"
	b := make([]byte, 16)
	rand.Read(b)
	for i := range b {
		b[i] = letters[int(b[i])%len(letters)]
	}
	n, _ := rand.Int(rand.Reader, big.NewInt(999999999))
	return "LM" + string(b), int(n.Int64()) + 1
}

// Check runs the whole search. It returns an error only for a bad question.
// Everything that went wrong on the way is a Problem, and then Complete is false.
func (c *Checker) Check(ctx context.Context, q Question) (*Result, error) {
	if err := q.Check(); err != nil {
		return nil, err
	}
	r := &run{c: c, q: &q, queued: map[string]int{}, results: map[string]*Asked{}, covers: map[string]*Cover{},
		out: &Result{CheckedOn: c.Now().Format(time.DateOnly), Covers: []Cover{}, Asked: []Asked{}, Problems: []Problem{}}}
	for i := range c.Config.Agencies {
		if c.Config.Agencies[i].AgencyID == q.AgencyID {
			r.ag = &c.Config.Agencies[i]
		}
	}
	if r.ag == nil {
		return nil, fmt.Errorf("agency_id %q is not in the setup", q.AgencyID)
	}
	if c.Rulings != nil {
		r.rules = c.Rulings(&q)
	}
	r.plan65()
	for i := 0; i < len(r.queue); i++ {
		r.one(ctx, r.queue[i])
		r.again(ctx, i)
	}
	r.finish()
	return r.out, nil
}

func (r *run) add(a ask) {
	if i, ok := r.queued[a.p.PayerID]; ok {
		if a.expect && !r.queue[i].expect {
			r.queue[i].expect = true
			if x := r.results[a.p.PayerID]; x != nil && x.Result != "covered" && x.Result != "unsettled" {
				r.problem("payers_disagree", a.p.PayerID, "", a.because+", and "+a.p.Name+" says: "+x.Why, false)
			}
		}
		return
	}
	r.queued[a.p.PayerID] = len(r.queue)
	r.queue = append(r.queue, a)
}

func (r *run) byName(name string) *Payer {
	k := key(name)
	for i := range r.c.Config.Payers {
		p := &r.c.Config.Payers[i]
		for _, n := range append([]string{p.Name, p.PayerID, p.OfficeAllyID}, p.OtherNames...) {
			if k != "" && key(n) == k {
				return p
			}
		}
	}
	return nil
}

// plan65 decides whom to ask at the start.
func (r *run) plan65() {
	medicare := "" // a Medicare number, on whichever card
	for _, c := range r.cards() {
		name, number := c.PayerName, key(c.MemberID)
		isMBI := r.isMBI(number)
		if isMBI && medicare == "" {
			medicare = number
		}
		card := r.byName(name)
		if card != nil {
			x := ask{p: card, card: true, because: "the card names it"}
			if !isMBI || card.Kind == "medicare" {
				x.number = number
			}
			r.add(x)
		} else if key(name) != "" || number != "" && !isMBI {
			what := "the insurance on the card is not in the setup"
			if name != "" {
				what = fmt.Sprintf("%q, the insurance on the card, is not in the setup", name)
			}
			r.problem("unknown_payer", "", key(name)+number, what, false)
		}
	}
	senior := r.q.BirthDate == "" || r.q.ServiceDate >= medicareStart(r.q.BirthDate)
	for i := range r.c.Config.Payers {
		p := &r.c.Config.Payers[i]
		switch {
		case p.Kind == "medicare" && medicare != "":
			r.add(ask{p: p, because: "the member number is a Medicare number", number: medicare})
		case p.Ask == "always":
			r.add(ask{p: p, because: "every patient is checked with it"})
		case p.Ask == "from_65" && senior:
			r.add(ask{p: p, because: "the patient is 65 or older, or the birth date is not known"})
		}
	}
}

// medicareStart is the first day of the month someone turns 65, or of the month
// before for people born on the first of a month.
func medicareStart(birth string) string {
	d, err := time.Parse(time.DateOnly, birth)
	if err != nil {
		return ""
	}
	d = d.AddDate(65, 0, -1)
	return time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

// problem notes what stands in the way, unless a person has already settled it.
func (r *run) problem(code, payer, about, why string, again bool) {
	h := sha256.Sum256([]byte(strings.Join([]string{r.q.AgencyID, key(r.q.LastName), key(r.q.FirstName), r.q.BirthDate, r.q.ServiceDate, code, payer, about}, "\x1f")))
	p := Problem{"prb-" + hex.EncodeToString(h[:8]), code, payer, why, again}
	if _, ok := r.rules[p.ProblemID]; ok {
		return
	}
	for _, x := range r.out.Problems {
		if x.ProblemID == p.ProblemID {
			return
		}
	}
	r.out.Problems = append(r.out.Problems, p)
}

// again goes back to payers that did not know the patient, once a later payer has
// corrected the name or birth date they were asked with.
func (r *run) again(ctx context.Context, last int) {
	for i := 0; i <= last; i++ {
		k := r.queue[i]
		id := k.p.PayerID
		res := r.results[id]
		if res.known == len(r.people) || res.Result != "not_found" && !res.wrong {
			continue
		}
		kept := r.out.Problems[:0]
		for _, p := range r.out.Problems {
			if p.PayerID != id {
				kept = append(kept, p)
			}
		}
		r.out.Problems = kept
		n := len(r.people)
		r.one(ctx, k)
		if len(r.people) > n {
			i = -1 // this payer corrected something too
		}
	}
}

func (r *run) fact(name, number string, who person) string {
	switch name {
	case "member_id":
		return number
	case "last_name":
		return who.last
	case "first_name":
		return x12.Clean(who.first)
	}
	return who.birth
}

// one asks one payer, trying each search the payer accepts until one settles it.
func (r *run) one(ctx context.Context, k ask) {
	p := k.p
	res := r.results[p.PayerID]
	if res == nil {
		res = &Asked{PayerID: p.PayerID, Because: k.because, Traces: []string{}}
		r.results[p.PayerID] = res
		r.order = append(r.order, p.PayerID)
	}
	res.Result, res.Why, res.wrong, res.known = "unsettled", "", false, len(r.people)
	stuck := func(code, why string, again bool) {
		res.Result, res.Why = "unsettled", why
		r.problem(code, p.PayerID, "", p.Name+": "+why, again)
	}
	today := r.c.Now().Format(time.DateOnly)
	switch age := days(r.q.ServiceDate, today); {
	case age > p.PastDays:
		stuck("too_old", fmt.Sprintf("it answers only for the last %d days", p.PastDays), false)
		return
	case -age > p.FutureDays:
		stuck("too_early", fmt.Sprintf("it answers for at most %d days ahead", p.FutureDays), false)
		return
	}
	missing, fewest, last := "", len(facts)+1, refusal{}
	lastCodes := ""
	asked := map[string]bool{}
	unknown := "" // it looked for the person and has nobody
	// The name on this payer's own card comes first, then the patient as another
	// payer has them on file, then the chart.
people:
	for _, who := range slices.Concat(r.onCards(p), r.people, []person{r.chart()}) {
		for _, search := range p.Searches {
			use, gap, gaps := map[string]string{}, "", 0
			for _, f := range search {
				if use[f] = r.fact(f, k.number, who); use[f] == "" {
					gap = f
					gaps++
				}
			}
			if gap != "" {
				if gaps < fewest { // name the fact that is closest to being enough
					missing, fewest = gap, gaps
				}
				continue
			}
			if s := fmt.Sprint(use); asked[s] {
				continue
			} else {
				asked[s] = true
			}
			a, err := r.send(ctx, p, res, use)
			if err != nil {
				if errors.Is(err, ErrSetup) {
					stuck("not_set_up", err.Error(), false)
				} else {
					stuck("no_answer", err.Error(), true)
				}
				return
			}
			if a.Kind != "271" {
				stuck("question_refused", "its system refused the question itself ("+a.Kind+")", false)
				return
			}
			if len(a.Rejects) == 0 {
				r.hear(k, res, a, use["member_id"] != "", who)
				return
			}
			last, lastCodes = refused(a.Rejects)
			switch last.kind {
			case "later":
				stuck("no_answer", last.why, true)
				return
			case "person":
				stuck("refused", last.why+" (code "+lastCodes+")", false)
				return
			case "not_found":
				if use["member_id"] == "" { // it looked for the person, not for a number that may be mistyped
					unknown = last.why
					continue people
				}
			}
		}
	}
	switch {
	case unknown != "" && k.card:
		stuck("card_not_found", unknown+", though the patient's card names it; check the card", false)
		res.wrong = true
	case unknown != "":
		res.Result, res.Why = "not_found", unknown
		if k.expect {
			r.problem("payers_disagree", p.PayerID, "", k.because+", and "+p.Name+" says: "+unknown, false)
		}
	case last.kind != "":
		stuck("details_wrong", last.why+" (code "+lastCodes+"); check the card", false)
		res.wrong = true
	case missing == "member_id" && p.Kind == "medicare":
		res.Why = "it answers only with the patient's Medicare number"
		r.noNumber = p.PayerID // whether that matters is decided at the end
	default:
		stuck("facts_missing", "the question needs the patient's "+strings.ReplaceAll(missing, "_", " "), false)
	}
}

// send asks once, and once more when nothing usable came back.
func (r *run) send(ctx context.Context, p *Payer, res *Asked, use map[string]string) (*x12.Answer, error) {
	var last error
	for range 2 {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("the check was stopped before it answered")
		}
		next := r.c.Trace
		if next == nil {
			next = NewTrace
		}
		trace, control := next()
		sex := ""
		if p.SendsSex && (r.q.Sex == "M" || r.q.Sex == "F") {
			sex = r.q.Sex
		}
		raw, err := x12.Question{Envelope: x12.Envelope{Test: r.c.Config.Test, SenderID: r.c.Config.SenderID, ReceiverID: p.ReceiverID, Control: control, Now: r.c.Now(), Separators: p.Separators}, PayerName: p.Name, PayerNumber: p.AskAs, ProviderName: r.ag.Name, NPI: r.ag.NPI,
			Trace: trace, LastName: use["last_name"], FirstName: use["first_name"], MemberID: use["member_id"], BirthDate: use["birth_date"], Sex: sex,
			ServiceDate: r.q.ServiceDate, ServiceTypes: p.ServiceTypes}.Write()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrSetup, err)
		}
		res.Tries++
		res.Traces = append(res.Traces, trace)
		got, err := r.c.Carrier.Exchange(ctx, p, raw)
		if r.c.Keep != nil {
			if e := r.c.Keep(trace, raw, got); e != nil {
				return nil, fmt.Errorf("the answer could not be saved: %v", e)
			}
		}
		if err != nil {
			if errors.Is(err, ErrSetup) {
				return nil, err
			}
			last = fmt.Errorf("no answer came (%v)", err)
			continue
		}
		a, err := x12.Read(got)
		if err != nil {
			last = fmt.Errorf("the answer could not be read: %v", err)
			continue
		}
		if a.Kind == "271" && !has(a.Traces, trace) {
			last = errors.New("the answer belongs to another question")
			continue
		}
		return a, nil
	}
	return nil, last
}

// hear takes one readable answer into the result.
//
// The answer must be about the person asked for, whom another payer may have on
// file with another name or birth date than the chart.
func (r *run) hear(k ask, res *Asked, a *x12.Answer, byNumber bool, me person) {
	p, who := k.p, a.Person()
	stuck := func(code, about, why string) {
		res.Result, res.Why = "unsettled", why
		r.problem(code, p.PayerID, about, p.Name+": "+why, false)
	}
	c := Cover{OfficeAllyID: p.OfficeAllyID, PayerID: p.PayerID, Kind: p.Kind, LastName: who.LastName, FirstName: who.FirstName, BirthDate: who.BirthDate, Sex: who.Sex, MemberID: who.MemberID, Corrected: []string{}, Notes: []string{}}
	fill := func(v *string, chart string) {
		if *v == "" {
			*v = chart
		}
	}
	differs := func(me person) (last, first, birth bool) {
		fn, qn := key(who.FirstName), key(me.first)
		return who.LastName != "" && key(who.LastName) != key(me.last), fn != "" && qn != "" && fn != qn,
			who.BirthDate != "" && me.birth != "" && who.BirthDate != me.birth
	}
	lastOff, firstOff, birthOff := differs(me)
	fn, qn := key(who.FirstName), key(me.first)
	n := 0
	for _, off := range []bool{lastOff, firstOff && fn[0] != qn[0], birthOff} {
		if off {
			n++
		}
	}
	// A twin shares the last name and the birth date, so a different first name is never waved through.
	// Nor is a birth date a generation away: a father and son can share a name.
	if n > 1 || n == 1 && !byNumber || birthOff && !slip(who.BirthDate, me.birth) || firstOff && fn[0] != qn[0] || who.LastName == "" && who.MemberID == "" {
		stuck("different_person", "", fmt.Sprintf("the answer is about %s %s, born %s; check that this is the patient", who.FirstName, who.LastName, who.BirthDate))
		return
	}
	lastOff, firstOff, birthOff = differs(r.chart())
	for _, x := range []struct {
		off  bool
		name string
	}{{lastOff, "last_name"}, {firstOff, "first_name"}, {birthOff, "birth_date"}, {byNumber && who.MemberID != "" && key(who.MemberID) != k.number, "member_id"}, {who.Sex != "" && r.q.Sex != "" && who.Sex != r.q.Sex, "sex"}} {
		if x.off {
			c.Corrected = append(c.Corrected, x.name)
		}
	}
	if byNumber {
		fill(&c.MemberID, k.number)
	}
	fill(&c.LastName, r.q.LastName)
	fill(&c.FirstName, r.q.FirstName)
	fill(&c.BirthDate, r.q.BirthDate)
	fill(&c.Sex, r.q.Sex)
	// Found by number, so this payer means our patient. Others may have them on
	// file the same way.
	if seen := (person{cmp.Or(who.LastName, me.last), cmp.Or(who.FirstName, me.first), cmp.Or(who.BirthDate, me.birth)}); byNumber && (lastOff || firstOff || birthOff) && !slices.Contains(r.people, seen) {
		r.people = append(r.people, seen)
	}
	if a.Patient != nil {
		m := a.Member
		c.Insured = &Insured{m.LastName, m.FirstName, m.MemberID, m.BirthDate, m.Sex, a.Patient.Relation, Address{m.Street, m.City, m.State, m.Zip}}
	}
	if who.DeathDate != "" {
		r.out.DeathDate = who.DeathDate
	}

	m := understand(p, a, r.q.ServiceDate)
	r.out.Hospice = r.out.Hospice || m.hospice
	r.qmb = r.qmb || m.qmb
	if p.Kind == "medicare" {
		r.basis = m.basis
	}
	c.Notes = append(c.Notes, m.notes...)
	switch m.state {
	case "unclear", "silent":
		stuck("unclear", "", m.why)
	case "no":
		res.Result, res.Why = "not_covered", m.why
		if k.expect {
			r.problem("payers_disagree", p.PayerID, "", k.because+", and "+p.Name+" says: "+m.why, false)
		}
	case "yes":
		if c.MemberID == "" {
			stuck("number_missing", "", "it covers the patient and gave no member number")
			break
		}
		res.Result, res.Why = "covered", "in force on the trip date"
		if p.Kind == "texas_medicaid" || p.Kind == "other_medicaid" {
			if m.qmb {
				only := !m.medicaid
				c.QMBOnly = &only
			}
		}
		if m.railroad {
			stuck("railroad_medicare", "", "this is Railroad Medicare, which is billed to its own contractor")
			break
		}
		if m.snf {
			yes := true
			c.SNFPartA = &yes
		}
		r.plan = r.plan || p.Kind == "medicare_advantage"
		r.covers[p.PayerID] = &c
	}
	for _, o := range m.others {
		r.follow(p, &c, o)
	}
}

// slip reports whether two birth dates differ the way a typing mistake does: in
// one part of the date, or with month and day the other way round, and by less
// than a generation.
func slip(a, b string) bool {
	if len(a) != 10 || len(b) != 10 {
		return false
	}
	same := 0
	for _, x := range [][2]int{{0, 4}, {5, 7}, {8, 10}} {
		if a[x[0]:x[1]] == b[x[0]:x[1]] {
			same++
		}
	}
	swapped := a[:4] == b[:4] && a[5:7] == b[8:] && a[8:] == b[5:7]
	apart := days(a, b)
	return (same == 2 || swapped) && max(apart, -apart) < 14*365
}

// follow goes after another payer that an answer names.
func (r *run) follow(from *Payer, c *Cover, o other) {
	name := o.name
	if name == "" {
		name = "a plan it does not name"
	}
	if o.kind == "medicare_advantage" {
		switch o.option {
		case "A", "1":
			c.Notes = addOnce(c.Notes, fmt.Sprintf("the patient is in %s, and Medicare still pays the claims (option %s)", name, o.option))
			return
		case "B", "2":
			r.problem("split_plan", from.PayerID, o.number, fmt.Sprintf("Medicare and %s each pay part of the claims (option %s); ask the plan who pays for an ambulance", name, o.option), false)
			return
		}
		r.replaced = true
		because := fmt.Sprintf("Medicare says the patient is in %s", name)
		if o.number != "" {
			because += " (" + o.number + ")"
		}
		for i := range r.c.Config.Payers {
			if p := &r.c.Config.Payers[i]; o.number != "" && has(p.Contracts, o.number) {
				r.add(ask{p: p, because: because, expect: true, number: r.onCard(p)})
				return
			}
		}
		if p := r.byName(o.name); p != nil && p.Kind == "medicare_advantage" {
			r.add(ask{p: p, because: because, expect: true, number: r.onCard(p)})
			return
		}
		r.problem("unknown_payer", "", "ma"+o.number+key(o.name), because+", which is not in the setup", false)
		return
	}
	if o.kind == "medicaid_plan" {
		if p := r.byName(o.name); p != nil && p != from {
			c.OfficeAllyID, c.PayerID, c.Kind = p.OfficeAllyID, p.PayerID, p.Kind
			c.Notes = addOnce(c.Notes, from.Name+" is run for this patient by "+p.Name)
		} else if p == nil {
			r.problem("unknown_payer", from.PayerID, "mco"+o.number+key(o.name), fmt.Sprintf("%s is run for this patient by %s, which is not in the setup", from.Name, name), false)
		}
		return
	}
	b, first := before[o.kind]
	if first && b.related {
		r.problem("injury_insurance", from.PayerID, o.kind+o.number+key(o.name), fmt.Sprintf("%s lists %s from %s that pays first for one injury or illness; decide whether this trip was for it", from.Name, b.word, name), false)
		return
	}
	because := fmt.Sprintf("%s says %s covers the patient too", from.Name, name)
	if first {
		because = fmt.Sprintf("%s says %s, from %s, pays first", from.Name, b.word, name)
	}
	if p := r.byName(o.name); p != nil {
		if p != from {
			r.add(ask{p: p, because: because, expect: true, number: r.onCard(p)})
		}
		return
	}
	r.problem("unknown_payer", "", o.kind+o.number+key(o.name), because+"; that insurance is not in the setup", false)
}

// onCard is the member number of the card that names this payer.
func (r *run) onCard(p *Payer) string {
	for _, c := range r.cards() {
		if r.byName(c.PayerName) == p && key(c.MemberID) != "" {
			return key(c.MemberID)
		}
	}
	return ""
}

// onCards is the patient as the cards of this payer name them. A card in another
// first name is somebody else's, so it is asked about with the chart's name, and
// the payer's answer then shows the difference.
func (r *run) onCards(p *Payer) (list []person) {
	for _, c := range r.q.OtherCards {
		card, chart := key(c.FirstName), key(r.q.FirstName)
		if r.byName(c.PayerName) == p && c.LastName+c.FirstName != "" && (card == "" || chart == "" || card[0] == chart[0]) {
			list = append(list, person{cmp.Or(c.LastName, r.q.LastName), cmp.Or(c.FirstName, r.q.FirstName), r.q.BirthDate})
		}
	}
	return list
}

func (r *run) isMBI(number string) bool {
	if r.c.Config.Test && strings.HasPrefix(number, "0") { // made-up numbers start with 0, which no real one does
		number = "1" + number[1:]
	}
	return mbi.MatchString(number)
}

// What crews and dispatchers write when there is no card. It names no insurance.
var noCard = []string{"SELFPAY", "SELF", "PRIVATEPAY", "CASH", "NONE", "NA", "NOINSURANCE", "NOTINSURED", "UNINSURED", "UNKNOWN", "UNK", "NOTKNOWN"}

// Of those, the ones that say nobody knows. The others say the patient pays alone.
var notKnown = []string{"NA", "UNKNOWN", "UNK", "NOTKNOWN"}

// cards are all cards the patient showed, the first one first.
func (r *run) cards() []Card {
	list := append([]Card{{PayerName: r.q.PayerName, MemberID: r.q.MemberID}}, r.q.OtherCards...)
	for i, c := range list {
		if has(noCard, key(c.PayerName)) && r.byName(c.PayerName) == nil {
			list[i].PayerName = ""
		}
	}
	return list
}

func (r *run) finish() {
	if r.noNumber != "" {
		if r.plan {
			// The plan pays in Medicare's place. Only Medicare knows of a hospice.
			r.out.HospiceUnknown = true
			r.results[r.noNumber].Why += "; not needed, because a Medicare Advantage plan covers the patient that day"
		} else {
			r.problem("number_needed", r.noNumber, "", r.name(r.noNumber)+": "+r.results[r.noNumber].Why, false)
		}
	}
	r.lostMedicaid()
	for _, id := range r.order {
		r.out.Asked = append(r.out.Asked, *r.results[id])
		c := r.covers[id]
		if c == nil {
			continue
		}
		if c.Kind == "medicare" {
			if r.replaced {
				continue // the plan pays in Medicare's place
			}
			if r.plan {
				r.problem("payers_disagree", id, "plan", "a Medicare Advantage plan says it covers the patient, and Medicare does not show one", false)
			}
		}
		if c.Kind == "medicare" || c.Kind == "medicare_advantage" {
			c.QMB, c.MedicareBasis = r.qmb, r.basis
		}
		r.out.Covers = append(r.out.Covers, *c)
	}
	if len(r.out.Covers) == 0 && len(r.out.Problems) == 0 && !r.asked() {
		r.out.NotAsked = true
		if r.c.Config.AskFirst {
			r.problem("insurance_not_asked", "", "", "no card is on the chart, and nobody we could ask knows the patient; ask the patient or the hospital for the insurance, and look at the hospital's face sheet, before the patient gets a bill", false)
			r.out.NotAsked = len(r.out.Problems) > 0 // a person may have settled it
		}
	}
	r.out.Complete = len(r.out.Problems) == 0
}

// asked says whether somebody has spoken about insurance: a card, or "self pay".
func (r *run) asked() bool {
	for _, c := range append([]Card{{PayerName: r.q.PayerName, MemberID: r.q.MemberID}}, r.q.OtherCards...) {
		if k := key(c.PayerName); key(c.MemberID) != "" || k != "" && !has(notKnown, k) {
			return true
		}
	}
	return false
}

func (r *run) name(id string) string {
	for _, p := range r.c.Config.Payers {
		if p.PayerID == id {
			return p.Name
		}
	}
	return id
}

// lostMedicaid: a Qualified Medicare Beneficiary always has Medicaid. When no
// Medicaid knows one, somebody has a fact wrong.
func (r *run) lostMedicaid() {
	if !r.qmb {
		return
	}
	for _, p := range r.c.Config.Payers {
		if p.Kind != "texas_medicaid" && p.Kind != "other_medicaid" {
			continue
		}
		if r.covers[p.PayerID] != nil {
			return
		}
		for _, x := range r.out.Problems {
			if x.PayerID == p.PayerID {
				return // already somebody's question
			}
		}
	}
	r.problem("payers_disagree", "", "qmb", "Medicare says Medicaid pays this patient's share (QMB), and no Medicaid we asked covers the patient; find out which state's Medicaid it is, or which fact is wrong", false)
}

func days(from, to string) int {
	a, _ := time.Parse(time.DateOnly, from)
	b, _ := time.Parse(time.DateOnly, to)
	return int(b.Sub(a).Hours() / 24)
}
