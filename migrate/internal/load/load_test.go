package load

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"loadedmile/migrate/internal/columns"
	"loadedmile/migrate/internal/table"
)

// right is what a person says about spellings, for the tests that need it.
var right func(a, b *Patient) string

// build runs small files, given as name and text, through the real readers and
// the real guesses. The headings used here are all ones it is sure of.
func build(t *testing.T, same func(a, b *Patient) string, files ...string) *Result {
	t.Helper()
	dir := t.TempDir()
	var ts []*table.Table
	for i := 0; i < len(files); i += 2 {
		p := filepath.Join(dir, files[i])
		if err := os.WriteFile(p, []byte(files[i+1]), 0o644); err != nil {
			t.Fatal(err)
		}
		x, err := table.ReadFile(p, files[i])
		if err != nil {
			t.Fatal(files[i], err)
		}
		ts = append(ts, x...)
	}
	b := &columns.Book{Agencies: []columns.Agency{{AgencyID: "BAY", Name: "Bayline"}}}
	by := map[string]*columns.Mapping{}
	for _, m := range b.Plan(ts) {
		by[m.Layout] = m
		for f, w := range m.Words {
			if u := columns.Unknown(w); len(u) > 0 {
				t.Fatalf("%s: %q is not known", f, u)
			}
		}
	}
	r := Build(Input{AgencyID: "BAY", Today: "2026-12-30", Tables: ts, Same: same, Right: right, Mapping: func(x *table.Table) *columns.Mapping {
		if len(x.Columns) == 0 {
			return nil
		}
		return by[columns.LayoutOf(x)]
	}})
	for _, c := range r.Counts {
		if c.Rows != c.BroughtIn+c.Matched+c.Repeated+c.SetAside {
			t.Errorf("rows are lost: %+v", c)
		}
	}
	return r
}

func kinds(r *Result) map[string]int {
	m := map[string]int{}
	for _, p := range r.Problems {
		m[p.Kind]++
	}
	return m
}

const (
	people = "Patient No,Last Name,First Name,DOB,Sex,Member ID,Insurance Company\n1,Garrity,Inez,3/4/1950,F,0AB123456,Sample Plan\n2,Oakley,Otis,5/6/1944,M,0CD123456,Sample Plan\n"
	rides  = "Trip No,Patient No,Date of Service\nT1,1,11/13/2026\nT2,2,11/14/2026\n"
	bills  = "Claim No,Trip No,Payer Order,Payer,Total Charge,Balance\n"
	ledger = "Transaction No,Claim No,Payment Date,Transaction Type,Paid By,Amount\n"
)

func TestMoneyOnClaims(t *testing.T) {
	r := build(t, nil, "patients.csv", people, "trips.csv", rides,
		"claims.csv", bills+"C1,T1,1,Sample Medicare,1000.00,100.00\nC2,T1,2,Sample Medigap,1000.00,100.00\nC3,T2,1,Sample Plan,500.00,499.99\n",
		"payments.csv", ledger+"1,C1,11/20/2026,Payment,Insurance,600.00\n2,C1,11/20/2026,Contractual Adjustment,,250.00\n3,C2,12/1/2026,Payment,Insurance,75.00\n4,C1,12/2/2026,Payment,Patient,50.00\n5,C1,12/3/2026,Refund,Patient,25.00\n6,C1,12/3/2026,Recoupment,Insurance,-50.00\n7,C9,12/3/2026,Payment,Insurance,80.00\n")
	c := r.Claims[0]
	// 1000 - 600 - 75 - 50 + 25 + 50 - 250 = 100, whichever sign the refund had
	if c.Balance != 10000 || c.PayerPaid != 62500 || c.PatientPaid != 2500 || c.Adjusted != 25000 || c.AddsUp != "yes" {
		t.Errorf("%+v", c)
	}
	if r.Claims[1].CopyOf != "C1" || r.Claims[1].Open {
		t.Errorf("the next payer's copy: %+v", r.Claims[1])
	}
	if want := map[string]int{"does_not_add_up": 1, "payment_without_claim": 1}; !reflect.DeepEqual(kinds(r), want) {
		t.Errorf("%v\n%+v", kinds(r), r.Problems)
	}
}

func TestNumbersUsedTwice(t *testing.T) {
	r := build(t, nil, "patients.csv", people+"1,Zavala,Kermit,1/2/1960,M,,\n",
		"trips.csv", rides+"T1,2,11/13/2026\nT2,2,12/25/2026\nT2,2,11/14/2026\n",
		"claims.csv", bills+"C1,T1,1,Sample Plan,1000.00,100.00\nC1,T1,1,Sample Plan,900.00,100.00\nC1,T1,1,Sample Plan,1000.00,100.00\n")
	k := kinds(r)
	// Somebody else under number 1, trip T2 on another day, claim C1 with another
	// charge: set aside. T1 with a second rider is a trip of its own.
	if k["same_number_other_facts"] != 3 || k["trip_number_shared"] != 1 || len(r.Trips) != 3 || len(r.Claims) != 1 || len(r.Patients) != 2 {
		t.Errorf("%v trips %d claims %d patients %d", k, len(r.Trips), len(r.Claims), len(r.Patients))
	}
	if r.Trips[0].TripID == r.Trips[2].TripID {
		t.Error("two riders got one trip id")
	}
	if r.Aside.Charge != 90000 || r.Elsewhere["claim.charge"][SetAside] != 90000 || r.Elsewhere["claim.charge"][Repeated] != 100000 {
		t.Errorf("%+v %+v", r.Aside, r.Elsewhere)
	}
}

