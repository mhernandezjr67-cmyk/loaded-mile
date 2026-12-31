package engine

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// What a screening can say about one person.
const (
	notListed   = "not_on_list"
	possible    = "possible_match" // a person must settle it
	excludedNow = "excluded"
)

const oigList = "OIG LEIE"

// ListInfo is an exclusion list that was loaded.
type ListInfo struct {
	List   string `json:"list"`
	Date   Date   `json:"list_date"`
	SHA256 string `json:"sha256"`
	Rows   int    `json:"rows"`
	On     Date   `json:"loaded_on"`
}

// Screen is the newest result for one staff member.
type Screen struct {
	StaffID    string  `json:"staff_id"`
	Result     string  `json:"result"`
	ListDate   Date    `json:"list_date"` // of the OIG list; empty until that one is used
	CheckedOn  Date    `json:"checked_on"`
	ExcludedOn Date    `json:"excluded_on,omitempty"`
	Matches    []Match `json:"matches,omitempty"`
}

// Match is one line of the list that may be this staff member. Row is the hash
// of that line, so an answer about it is remembered next month.
type Match struct {
	Row        string `json:"row"`
	List       string `json:"list"`
	Why        string `json:"why"`
	ExcludedOn Date   `json:"excluded_on,omitempty"`
	Waiver     string `json:"waiver_state,omitempty"`
	Answer     string `json:"answer,omitempty"`
}

type ScreenAnswer struct {
	StaffID string `json:"staff_id"`
	Row     string `json:"row"`
	Answer  string `json:"answer"` // same_person or different_person
	Proof   string `json:"proof"`
	By      string `json:"by"`
	On      Date   `json:"on"`
}

func init() {
	readers["list_loaded"] = reads(func(b *Book, _ Entry, l *ListInfo) { b.s.lists[l.List] = l })
	readers["staff_screened"] = reads(func(b *Book, e Entry, s *Screen) { b.s.screens[claimKey{e.AgencyID, s.StaffID}] = s })
	readers["screen_answered"] = reads(func(b *Book, e Entry, a *ScreenAnswer) { b.s.answers[e.AgencyID+"|"+a.StaffID+"|"+a.Row] = a })
}

type ScreenIn struct {
	AsOf     Date   `json:"as_of,omitempty"`
	List     string `json:"list,omitempty"` // OIG LEIE unless said otherwise
	Path     string `json:"path"`
	ListDate Date   `json:"list_date"`
}

type ScreenOut struct {
	AsOf       Date           `json:"as_of"`
	List       ListInfo       `json:"list"`
	Clear      int            `json:"not_on_list"`
	Results    []ScreenResult `json:"needs_a_person"`
	Warnings   []string       `json:"warnings"`
	Sources    []Source       `json:"sources"`
	Unverified []string       `json:"unverified"`
}

type ScreenResult struct {
	AgencyID string `json:"agency_id"`
	Screen
}

type listed struct {
	last, first, middle, business, npi, waiver string
	born, excluded, reinstated                 Date
	row                                        string
}

var listColumns = []string{"LASTNAME", "FIRSTNAME", "MIDNAME", "BUSNAME", "NPI", "DOB", "EXCLDATE", "REINDATE", "WVRSTATE"}

// readList reads a file in the columns OIG uses for its downloadable list.
func readList(raw []byte) ([]listed, error) {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte("\ufeff"))))
	r.FieldsPerRecord = -1
	head, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("the exclusion list could not be read: %w", err)
	}
	at := map[string]int{}
	for i, h := range head {
		at[strings.ToUpper(strings.TrimSpace(h))] = i
	}
	for _, c := range listColumns {
		if _, ok := at[c]; !ok {
			return nil, fmt.Errorf("the exclusion list has no %s column. It must be the file from OIG, or have the same columns", c)
		}
	}
	day := func(s string) Date { // the file writes 20260131, and 00000000 for none
		if s = strings.TrimSpace(s); len(s) != 8 {
			return ""
		}
		if d := Date(s[:4] + "-" + s[4:6] + "-" + s[6:]); d.Valid() {
			return d
		}
		return ""
	}
	var out []listed
	for n := 2; ; n++ {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || len(rec) != len(head) {
			return nil, fmt.Errorf("line %d of the exclusion list is damaged. Download it again", n)
		}
		f := func(c string) string { return strings.TrimSpace(rec[at[c]]) }
		out = append(out, listed{f("LASTNAME"), f("FIRSTNAME"), f("MIDNAME"), f("BUSNAME"), strings.Trim(f("NPI"), "0"), f("WVRSTATE"), day(f("DOB")), day(f("EXCLDATE")), day(f("REINDATE")), sum([]byte(strings.Join(rec, "|")))})
	}
	if len(out) == 0 {
		return nil, errors.New("the exclusion list is empty")
	}
	return out, nil
}

// listIndex finds the few lines worth comparing, since the real list has tens of
// thousands.
type listIndex struct {
	rows []listed
	by   map[string][]int
}

