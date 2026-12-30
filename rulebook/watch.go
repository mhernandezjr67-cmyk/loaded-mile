package rulebook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Seen is what a source said the last time a person dealt with it. The shipped
// copy holds only fingerprints of the sentences, not their text.
type Seen struct {
	Address string   `json:"address"`
	On      Date     `json:"on"`
	Hashes  []string `json:"hashes"`
	Text    []string `json:"text,omitempty"`
}

// Draft is a proposed change. Nothing in it is used until a person approves it.
type Draft struct {
	DraftID     string     `json:"draft_id"`
	Kind        string     `json:"kind"` // source_changed, source_problem, new_rates, review_due or by_hand
	SourceID    string     `json:"source_id,omitempty"`
	Title       string     `json:"title"`
	URL         string     `json:"url,omitempty"`
	FoundAt     string     `json:"found_at"`
	ProposedBy  string     `json:"proposed_by"`
	Summary     string     `json:"summary"`
	NewText     []string   `json:"new_text"`
	RemovedText []string   `json:"removed_text"`
	Removed     int        `json:"removed_sentences"`
	Proposals   []Proposal `json:"proposals"`
	// ReadAgain lists rules that cite this source and whose own words are still
	// in it. The change may still matter to them, for example a longer list.
	ReadAgain []string          `json:"rules_to_read_again"`
	Tables    map[string]string `json:"tables,omitempty"`
	Tests     []TestCase        `json:"tests"`
	Status    string            `json:"status"` // pending, approved, rejected or replaced
	Affected  *AffectedReport   `json:"affected,omitempty"`
	DecidedBy string            `json:"decided_by,omitempty"`
	DecidedAt string            `json:"decided_at,omitempty"`
	Note      string            `json:"note,omitempty"`
	Seen      *Seen             `json:"seen,omitempty"`
}

// Proposal is one new rule version. Needs lists what a person must fill in.
type Proposal struct {
	Replaces string   `json:"replaces,omitempty"`
	Rule     *Rule    `json:"rule"`
	Changes  []Change `json:"changes"`
	Needs    []string `json:"needs"`
}

type Change struct {
	Param string `json:"param"`
	From  any    `json:"from"`
	To    any    `json:"to"`
}

// WatchResult says what happened with one source.
type WatchResult struct {
	SourceID string `json:"source_id"`
	Status   string `json:"status"` // unchanged, changed or problem
	Address  string `json:"address,omitempty"`
	Detail   string `json:"detail,omitempty"`
	DraftID  string `json:"draft_id,omitempty"`
}

func builtInSeen() (map[string]*Seen, error) {
	raw, err := builtIn.ReadFile("data/seen.json")
	if err != nil {
		return nil, err
	}
	var m map[string]*Seen
	return m, strict(raw, &m)
}

func (s *Store) seen(id string) (*Seen, error) {
	v := &Seen{}
	if err := s.load("seen/"+id+".json", v); err != nil || v.Address != "" {
		return v, err
	}
	all, err := builtInSeen()
	if err != nil {
		return nil, err
	}
	return all[id], nil
}

func snapshot(p *passage, address string, on Date) *Seen {
	v := &Seen{Address: address, On: on}
	for _, x := range p.pieces() {
		v.Hashes, v.Text = append(v.Hashes, x.Hash), append(v.Text, x.Text)
	}
	return v
}

