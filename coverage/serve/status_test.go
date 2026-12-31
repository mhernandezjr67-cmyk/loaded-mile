package serve_test

import (
	"encoding/json"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loadedmile/coverage/pretend"
	"loadedmile/coverage/status"
)

func claimQ() status.Question {
	return status.Question{AgencyID: "BAY", TripID: "T1", ClaimID: "LM00001", PayerID: "COM", LastName: "Stockard", FirstName: "Nell", BirthDate: "1950-05-05", Sex: "F", MemberID: "MH5510",
		ServiceDate: "2026-10-20", ChargeCents: 129960, SentOn: "2026-11-20", FileBy: "2027-04-18"}
}

func (r *rig) status(q status.Question) *status.Result {
	r.t.Helper()
	code, m := r.post("/v1/claim-status", q)
	if code != 200 {
		r.t.Fatal(code, m)
	}
	b, _ := json.Marshal(m)
	var out status.Result
	if err := json.Unmarshal(b, &out); err != nil {
		r.t.Fatal(err)
	}
	return &out
}

func held(states ...string) pretend.Claim {
	return pretend.Claim{Payer: "COM01", Member: "MH5510", Number: "LM00001", Day: "2026-10-20", PayerNo: "ICN1", States: states}
}

func TestWhatBecameOfAClaim(t *testing.T) {
	other := held("F1:65*20261210**500*400*20261210**20261212*EFT9")
	other.Number = "LM00777"
	leg := held("F1:65*20261210**1299.6*644.6*20261210**20261212*EFT9") // the way home: same day, same price
	leg.Number = "LM00002"
	quiet := held("P1:20*20261220**1299.6")
	quiet.Hide = true
	twin := quiet
	twin.PayerNo = "ICN2"
	early := claimQ()
	early.SentOn = "2026-12-20"
	slow := claimQ()
	slow.SentOn = "2026-10-22"
	old := claimQ()
	old.ServiceDate = "2024-01-01"
	proven := claimQ()
	proven.AcceptedOn = "2026-11-21"
	noSetup := claimQ()
	noSetup.PayerID = "ADV"
	for _, x := range []struct {
		name               string
		q                  status.Question
		held               []pretend.Claim
		status, next, look string
	}{
		{"in process", claimQ(), []pretend.Claim{held("P1:20*20261220**1299.6")}, "pending", "wait", "2027-01-06"},
		{"only received", claimQ(), []pretend.Claim{held("A1:20*20261220**1299.6")}, "received", "wait", "2027-01-06"},
		{"paid", claimQ(), []pretend.Claim{held("F1:65*20261210**1299.6*644.6*20261210**20261212*EFT77")}, "paid", "find_payment", ""},
		{"paid, money next week", claimQ(), []pretend.Claim{held("F1:65*20261229**1299.6*644.6*20261229**20270105*EFT77")}, "paid", "wait", "2027-01-06"},
		{"paid, no date yet", claimQ(), []pretend.Claim{held("F1:3*20261229**1299.6*644.6*20261229")}, "paid", "wait", "2027-01-06"},
		{"paid nothing", claimQ(), []pretend.Claim{held("F1:65*20261210**1299.6*0*20261210")}, "finished", "get_remittance", ""},
		{"denied", claimQ(), []pretend.Claim{held("F2:88:QC*20261210**1299.6*0*20261210")}, "denied", "get_remittance", ""},
		{"finished, no amount", claimQ(), []pretend.Claim{held("F0:3*20261210**1299.6")}, "finished", "get_remittance", ""},
		{"no payment to come", claimQ(), []pretend.Claim{held("F4:107*20261210**1299.6*0")}, "finished", "get_remittance", ""},
		{"wants papers", claimQ(), []pretend.Claim{held("P1:20*20261220**1299.6", "P3:294*20261220**1299.6")}, "needs_records", "person", ""},
		{"asked for papers", claimQ(), []pretend.Claim{held("R4:294*20261220**1299.6")}, "needs_records", "person", ""},
		{"waits for the patient", claimQ(), []pretend.Claim{held("P4:171*20261220**1299.6")}, "needs_patient", "person", ""},
		{"sent back", claimQ(), []pretend.Claim{held("A3:21*20261120**1299.6")}, "returned", "person", ""},
		{"passed on", claimQ(), []pretend.Claim{held("A0:17*20261120**1299.6")}, "forwarded", "person", ""},
		{"paid and pending at once", claimQ(), []pretend.Claim{held("F1:65*20261210**1299.6*5", "P1:20*20261220")}, "unclear", "person", ""},
		{"a code nobody knows", claimQ(), []pretend.Claim{held("Z9:1*20261220**1299.6")}, "unclear", "person", ""},
		{"not found", claimQ(), nil, "not_found", "person", ""},
		{"not found, only a stranger's claim", claimQ(), []pretend.Claim{other}, "not_found", "person", ""},
		{"not found, only the other leg", claimQ(), []pretend.Claim{leg}, "not_found", "person", ""},
		{"number lost, another amount", claimQ(), []pretend.Claim{func() pretend.Claim { c := quiet; c.States = []string{"P1:20*20261220**99"}; return c }()}, "not_found", "person", ""},
		{"number lost, claim there", claimQ(), []pretend.Claim{quiet}, "pending", "wait", "2027-01-06"},
		{"number lost, two fit", claimQ(), []pretend.Claim{quiet, twin}, "unclear", "person", ""},
		{"a denied copy beside the paid one", claimQ(), []pretend.Claim{held("F2:54*20261210**1299.6*0"), held("F1:65*20261210**1299.6*644.6*20261210**20261212*EFT77")}, "paid", "find_payment", ""},
		{"paid twice", claimQ(), []pretend.Claim{held("F1:65*20261210**1299.6*644.6*20261210**20261212*EFT77"), held("F1:65*20261210**1299.6*644.6*20261210**20261212*EFT78")}, "paid", "person", ""},
		{"sent ten days ago", early, nil, "too_early", "wait", "2027-01-03"},
		{"too slow", slow, []pretend.Claim{held("P1:20*20261220**1299.6")}, "pending", "person", "2027-01-06"},
		{"too old", old, nil, "cannot_ask", "person", ""},
		{"payer cannot be asked", noSetup, nil, "cannot_ask", "person", ""},
		{"lost after the door took it", proven, nil, "not_found", "person", ""},
	} {
		r := start(t)
		r.house.Claims = x.held
		got := r.status(x.q)
		if got.Status != x.status || got.Next != x.next || got.LookAgain != x.look || got.Why == "" {
			t.Errorf("%s: %s, %s, %q: %s", x.name, got.Status, got.Next, got.LookAgain, got.Why)
		}
		if x.name == "paid" && (got.PaidCents == nil || *got.PaidCents != 64460 || got.CheckNumber != "EFT77" || got.PaidOn != "2026-12-12" || got.PayerClaimNumber != "ICN1") {
			t.Errorf("%+v", got)
		}
		if x.name == "lost after the door took it" && (!strings.Contains(got.Why, "2026-11-21") || !strings.Contains(got.Why, "before sending anything again")) {
			t.Error(got.Why)
		}
		if x.name == "finished, no amount" && strings.Contains(got.Why, "nothing") {
			t.Error(got.Why)
		}
		if x.name == "not found" && got.ActBy != "2027-04-18" {
			t.Error("no last day to act")
		}
	}
}