func TestWrongPatientOnClaim(t *testing.T) {
	r := build(t, nil, "patients.csv", people, "trips.csv", rides, "claims.csv", "Claim No,Trip No,Patient No,Total Charge,Balance\nC1,T1,2,1000.00,1000.00\nC2,T2,2,1000.00,1000.00\n")
	if kinds(r)["patient_differs"] != 1 {
		t.Error(kinds(r))
	}
}

func TestLedgerIsTheOnlySource(t *testing.T) {
	r := build(t, nil, "patients.csv", people, "trips.csv", rides,
		"transactions.csv", "Transaction No,Trip No,Transaction Date,Transaction Type,Amount\n1,T1,11/13/2026,Charge,900.00\n2,T1,11/13/2026,Charge,100.00\n3,T1,11/20/2026,Payment,-400.00\n4,T1,11/20/2026,Contractual Adjustment,-600.00\n5,T2,11/20/2026,Charge,50.00\n")
	if len(r.Claims) != 2 || r.Claims[0].Charge != 100000 || r.Claims[0].Balance != 0 || r.Claims[1].Balance != 5000 {
		for _, c := range r.Claims {
			t.Errorf("%+v", c)
		}
	}
}

// The same receipt twice, with no number of its own, may be two real payments.
func TestMaybePaidTwice(t *testing.T) {
	r := build(t, nil, "patients.csv", people, "trips.csv", rides, "claims.csv", bills+"C1,T1,1,Sample Plan,100.00,60.00\n",
		"payments.csv", "Claim No,Payment Date,Amount\nC1,11/20/2026,20.00\nC1,11/20/2026,20.00\n")
	if r.Claims[0].PayerPaid+r.Claims[0].OtherPaid+r.Claims[0].PatientPaid != 4000 || kinds(r)["maybe_paid_twice"] != 1 {
		t.Errorf("%+v %v", r.Claims[0], kinds(r))
	}
}

func TestPrivateNumbersAreNotKept(t *testing.T) {
	r := build(t, nil, "patients.csv", "Patient No,Last Name,First Name,DOB,SSN,Tax Ref,Card on file\n1,Garrity,Inez,3/4/1950,666-12-3456,666-12-3456,4111111111111111\n2,Garrity,Inez,3/4/1950,666-12-3456,666-12-3456,4111111111111111\n3,Doe,Ann,bad row\n")
	if len(r.Patients) != 1 || len(r.Patients[0].Joined) != 1 {
		t.Fatal("the same Social Security number, name and birth date is one person")
	}
	all := fmt.Sprintf("%+v %+v %+v %+v", *r.Patients[0], r.Patients[0].Joined, r.Problems, r.IDs)
	all = strings.ReplaceAll(all, "ssn:666123456", "") // in memory for matching; the field is never written out
	for _, s := range []string{"666-12", "666123456", "411111"} {
		if strings.Contains(all, s) {
			t.Errorf("%s is still in the records", s)
		}
	}
}