// Watch reads every official source, or the ones named, and drafts an update
// for each change. It never changes a rule.
func (s *Store) Watch(only []string) ([]WatchResult, error) {
	b, err := s.Book()
	if err != nil {
		return nil, err
	}
	for _, id := range only {
		if b.sources[id] == nil {
			return nil, fmt.Errorf("there is no source called %s", id)
		}
	}
	get := remember(s.get)
	out := []WatchResult{}
	ids := sortedKeys(b.sources)
	for _, id := range ids {
		if len(only) > 0 && !has(only, id) {
			continue
		}
		src := b.sources[id]
		res := WatchResult{SourceID: id, Status: "unchanged"}
		var d *Draft
		switch src.Kind {
		case "cms_rates":
			d, res.Address, err = s.watchRates(b, src, get)
		case "cms_zips":
			d, res.Address, err = s.watchZips(b, src, get)
		default:
			d, res.Address, err = s.watchText(b, src, get)
		}
		if err != nil {
			res.Status, res.Detail = "problem", err.Error()
			if errors.Is(err, errMoved) {
				d = problemDraft(b, src, err)
			}
		}
		if d != nil {
			if res.Status == "unchanged" {
				res.Status, res.Detail = "changed", d.Summary
			}
			if res.DraftID, err = s.keepDraft(d); err != nil {
				return out, err
			}
		}
		out = append(out, res)
	}
	if len(only) == 0 {
		for _, d := range s.reviewDrafts(b) {
			id, err := s.keepDraft(d)
			if err != nil {
				return out, err
			}
			out = append(out, WatchResult{SourceID: "review", Status: "changed", Detail: d.Summary, DraftID: id})
		}
	}
	return out, s.save("last_watch.json", map[string]any{"at": s.stamp(), "results": out})
}

// remember avoids reading the same address twice in one run.
func remember(get Fetcher) Fetcher {
	type got struct {
		data []byte
		err  error
	}
	have := map[string]got{}
	return func(address string) ([]byte, error) {
		g, ok := have[address]
		if !ok {
			g.data, g.err = get(address)
			have[address] = g
		}
		return g.data, g.err
	}
}

var errMoved = errors.New("the source is there but its layout changed")

func hashOf(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:6])
}

func newDraft(kind string, src *Source, id, summary string) *Draft {
	d := &Draft{DraftID: "draft-" + id, Kind: kind, ProposedBy: "watcher", Summary: summary, NewText: []string{}, RemovedText: []string{},
		Proposals: []Proposal{}, ReadAgain: []string{}, Tables: map[string]string{}, Tests: []TestCase{}, Status: "pending"}
	if src != nil {
		d.SourceID, d.Title, d.URL = src.SourceID, src.Title, src.URL
	}
	return d
}

func problemDraft(b *Book, src *Source, err error) *Draft {
	d := newDraft("source_problem", src, hashOf(src.SourceID, err.Error()), "A person must look at this source: "+err.Error()+".")
	for _, r := range b.Rules("", "", "") {
		if slices.ContainsFunc(r.Sources, func(c Citation) bool { return c.SourceID == src.SourceID }) {
			d.ReadAgain = append(d.ReadAgain, r.Version())
		}
	}
	return d
}

func (s *Store) watchText(b *Book, src *Source, get Fetcher) (*Draft, string, error) {
	p, address, err := src.read(get)
	if err != nil {
		if p == nil && strings.Contains(err.Error(), "no longer") {
			err = fmt.Errorf("%w: %w", errMoved, err)
		}
		return nil, address, err
	}
	now := snapshot(p, address, s.today())
	old, err := s.seen(src.SourceID)
	if err != nil {
		return nil, address, err
	}
	if old == nil {
		return nil, address, fmt.Errorf("this source has never been read by a person")
	}
	left := map[string]int{}
	for _, h := range old.Hashes {
		left[h]++
	}
	d := newDraft("source_changed", src, hashOf(append([]string{src.SourceID}, now.Hashes...)...), "")
	for i, h := range now.Hashes {
		if left[h] > 0 {
			left[h]--
		} else {
			d.NewText = append(d.NewText, now.Text[i])
		}
	}
	for i, h := range old.Hashes {
		if left[h] > 0 {
			left[h]--
			d.Removed++
			if i < len(old.Text) {
				d.RemovedText = append(d.RemovedText, old.Text[i])
			}
		}
	}
	if len(d.NewText) == 0 && d.Removed == 0 {
		return nil, address, nil
	}
	d.Seen = now
	if src.Kind == "texas_fees" {
		if err := s.proposeTexasFees(b, p, d); err != nil {
			return nil, address, fmt.Errorf("%w: %w", errMoved, err)
		}
	}
	holidays := false
	if src.SourceID == "tmppm-claims" {
		holidays = s.proposeHolidays(b, p, d)
	}
	for _, r := range b.Rules("", "", "") {
		if holidays && r.RuleID == "texas_medicaid.deadline.holidays" {
			continue
		}
		if r.EndDate < s.today() && r.DateBasis == "trip_date" {
			continue // an ended version is history; its source may move on
		}
		if src.Kind == "texas_fees" && r.RuleID == "texas_medicaid.rates.transport" {
			continue
		}
		for _, c := range r.Sources {
			if c.SourceID != src.SourceID {
				continue
			}
			if prop := compare(r, c, p); prop != nil {
				d.Proposals = append(d.Proposals, *prop)
			} else if !has(d.ReadAgain, r.Version()) {
				d.ReadAgain = append(d.ReadAgain, r.Version())
			}
		}
	}
	d.Summary = fmt.Sprintf("%d new or changed sentences, %d removed. %d rules have a new or missing value. A person must read the new text against %d more rules that cite this source.",
		len(d.NewText), d.Removed, len(d.Proposals), len(d.ReadAgain))
	return d, address, nil
}