func TestClaimStatusTrouble(t *testing.T) {
	r := start(t)
	r.house.Claims = []pretend.Claim{held("P1:20*20261220**1299.6")}
	whole := func(s string) string { // the payer answers about itself only
		return fix(s[:strings.Index(s, "HL*3")] + "STC*E1:0*20261230~" + s[strings.Index(s, "SE*"):])
	}
	for name, x := range map[string]struct {
		change func(string) string
		want   string
	}{
		"payer's system is down": {whole, "no_answer"},
		"agency not known":       {func(s string) string { return strings.Replace(whole(s), "E1:0", "E0:24:1P", 1) }, "cannot_ask"},
		"another question's":     {func(s string) string { return strings.ReplaceAll(s, "TRN*2*LM", "TRN*2*LN") }, "no_answer"},
		"the wrong kind of 277":  {func(s string) string { return strings.ReplaceAll(s, "005010X212", "005010X214") }, "no_answer"},
		"cut off":                {func(s string) string { return s[:len(s)-30] }, "no_answer"},
		"about someone else": {func(s string) string {
			return strings.Replace(fix(strings.Replace(s, "NM1*IL*1*STOCKARD", "DMG*D8*19700101*M~NM1*IL*1*SOMEBODY", 1)), "x", "x", 1)
		}, "unclear"},
	} {
		r.house.Fault = func(int, http.ResponseWriter, string) (bool, func(string) string) { return false, x.change }
		if got := r.status(claimQ()); got.Status != x.want {
			t.Errorf("%s: %s: %s", name, got.Status, got.Why)
		}
	}
	for i, f := range []func(*status.Question){func(q *status.Question) { q.ClaimID = "" }, func(q *status.Question) { q.ChargeCents = 0 }, func(q *status.Question) { q.BirthDate = "" }, func(q *status.Question) { q.SentOn = "2027-05-05" }, func(q *status.Question) { q.PayerID = "NOBODY" }} {
		q := claimQ()
		f(&q)
		if code, _ := r.post("/v1/claim-status", q); code != 400 {
			t.Errorf("bad question %d got %d", i, code)
		}
	}
}

