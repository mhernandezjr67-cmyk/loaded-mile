package rulebook

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

// Store is a rulebook with a folder behind it. The folder keeps approved
// changes, drafts, agency contracts and a log of who did what.
type Store struct {
	dir string
	get Fetcher
	now func() time.Time
}

// Open uses a folder, and makes it if it is not there. A nil get reads the
// official sites over HTTPS.
func Open(dir string, get Fetcher) (*Store, error) {
	if get == nil {
		get = HTTPFetch
	}
	s := &Store{dir: dir, get: get, now: time.Now}
	for _, d := range []string{"drafts", "seen"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	_, err := s.Book()
	return s, err
}

// BuiltIn is the rulebook as shipped, with no contracts and no local changes.
func BuiltIn() (*Book, error) {
	c, sources, err := builtInContents()
	if err != nil {
		return nil, err
	}
	return build(c, sources, nil)
}

// approvedChanges holds the full list of versions for every rule a person has
// changed here. It takes the place of the shipped list for those rules.
type approvedChanges struct {
	Rules        map[string][]*Rule `json:"rules"`
	Tables       map[string]string  `json:"tables"`
	Tests        []TestCase         `json:"tests"`
	RetiredTests []string           `json:"retired_tests"`
}

func (s *Store) approved() (*approvedChanges, error) {
	a := &approvedChanges{Rules: map[string][]*Rule{}, Tables: map[string]string{}}
	err := s.load("approved.json", a)
	return a, err
}

func (s *Store) load(name string, v any) error {
	raw, err := os.ReadFile(filepath.Join(s.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = strict(raw, v)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func (s *Store) save(name string, v any) error {
	raw, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	path := filepath.Join(s.dir, name)
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if err2 := f.Close(); err == nil {
		err = err2
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func merged(change *approvedChanges) (*contents, []*Source, error) {
	c, sources, err := builtInContents()
	if err != nil {
		return nil, nil, err
	}
	var rules []*Rule
	for _, r := range c.Rules {
		if change.Rules[r.RuleID] == nil {
			rules = append(rules, r)
		}
	}
	for _, list := range change.Rules {
		rules = append(rules, list...)
	}
	c.Rules = rules
	for k, v := range change.Tables {
		c.Tables[k] = v
	}
	var tests []TestCase
	for _, t := range append(c.Tests, change.Tests...) {
		if !has(change.RetiredTests, t.Name) {
			tests = append(tests, t)
		}
	}
	c.Tests = tests
	return c, sources, nil
}

// Book reads the current rulebook from the folder.
func (s *Store) Book() (*Book, error) {
	change, err := s.approved()
	if err != nil {
		return nil, err
	}
	c, sources, err := merged(change)
	if err != nil {
		return nil, err
	}
	var contracts []Contract
	if err := s.load("contracts.json", &contracts); err != nil {
		return nil, err
	}
	return build(c, sources, contracts)
}

// lock keeps two programs from writing at once.
func (s *Store) lock() (func(), error) {
	path := filepath.Join(s.dir, "lock")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			return func() { os.Remove(path) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("another program is changing the rulebook. If none is running, delete %s", path)
		}
	}
}

func (s *Store) log(who, action, id, note string) error {
	b, err := s.Book()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]string{"at": s.stamp(), "who": who, "action": action, "id": id, "note": note, "book_version": b.version})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, "log.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(raw, '\n'))
	if err2 := f.Close(); err == nil {
		err = err2
	}
	return err
}

func (s *Store) stamp() string { return s.now().UTC().Format(time.RFC3339) }
func (s *Store) today() Date   { return Date(s.now().Format(time.DateOnly)) }

// person refuses names that are plainly not a person's. The program that calls
// this one must still check that the caller is who they say they are.
func person(name string) error {
	n := strings.ToLower(strings.TrimSpace(name))
	if len(n) < 2 || has([]string{"system", "auto", "automatic", "autopilot", "bot", "ai", "claude", "watcher", "rulebook", "admin", "none", "n/a"}, n) {
		return fmt.Errorf("a person's name is required, not %q", name)
	}
	return nil
}

func newID(prefix string) string {
	b := make([]byte, 5)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// AddContract stores a contract as unverified. It answers nothing until a
// person confirms it against the signed document.
func (s *Store) AddContract(raw []byte) (*Contract, error) {
	c, err := decodeContract(raw)
	if err != nil {
		return nil, err
	}
	if err := person(c.EnteredBy); err != nil {
		return nil, fmt.Errorf("entered_by: %w", err)
	}
	c.ContractID = newID("contract-")
	return &c, s.contracts(func(list []Contract) ([]Contract, error) {
		for _, o := range list {
			if o.AgencyID == c.AgencyID && o.PayerID == c.PayerID && o.StartDate <= c.EndDate && c.StartDate <= o.EndDate {
				return nil, fmt.Errorf("it overlaps %s, which runs %s to %s. End that one first", o.ContractID, o.StartDate, o.EndDate)
			}
		}
		return append(list, c), nil
	}, c.EnteredBy, "contract_add", c.ContractID, c.Document)
}

func (s *Store) contracts(change func([]Contract) ([]Contract, error), who, action, id, note string) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	var list []Contract
	if err := s.load("contracts.json", &list); err != nil {
		return err
	}
	if list, err = change(list); err != nil {
		return err
	}
	if err := s.save("contracts.json", list); err != nil {
		return err
	}
	return s.log(who, action, id, note)
}

func (s *Store) changeContract(id, agency, who, action string, edit func(*Contract) error) (*Contract, error) {
	if err := person(who); err != nil {
		return nil, err
	}
	var out *Contract
	err := s.contracts(func(list []Contract) ([]Contract, error) {
		for i := range list {
			if list[i].ContractID == id && list[i].AgencyID == agency {
				if err := edit(&list[i]); err != nil {
					return nil, err
				}
				out = &list[i]
				return list, nil
			}
		}
		return nil, fmt.Errorf("agency %s has no contract %s", agency, id)
	}, who, action, id, "")
	return out, err
}

// ConfirmContract records that a person compared the entry with the document.
func (s *Store) ConfirmContract(id, agency, who string) (*Contract, error) {
	return s.changeContract(id, agency, who, "contract_confirm", func(c *Contract) error {
		if c.Status == Verified {
			return fmt.Errorf("it was already confirmed by %s", c.ConfirmedBy)
		}
		c.Status, c.ConfirmedBy, c.ConfirmedAt = Verified, who, s.stamp()
		return nil
	})
}

// EndContract moves the end date earlier, for example when rates are renegotiated.
func (s *Store) EndContract(id, agency, who string, end Date) (*Contract, error) {
	return s.changeContract(id, agency, who, "contract_end", func(c *Contract) error {
		if end < c.StartDate || end > c.EndDate {
			return fmt.Errorf("the new end_date must fall within the contract")
		}
		c.EndDate = end
		return nil
	})
}

// RemoveContract deletes an entry nobody has confirmed.
func (s *Store) RemoveContract(id, agency, who string) error {
	if err := person(who); err != nil {
		return err
	}
	return s.contracts(func(list []Contract) ([]Contract, error) {
		for i, c := range list {
			if c.ContractID == id && c.AgencyID == agency {
				if c.Status == Verified {
					return nil, fmt.Errorf("a confirmed contract is kept. End it instead")
				}
				return append(list[:i], list[i+1:]...), nil
			}
		}
		return nil, fmt.Errorf("agency %s has no contract %s", agency, id)
	}, who, "contract_remove", id, "")
}

// runTest asks a worked example and says what was different, or "".
func (b *Book) runTest(t TestCase) string {
	a := b.Ask(t.Ask)
	got := plain(a).(map[string]any)
	want := plain(t.Expect).(map[string]any)
	for _, id := range t.Rules {
		used := false
		for _, u := range a.Rules {
			used = used || u.Version == id
		}
		if !used {
			return fmt.Sprintf("the answer did not use rule %s", id)
		}
	}
	for _, k := range sortedKeys(want) {
		v := got[k]
		if v == nil {
			v = got["result"].(map[string]any)[k]
		}
		if !reflect.DeepEqual(v, want[k]) {
			w, _ := json.Marshal(want[k])
			g, _ := json.Marshal(v)
			return fmt.Sprintf("%s should be %s but is %s", k, w, g)
		}
	}
	return ""
}

// CheckReport is the result of checking the whole book.
type CheckReport struct {
	OK          bool     `json:"ok"`
	BookVersion string   `json:"book_version"`
	Rules       int      `json:"rules"`
	Verified    int      `json:"verified"`
	Unverified  []string `json:"unverified"`
	Tests       int      `json:"tests"`
	Problems    []string `json:"problems"`
	// ReviewSoon lists rules that stop being used within 45 days unless a person confirms them again.
	ReviewSoon []string `json:"review_soon"`
}

// Check runs every worked example and finds rules that have none.
func (b *Book) Check(today Date) *CheckReport {
	r := &CheckReport{BookVersion: b.version, Tests: len(b.tests), Unverified: []string{}, Problems: []string{}, ReviewSoon: []string{}}
	tested := map[string]bool{}
	for _, t := range b.tests {
		if why := b.runTest(t); why != "" {
			r.Problems = append(r.Problems, "test \""+t.Name+"\": "+why)
		}
		if len(t.Expect) == 0 {
			r.Problems = append(r.Problems, "test \""+t.Name+"\" expects nothing")
		}
		for _, id := range t.Rules {
			tested[id] = true
		}
	}
	for _, rule := range b.Rules("", "", "") {
		r.Rules++
		if rule.Status == Verified {
			r.Verified++
		} else {
			r.Unverified = append(r.Unverified, rule.Version())
		}
		if !tested[rule.Version()] {
			r.Problems = append(r.Problems, "rule "+rule.Version()+" has no test")
		}
		if b.reviewDue(rule, today) {
			r.ReviewSoon = append(r.ReviewSoon, rule.Version())
		}
	}
	r.OK = len(r.Problems) == 0
	return r
}

const reviewDays = 45

func (b *Book) reviewDue(r *Rule, today Date) bool {
	list := b.rules[r.RuleID]
	return r.EndBasis == "review_by" && r.Status == Verified && list[len(list)-1] == r && r.EndDate <= today.AddDays(reviewDays)
}

func clone[T any](v T) T {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out T
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&out); err != nil {
		panic(err)
	}
	return out
}
