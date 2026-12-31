package serve_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/coverage/auth"
	"loadedmile/coverage/check"
	"loadedmile/coverage/link"
	"loadedmile/coverage/pretend"
	"loadedmile/coverage/serve"
	"loadedmile/coverage/status"
)

type rig struct {
	t     *testing.T
	house *pretend.House
	c     *check.Checker
	s     *serve.Store
	dir   string
	h     http.Handler
	desk  *auth.Desk
}

func start(t *testing.T) *rig {
	t.Helper()
	f, err := os.Open("../testdata/setup.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, err := serve.ReadSetup(f)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, dir: t.TempDir(), house: &pretend.House{User: "pretend", Password: "x", Policies: pretend.People(), Medicare: "CMS"}}
	srv := httptest.NewServer(r.house)
	t.Cleanup(srv.Close)
	t.Setenv("COVERAGE_TEST_PASSWORD", "x")
	l, err := link.New(link.Settings{URL: srv.URL, Username: "pretend", PasswordEnv: "COVERAGE_TEST_PASSWORD", TimeoutSeconds: 2}, cfg.SenderID, true)
	if err != nil {
		t.Fatal(err)
	}
	r.c = &check.Checker{Config: cfg, Carrier: l, Now: func() time.Time { return time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC) }}
	r.open()
	return r
}