// Damage may stop an answer. It may never turn it into another answer.
func TestDamagedClaimAnswers(t *testing.T) {
	r := start(t)
	r.house.Claims = []pretend.Claim{held("F1:65*20261210**1299.6*644.6*20261210**20261212*EFT77")}
	rnd := rand.New(rand.NewSource(277))
	for range 600 {
		r.house.Fault = func(int, http.ResponseWriter, string) (bool, func(string) string) {
			return false, func(s string) string {
				seg := strings.Split(s, "~")
				i := rnd.Intn(len(seg) - 1)
				if rnd.Intn(2) == 0 {
					return s[:rnd.Intn(len(s)-1)]
				}
				return strings.Join(append(append([]string{}, seg[:i]...), seg[i+1:]...), "~")
			}
		}
		if got := r.status(claimQ()); got.Status != "no_answer" && got.Status != "paid" {
			t.Fatalf("%s: %s", got.Status, got.Why)
		}
	}
}

func TestClaimQuestionOnTheWire(t *testing.T) {
	r := start(t)
	q := claimQ()
	q.PayerClaimNumber, q.ServiceEnd = "ICN 9", ""
	q.PayerClaimNumber = "ICN9"
	r.status(q)
	s := r.house.Heard()[0]
	for _, want := range []string{"~ST*276*0001*005010X212~BHT*0010*13*LM", "NM1*41*2*PRETEND BILLING*****46*PRETENDBILL~HL*3*2*19*1~", "~HL*4*3*22*0~DMG*D8*19500505*F~NM1*IL*1*STOCKARD*NELL****MI*MH5510~TRN*1*LM",
		"~REF*1K*ICN9~REF*EJ*LM00001~AMT*T3*1299.6~DTP*472*D8*20261020~SE*17*0001~"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %s in\n%s", want, s)
		}
	}
	files, _ := filepath.Glob(filepath.Join(r.dir, "files", "*.27[67]"))
	if b, err := os.ReadFile(filepath.Join(r.dir, "claims.jsonl")); err != nil || len(files) != 2 || !strings.Contains(string(b), "LM00001") {
		t.Errorf("not kept: %v %v", files, err)
	}
}
