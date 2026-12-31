package flow

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/oa"
	"loadedmile/claims/pretend"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

// losingBox takes files and drops them on the way, as the world's clearinghouse does.
type losingBox struct {
	Mailbox
	lost int
}

func (b *losingBox) Put(string, []byte) error { b.lost++; return nil }

// Bug 17: a whole file that vanished goes again, once.
func TestLostFileGoesAgain(t *testing.T) {
	w := start(t)
	good := w.Box
	w.Box = &losingBox{Mailbox: good}
	sent := w.send(sample.Batch())
	name := sent.Files[0].Name
	n := len(sent.Files[0].Claims)
	w.Box = good
	id := w.rec("2001").ClaimID
	if _, err := w.ReleaseFile(sample.Batch(), name); err == nil {
		t.Fatal("sent again within the hour")
	}
	w.clock = w.clock.Add(25 * time.Hour)
	if _, err := w.Release(sample.Batch(), id, false); err == nil {
		t.Fatal("sent again though nobody asked the clearinghouse")
	}
	b := sample.Batch()
	for i := range b.Trips { // one trip no longer passes
		if b.Trips[i].TripID == "2005" {
			b.Trips[i].Mileage = engine.Mileage{}
		}
	}
	res, err := w.ReleaseFile(b, name)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 || len(res.Files[0].Claims) != n-1 || len(res.Kept) != 1 || res.Kept[0].TripID != "2005" || res.Files[0].Name == name {
		t.Fatalf("%d claims, %+v", n, res)
	}
	w.want("2005", NeedsPerson, "never came, and the trip is now held", 1)
	if _, err := w.ReleaseFile(sample.Batch(), name); err == nil && len(w.rec("2001").Attempts) > 2 {
		t.Error("the same file was sent a third time")
	}
	w.poll(sample.Batch())
	w.want("2001", PayerTook, "", 2)
	if w.rec("2001").last().Why != neverCame {
		t.Error(w.rec("2001").last().Why)
	}
	// Now that replies came, nobody can say the second file was lost.
	if _, err := w.ReleaseFile(sample.Batch(), res.Files[0].Name); err == nil || !strings.Contains(err.Error(), "did arrive") {
		t.Error(err)
	}
	if _, err := w.ReleaseFile(sample.Batch(), "made-up.837"); err == nil {
		t.Error("released a file nobody made")
	}
}

// One claim of a lost file, and a file that turns out not to be lost.
func TestLostClaimAndLateArrival(t *testing.T) {
	w := start(t)
	good := w.Box
	w.Box = &losingBox{Mailbox: good}
	w.send(only(sample.Batch(), "2001"))
	w.Box = good
	w.clock = w.clock.Add(48 * time.Hour)
	b := only(sample.Batch(), "2001")
	if _, err := w.Release(b, w.rec("2001").ClaimID, true); err != nil {
		t.Fatal(err)
	}
	w.poll(b)
	w.want("2001", PayerTook, "", 2)
	// The first file turns up after all, and the payer took that one too.
	first := w.rec("2001").Attempts[0]
	first.Answers = append(first.Answers, Answer{Reply: "late.txt", Kind: "277CA", From: x12.FromPayer, Status: x12.Accepted})
	w.settle()
	w.want("2001", NeedsPerson, "Check that it is not paid twice", 2)

	// A claim whose neighbor in the same file was answered did arrive.
	w = start(t)
	w.house.SilentOn[claimID("2001")] = true
	w.send(sample.Batch())
	w.poll(sample.Batch())
	w.clock = w.clock.Add(48 * time.Hour)
	rec := w.rec("2001")
	rec.last().Answers, rec.Status = nil, Sent // as if its own receipt went missing
	if _, err := w.Release(sample.Batch(), rec.ClaimID, true); err == nil || !strings.Contains(err.Error(), "did arrive") {
		t.Error(err)
	}
}