func (r *rig) open() {
	s, err := serve.Open(r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	list, err := s.Auths()
	if err != nil {
		r.t.Fatal(err)
	}
	r.desk = &auth.Desk{Config: r.c.Config, Carrier: r.c.Carrier.(*link.Core), Now: r.c.Now, Keep: s.KeepAuth, Log: s.LogAuth}
	r.desk.Load(list)
	r.s, r.c.Keep, r.c.Rulings, r.h = s, s.Keep, s.Rulings, serve.Handler(r.c, &status.Asker{Config: r.c.Config, Carrier: r.c.Carrier.(*link.Core), Now: r.c.Now, Keep: s.KeepStatus}, r.desk, s)
}

func (r *rig) post(path string, v any) (int, map[string]any) {
	b, _ := json.Marshal(v)
	w := httptest.NewRecorder()
	q := httptest.NewRequest("POST", "http://127.0.0.1"+path, bytes.NewReader(b))
	r.h.ServeHTTP(w, q)
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func httptestPost(r *rig, path string, b []byte) int {
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, httptest.NewRequest("POST", "http://127.0.0.1"+path, bytes.NewReader(b)))
	return w.Code
}

func (r *rig) check(q check.Question) *check.Result {
	r.t.Helper()
	out, err := r.c.Check(context.Background(), q)
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func ask(last, first, birth, payer, number string) check.Question {
	return check.Question{AgencyID: "BAY", TripID: "T1", LastName: last, FirstName: first, BirthDate: birth, ServiceDate: "2026-12-20", PayerName: payer, MemberID: number}
}

func short(o *check.Result) string {
	var c, p []string
	for _, x := range o.Covers {
		c = append(c, x.PayerID+":"+x.MemberID)
	}
	for _, x := range o.Problems {
		p = append(p, x.Code)
	}
	return strings.Join(c, ",") + "|" + strings.Join(p, ",")
}

func TestWhoCovers(t *testing.T) {
	for _, x := range []struct {
		name string
		q    check.Question
		want string
	}{
		{"Medicare", ask("Pickering", "Dale", "1944-07-15", "Medicare", "0EG4-TE5-MK71"), "MCR:0EG4TE5MK71|"},
		{"Medicare number on an unnamed card", ask("Pickering", "Dale", "1944-07-15", "", "0EG4TE5MK71"), "MCR:0EG4TE5MK71|"},
		{"Medicare and a QMB", ask("Quillen", "Pearl", "1941-03-02", "Medicare", "0EG4TE5MK72"), "MCR:0EG4TE5MK72,MCD:501000001|"},
		{"a Medicare Advantage plan pays instead", ask("Ravenel", "Otis", "1939-11-20", "Medicare", "0EG4TE5MK73"), "ADV:GA7781|"},
		{"a job plan pays before Medicare", ask("Stockard", "Nell", "1950-05-05", "Medicare", "0EG4TE5MK74"), "MCR:0EG4TE5MK74,COM:MH5510|"},
		{"an open injury case", ask("Tillery", "Hal", "1945-08-08", "Medicare", "0EG4TE5MK75"), "MCR:0EG4TE5MK75|injury_insurance"},
		{"a child on a parent's plan", ask("Marlowe", "Kit", "2015-06-06", "Meridian", ""), "COM:MH9001|"},
		{"a plan that ended before the trip", ask("Nettles", "Inez", "1980-02-02", "Meridian", "MH7002"), "|"},
		{"Medicaid nobody mentioned", ask("Kettle", "Jude", "1990-09-09", "", ""), "MCD:502000002|"},
		{"nobody", ask("Fairbank", "Ada", "1985-01-01", "", ""), "|"},
		{"65 with no Medicare number", ask("Pickering", "Dale", "1944-07-15", "", ""), "|number_needed"},
		{"no birth date", ask("Kettle", "Jude", "", "", ""), "|facts_missing,number_needed"},
		{"a card we have no setup for", ask("Fairbank", "Ada", "1985-01-01", "Acme Mutual", "77"), "|unknown_payer"},
		{"a card the payer does not know", ask("Fairbank", "Ada", "1985-01-01", "Meridian", "77"), "|card_not_found"},
		{"a mistyped number found by name", ask("Stockard", "Nell", "1950-05-05", "Meridian", "MH5511"), "COM:MH5510|number_needed"},
		{"wrong Medicare number", ask("Pickering", "Dale", "1944-07-15", "Medicare", "0EG4TE5MK79"), "|details_wrong"},
		{"Part A only", ask("Larkspur", "Gwen", "1946-04-04", "Medicare", "0EG4TE5MK77"), "|"},
	} {
		if got := short(start(t).check(x.q)); got != x.want {
			t.Errorf("%s: got %s, want %s", x.name, got, x.want)
		}
	}
}

func TestFactsOnTheCover(t *testing.T) {
	r := start(t)
	o := r.check(ask("Quillen", "Pearl", "1941-03-02", "Medicare", "0EG4TE5MK72"))
	if !o.Covers[0].QMB || o.Covers[0].MedicareBasis != "age" || o.Covers[1].QMBOnly == nil || !*o.Covers[1].QMBOnly {
		t.Errorf("%+v", o.Covers)
	}
	o = r.check(ask("Marlowe", "Kit", "2015-06-06", "Meridian", ""))
	want := &check.Insured{LastName: "MARLOWE", FirstName: "ADA", MemberID: "MH9001", BirthDate: "1985-03-03", Sex: "F", Relationship: "19", Address: check.Address{Street: "9 PARENT ROAD", City: "HOUSTON", State: "TX", Zip: "77003"}}
	if !reflect.DeepEqual(o.Covers[0].Insured, want) || o.Covers[0].FirstName != "KIT" {
		t.Errorf("%+v", o.Covers[0])
	}
	o = r.check(ask("Irons", "Enid", "1940-01-10", "Medicare", "0EG4TE5MK76"))
	if !o.Hospice || !o.Complete {
		t.Errorf("hospice: %+v", o)
	}
	q := ask("Pickering", "Dale", "1944-07-16", "Medicare", "0EG4TE5MK71") // the chart has the wrong day
	o = r.check(q)
	if !o.Complete || o.Covers[0].BirthDate != "1944-07-15" || !reflect.DeepEqual(o.Covers[0].Corrected, []string{"birth_date"}) {
		t.Errorf("%+v", o)
	}
	for _, s := range r.house.Heard() { // Medicare refuses a question that carries these
		if strings.Contains(s, "*CMS~") && strings.Contains(s, "DMG*D8*") && strings.Contains(s, "*F~") {
			t.Error("sent the patient's sex to Medicare")
		}
	}
}

// world/BUGS.md 48. The plan pays in Medicare's place, so nobody has to look for
// the Medicare number. That Medicare could not say if there is a hospice is told.
func TestPlanCardWithoutTheMedicareNumber(t *testing.T) {
	r := start(t)
	o := r.check(ask("Ravenel", "Otis", "1939-11-20", "Gulfstar", "GA7781"))
	if short(o) != "ADV:GA7781|" || !o.Complete || !o.HospiceUnknown {
		t.Errorf("%+v", o)
	}
	if x := o.Asked[len(o.Asked)-1]; !strings.Contains(fmt.Sprint(o.Asked), "not needed, because") {
		t.Errorf("%+v", x)
	}
	// Another plan's card does not stand in for Medicare.
	o = r.check(ask("Stockard", "Nell", "1950-05-05", "Meridian", "MH5510"))
	if short(o) != "COM:MH5510|number_needed" || o.HospiceUnknown {
		t.Errorf("%+v", o)
	}
	// Nor does a Medicare Advantage plan that had ended.
	for i := range r.house.Policies {
		if p := &r.house.Policies[i]; p.Payer == "ADV01" {
			p.To = "2026-06-30"
		}
	}
	if o = r.check(ask("Ravenel", "Otis", "1939-11-20", "Gulfstar", "GA7781")); short(o) != "|number_needed" || o.HospiceUnknown {
		t.Errorf("%+v", o)
	}
	// With the number, Medicare is asked and the doubt is gone.
	r = start(t)
	if o = r.check(ask("Ravenel", "Otis", "1939-11-20", "Gulfstar", "0EG4TE5MK73")); short(o) != "ADV:GA7781|" || o.HospiceUnknown {
		t.Errorf("%+v", o)
	}
}

// world/BUGS.md 49. Medicare corrects the birth date, and Medicaid must be asked
// with the right one, in whichever order they come.
func TestCorrectedFactsReachTheOthers(t *testing.T) {
	for _, first := range []string{"MCR", "MCD"} {
		r := start(t)
		slices.SortStableFunc(r.c.Config.Payers, func(a, b check.Payer) int {
			return map[bool]int{true: 0, false: 1}[a.PayerID == first] - map[bool]int{true: 0, false: 1}[b.PayerID == first]
		})
		q := ask("Quillen", "Pearl", "1941-03-12", "", "0EG4TE5MK72") // the chart has the wrong day
		o := r.check(q)
		if !o.Complete || len(o.Covers) != 2 || !strings.Contains(short(o), "MCD:501000001") {
			t.Fatalf("%s first: %s %+v", first, short(o), o)
		}
		for _, c := range o.Covers {
			if c.BirthDate != "1941-03-02" || !reflect.DeepEqual(c.Corrected, []string{"birth_date"}) {
				t.Errorf("%s first: %+v", first, c)
			}
		}
		if len(o.Asked) != 2 {
			t.Errorf("%s first: a payer is listed twice: %+v", first, o.Asked)
		}
	}
}

// "Self pay" is not the name of an insurance (together/FOUND.md 8).
func TestNoCard(t *testing.T) {
	r := start(t)
	for _, name := range []string{"Self pay", "SELF-PAY", "none", "N/A", "Unknown", "uninsured", " "} {
		if got := short(r.check(ask("Kettle", "Jude", "1990-09-09", name, ""))); got != "MCD:502000002|" {
			t.Errorf("%q: %s", name, got)
		}
	}
	if got := short(r.check(ask("Kettle", "Jude", "1990-09-09", "Self pay", "77"))); got != "MCD:502000002|unknown_payer" {
		t.Errorf("a number without a payer still means something: %s", got)
	}
}

// Medicare does not name a supplement; the second card does (together/FOUND.md 10).
func TestSecondCard(t *testing.T) {
	r := start(t)
	sup := r.c.Config.Payers[3]
	sup.PayerID, sup.Name, sup.OtherNames, sup.Kind, sup.OfficeAllyID, sup.AskAs = "SUP", "Pelican Supplement", nil, "medicare_supplement", "T0099", "SUP01"
	r.c.Config.Payers = append(r.c.Config.Payers, sup)
	r.house.Policies = append(r.house.Policies, pretend.Policy{Payer: "SUP01", Last: "PICKERING", First: "DALE", Birth: "1944-07-15", Sex: "M", Number: "PS55", From: "2026-01-01"})
	q := ask("Pickering", "Dale", "1944-07-15", "Medicare", "0EG4TE5MK71")
	if got := short(r.check(q)); got != "MCR:0EG4TE5MK71|" {
		t.Error(got)
	}
	q.OtherCards = []check.Card{{PayerName: "Pelican Supplement", MemberID: "PS55"}}
	if got := short(r.check(q)); got != "MCR:0EG4TE5MK71,SUP:PS55|" {
		t.Error(got)
	}
	// The other way round, with a number each.
	q.PayerName, q.MemberID, q.OtherCards = "Pelican Supplement", "PS55", []check.Card{{PayerName: "Medicare", MemberID: "0EG4-TE5-MK71"}}
	if got := short(r.check(q)); got != "SUP:PS55,MCR:0EG4TE5MK71|" {
		t.Error(got)
	}
	// A second card nobody knows is a question, and the first one still counts.
	q = ask("Pickering", "Dale", "1944-07-15", "Medicare", "0EG4TE5MK71")
	q.OtherCards = []check.Card{{PayerName: "Acme Mutual", MemberID: "9"}}
	if got := short(r.check(q)); got != "MCR:0EG4TE5MK71|unknown_payer" {
		t.Error(got)
	}
	// The plan Medicare names is asked with the number of its own card.
	q = ask("Ravenel", "Otis", "1939-11-20", "Medicare", "0EG4TE5MK73")
	q.OtherCards = []check.Card{{PayerName: "Gulfstar", MemberID: "GA7781"}}
	if got := short(r.check(q)); got != "ADV:GA7781|" {
		t.Error(got)
	}
	if heard := strings.Join(r.house.Heard(), ""); !strings.Contains(heard, "MI*GA7781") || strings.Contains(heard, "MI*0EG4TE5MK73~N3") {
		t.Error("the plan was not asked with its own number")
	}
	if code, _ := r.post("/v1/checks", map[string]any{"agency_id": "BAY", "trip_id": "T1", "last_name": "Pickering", "first_name": "Dale", "birth_date": "1944-07-15", "service_date": "2026-12-20", "payer_name": "Medicare", "member_id": "0EG4TE5MK71", "sex": "", "other_cards": []map[string]string{{"payer_name": "Pelican Supplement", "member_id": "PS55"}}}); code != 200 {
		t.Errorf("over HTTP: %d", code)
	}
}

// Medicare still has the name from before the wedding, and the supplement the new
// one. Each card is asked with the name that stands on it.
func TestNameOnTheCard(t *testing.T) {
	r := start(t)
	sup := r.c.Config.Payers[3]
	sup.PayerID, sup.Name, sup.OtherNames, sup.Kind, sup.OfficeAllyID, sup.AskAs = "SUP", "Pelican Supplement", nil, "medicare_supplement", "T0099", "SUP01"
	r.c.Config.Payers = append(r.c.Config.Payers, sup)
	r.house.Policies = append(r.house.Policies, pretend.Policy{Payer: "SUP01", Last: "OAKES", First: "DALE", Birth: "1944-07-15", Sex: "M", Number: "PS55", From: "2026-01-01"})
	q := ask("Pickering", "Dale", "1944-07-15", "Medicare", "0EG4TE5MK71")
	q.OtherCards = []check.Card{{PayerName: "Pelican Supplement", MemberID: "PS55"}}
	if got := short(r.check(q)); got != "MCR:0EG4TE5MK71|card_not_found" {
		t.Error("without the name:", got)
	}
	q.OtherCards[0].LastName = "Oakes"
	if got := short(r.check(q)); got != "MCR:0EG4TE5MK71,SUP:PS55|" {
		t.Error(got)
	}
	q.OtherCards[0].FirstName = "Wanda" // the wife's card
	if got := short(r.check(q)); got != "MCR:0EG4TE5MK71|card_not_found" {
		t.Error("somebody else's card:", got)
	}
	q.LastName, q.PayerName, q.MemberID, q.OtherCards = "Oakes", "Pelican Supplement", "PS55", []check.Card{{PayerName: "Medicare", MemberID: "0EG4TE5MK71", LastName: "Pickering"}}
	if got := short(r.check(q)); got != "SUP:PS55,MCR:0EG4TE5MK71|" {
		t.Error(got)
	}
}

// A father's card in the son's hand: same name, same number, another man.
func TestFatherAndSon(t *testing.T) {
	r := start(t)
	r.house.Policies = append(r.house.Policies, pretend.Policy{Payer: "MCD01", Last: "PICKERING", First: "DALE", Birth: "1944-07-15", Sex: "M", Number: "503000001", From: "2026-01-01"})
	for birth, want := range map[string]string{
		"1972-07-15": "|different_person", // born on the same day of the year
		"1972-03-08": "|different_person",
		"1944-07-16": "MCR:0EG4TE5MK71,MCD:503000001|",
		"1945-07-15": "MCR:0EG4TE5MK71,MCD:503000001|",
		"1944-08-16": "|different_person",
	} {
		if got := short(r.check(ask("Pickering", "Dale", birth, "Medicare", "0EG4TE5MK71"))); got != want {
			t.Errorf("born %s: %s, want %s", birth, got, want)
		}
	}
	for _, x := range [][2]string{{"1944-07-05", "1944-05-07"}} {
		r = start(t)
		r.house.Policies[0].Birth = x[0]
		if got := short(r.check(ask("Pickering", "Dale", x[1], "Medicare", "0EG4TE5MK71"))); got != "MCR:0EG4TE5MK71|" {
			t.Errorf("month and day swapped: %s", got)
		}
	}
}

// Medicare says the patient is a QMB, so some Medicaid must know the patient.
func TestLostMedicaid(t *testing.T) {
	r := start(t)
	r.house.Policies = slices.DeleteFunc(r.house.Policies, func(p pretend.Policy) bool { return p.Number == "501000001" })
	if got := short(r.check(ask("Quillen", "Pearl", "1941-03-02", "Medicare", "0EG4TE5MK72"))); got != "MCR:0EG4TE5MK72|payers_disagree" {
		t.Error(got)
	}
}

// world/BUGS.md 50. "Inactive" with nothing but the day it ended.
func TestInactiveWithItsLastDay(t *testing.T) {
	for _, x := range []struct {
		name, service, want string
		lines               []string
	}{
		{"ended before", "2026-12-20", "|", []string{"EB*6**30", "DTP*347*D8*20260115"}},
		{"ended the day before", "2026-01-16", "|", []string{"EB*6**30", "DTP*347*D8*20260115"}},
		{"trip on its last day", "2026-01-15", "|unclear", []string{"EB*6**30", "DTP*347*D8*20260115"}},
		{"other word for the end", "2026-12-20", "|", []string{"EB*6**30", "DTP*357*D8*20260115"}},
		{"inactive now, active then", "2026-01-10", "COM:MH1|", []string{"EB*1**30", "DTP*291*RD8*20250101-20260115", "EB*6**30", "DTP*347*D8*20260115"}},
		{"inactive for a while", "2026-01-10", "|", []string{"EB*6**30", "DTP*291*RD8*20260101-20260131"}},
	} {
		r := start(t)
		r.house.Policies = []pretend.Policy{{Payer: "COM01", Last: "VESPER", First: "ROY", Birth: "1980-01-01", Sex: "M", Number: "MH1", Bare: true, Lines: x.lines}}
		q := ask("Vesper", "Roy", "1980-01-01", "Meridian", "MH1")
		q.ServiceDate = x.service
		if got := short(r.check(q)); got != x.want {
			t.Errorf("%s: %s, want %s", x.name, got, x.want)
		}
	}
}

func TestTwinIsNotThePatient(t *testing.T) {
	r := start(t)
	o := r.check(ask("Pickering", "Ruth", "1944-07-15", "Medicare", "0EG4TE5MK71"))
	if len(o.Covers) != 0 || o.Problems[0].Code != "different_person" {
		t.Errorf("%+v", o)
	}
}

func TestPlansThatDisagree(t *testing.T) {
	r := start(t)
	for i := range r.house.Policies {
		if p := &r.house.Policies[i]; p.Payer == "ADV01" {
			p.To = "2026-06-30"
		}
	}
	if got := short(r.check(ask("Ravenel", "Otis", "1939-11-20", "Medicare", "0EG4TE5MK73"))); got != "|payers_disagree" {
		t.Error(got)
	}
	for opt, want := range map[string]string{"A": "MCR:0EG4TE5MK73|", "2": "MCR:0EG4TE5MK73|split_plan"} {
		r := start(t)
		for i := range r.house.Policies {
			for k, l := range r.house.Policies[i].Lines {
				r.house.Policies[i].Lines[k] = strings.Replace(l, "Code- C", "Code- "+opt, 1)
			}
		}
		if got := short(r.check(ask("Ravenel", "Otis", "1939-11-20", "Medicare", "0EG4TE5MK73"))); got != want {
			t.Errorf("option %s: %s", opt, got)
		}
	}
}

func TestDiedBeforeTheTrip(t *testing.T) {
	r := start(t)
	q := ask("Pickering", "Dale", "1944-07-15", "Medicare", "0EG4TE5MK71")
	r.house.Policies[0].Died = "2026-12-19"
	if got := short(r.check(q)); got != "|unclear" {
		t.Error(got)
	}
	r.house.Policies[0].Died = "2026-12-20" // died on the day of the trip
	if o := r.check(q); short(o) != "MCR:0EG4TE5MK71|" || o.DeathDate != "2026-12-20" {
		t.Error(short(o), o.DeathDate)
	}
}

func TestPlanThatMedicareDoesNotShow(t *testing.T) {
	r := start(t)
	r.house.Policies = append(r.house.Policies, pretend.Policy{Payer: "ADV01", Last: "PICKERING", First: "DALE", Birth: "1944-07-15", Sex: "M", Number: "GA1", From: "2026-01-01"})
	r.house.Medicare = ""
	for i := range r.c.Config.Payers { // a Medicare that can be searched by name
		if r.c.Config.Payers[i].PayerID == "MCR" {
			r.c.Config.Payers[i].Searches = append(r.c.Config.Payers[i].Searches, []string{"last_name", "first_name", "birth_date"})
		}
	}
	r.house.Policies[0].Lines = []string{"EB*1**30*MB", "DTP*291*D8*20180101"}
	if got := short(r.check(ask("Pickering", "Dale", "1944-07-15", "Gulfstar", "GA1"))); got != "ADV:GA1,MCR:0EG4TE5MK71|payers_disagree" {
		t.Error(got)
	}
}

// Finding one insurance is not the end of the search.
func TestSomeCoverageIsNotAFinishedSearch(t *testing.T) {
	r := start(t)
	code, out := r.post("/eligibility", ask("Tillery", "Hal", "1945-08-08", "Medicare", "0EG4TE5MK75"))
	if code != 422 || out["code"] != "coverage_needs_person" || len(out["result"].(map[string]any)["covers"].([]any)) != 1 {
		t.Errorf("%d %v", code, out)
	}
}

// "Not found" for a number may only mean the number was typed wrong.
func TestUnknownNumberIsNotNoCoverage(t *testing.T) {
	r := start(t)
	r.house.Fault = func(int, http.ResponseWriter, string) (bool, func(string) string) {
		return false, func(s string) string { return strings.Replace(s, "AAA*N**72", "AAA*N**75", 1) }
	}
	if got := short(r.check(ask("Pickering", "Dale", "1944-07-15", "Medicare", "0EG4TE5MK79"))); got != "|details_wrong" {
		t.Error(got)
	}
}

// The plan on the card says no, and then Medicare says that very plan covers her.
func TestLaterAnswerContradictsAnEarlierOne(t *testing.T) {
	r := start(t)
	for i := range r.house.Policies {
		if p := &r.house.Policies[i]; p.Payer == "ADV01" {
			p.To = "2026-06-30"
		}
	}
	if got := short(r.check(ask("Ravenel", "Otis", "1939-11-20", "Gulfstar", "0EG4TE5MK73"))); got != "|payers_disagree" {
		t.Error(got)
	}
}

func TestWhatTheGuidesWarnAbout(t *testing.T) {
	dale := ask("Pickering", "Dale", "1944-07-15", "Medicare", "0EG4TE5MK71")
	for _, x := range []struct {
		name  string
		bare  bool
		lines []string
		want  string
		snf   bool
	}{
		{"transplant drugs only", true, []string{"EB*1**30*MB", "DTP*291*D8*20230101", "MSG*P - Part B immunosuppressive drug"}, "|unclear", false},
		{"railroad", false, []string{"EB*1**30*MB", "DTP*291*D8*20180101", "MSG*Railroad Retirement Medicare Beneficiary"}, "|railroad_medicare", false},
		{"in a nursing home", false, []string{"EB*D**AH*MA", "DTP*435*RD8*20261201-20261222"}, "MCR:0EG4TE5MK71|", true},
		{"left it the day before", false, []string{"EB*D**AH*MA", "DTP*435*RD8*20261201-20261219"}, "MCR:0EG4TE5MK71|", false},
	} {
		r := start(t)
		r.house.Policies[0].Bare, r.house.Policies[0].Lines = x.bare, x.lines
		o := r.check(dale)
		if got := short(o); got != x.want {
			t.Errorf("%s: %s", x.name, got)
		}
		if len(o.Covers) == 1 && (o.Covers[0].SNFPartA != nil) != x.snf {
			t.Errorf("%s: snf %v", x.name, o.Covers[0].SNFPartA)
		}
	}
	for plan, want := range map[string]string{"LONESTAR": "STAR:502000002|", "NOBODY KNOWN": "MCD:502000002|unknown_payer"} {
		r := start(t)
		for i := range r.house.Policies {
			if p := &r.house.Policies[i]; p.Last == "KETTLE" {
				p.Bare, p.Lines = true, []string{"EB*1**30*MC*LS PLAN", "DTP*356*D8*20260101", "DTP*357*D8*20261231", "LS*2120", "NM1*PR*2*" + plan, "LE*2120"}
			}
		}
		if got := short(r.check(ask("Kettle", "Jude", "1990-09-09", "", ""))); got != want {
			t.Errorf("%s: %s", plan, got)
		}
	}
}

func TestCustodyAsksAPerson(t *testing.T) {
	r := start(t)
	r.house.Policies[0].Lines = []string{"EB*6**30", "DTP*307*RD8*20261201-20261231"}
	if got := short(r.check(ask("Pickering", "Dale", "1944-07-15", "Medicare", "0EG4TE5MK71"))); got != "|unclear" {
		t.Error(got)
	}
	if got := func() string {
		q := ask("Pickering", "Dale", "1944-07-15", "Medicare", "0EG4TE5MK71")
		q.ServiceDate = "2026-11-30"
		return short(r.check(q))
	}(); got != "MCR:0EG4TE5MK71|" {
		t.Error("the day before: " + got)
	}
}

func TestDates(t *testing.T) {
	r := start(t)
	q := ask("Nettles", "Inez", "1980-02-02", "Meridian", "MH7002")
	for day, covered := range map[string]bool{"2025-02-01": true, "2026-06-30": true, "2026-07-01": false} {
		q.ServiceDate = day
		if o := r.check(q); (len(o.Covers) == 1) != covered || !o.Complete {
			t.Errorf("%s: %+v", day, o)
		}
	}
	q.ServiceDate = "2024-12-31"
	if o := r.check(q); !strings.Contains(short(o), "too_old") {
		t.Error(short(o))
	}
}

// Whatever goes wrong at a payer, the app must not hear "nobody covers her".
func TestTroubleIsNeverNoCoverage(t *testing.T) {
	aaa := func(code string) func(string) string {
		return func(s string) string {
			i := strings.Index(s, "NM1|IL")
			if i < 0 {
				i = strings.Index(s, "NM1*IL")
			}
			return fix(s[:i] + "AAA*Y**" + code + "*R~" + s[strings.Index(s, "SE*"):])
		}
	}
	faults := map[string]struct {
		status int
		f      func(int, http.ResponseWriter, string) (bool, func(string) string)
	}{
		"server error": {503, func(_ int, w http.ResponseWriter, _ string) (bool, func(string) string) {
			w.WriteHeader(500)
			return true, nil
		}},
		"too slow": {503, func(int, http.ResponseWriter, string) (bool, func(string) string) {
			time.Sleep(2200 * time.Millisecond)
			return true, nil
		}},
		"web page": {503, func(_ int, w http.ResponseWriter, _ string) (bool, func(string) string) {
			fmt.Fprint(w, "<html>")
			return true, nil
		}},
		"signed out": {422, func(_ int, w http.ResponseWriter, _ string) (bool, func(string) string) {
			w.WriteHeader(401)
			return true, nil
		}},
		"payer is down":  {503, func(int, http.ResponseWriter, string) (bool, func(string) string) { return false, aaa("42") }},
		"unknown agency": {422, func(int, http.ResponseWriter, string) (bool, func(string) string) { return false, aaa("51") }},
		"new refusal":    {422, func(int, http.ResponseWriter, string) (bool, func(string) string) { return false, aaa("Q9") }},
		"someone else's": {503, func(int, http.ResponseWriter, string) (bool, func(string) string) {
			return false, func(s string) string { return strings.ReplaceAll(s, "*LM", "*LN") }
		}},
		"says nothing": {422, func(int, http.ResponseWriter, string) (bool, func(string) string) {
			return false, func(s string) string { return fix(s[:strings.Index(s, "EB*")] + s[strings.Index(s, "SE*"):]) }
		}},
		"empty": {503, func(int, http.ResponseWriter, string) (bool, func(string) string) {
			return false, func(string) string { return "" }
		}},
	}
	for name, x := range faults {
		r := start(t)
		r.house.Fault = func(n int, w http.ResponseWriter, payer string) (bool, func(string) string) {
			if payer != "MCD01" {
				return false, nil
			}
			return x.f(n, w, payer)
		}
		if code, out := r.post("/eligibility", ask("Kettle", "Jude", "1990-09-09", "", "")); code != x.status {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
}

// fix makes the segment count right again after a test edits an answer.
func fix(s string) string {
	seg := strings.Split(s, "~")
	from := 0
	for i, x := range seg {
		if strings.HasPrefix(x, "ST*") {
			from = i
		}
		if strings.HasPrefix(x, "SE*") {
			seg[i] = fmt.Sprintf("SE*%d*0001", i-from+1)
		}
	}
	return strings.Join(seg, "~")
}

func TestOneBadTryIsForgiven(t *testing.T) {
	r := start(t)
	r.house.Fault = func(n int, w http.ResponseWriter, _ string) (bool, func(string) string) {
		if n == 1 {
			w.WriteHeader(502)
		}
		return n == 1, nil
	}
	if got := short(r.check(ask("Kettle", "Jude", "1990-09-09", "", ""))); got != "MCD:502000002|" {
		t.Error(got)
	}
}

func TestDamagedAnswers(t *testing.T) {
	rnd := rand.New(rand.NewSource(271))
	r := start(t)
	q := ask("Quillen", "Pearl", "1941-03-02", "Medicare", "0EG4TE5MK72")
	want := short(r.check(q))
	n := 0
	for range 1500 {
		r.house.Fault = func(int, http.ResponseWriter, string) (bool, func(string) string) {
			return false, func(s string) string {
				seg := strings.Split(s, "~")
				switch i := rnd.Intn(len(seg) - 1); rnd.Intn(3) {
				case 0:
					return s[:rnd.Intn(len(s)-1)]
				case 1:
					return strings.Join(append(append([]string{}, seg[:i]...), seg[i+1:]...), "~")
				default:
					return strings.Join(append(append([]string{}, seg[:i+1]...), seg[i:]...), "~")
				}
			}
		}
		o := r.check(q)
		if o.Complete && short(o) != want {
			t.Fatalf("a damaged answer was believed: %s", short(o))
		}
		if !o.Complete {
			n++
		}
	}
	t.Logf("%d of 1500 checks with damaged answers were stopped; the rest read the same", n)
}

func TestRulings(t *testing.T) {
	r := start(t)
	q := ask("Pickering", "Dale", "1944-07-15", "", "")
	code, out := r.post("/eligibility", q)
	if code != 422 {
		t.Fatal(code, out)
	}
	id := out["result"].(map[string]any)["problems"].([]any)[0].(map[string]any)["problem_id"].(string)
	good := check.Ruling{AgencyID: "BAY", ProblemID: id, Person: "D. Biller", Date: "2026-12-30", Reason: "Family says he never signed up for Medicare"}
	for i, f := range []func(*check.Ruling){func(x *check.Ruling) { x.Person = " " }, func(x *check.Ruling) { x.Reason = "" }, func(x *check.Ruling) { x.AgencyID = "CFA" }, func(x *check.Ruling) { x.ProblemID = "prb-1" }, func(x *check.Ruling) { x.Date = "2027-01-01" }} {
		x := good
		f(&x)
		if code, _ := r.post("/v1/rulings", x); code != 422 {
			t.Errorf("bad ruling %d got %d", i, code)
		}
	}
	if code, out := r.post("/v1/rulings", good); code != 200 {
		t.Fatal(code, out)
	}
	// It holds after a restart, even when the crash cut a line of the log short.
	f, _ := os.OpenFile(filepath.Join(r.dir, "checks.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"at":"2026`)
	f.Close()
	r.open()
	if code, out := r.post("/eligibility", q); code != 200 || len(out["covers"].([]any)) != 0 {
		t.Errorf("%d %v", code, out)
	}
	q.ServiceDate = "2026-12-21" // another trip is another question
	if code, _ := r.post("/eligibility", q); code != 422 {
		t.Error("a ruling carried over to another trip")
	}
}

func TestOnlyThisComputer(t *testing.T) {
	r := start(t)
	for _, f := range []func(*http.Request){func(q *http.Request) { q.Host = "evil.example" }, func(q *http.Request) { q.Header.Set("Origin", "http://evil.example") }} {
		q := httptest.NewRequest("GET", "http://127.0.0.1/healthz", nil)
		f(q)
		w := httptest.NewRecorder()
		if r.h.ServeHTTP(w, q); w.Code != 403 {
			t.Error(w.Code)
		}
	}
	for _, u := range []string{"http://10.0.0.5/", "https://payer.example/"} {
		if _, err := link.New(link.Settings{URL: u, PasswordEnv: "COVERAGE_TEST_PASSWORD"}, "S", true); err == nil {
			t.Error("reached outside without allow_live: " + u)
		}
	}
	if _, err := link.New(link.Settings{URL: "http://payer.example/", PasswordEnv: "COVERAGE_TEST_PASSWORD", AllowLive: true}, "S", true); err == nil {
		t.Error("allowed a payer without https")
	}
}

// The app folder reads our answer into its own types. Every field it has for a
// question we must take, and the ones we fill must be spelled its way.
func TestFitsTheApp(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "../../app/parts/outside.go", nil, 0)
	if err != nil {
		t.Skip("the app folder is not here")
	}
	tags := map[string][]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		if s, ok := n.(*ast.TypeSpec); ok {
			if st, ok := s.Type.(*ast.StructType); ok {
				for _, x := range st.Fields.List {
					if x.Tag != nil {
						name, _, _ := strings.Cut(reflect.StructTag(strings.Trim(x.Tag.Value, "`")).Get("json"), ",")
						tags[s.Name.Name] = append(tags[s.Name.Name], name)
					}
				}
			}
		}
		return true
	})
	ours := func(v any) map[string]bool {
		out := map[string]bool{}
		for i, x := 0, reflect.TypeOf(v); i < x.NumField(); i++ {
			name, _, _ := strings.Cut(x.Field(i).Tag.Get("json"), ",")
			out[name] = true
		}
		return out
	}
	q, c, res := ours(check.Question{}), ours(check.Cover{}), ours(check.Result{})
	for _, n := range tags["CoverageQuestion"] {
		if !q[n] {
			t.Errorf("the app sends %q and we would refuse it", n)
		}
	}
	for _, n := range tags["Coverage"] {
		if !res[n] {
			t.Errorf("the app reads %q and we do not send it", n)
		}
	}
	have := strings.Join(tags["Cover"], " ")
	for _, n := range []string{"office_ally_payer_id", "member_id", "last_name", "first_name", "birth_date", "sex", "medicare_basis", "qmb", "qmb_only"} {
		if !c[n] || !strings.Contains(have, n) {
			t.Errorf("%q does not match the app", n)
		}
	}
}