// compare checks one citation against the new text. It reads new numbers only
// through the citation's own pattern. Anything else is left for a person.
func compare(r *Rule, c Citation, p *passage) *Proposal {
	next := clone(r)
	next.Status, next.WhyNot = Unverified, "Drafted from a changed source. Nobody has approved it."
	next.ApprovedBy, next.ApprovedAt, next.DraftID = "", "", ""
	next.StartDate, next.StartBasis = "", "official"
	prop := &Proposal{Replaces: r.Version(), Rule: next, Changes: []Change{}, Needs: []string{"start_date", "statement", "quote"}}
	if c.Extract != "" {
		re, err := compileExtract(c.Extract)
		if err != nil {
			panic(err) // patterns are checked when the rule is loaded
		}
		m := re.FindStringSubmatch(p.bare)
		if m == nil {
			prop.Needs = append(prop.Needs, "params")
			return prop
		}
		for i, name := range re.SubexpNames() {
			if name == "" {
				continue
			}
			raw := json.RawMessage(m[i])
			if was := param[int64](r, name); fmt.Sprint(was) != m[i] {
				next.Params[name] = raw
				prop.Changes = append(prop.Changes, Change{name, was, raw})
			}
		}
		if len(prop.Changes) > 0 {
			return prop
		}
	}
	if c.Quote != "" && !p.contains(c.Quote) {
		prop.Needs = append(prop.Needs, "params")
		return prop
	}
	return nil
}

func (s *Store) proposeTexasFees(b *Book, p *passage, d *Draft) error {
	fees, err := parseTexasFees(p)
	if err != nil {
		return err
	}
	cur := b.find("texas_medicaid.rates.transport", s.today())
	if cur == nil {
		return errors.New("no transport fees are in force today")
	}
	next := clone(param[map[string]int64](cur, "fees_cents"))
	var changes []Change
	starts := map[Date]bool{}
	for _, code := range sortedKeys(next) {
		f, ok := fees[code]
		if !ok {
			return fmt.Errorf("the schedule no longer lists %s", code)
		}
		if f.Cents != next[code] {
			changes = append(changes, Change{code, next[code], f.Cents})
			next[code] = f.Cents
			starts[f.From] = true
		}
	}
	if len(changes) == 0 {
		return nil
	}
	r := clone(cur)
	raw, _ := json.Marshal(next)
	r.Params = map[string]json.RawMessage{"fees_cents": raw}
	r.Status, r.WhyNot = Unverified, "Drafted from the new fee schedule. Nobody has approved it."
	r.StartBasis, r.ApprovedBy, r.ApprovedAt, r.DraftID = "official", "", "", ""
	prop := Proposal{Replaces: cur.Version(), Rule: r, Changes: changes, Needs: []string{"quote"}}
	if days := sortedDates(starts); len(days) == 1 {
		r.StartDate, r.Title = days[0], "Transport fees from "+string(days[0])
	} else {
		r.StartDate = ""
		prop.Needs = append(prop.Needs, "start_date")
	}
	if r.StartDate > r.EndDate {
		prop.Needs = append(prop.Needs, "end_date")
	}
	d.Proposals = append(d.Proposals, prop)
	return nil
}