// A failed upload of a lost claim leaves it where it was, and it can go later.
func TestLostClaimWhoseSecondUploadFails(t *testing.T) {
	w := start(t)
	good := w.Box
	w.Box = &losingBox{Mailbox: good}
	w.send(only(sample.Batch(), "2001"))
	w.clock = w.clock.Add(48 * time.Hour)
	b := only(sample.Batch(), "2001")
	w.Box = refusingBox{good}
	if _, err := w.Release(b, w.rec("2001").ClaimID, true); err == nil {
		t.Fatal("no error")
	}
	w.want("2001", Sent, "", 1)
	w.Box = good
	w.poll(b)
	w.want("2001", Sent, "", 1)
	if _, err := w.Release(b, w.rec("2001").ClaimID, true); err != nil {
		t.Fatal(err)
	}
	w.poll(b)
	w.want("2001", PayerTook, "", 2)
}

const plan = `{"kind":"commercial","name":"Meridian Health Plan","office_ally_payer_id":"TESTMER","member_id":"0RP51720486","active_on_date_of_service":true,
	"contract":{"source":"Meridian contract","filing_limit_days":30,"authorization_for_non_emergency":false,"pcs_for_non_emergency":false}}`

// denied is a claim to a plan that took it and then denied it.
func denied(t *testing.T) (*world, func() *engine.Batch, string) {
	w := start(t)
	batch := func() *engine.Batch {
		b := only(sample.Batch(), "2001")
		p := engine.Payer{}
		if err := json.Unmarshal([]byte(plan), &p); err != nil {
			t.Fatal(err)
		}
		yes := true
		b.Trips[0].Payers = []engine.Payer{p}
		b.Agencies[0].AcceptsAssignment = &yes
		return b
	}
	p := batch().Trips[0].Patient
	w.house.Members = append(w.house.Members, pretend.Member{PayerID: "TESTMER", MemberID: "0RP51720486", LastName: p.LastName, FirstName: p.FirstName, BirthDate: string(p.BirthDate), Sex: p.Sex})
	w.send(batch())
	w.poll(batch())
	w.want("2001", PayerTook, "", 1)
	id := w.rec("2001").ClaimID
	w.house.Decided = map[string]string{id: "ICN 7"}
	w.house.Members[len(w.house.Members)-1].MemberID = "0RP99999999" // the number it wanted
	return w, batch, id
}

func fix(id string) Correction {
	c := Correction{ID: "cor1", AgencyID: "BAY", ClaimID: id, Submission: "replacement", Changes: []Correctness{{"member_id", "0RP51720486", "0RP-99999999", ""}}, SendBy: "2027-04-01"}
	c.Claim.OriginalNumber = "ICN 7"
	return c
}