// Nobody covers the patient, but nobody asked the patient either (together/FOUND.md 17).
func TestInsuranceNotAsked(t *testing.T) {
	for _, first := range []bool{false, true} {
		r := start(t)
		r.c.Config.AskFirst = first
		for name, asked := range map[string]bool{"": false, "unknown": false, "N/A": false, "Self pay": true, "none": true, "Uninsured": true} {
			out := r.check(ask("Nobody", "Known", "1990-09-09", name, ""))
			if len(out.Covers) != 0 || out.NotAsked == asked || out.Complete != (asked || !first) {
				t.Errorf("%v %q: %s, not asked %v, complete %v", first, name, short(out), out.NotAsked, out.Complete)
			}
		}
		if out := r.check(ask("Kettle", "Jude", "1990-09-09", "", "")); len(out.Covers) != 1 || out.NotAsked || !out.Complete {
			t.Errorf("%v: Medicaid was found, and still: %+v", first, out)
		}
	}
	r := start(t)
	r.c.Config.AskFirst = true
	q := ask("Nobody", "Known", "1990-09-09", "", "")
	code, m := r.post("/eligibility", q)
	if code != 422 || m["code"] != "coverage_needs_person" {
		t.Fatal(code, m)
	}
	id := r.check(q).Problems[0].ProblemID
	if code, m := r.post("/v1/rulings", check.Ruling{AgencyID: "BAY", ProblemID: id, Person: "D. Biller", Date: "2026-12-30", Reason: "The patient says she has no insurance"}); code != 200 {
		t.Fatal(m)
	}
	if code, m := r.post("/eligibility", q); code != 200 || m["insurance_not_asked"] != nil {
		t.Error("the person's word did not count", code, m)
	}
}