func indexList(rows []listed) listIndex {
	x := listIndex{rows, map[string][]int{}}
	for i, l := range rows {
		for _, k := range []string{"npi " + l.npi, "name " + plain(l.last), "born " + string(l.born), "firm " + plain(l.business)} {
			if !strings.HasSuffix(k, " ") {
				x.by[k] = append(x.by[k], i)
			}
		}
	}
	return x
}

func (x listIndex) near(s *Staff) []listed {
	keys := []string{"npi " + strings.Trim(s.NPI, "0"), "name " + plain(s.LastName), "born " + string(s.BirthDate), "firm " + plain(s.BusinessName)}
	for _, n := range s.OtherNames {
		keys = append(keys, "name "+plain(n.LastName))
	}
	var at []int
	for _, k := range keys {
		at = append(at, x.by[k]...)
	}
	slices.Sort(at)
	out := []listed{}
	for _, i := range slices.Compact(at) {
		out = append(out, x.rows[i])
	}
	return out
}

// alike allows one or two typing slips in a name of four letters or more.
func alike(a, b string) bool {
	a, b = plain(a), plain(b)
	if a == b || len(a) < 4 || len(b) < 4 {
		return a == b
	}
	return distance([]rune(a), []rune(b)) <= 1+min(len(a), len(b))/8
}