// Bug 21: a corrected claim from the payments part.
func TestCorrectsADecidedClaim(t *testing.T) {
	w, batch, id := denied(t)
	right := batch()
	right.Trips[0].Payers[0].MemberID = "0RP99999999"
	right.AsOf = "2027-02-20" // past the first filing limit, inside the payer's own
	good := fix(id)
	refuse := func(name, want string, b *engine.Batch, change func(*Correction)) {
		t.Helper()
		c := good
		c.Changes = append([]Correctness{}, good.Changes...)
		change(&c)
		res, err := w.Correct(b, []Correction{c}, "R. Quill")
		if err != nil || len(res.Files) != 0 || len(res.NotSent) != 1 || !strings.Contains(res.NotSent[0].Reason, want) {
			t.Errorf("%s: %v %+v", name, err, res)
		}
	}
	same := func(*Correction) {}
	refuse("record not updated", "Put the record right first", batch(), same)
	refuse("nothing named", "names no change", right, func(c *Correction) { c.Changes = nil })
	refuse("no payer number", "payer's own number", right, func(c *Correction) { c.Claim.OriginalNumber = "" })
	refuse("too late", "last day to send it was 2027-02-19", right, func(c *Correction) { c.SendBy = "2027-02-19" })
	refuse("no day given", "filing deadline was", right, func(c *Correction) { c.SendBy = "" })
	refuse("unknown claim", "not in the state file", right, func(c *Correction) { c.ClaimID = "LMX" })
	refuse("other agency", "different agency", right, func(c *Correction) { c.AgencyID = "ZZZ" })
	refuse("odd submission", "is not new_claim or replacement", right, func(c *Correction) { c.Submission = "void" })
	refuse("payer change", "a new claim, not a replacement", right, func(c *Correction) { c.Changes[0].Field = "first_payer" })
	more := batch()
	more.AsOf, more.Trips[0].Payers[0].MemberID, more.Trips[0].Patient.FirstName = right.AsOf, "0RP99999999", "Someone"
	refuse("something else changed", "which the correction does not name", more, same)
	if _, err := w.Correct(right, []Correction{good}, " "); err == nil {
		t.Error("nobody approved it")
	}

	res, err := w.Correct(right, []Correction{good, good}, "R. Quill")
	if err != nil || len(res.Files) != 1 || len(res.NotSent) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	body := string(res.Files[0].Body)
	for _, want := range []string{"*41:B:7*", "~REF*F8*ICN 7~", "*MI*0RP99999999~", "CLM*" + id + "*"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %s in %s", want, body)
		}
	}
	refuse("while it is out", "already sent", right, same)
	w.poll(right)
	w.want("2001", PayerTook, "", 2) // the acceptance before the denial is not a double
	a := w.rec("2001").last()
	if a.ApprovedBy != "R. Quill" || a.Correction != "cor1" || a.Claim.FilingDeadline != "2027-04-01" {
		t.Errorf("%+v", a)
	}
	refuse("the same one later", "already sent", right, same)
	if r := w.send(right); len(r.Files) != 0 {
		t.Error("Send sent the corrected claim again")
	}
}

// A refused replacement that is put right is still a replacement.
func TestRefusedReplacementStaysAReplacement(t *testing.T) {
	w, batch, id := denied(t)
	right := batch()
	right.Trips[0].Payers[0].MemberID = "0RP99999999"
	w.house.Refuse[id] = &pretend.Refusal{By: "clearinghouse", Status: "A7:500:PW", Times: 1}
	if res, err := w.Correct(right, []Correction{fix(id)}, "R. Quill"); err != nil || len(res.Files) != 1 {
		t.Fatal(err, res)
	}
	right.Trips[0].Origin.Address.Zip = "77034"
	if r := w.poll(right); len(r.Resent) != 1 || !strings.Contains(string(r.Resent[0].Body), "*41:B:7*") || !strings.Contains(string(r.Resent[0].Body), "REF*F8*ICN 7~") {
		t.Fatalf("%+v %+v", r.Resent, w.rec("2001"))
	}
	w.poll(right)
	w.want("2001", PayerTook, "", 3)
}

// When the upload fails, the claim stands as the payer left it.
func TestCorrectionWhoseUploadFails(t *testing.T) {
	w, batch, id := denied(t)
	right := batch()
	right.Trips[0].Payers[0].MemberID = "0RP99999999"
	good := w.Box
	w.Box = refusingBox{good}
	if _, err := w.Correct(right, []Correction{fix(id)}, "R. Quill"); err == nil {
		t.Fatal("no error")
	}
	w.want("2001", PayerTook, "", 1)
	w.Box = good
	if res, err := w.Correct(right, []Correction{fix(id)}, "R. Quill"); err != nil || len(res.Files) != 1 {
		t.Fatal(err, res)
	}
}