var (
	holidayList = regexp.MustCompile(`onlythefollowingholidaysextendthedeadlinesin.*?federalholiday,butnotastateholiday`)
	holidayDate = regexp.MustCompile(`(january|february|march|april|may|june|july|august|september|october|november|december)(\d{1,2}),(20\d\d)`)
)

// proposeHolidays reads TMHP's yearly list. It reports false when there is no
// list it can read, and the rule is then handled like any other.
func (s *Store) proposeHolidays(b *Book, p *passage, d *Draft) bool {
	byYear := map[string]map[Date]bool{}
	for _, m := range holidayDate.FindAllStringSubmatch(holidayList.FindString(p.bare), -1) {
		day, err := time.Parse("January 2 2006", m[1]+" "+m[2]+" "+m[3])
		if err != nil {
			return false
		}
		if byYear[m[3]] == nil {
			byYear[m[3]] = map[Date]bool{}
		}
		byYear[m[3]][Date(day.Format(time.DateOnly))] = true
	}
	if len(byYear) == 0 {
		return false
	}
	list := b.rules["texas_medicaid.deadline.holidays"]
	for _, year := range sortedKeys(byYear) {
		if len(byYear[year]) < 10 {
			return false // a year with so few holidays was not read properly
		}
		days := sortedDates(byYear[year])
		r := clone(list[len(list)-1])
		prop := Proposal{Rule: r, Changes: []Change{}, Needs: []string{}}
		var was []Date
		if cur := b.find(r.RuleID, days[0]); cur != nil {
			was = param[[]Date](cur, "dates")
			if slices.Equal(was, days) {
				continue
			}
			prop.Replaces = cur.Version()
		}
		raw, _ := json.Marshal(days)
		r.StartDate, r.EndDate, r.Title, r.CheckedOn = Date(year+"-01-01"), Date(year+"-12-31"), "Holidays that move deadlines, "+year, s.today()
		r.Params = map[string]json.RawMessage{"dates": raw}
		r.Sources = []Citation{{SourceID: d.SourceID, Section: "6.1.4", Quote: "November 11, " + year + " Veterans Day"}}
		r.Status, r.WhyNot, r.ApprovedBy, r.ApprovedAt, r.DraftID = Unverified, "Drafted from TMHP's new list. Nobody has approved it.", "", "", ""
		if !p.contains(r.Sources[0].Quote) {
			prop.Needs = append(prop.Needs, "quote")
		}
		prop.Changes = append(prop.Changes, Change{"dates", was, days})
		d.Proposals = append(d.Proposals, prop)
	}
	return true
}