func distance(a, b []rune) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range a {
		diag := row[0]
		row[0] = i + 1
		for j := range b {
			cost := diag
			if a[i] != b[j] {
				cost++
			}
			diag = row[j+1]
			row[j+1] = min(cost, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}

// mayBe says why a line of the list could be this staff member. No reason means
// it is not.
func (s *Staff) mayBe(l listed) string {
	if npi := strings.Trim(s.NPI, "0"); npi != "" && npi == l.npi {
		return "the same NPI"
	}
	if s.BusinessName != "" && l.business != "" && plain(s.BusinessName) == plain(l.business) {
		return "the same business name"
	}
	if l.last == "" || s.LastName == "" {
		return ""
	}
	for _, n := range append([]OtherName{{s.LastName, s.FirstName}}, s.OtherNames...) {
		exact := plain(n.LastName) == plain(l.last) && plain(n.FirstName) == plain(l.first)
		born := s.BirthDate != "" && s.BirthDate == l.born
		switch {
		case exact && born:
			return "the same name and birth date"
		case exact && (s.BirthDate == "" || l.born == ""):
			return "the same name, with a birth date missing"
		case born && alike(n.LastName, l.last) && (alike(n.FirstName, l.first) || strings.HasPrefix(plain(n.FirstName), first(plain(l.first)))):
			return "the same birth date and a close name"
		case born && plain(n.FirstName) == plain(l.first):
			return "the same first name and birth date, with another last name"
		}
	}
	return ""
}

func first(s string) string {
	for _, r := range s {
		return string(r)
	}
	return "\x00" // matches nothing
}

// Screen checks every agency's staff and vendors against an exclusion list file.
// Each result is logged, so there is proof that the search was done.
func (b *Book) Screen(in ScreenIn) (ScreenOut, error) {
	return do(b, func() (ScreenOut, error) {
		asOf := b.day(in.AsOf)
		if len(b.s.staff) == 0 {
			return ScreenOut{}, errors.New("load a staff list first, with staff_load")
		}
		if in.ListDate == "" || in.ListDate > asOf {
			return ScreenOut{}, errors.New("give list_date, the day the list was published")
		}
		if in.List == "" {
			in.List = oigList
		}
		if old := b.s.lists[in.List]; old != nil && in.ListDate < old.Date {
			return ScreenOut{}, fmt.Errorf("this list is from %s, and a newer one from %s was already used", in.ListDate, old.Date)
		}
		raw, err := os.ReadFile(in.Path) //nolint:gosec // the caller chooses the list file
		if err != nil {
			return ScreenOut{}, fmt.Errorf("the exclusion list could not be opened: %w", err)
		}
		rows, err := readList(raw)
		if err != nil {
			return ScreenOut{}, err
		}
		out := ScreenOut{AsOf: asOf, List: ListInfo{in.List, in.ListDate, sum(raw), len(rows), asOf}, Results: []ScreenResult{}, Warnings: []string{}, Sources: cited([]string{"excluded", "screen-monthly", "screen-verify"}), Unverified: []string{"U-name-match", "U-texas-exclusions"}}
		b.write(software, "list_loaded", ids{ref: in.List}, out.List)
		index := indexList(rows)
		keys := make([]claimKey, 0, len(b.s.staff))
		for k := range b.s.staff {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(x, y claimKey) int {
			return strings.Compare(x.agency+"\x00"+x.claim, y.agency+"\x00"+y.claim)
		})
		for _, k := range keys {
			s := b.s.staff[k]
			r := Screen{StaffID: s.StaffID, CheckedOn: asOf}
			if old := b.s.screens[k]; old != nil {
				r.ListDate = old.ListDate
				for _, m := range old.Matches { // other lists keep their own results
					if m.List != in.List {
						r.Matches = append(r.Matches, m)
					}
				}
			}
			if in.List == oigList { // a newer State list must not hide an old OIG list
				r.ListDate = in.ListDate
			}
			for _, l := range index.near(s) {
				if l.reinstated != "" && l.reinstated <= asOf {
					continue
				}
				if why := s.mayBe(l); why != "" {
					r.Matches = append(r.Matches, Match{Row: l.row, List: in.List, Why: why, ExcludedOn: l.excluded, Waiver: l.waiver})
				}
			}
			b.settle(k.agency, &r)
			b.write(software, "staff_screened", ids{agency: k.agency, ref: s.StaffID}, r)
			if r.Result == notListed {
				out.Clear++
			} else {
				out.Results = append(out.Results, ScreenResult{k.agency, r})
			}
		}
		if Days(in.ListDate, asOf) > 31 {
			out.Warnings = append(out.Warnings, "This list is more than a month old. OIG updates it every month.")
		}
		return out, nil
	})
}

// settle turns matches and the answers people gave into one result.
func (b *Book) settle(agency string, r *Screen) {
	r.Result, r.ExcludedOn = notListed, ""
	for i := range r.Matches {
		m := &r.Matches[i]
		if a := b.s.answers[agency+"|"+r.StaffID+"|"+m.Row]; a != nil {
			m.Answer = a.Answer
		}
		switch m.Answer {
		case "different_person":
		case "same_person":
			if r.Result != excludedNow || m.ExcludedOn < r.ExcludedOn {
				r.ExcludedOn = m.ExcludedOn
			}
			r.Result = excludedNow
		default:
			if r.Result == notListed {
				r.Result = possible
			}
		}
	}
}

type ScreensIn struct {
	AgencyID string `json:"agency_id,omitempty"`
}

type ScreensOut struct {
	Results []ScreenResult `json:"needs_a_person"`
}

// Screens lists the staff who may be, or are, on an exclusion list, as of the last search.
func (b *Book) Screens(in ScreensIn) (ScreensOut, error) {
	out := ScreensOut{[]ScreenResult{}}
	for k, r := range b.s.screens {
		if b.s.staff[k] != nil && r.Result != notListed && (in.AgencyID == "" || in.AgencyID == k.agency) {
			out.Results = append(out.Results, ScreenResult{k.agency, *r})
		}
	}
	slices.SortFunc(out.Results, func(x, y ScreenResult) int {
		return strings.Compare(x.AgencyID+"\x00"+x.StaffID, y.AgencyID+"\x00"+y.StaffID)
	})
	return out, nil
}

type ScreenAnswerIn struct {
	Signer
	AsOf     Date   `json:"as_of,omitempty"`
	AgencyID string `json:"agency_id"`
	StaffID  string `json:"staff_id"`
	Row      string `json:"row"`
	Answer   string `json:"answer"`
	Proof    string `json:"proof"`
}

type ScreenAnswerOut struct {
	Screen
	Next   []string `json:"next"`
	Claims []string `json:"claims_to_look_at"`
}

// ScreenAnswer records a person's finding after they checked OIG's online
// database, which is the only place a match can be proved.
func (b *Book) ScreenAnswer(in ScreenAnswerIn) (ScreenAnswerOut, error) {
	return do(b, func() (ScreenAnswerOut, error) {
		old := b.s.screens[claimKey{in.AgencyID, in.StaffID}]
		if old == nil || !slices.ContainsFunc(old.Matches, func(m Match) bool { return m.Row == in.Row }) {
			return ScreenAnswerOut{}, fmt.Errorf("staff %q has no match with that row", in.StaffID)
		}
		who, err := b.sign(in.Signer, mayScreens)
		if err != nil {
			return ScreenAnswerOut{}, err
		}
		if !has([]string{"same_person", "different_person"}, in.Answer) || blank(in.Proof) {
			return ScreenAnswerOut{}, errors.New("answer same_person or different_person, and say in \"proof\" how the online search showed it")
		}
		on := b.day(in.AsOf)
		b.write(who, "screen_answered", ids{agency: in.AgencyID, ref: in.StaffID}, ScreenAnswer{in.StaffID, in.Row, in.Answer, in.Proof, in.By, on})
		r := *old
		r.Matches = slices.Clone(old.Matches)
		b.settle(in.AgencyID, &r)
		b.write(software, "staff_screened", ids{agency: in.AgencyID, ref: in.StaffID}, r)
		out := ScreenAnswerOut{Screen: r, Next: []string{}, Claims: []string{}}
		if r.Result != excludedNow {
			return out, nil
		}
		out.Next = []string{"Take this person off all work paid by Medicare, Medicaid or another Federal program today.", "Call a health care lawyer. Money already paid for their work may have to go back.", "Open an overpayment for each claim listed here."}
		s := b.s.staff[claimKey{in.AgencyID, in.StaffID}]
		for _, c := range b.s.order {
			if c.AgencyID == in.AgencyID && (c.SentOn != "" || c.Loaded) && c.Facts.Date >= r.ExcludedOn && s != nil {
				for _, m := range c.Facts.Crew {
					if b.s.staffByName[in.AgencyID][m] == s {
						out.Claims = append(out.Claims, c.ClaimID)
					}
				}
			}
		}
		return out, nil
	})
}