func TestMedicareTakesNoReplacement(t *testing.T) {
	w := start(t)
	w.send(only(sample.Batch(), "2001"))
	w.poll(only(sample.Batch(), "2001"))
	b := only(sample.Batch(), "2001")
	b.Trips[0].Origin.Address.Zip = "77034"
	c := Correction{ID: "cor2", AgencyID: b.Trips[0].AgencyID, ClaimID: claimID("2001"), Submission: "replacement", Changes: []Correctness{{"pickup_zip", "77089", "77034", ""}}}
	c.Claim.OriginalNumber = "ICN"
	if r, _ := w.Correct(b, []Correction{c}, "R. Quill"); len(r.NotSent) != 1 || !strings.Contains(r.NotSent[0].Reason, "Medicare refuses replacement") {
		t.Errorf("%+v", r)
	}
	w.house.Decided = map[string]string{c.ClaimID: "ICN"}
	c.Submission = "new_claim"
	r, err := w.Correct(b, []Correction{c}, "R. Quill")
	if err != nil || len(r.Files) != 1 || !strings.Contains(string(r.Files[0].Body), "*41:B:1*") || strings.Contains(string(r.Files[0].Body), "REF*F8*") {
		t.Fatalf("%v %+v", err, r)
	}
	w.poll(b)
	w.want("2001", PayerTook, "", 2)
}

func TestReadsWhatPaymentsWrites(t *testing.T) {
	one := `{"corrected_claim_id":"cor9","denial_id":"d","agency_id":"BAY","claim_id":"C","payer_id":"P","submission":"replacement","changes":[{"field":"member_id","from":"1","to":"2","trip_id":"t","document_id":"x"}],
		"claim":{"claim_id":"C","frequency_code":"7","original_payer_claim_number":"N1","lines":[]},"send_by":"2027-01-02","prepared_on":"2026-12-30","status":"prepared"}`
	for _, raw := range []string{one, "[" + one + "]", `{"as_of":"2026-12-30","claims":[],"corrected_claims":[` + one + `]}`} {
		l, err := ReadCorrections(strings.NewReader(raw))
		if err != nil || len(l) != 1 || l[0].ID != "cor9" || l[0].Claim.OriginalNumber != "N1" || l[0].Changes[0].To != "2" || l[0].SendBy != "2027-01-02" {
			t.Errorf("%v %+v", err, l)
		}
	}
	for _, raw := range []string{"", "{}", "[1]", `{"corrected_claim_id":"x","send_by":"soon"}`} {
		if _, err := ReadCorrections(strings.NewReader(raw)); err == nil {
			t.Errorf("%q was read", raw)
		}
	}
	if l, err := ReadCorrections(strings.NewReader(`{"corrected_claims":[]}`)); err != nil || len(l) != 0 {
		t.Error(err, l)
	}
}

// The one-trip shortcut must still see this trip's own claim after its member
// number changed, or the same claim could go twice.
func TestChangedMemberNumberIsNotANewClaim(t *testing.T) {
	w := start(t)
	w.send(only(sample.Batch(), "2001"))
	b := only(sample.Batch(), "2001")
	b.Trips[0].Payers[0].MemberID = "0F62-HN3-DA81"
	if r := w.send(b); len(r.Files) != 0 {
		t.Fatal("the same claim went twice")
	}
}

// dyingBox stops the run at one point of a poll, as a crash would.
type dyingBox struct {
	Mailbox
	gets, die int
}

var errDied = errors.New("died")

func (b *dyingBox) Get(r oa.Remote) ([]byte, error) {
	if b.gets++; b.gets == b.die {
		panic(errDied)
	}
	return b.Mailbox.Get(r)
}

// Bug 24: replies are saved together, so a poll may die anywhere and must still
// end where an undisturbed one does.
func TestPollMayDieAnywhere(t *testing.T) {
	end := func(die int) string {
		w := start(t)
		w.send(sample.Batch())
		if _, err := w.srv.Work(); err != nil {
			t.Fatal(err)
		}
		good := w.Box
		if die > 0 {
			w.Box = &dyingBox{Mailbox: good, die: die}
			func() {
				defer func() {
					if r := recover(); r != nil && r != errDied {
						panic(r)
					}
				}()
				w.Poll(sample.WithEligibility())
			}()
			w.Store.Close()
			st, err := OpenStore(w.path)
			if err != nil {
				t.Fatal(err)
			}
			w.Store, w.Box = st, good
		}
		for range 3 {
			w.poll(sample.WithEligibility())
		}
		w.Store.Log = nil
		out := []string{}
		for _, trip := range []string{"2001", "2002", "2003", "2005"} {
			r := w.rec(trip)
			out = append(out, fmt.Sprint(trip, r.Status, len(r.Attempts), len(r.last().Answers)))
		}
		return strings.Join(out, " ")
	}
	want := end(0)
	for die := 1; die <= 6; die++ {
		if got := end(die); got != want {
			t.Errorf("died at reply %d: %s, want %s", die, got, want)
		}
	}
}