func TestSamePerson(t *testing.T) {
	base := func() *Patient {
		return &Patient{LastName: "Garrity", FirstName: "Inez", MiddleName: "R", BirthDate: "1950-03-04", Sex: "F", Phone: "281-555-0101", ssn: "666123456",
			Address: Address{"10 Quail Ave", "Houston", "TX", "77034"}, Insurance: []Insurance{{PayerName: "Medicare", PayerKind: "medicare", MemberID: "0AB1CD2EF34"}}}
	}
	for _, x := range []struct {
		what         string
		change       func(*Patient)
		certain, ask bool
	}{
		{"nothing differs", func(p *Patient) {}, true, false},
		{"moved, new phone, capitals", func(p *Patient) {
			p.LastName, p.Phone, p.Address = "GARRITY", "", Address{"9 Elm", "Webster", "TX", "77598"}
		}, true, false},
		{"only the member number proves it", func(p *Patient) { p.ssn = "" }, true, false},
		{"middle name spelled out", func(p *Patient) { p.MiddleName = "Rosa" }, true, false},
		{"no number proves it", func(p *Patient) { p.ssn, p.Insurance = "", nil }, false, true},
		{"another Social Security number", func(p *Patient) { p.ssn = "666999999" }, false, true},
		{"another Medicare number", func(p *Patient) {
			p.ssn, p.Insurance = "", []Insurance{{PayerKind: "medicare", MemberID: "0ZZ9ZZ9ZZ99"}}
		}, false, true},
		{"another sex", func(p *Patient) { p.Sex = "M" }, false, true},
		{"another middle name", func(p *Patient) { p.MiddleName = "T" }, false, true},
		{"junior", func(p *Patient) { p.Suffix = "JR" }, false, true},
		{"one digit off in the birth date", func(p *Patient) { p.BirthDate = "1950-03-05" }, false, true},
		{"day and month swapped", func(p *Patient) { p.BirthDate = "1950-04-03" }, false, true},
		{"married name", func(p *Patient) { p.LastName = "Oakley" }, false, true},
		{"a slip in the first name", func(p *Patient) { p.FirstName = "Inex" }, false, true},
		{"a twin", func(p *Patient) {
			p.FirstName, p.MiddleName, p.ssn, p.Insurance = "Ruby", "", "666777777", []Insurance{{PayerKind: "medicare", MemberID: "0QQ1QQ2QQ34"}}
		}, false, false},
		{"a daughter on the same plan", func(p *Patient) {
			p.FirstName, p.BirthDate, p.ssn = "Ruby", "1980-01-01", ""
		}, false, false},
		{"another person of that name", func(p *Patient) {
			p.BirthDate, p.ssn, p.Insurance, p.Phone, p.Address = "1971-09-09", "", nil, "", Address{}
		}, false, false},
	} {
		a, b := base(), base()
		x.change(b)
		for range 2 { // either way round
			if c, q, same, differ := Judge(a, b); c != x.certain || q != x.ask {
				t.Errorf("%s: certain %v, ask %v; same %v, differ %v", x.what, c, q, same, differ)
			}
			a, b = b, a
		}
	}
}

// Two records that contradict each other are not joined because a third agrees
// with both.
func TestChainIsNotJoined(t *testing.T) {
	const f = "Patient No,Last Name,First Name,DOB,Sex,SSN,Member ID,Insurance Company\n1,Garrity,Inez,3/4/1950,F,666-12-3456,0AB123456,Plan\n2,Garrity,Inez,3/4/1950,,666-12-3456,0CD123456,Plan\n3,Garrity,Inez,3/4/1950,M,,0CD123456,Plan\n"
	r := build(t, nil, "patients.csv", f)
	if len(r.Patients) != 3 || len(r.Pairs) != 2 {
		t.Errorf("%d patients, %d questions", len(r.Patients), len(r.Pairs))
	}
	// A person may still say so.
	r = build(t, func(a, b *Patient) string { return "same" }, "patients.csv", f)
	if len(r.Patients) != 1 || len(r.Patients[0].Joined) != 2 {
		t.Errorf("%d patients after a person said they are one", len(r.Patients))
	}
	r = build(t, func(a, b *Patient) string { return "different" }, "patients.csv", f)
	if len(r.Patients) != 3 {
		t.Errorf("%d patients after a person said they are different", len(r.Patients))
	}
}

// Two spellings of one person: a slip does not win because it rode more often
// (world/BUGS.md 82).
func TestWhichSpellingIsRight(t *testing.T) {
	const patients = "Patient No,Last Name,First Name,DOB,Phone,Member ID,Insurance Company\n1,Qiuntero,Inez,3/14/1950,281-555-0101,,\n2,Quintero,Inez,3/14/1950,281-555-0101,0AB123456,Plan\n"
	const trips = "Trip No,Patient No,Service Date,Trip Status\nT1,1,1/14/2026,Transported\nT2,1,2/14/2026,Transported\nT3,2,3/14/2026,Transported\n"
	same := func(a, b *Patient) string { return "same" }
	r := build(t, same, "patients.csv", patients, "trips.csv", trips)
	if len(r.Patients) != 1 || len(r.Pairs) != 1 || !r.Pairs[0].Choose {
		t.Fatalf("%d patients, pairs %+v", len(r.Patients), r.Pairs)
	}
	if r.Patients[0].LastName != "Quintero" || kinds(r)["spelling_not_settled"] != 1 {
		t.Errorf("kept %q, problems %v", r.Patients[0].LastName, kinds(r))
	}
	for _, w := range []struct{ id, last string }{{r.Pairs[0].A.RecordID, "Qiuntero"}, {r.Pairs[0].B.RecordID, "Quintero"}} {
		right = func(a, b *Patient) string { return w.id }
		r := build(t, same, "patients.csv", patients, "trips.csv", trips)
		right = nil
		if len(r.Patients) != 1 || r.Patients[0].LastName != w.last || kinds(r)["spelling_not_settled"] != 0 || r.Pairs[0].Right != w.id {
			t.Errorf("a person said %s: kept %+v, problems %v", w.last, r.Patients[0], kinds(r))
		}
	}
}
