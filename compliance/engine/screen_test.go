package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

const header = "LASTNAME,FIRSTNAME,MIDNAME,BUSNAME,GENERAL,SPECIALTY,UPIN,NPI,DOB,ADDRESS,CITY,STATE,ZIP,EXCLTYPE,EXCLDATE,REINDATE,WAIVERDATE,WVRSTATE\n"

func list(t *testing.T, rows ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "list.csv")
	if err := os.WriteFile(path, []byte(header+strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// row is one made-up line: last, first, business, NPI, birth date, excluded, reinstated.
func row(last, first, firm, npi, born, excluded, back string) string {
	return strings.Join([]string{last, first, "", firm, "", "", "", npi, born, "", "", "TX", "", "1128b4", excluded, back, "00000000", ""}, ",")
}

func TestWhoMatchesTheExclusionList(t *testing.T) {
	const none = "0000000000"
	for name, c := range map[string]struct{ row, want string }{
		"same NPI under another name":      {row("OTHER", "NAME", "", "9000000023", "", "20250101", "00000000"), "the same NPI"},
		"same name and birth date":         {row("OKAFOR", "JONAH", "", none, "19880402", "20250101", "00000000"), "the same name and birth date"},
		"same name, no birth date listed":  {row("OKAFOR", "JONAH", "", none, "", "20250101", "00000000"), "birth date missing"},
		"close spelling, same birth date":  {row("OKAFORE", "JONAH", "", none, "19880402", "20250101", "00000000"), "a close name"},
		"new last name, same birth date":   {row("WINTERS", "JONAH", "", none, "19880402", "20250101", "00000000"), "another last name"},
		"a supplier":                       {row("", "", "GULF LINEN SUPPLY", none, "", "20250101", "00000000"), "the same business name"},
		"same name, another birth date":    {row("OKAFOR", "JONAH", "", none, "19610101", "20250101", "00000000"), ""},
		"same birth date, another person":  {row("ZWICK", "PETRA", "", none, "19880402", "20250101", "00000000"), ""},
		"back in the program since":        {row("OKAFOR", "JONAH", "", none, "19880402", "20200101", "20230101"), ""},
		"empty NPI is not a match for all": {row("ZWICK", "PETRA", "", none, "19010101", "20250101", "00000000"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			b := empty(t)
			must[engine.StaffOut](t)(b.StaffLoad(sample.Staff()))
			out := must[engine.ScreenOut](t)(b.Screen(engine.ScreenIn{AsOf: sample.AsOf, Path: list(t, c.row), ListDate: sample.ListDate}))
			if c.want == "" {
				if len(out.Results) != 0 || out.Clear != 4 {
					t.Errorf("nobody should match: %+v", out.Results)
				}
				return
			}
			if len(out.Results) != 1 || out.Results[0].Result != "possible_match" || !strings.Contains(out.Results[0].Matches[0].Why, c.want) {
				t.Errorf("one person should match for %q: %+v", c.want, out.Results)
			}
		})
	}
}

func TestAMatchIsSettledByAPerson(t *testing.T) {
	b := staffed(t)
	i := sample.Emergency("1")
	if r := check(t, b, i)["C-1"]; r.Decision != "clear" {
		t.Fatalf("the claim should start out clear: %v", bad(r.Findings))
	}
	send(t, b, i)
	path := list(t, row("OKAFOR", "JONAH", "", "0000000000", "19880402", "20261201", "00000000"))
	in := engine.ScreenIn{AsOf: "2027-01-12", Path: path, ListDate: "2027-01-08"}
	m := must[engine.ScreenOut](t)(b.Screen(in)).Results[0]
	waiting := func(agency string) int {
		return len(must[engine.ScreensOut](t)(b.Screens(engine.ScreensIn{AgencyID: agency})).Results)
	}
	if waiting(agency) != 1 || waiting("") != 1 || waiting("ELM") != 0 {
		t.Errorf("the match should be listed for its own agency: %d, %d, %d", waiting(agency), waiting(""), waiting("ELM"))
	}
	next := sample.Commercial("2")
	next.Trip.Payers[0].Kind, next.Claim.Payer.Kind = "medicare", "medicare"
	finding(t, check(t, b, next)["C-2"], "crew_not_excluded", "stop", "may be on the exclusion list")

	answer := engine.ScreenAnswerIn{AsOf: "2027-01-12", AgencyID: agency, StaffID: "S1", Row: m.Matches[0].Row, Answer: "same_person", Proof: "Online search with the SSN, saved as a screenshot."}
	_, err := b.ScreenAnswer(answer)
	refused(t, err, "a person must do this")
	answer.Signer = sample.Sign("ines")
	out := must[engine.ScreenAnswerOut](t)(b.ScreenAnswer(answer))
	if out.Result != "excluded" || out.ExcludedOn != "2026-12-01" || len(out.Claims) != 1 || out.Claims[0] != "C-1" {
		t.Errorf("the claim already sent with this person on board should be listed: %+v", out)
	}
	finding(t, check(t, b, next)["C-2"], "crew_not_excluded", "stop", "was excluded")

	// The ban covers Federal money, so a private plan's claim goes to a person instead.
	finding(t, check(t, b, sample.Commercial("3"))["C-3"], "crew_not_excluded", "review", "was excluded")

	// Next month's list has the same line. The answer is remembered.
	in.AsOf, in.ListDate = "2027-02-12", "2027-02-08"
	if got := must[engine.ScreenOut](t)(b.Screen(in)).Results[0]; got.Result != "excluded" {
		t.Errorf("the answer was forgotten: %+v", got)
	}
	answer.Answer, answer.AsOf = "different_person", "2027-02-12"
	if got := must[engine.ScreenAnswerOut](t)(b.ScreenAnswer(answer)); got.Result != "not_on_list" {
		t.Errorf("a corrected answer: %+v", got)
	}
	if waiting(agency) != 0 {
		t.Error("a settled match is still listed")
	}
}

func TestExclusionListProblems(t *testing.T) {
	b := empty(t)
	_, err := b.Screen(engine.ScreenIn{AsOf: sample.AsOf, Path: list(t, "x"), ListDate: sample.ListDate})
	refused(t, err, "staff list first")
	must[engine.StaffOut](t)(b.StaffLoad(sample.Staff()))
	other := filepath.Join(t.TempDir(), "other.csv")
	if err := os.WriteFile(other, []byte("NAME,DATE\nx,y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	good := row("ZWICK", "PETRA", "", "", "19010101", "20250101", "00000000")
	for want, in := range map[string]engine.ScreenIn{
		"no LASTNAME column":  {Path: other, ListDate: sample.ListDate},
		"is damaged":          {Path: list(t, good, "only,three,fields"), ListDate: sample.ListDate},
		"list_date":           {Path: list(t, good)},
		"could not be opened": {Path: "/no/such/file", ListDate: sample.ListDate},
		"is empty":            {Path: list(t), ListDate: sample.ListDate},
	} {
		in.AsOf = sample.AsOf
		_, err := b.Screen(in)
		refused(t, err, want)
	}
	out := must[engine.ScreenOut](t)(b.Screen(engine.ScreenIn{AsOf: sample.AsOf, Path: list(t, good), ListDate: "2026-11-08"}))
	if len(out.Warnings) != 1 {
		t.Errorf("a list from last month should bring a warning: %v", out.Warnings)
	}
	_, err = b.Screen(engine.ScreenIn{AsOf: sample.AsOf, Path: list(t, good), ListDate: "2026-10-08"})
	refused(t, err, "a newer one")
	finding(t, check(t, b, sample.Emergency("1"))["C-1"], "crew_not_excluded", "review", "more than a month before the trip")
	b = empty(t)
	must[engine.StaffOut](t)(b.StaffLoad(sample.Staff()))
	screen(t, b, sample.Day.Add(-31), sample.AsOf)
	if r := check(t, b, sample.Emergency("1"))["C-1"]; r.Decision != "clear" {
		t.Errorf("a list from 31 days before is still good: %v", bad(r.Findings))
	}
}

// A newer State list must not make an old or missing OIG list look current.
func TestAnotherListDoesNotStandInForOIGs(t *testing.T) {
	b := staffed(t)
	nobody := row("ZWICK", "PETRA", "", "", "19010101", "20250101", "00000000")
	must[engine.StaffOut](t)(b.StaffLoad(sample.Staff()))
	fresh := empty(t)
	must[engine.StaffOut](t)(fresh.StaffLoad(sample.Staff()))
	must[engine.ScreenOut](t)(fresh.Screen(engine.ScreenIn{AsOf: sample.AsOf, List: "Texas", Path: list(t, nobody), ListDate: sample.ListDate}))
	finding(t, check(t, fresh, sample.Emergency("1"))["C-1"], "crew_not_excluded", "review", "never checked against OIG")

	// A match on the State list still counts, and the OIG list does not erase it.
	must[engine.ScreenOut](t)(b.Screen(engine.ScreenIn{AsOf: "2027-01-12", List: "Texas", Path: list(t, row("OKAFOR", "JONAH", "", "", "19880402", "20260101", "00000000")), ListDate: "2027-01-08"}))
	out := must[engine.ScreenOut](t)(b.Screen(engine.ScreenIn{AsOf: "2027-01-12", Path: list(t, nobody), ListDate: "2027-01-08"}))
	if len(out.Results) != 1 || out.Results[0].Matches[0].List != "Texas" {
		t.Errorf("the State list's match was lost: %+v", out.Results)
	}
}

func TestStaffNamesMustBeClear(t *testing.T) {
	b := empty(t)
	s := sample.Staff()
	s.Staff[1].ChartName = "J. Okafor"
	_, err := b.StaffLoad(s)
	refused(t, err, "a different chart_name")
}