func sortedDates(m map[Date]bool) []Date {
	var out []Date
	for d := range m {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (s *Store) watchRates(b *Book, src *Source, get Fetcher) (*Draft, string, error) {
	found, err := src.links(get, src.URL)
	if err != nil {
		return nil, src.URL, fmt.Errorf("%w: %w", errMoved, err)
	}
	d := newDraft("new_rates", src, "", "")
	var parts []string
	for _, m := range found {
		year := m[2]
		if year < "2024" {
			continue
		}
		raw, err := get(m[1])
		if err != nil {
			return nil, m[1], err
		}
		t, err := parseRateFile(raw)
		if err != nil {
			return nil, m[1], fmt.Errorf("%w: %w", errMoved, err)
		}
		start := Date(year + "-01-01")
		cur := b.find("medicare.rates.fee_schedule", start)
		text := t.csv()
		if cur != nil && b.tables[param[string](cur, "table")].csv() == text {
			continue
		}
		name := "medicare_rates_" + year
		if cur != nil {
			name += "_" + hashOf(text)
		}
		last := b.rules["medicare.rates.fee_schedule"]
		r := clone(last[len(last)-1])
		r.StartDate, r.EndDate, r.Title = start, Date(year+"-12-31"), "Medicare ambulance rates, "+year
		r.Statement = "The rates CMS published for " + year + " for every Texas payment locality, with the add-on payments included."
		r.Sources[0].Section, r.Sources[0].Quote = "CY "+year+" file", "CY "+year+" File"
		r.CheckedOn = s.today()
		r.Status, r.WhyNot, r.ApprovedBy, r.ApprovedAt, r.DraftID = Unverified, "Drafted from a new CMS file. Nobody has approved it.", "", "", ""
		tableName, _ := json.Marshal(name)
		r.Params = map[string]json.RawMessage{"table": tableName}
		prop := Proposal{Rule: r, Changes: []Change{{"table", nil, name}}, Needs: []string{}}
		if cur != nil {
			prop.Replaces = cur.Version()
			prop.Changes = rateChanges(b.tables[param[string](cur, "table")], t)
		}
		d.Proposals, d.Tables[name] = append(d.Proposals, prop), text
		parts = append(parts, year, hashOf(text))
	}
	if len(d.Proposals) == 0 {
		return nil, src.URL, nil
	}
	d.DraftID = "draft-" + hashOf(append([]string{src.SourceID}, parts...)...)
	d.Summary = fmt.Sprintf("CMS published new or corrected rates for %d year(s).", len(d.Proposals))
	return d, src.URL, nil
}

func rateChanges(was, now *table) []Change {
	out := []Change{}
	for _, k := range sortedKeys(now.rates) {
		if was.rates[k] != now.rates[k] {
			out = append(out, Change{k, was.rates[k], now.rates[k]})
		}
	}
	for _, k := range sortedKeys(was.rates) {
		if _, ok := now.rates[k]; !ok {
			out = append(out, Change{k, was.rates[k], nil})
		}
	}
	return out
}

func (s *Store) watchZips(b *Book, src *Source, get Fetcher) (*Draft, string, error) {
	found, err := src.links(get, src.URL)
	if err != nil {
		return nil, src.URL, fmt.Errorf("%w: %w", errMoved, err)
	}
	address := found[0][1]
	raw, err := get(address)
	if err != nil {
		return nil, address, err
	}
	t, quarter, err := parseZipFile(raw)
	if err != nil {
		return nil, address, fmt.Errorf("%w: %w", errMoved, err)
	}
	if len(quarter) != 5 || quarter[4] < '1' || quarter[4] > '4' {
		return nil, address, fmt.Errorf("%w: the quarter %q could not be read", errMoved, quarter)
	}
	year := quarter[:4]
	start := Date(fmt.Sprintf("%s-%02d-01", year, int(quarter[4]-'1')*3+1))
	cur := b.find("medicare.rates.zip_areas", start)
	last := b.rules["medicare.rates.zip_areas"]
	base := cur
	if base == nil {
		base = last[len(last)-1]
	}
	was := b.tables[param[string](base, "table")]
	changes := []Change{}
	for _, z := range sortedKeys(t.zips) {
		o, ok := was.zips[z]
		n := t.zips[z]
		if !ok {
			changes = append(changes, Change{z, nil, n.Locality + " " + n.Area})
		} else if o.Locality != n.Locality || o.Area != n.Area {
			changes = append(changes, Change{z, o.Locality + " " + o.Area, n.Locality + " " + n.Area})
		}
	}
	for _, z := range sortedKeys(was.zips) {
		if _, ok := t.zips[z]; !ok {
			changes = append(changes, Change{z, was.zips[z].Locality + " " + was.zips[z].Area, nil})
		}
	}
	if cur != nil && len(changes) == 0 {
		return nil, address, nil
	}
	text := t.csv()
	name := "medicare_zips_" + year + "q" + quarter[4:] + "_" + hashOf(text)
	r := clone(base)
	r.StartDate, r.StartBasis, r.EndDate, r.EndBasis = start, "official", Date(year+"-12-31"), "review_by"
	r.Title, r.CheckedOn = "Pickup ZIP Codes, "+year+" quarter "+quarter[4:], s.today()
	r.Statement = "The pickup ZIP Code decides the payment locality and whether the pickup is urban, rural or super rural. Only the five-digit ZIP Code counts."
	r.Status, r.WhyNot, r.ApprovedBy, r.ApprovedAt, r.DraftID = Unverified, "Drafted from a new CMS file. Nobody has approved it.", "", "", ""
	tableName, _ := json.Marshal(name)
	r.Params = map[string]json.RawMessage{"table": tableName}
	d := newDraft("new_rates", src, hashOf(src.SourceID, quarter, text), fmt.Sprintf("CMS published the ZIP Code file for %s quarter %s. %d Texas ZIP Codes differ.", year, quarter[4:], len(changes)))
	d.Tables[name] = text
	prop := Proposal{Rule: r, Changes: changes, Needs: []string{}}
	if cur != nil {
		prop.Replaces = cur.Version()
	}
	d.Proposals = append(d.Proposals, prop)
	return d, address, nil
}

// reviewDrafts asks a person to confirm rules whose review date is near.
func (s *Store) reviewDrafts(b *Book) []*Draft {
	byPayer := map[string][]*Rule{}
	for _, r := range b.Rules("", "", "") {
		if b.reviewDue(r, s.today()) {
			byPayer[r.Payer] = append(byPayer[r.Payer], r)
		}
	}
	var out []*Draft
	for _, payer := range sortedKeys(byPayer) {
		list := byPayer[payer]
		ids := []string{payer}
		d := newDraft("review_due", nil, "", fmt.Sprintf("%d rules stop being used soon because their source sets no end date. Read each source and confirm the rule still stands.", len(list)))
		d.Title = "Yearly or quarterly review, " + payer
		for _, r := range list {
			next := clone(r)
			months := 12
			if payer == TexasMedicaid {
				months = 3
			}
			next.EndDate, next.CheckedOn = r.EndDate.addMonths(months), s.today()
			next.Status, next.WhyNot = Unverified, "Waiting for a person to confirm it again."
			d.Proposals = append(d.Proposals, Proposal{Replaces: r.Version(), Rule: next, Changes: []Change{{"end_date", r.EndDate, next.EndDate}}, Needs: []string{}})
			ids = append(ids, r.Version()+string(r.EndDate))
		}
		d.DraftID = "draft-" + hashOf(ids...)
		out = append(out, d)
	}
	return out
}

// keepDraft saves a draft once. Seeing the same change again adds nothing.
func (s *Store) keepDraft(d *Draft) (string, error) {
	if _, err := s.Draft(d.DraftID); err == nil {
		return d.DraftID, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	unlock, err := s.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	// A newer reading of the same source replaces one nobody has decided yet.
	if d.SourceID != "" {
		pending, err := s.Drafts("pending")
		if err != nil {
			return "", err
		}
		for _, o := range pending {
			if o.SourceID == d.SourceID && o.ProposedBy == "watcher" {
				o.Status, o.Note = "replaced", "Replaced by "+d.DraftID+"."
				if err := s.save("drafts/"+o.DraftID+".json", o); err != nil {
					return "", err
				}
			}
		}
	}
	d.FoundAt = s.stamp()
	return d.DraftID, s.save("drafts/"+d.DraftID+".json", d)
}

// Draft reads one draft.
func (s *Store) Draft(id string) (*Draft, error) {
	if !strings.HasPrefix(id, "draft-") || strings.ContainsAny(id, `/\.`) {
		return nil, fmt.Errorf("%q is not a draft_id", id)
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, "drafts", id+".json"))
	if err != nil {
		return nil, fmt.Errorf("draft %s: %w", id, err)
	}
	d := &Draft{}
	return d, strict(raw, d)
}

// Drafts lists drafts, newest first. An empty status lists all of them.
func (s *Store) Drafts(status string) ([]*Draft, error) {
	files, err := os.ReadDir(filepath.Join(s.dir, "drafts"))
	if err != nil {
		return nil, err
	}
	out := []*Draft{}
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || strings.HasPrefix(id, ".") {
			continue
		}
		d, err := s.Draft(id)
		if err != nil {
			return nil, err
		}
		if status == "" || d.Status == status {
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].FoundAt > out[j].FoundAt })
	return out, nil
}