// memoryBox is a mailbox that answers from memory.
type memoryBox struct{ files map[string][]byte }

func (memoryBox) Put(string, []byte) error { return nil }
func (b memoryBox) List() ([]oa.Remote, error) {
	out := []oa.Remote{}
	for n := range b.files {
		out = append(out, oa.Remote{Name: n})
	}
	return out, nil
}
func (b memoryBox) Get(r oa.Remote) ([]byte, error) { return b.files[r.Name], nil }

// BenchmarkPoll reads 40 replies with a year of claims on record.
func BenchmarkPoll(b *testing.B) {
	st, err := OpenStore(b.TempDir() + "/state.json")
	if err != nil {
		b.Fatal(err)
	}
	c := sample.Batch().Check()
	var one *engine.Claim
	for _, r := range c.Results {
		if r.Claim != nil {
			one = r.Claim
		}
	}
	for i := range 20000 {
		cl := *one
		cl.ClaimID, cl.TripID = fmt.Sprintf("LM%012d", i), fmt.Sprint("t", i)
		file := fmt.Sprintf("f%d", i/400)
		st.Files[file] = &Sheet{Control: fmt.Sprintf("%09d", i/400+1)}
		st.Claims[cl.ClaimID] = &Record{ClaimID: cl.ClaimID, AgencyID: "BAY", TripID: cl.TripID, Status: Sent, Attempts: []*Attempt{{FileName: file, SetControl: fmt.Sprintf("%04d", i%400+1), BatchRef: fmt.Sprint("b", i), SentAt: "2026-12-30T00:00:00Z", Answers: []Answer{}, Claim: &cl}}}
	}
	r := &Runner{Store: st, Test: true}
	n := 0
	for b.Loop() {
		files := map[string][]byte{}
		for i := range 40 {
			n++
			files[fmt.Sprintf("%d_f%d_999.999", n, i)] = []byte("ISA*00*          *00*          *ZZ*A              *ZZ*B              *261230*1200*^*00501*000000001*0*T*:~TA1*" + fmt.Sprintf("%09d", i+1) + "*261230*1200*A*000~IEA*0*000000001~")
		}
		r.Box = memoryBox{files}
		if res, err := r.Poll(nil); err != nil || len(res.Replies) != 40 {
			b.Fatal(err, res.Problems[:min(3, len(res.Problems))])
		}
	}
	if fi, err := os.Stat(st.Path); err == nil {
		b.ReportMetric(float64(fi.Size())/1e6, "state_MB")
	}
}

// Each sign that a file arrived is enough by itself to stop a second sending.
func TestEitherSignOfArrivalIsEnough(t *testing.T) {
	for name, sign := range map[string]func(*Sheet, *Attempt){
		"a file number": func(s *Sheet, _ *Attempt) { s.FileID = "700000001" },
		"one reply": func(_ *Sheet, a *Attempt) {
			a.Answers = append(a.Answers, Answer{Kind: "999", From: x12.FromClearinghouse, Status: x12.Received})
		},
	} {
		w := start(t)
		w.Box = &losingBox{Mailbox: w.Box}
		file := w.send(sample.Batch()).Files[0].Name
		w.clock = w.clock.Add(48 * time.Hour)
		sign(w.Store.Files[file], w.rec("2003").last()) // about another claim in the file
		if _, err := w.Release(sample.Batch(), w.rec("2001").ClaimID, true); err == nil || !strings.Contains(err.Error(), "did arrive") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
