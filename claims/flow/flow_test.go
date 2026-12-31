package flow

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/oa"
	"loadedmile/claims/pretend"
	"loadedmile/claims/sample"
	"loadedmile/claims/x12"
)

type world struct {
	*testing.T
	*Runner
	house *pretend.House
	srv   *pretend.Server
	path  string
	clock time.Time
}

func start(t *testing.T) *world {
	t.Helper()
	w := &world{T: t, clock: time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)}
	now := func() time.Time { return w.clock }
	w.house = &pretend.House{User: "pretend", Members: sample.Members(), Refuse: map[string]*pretend.Refusal{}, SilentOn: map[string]bool{}, Now: now}
	for i := range w.house.Members { // by default the payers agree with the trips
		m := &w.house.Members[i]
		if m.LastName == "Broussard-Hale" {
			m.LastName = "Broussard"
		}
		if m.BirthDate == "1951-01-22" {
			m.BirthDate = "1951-11-22"
		}
	}
	dir := t.TempDir()
	var err error
	if w.srv, err = pretend.Start(filepath.Join(dir, "house"), "pretend", "made-up", w.house); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.srv.Close)
	t.Setenv("PW", "made-up")
	w.path = filepath.Join(dir, "state.json")
	st, err := OpenStore(w.path)
	if err != nil {
		t.Fatal(err)
	}
	w.Runner = &Runner{Store: st, Test: true, Now: now, Sender: x12.Sender{ID: "PRETENDBILL", Name: "Pretend Billing", ContactName: "Pat Example", ContactPhone: "5555550100"}}
	w.connect()
	return w
}

func (w *world) connect() {
	w.Helper()
	b, err := oa.Open(oa.Config{Host: "127.0.0.1", Port: w.srv.Port, Username: "pretend", PasswordEnv: "PW", HostKey: w.srv.HostKey, Inbound: "inbound", Outbound: "outbound", TimeoutSeconds: 5, Test: true})
	if err != nil {
		w.Fatal(err)
	}
	w.Cleanup(func() { b.Close() })
	w.Box = b
}

// only keeps one trip of the sample batch.
func only(b *engine.Batch, trip string) *engine.Batch {
	for _, t := range b.Trips {
		if t.TripID == trip {
			b.Trips = []engine.Trip{t}
			return b
		}
	}
	panic("no trip " + trip)
}

func (w *world) send(b *engine.Batch) *SendResult {
	w.Helper()
	r, err := w.Send(b)
	if err != nil {
		w.Fatal(err)
	}
	return r
}

func (w *world) poll(b *engine.Batch) *PollResult {
	w.Helper()
	if _, err := w.srv.Work(); err != nil {
		w.Fatal(err)
	}
	r, err := w.Poll(b)
	if err != nil {
		w.Fatal(err)
	}
	return r
}

func (w *world) rec(trip string) *Record {
	w.Helper()
	for _, r := range w.Store.Claims {
		if r.TripID == trip {
			return r
		}
	}
	w.Fatalf("no claim for trip %s", trip)
	return nil
}

func (w *world) want(trip, status, reason string, attempts int) {
	w.Helper()
	r := w.rec(trip)
	if r.Status != status || !strings.Contains(r.Reason, reason) || len(r.Attempts) != attempts {
		w.Errorf("trip %s: %s after %d sendings, %q. Want %s after %d, %q", trip, r.Status, len(r.Attempts), r.Reason, status, attempts, reason)
	}
	if status == NeedsPerson && len(r.Sources) == 0 {
		w.Errorf("trip %s stopped without a source", trip)
	}
}

func claimID(trip string) string {
	return only(sample.Batch(), trip).Check().Results[0].ClaimID
}

func TestCleanRun(t *testing.T) {
	w := start(t)
	r := w.send(sample.Batch())
	if len(r.Files) != 1 || len(r.Files[0].Claims) != 4 {
		t.Fatalf("%+v", r.Files)
	}
	p := w.poll(sample.Batch())
	if p.Summary.Counts[PayerTook] != 4 || len(p.Problems) > 0 || len(p.Resent) > 0 {
		t.Errorf("%+v %v", p.Summary, p.Problems)
	}
	// Again and again, nothing more happens.
	if r := w.send(sample.Batch()); len(r.Files) != 0 || r.Report.Counts.Ready != 0 {
		t.Error("a second run sent claims again")
	}
	if p := w.poll(sample.Batch()); len(p.Replies) != 0 {
		t.Error("old replies were read twice")
	}
}

func TestCorrectsWhatTheRecordsProve(t *testing.T) {
	w := start(t)
	w.house.Members = sample.Members() // the payer knows Broussard as Broussard-Hale
	w.send(only(sample.Batch(), "2002"))
	p := w.poll(only(sample.WithEligibility(), "2002"))
	if len(p.Resent) != 1 {
		t.Fatalf("not resent: %+v", p.Summary.NeedsPerson)
	}
	w.poll(only(sample.WithEligibility(), "2002"))
	w.want("2002", PayerTook, "", 2)
	r := w.rec("2002")
	if len(r.Attempts[1].Changes) != 2 || r.Attempts[1].Changes[0].After != "Broussard-Hale" || r.Attempts[0].Claim.ClaimID != r.Attempts[1].Claim.ClaimID {
		t.Errorf("%+v", r.Attempts[1].Changes)
	}
	if r.Attempts[0].FileName == r.Attempts[1].FileName {
		t.Error("the second file has the same name as the first")
	}
}

func TestLaterRecordsUnlockACorrection(t *testing.T) {
	w := start(t)
	w.house.Members = sample.Members()
	w.send(only(sample.Batch(), "2002"))
	w.poll(only(sample.Batch(), "2002"))
	w.want("2002", NeedsPerson, "no proof of what is right", 1)
	w.poll(only(sample.WithEligibility(), "2002")) // the payer's answer arrives the next day
	w.poll(only(sample.WithEligibility(), "2002"))
	w.want("2002", PayerTook, "", 2)
}

func TestUnsafeRefusalsStop(t *testing.T) {
	id := claimID("2001")
	for _, c := range []struct{ by, status, want string }{
		{"payer", "A3:54", "repeats a claim already processed"}, {"payer", "A3:33:IL", "member was not found"}, {"clearinghouse", "A3:116", "wrong payer"},
		{"payer", "A7:562:85", "Status code 562"}, {"payer", "A3:718", "filing deadline"}, {"payer", "A7:999", "Status code 999"},
		{"clearinghouse", "A7:21", "no standard code"}, {"payer", "A7:453", "same values"}, {"payer", "A4:35", "could not be understood"},
	} {
		w := start(t)
		w.house.Refuse[id] = &pretend.Refusal{By: c.by, Status: c.status, Times: 9}
		w.send(only(sample.Batch(), "2001"))
		w.poll(only(sample.Batch(), "2001"))
		w.want("2001", NeedsPerson, c.want, 1)
	}
}

func TestNothingElseMayChange(t *testing.T) {
	id := claimID("2001")
	refuse := func(w *world, code string) {
		w.house.Refuse[id] = &pretend.Refusal{By: "payer", Status: code, Times: 1}
		w.send(only(sample.Batch(), "2001"))
	}
	w := start(t)
	refuse(w, "A7:500:PW")
	b := only(sample.Batch(), "2001")
	b.Trips[0].Origin.Address.Zip, b.Trips[0].Diagnoses = "77034", []string{"R55"}
	w.poll(b)
	w.want("2001", NeedsPerson, "also changed diagnoses", 1)

	w = start(t)
	refuse(w, "A7:500:PW")
	b = only(sample.Batch(), "2001")
	b.Trips[0].Diagnoses = []string{"R55"}
	w.poll(b)
	w.want("2001", NeedsPerson, "status code 500", 1)

	w = start(t)
	refuse(w, "A7:500:PW")
	b = only(sample.Batch(), "2001")
	b.Trips[0].Origin.Address.Zip = "77034"
	w.poll(b)
	w.poll(b)
	w.want("2001", PayerTook, "", 2)

	w = start(t)
	refuse(w, "A7:500:PW")
	b.Trips[0].Signature = nil
	w.poll(b)
	w.want("2001", NeedsPerson, "No signature", 1)

	w = start(t)
	refuse(w, "A7:500:PW")
	w.poll(only(sample.Batch(), "2002"))
	w.want("2001", NeedsPerson, "not in today's records", 1)

	w = start(t)
	refuse(w, "A7:500:PW")
	b = only(sample.Batch(), "2001")
	b.Trips[0].Payers[0].OfficeAllyID = "T0003"
	w.poll(b)
	w.want("2001", NeedsPerson, "different payer", 1)
}

func TestStopsAfterThreeSendings(t *testing.T) {
	w := start(t)
	w.house.Refuse[claimID("2001")] = &pretend.Refusal{By: "clearinghouse", Status: "A7:500:PW", Times: 99}
	b := only(sample.Batch(), "2001")
	w.send(b)
	for _, zip := range []string{"77034", "77035", "77036", "77037"} {
		b.Trips[0].Origin.Address.Zip = zip
		w.poll(b)
	}
	w.want("2001", NeedsPerson, "sent 3 times", 3)
}

func TestNeverSendsTheSameRefusedClaimAgain(t *testing.T) {
	w := start(t)
	w.house.Refuse[claimID("2001")] = &pretend.Refusal{By: "clearinghouse", Status: "A7:500:PW", Times: 99}
	b := only(sample.Batch(), "2001")
	w.send(b)
	b.Trips[0].Origin.Address.Zip = "77034"
	w.poll(b)
	w.poll(only(sample.Batch(), "2001")) // someone puts the old ZIP back
	w.want("2001", NeedsPerson, "already refused", 2)
}

func TestFormatRefusalStops(t *testing.T) {
	w := start(t)
	w.send(only(sample.Batch(), "2001"))
	a := w.rec("2001").last()
	seg := "AK1*HC*1*005010X222A1~AK2*837*" + a.SetControl + "~IK3*N4*17*2010BA*8~IK4*3**7*X~IK5*R*5~AK9*R*1*1*0~"
	w.srv.Drop("1_"+a.FileName+"_999.999", []byte("ISA*00*          *00*          *ZZ*330897513      *ZZ*PRETENDBILL    *261230*1500*^*00501*000000001*0*T*:~GS*FA*OA*P*20261230*1500*1*X*005010X231A1~ST*999*0001*005010X231A1~"+seg+"SE*8*0001~GE*1*1~IEA*1*000000001~"))
	if _, err := w.Poll(only(sample.Batch(), "2001")); err != nil {
		t.Fatal(err)
	}
	w.want("2001", NeedsPerson, "ZIP code has a code that is not allowed (N4 element 3 in loop 2010BA). That points to the software", 1)
}

func TestReusedFileNumberGoesAgain(t *testing.T) {
	w := start(t)
	w.send(only(sample.Batch(), "2001"))
	w.poll(only(sample.Batch(), "2001"))
	w.Store.NextControl = 1 // as if the state file had been rebuilt
	w.Store.Files = map[string]*Sheet{}
	r, err := w.Send(only(sample.Batch(), "2002"))
	if err != nil || len(r.Files) != 1 {
		t.Fatal(err)
	}
	p := w.poll(only(sample.Batch(), "2002"))
	if len(p.Resent) != 1 {
		t.Fatalf("%+v %v", p.Summary, p.Problems)
	}
	w.poll(only(sample.Batch(), "2002"))
	w.want("2002", PayerTook, "", 2)
}

func TestTextReportsAloneNeverCorrect(t *testing.T) {
	w := start(t)
	w.house.NoX12, w.house.Members = true, sample.Members()
	w.send(sample.Batch())
	p := w.poll(sample.WithEligibility())
	w.want("2001", PayerTook, "", 1)
	w.want("2002", NeedsPerson, "no standard code", 1)
	if len(p.Resent) != 0 {
		t.Error("corrected a claim from text alone")
	}
}

func TestOneBadClaimDoesNotStopTheRest(t *testing.T) {
	w := start(t)
	b := sample.Batch()
	b.Trips[0].Patient.LastName = "Pick~ering"
	r := w.send(b)
	if len(r.Files) != 1 || len(r.Files[0].Claims) != 3 {
		t.Fatalf("%+v", r.Files)
	}
	w.want("2001", NeedsPerson, "character that a claim file cannot carry", 1)
	w.poll(b)
	w.want("2002", PayerTook, "", 1)
	// Fixed and released by a person.
	res, err := w.Release(sample.Batch(), w.rec("2001").ClaimID, false)
	if err != nil || len(res.Files) != 1 {
		t.Fatal(err)
	}
	w.poll(sample.Batch())
	w.want("2001", PayerTook, "", 2)
}

func TestCutUploadIsNeverSentAgainByItself(t *testing.T) {
	w := start(t)
	w.srv.CutUploadsAfter.Store(1)
	if _, err := w.Send(only(sample.Batch(), "2001")); !errors.Is(err, oa.ErrUnsure) {
		t.Fatalf("want unsure, got %v", err)
	}
	w.want("2001", NeedsPerson, "may or may not have arrived", 1)
	w.srv.CutUploadsAfter.Store(0)
	w.connect()
	if r := w.send(only(sample.Batch(), "2001")); len(r.Files) != 0 {
		t.Fatal("it was sent again without anyone asking")
	}
	id := w.rec("2001").ClaimID
	if _, err := w.Release(only(sample.Batch(), "2001"), id, false); err == nil {
		t.Error("released without anyone saying the file never came")
	}
	if _, err := w.Release(only(sample.Batch(), "2001"), id, true); err != nil {
		t.Fatal(err)
	}
	w.poll(only(sample.Batch(), "2001"))
	w.want("2001", PayerTook, "", 2)
}

func TestCrashDuringUpload(t *testing.T) {
	w := start(t)
	w.send(only(sample.Batch(), "2001"))
	w.rec("2001").Status = Sending
	if err := w.Store.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(w.path); err == nil {
		t.Fatal("two runs at once")
	}
	w.Store.Close()
	st, err := OpenStore(w.path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w.Store = st
	w.want("2001", NeedsPerson, "stopped during the upload", 1)
	w.poll(only(sample.Batch(), "2001")) // but a reply proves it arrived
	w.want("2001", PayerTook, "", 1)
}

type refusingBox struct{ Mailbox }

func (refusingBox) Put(string, []byte) error { return errors.New("the server refused the upload") }

func TestCleanUploadFailure(t *testing.T) {
	w := start(t)
	good := w.Box
	w.Box = refusingBox{good}
	if _, err := w.Send(only(sample.Batch(), "2001")); err == nil {
		t.Fatal("no error")
	}
	if len(w.Store.Claims) != 0 {
		t.Error("a claim that never left is on record as sent")
	}
	w.Box = good
	w.send(only(sample.Batch(), "2001"))
	if n := w.rec("2001").last().FileName; !strings.Contains(n, "000000002") {
		t.Errorf("file number used twice: %s", n)
	}
	// The same failure while resending a correction.
	w.house.Refuse[claimID("2001")] = &pretend.Refusal{By: "clearinghouse", Status: "A7:500:PW", Times: 1}
	b := only(sample.Batch(), "2001")
	b.Trips[0].Origin.Address.Zip = "77034"
	w.srv.Work()
	w.Box = refusingBox{good}
	if _, err := w.Poll(b); err == nil {
		t.Fatal("no error")
	}
	if r := w.send(b); len(r.Files) != 0 || len(w.rec("2001").Attempts) != 1 {
		t.Error("Send took over a claim that Poll was correcting")
	}
	w.Box = good
	w.poll(b)
	w.poll(b)
	w.want("2001", PayerTook, "", 2)
}

func TestReplyOrderDoesNotMatter(t *testing.T) {
	answers := []Answer{{Kind: "999", From: "clearinghouse", Status: x12.Received}, {Kind: "277CA", From: "clearinghouse", Status: x12.Accepted}, {Kind: "file_summary", From: "clearinghouse", Status: x12.Accepted}, {Kind: "277CA", From: "payer", Status: x12.Rejected, Message: "x"}}
	for i := 0; i < 4; i++ {
		a := append(append([]Answer{}, answers[i:]...), answers[:i]...)
		if s, _, _ := judge(&Attempt{Answers: a}); s != WasRejected {
			t.Errorf("order %d gave %s", i, s)
		}
	}
	for _, c := range []struct {
		want string
		a    []Answer
	}{
		{Received, answers[:1]}, {ClearingTook, answers[:2]},
		{NeedsPerson, []Answer{{Kind: "277CA", From: "payer", Status: x12.Accepted}, {Kind: "277CA", From: "payer", Status: x12.Rejected}}},
		{NeedsPerson, []Answer{{Kind: "277CA", From: "clearinghouse", Status: x12.Rejected}, {Kind: "277CA", From: "payer", Status: x12.Accepted}}},
		{NeedsPerson, []Answer{{Kind: "file_summary", From: "clearinghouse", Status: x12.Unclear}}},
		{ClearingTook, []Answer{{Kind: "file_summary", From: "clearinghouse", Status: x12.Unclear}, answers[1]}},
	} {
		if s, _, _ := judge(&Attempt{Answers: c.a}); s != c.want {
			t.Errorf("%+v gave %s, want %s", c.a, s, c.want)
		}
	}
}

func TestOldReplyDoesNotTouchTheNewSending(t *testing.T) {
	w := start(t)
	id := claimID("2001")
	w.house.Refuse[id] = &pretend.Refusal{By: "clearinghouse", Status: "A7:500:PW", Times: 1}
	b := only(sample.Batch(), "2001")
	w.send(b)
	b.Trips[0].Origin.Address.Zip = "77034"
	w.poll(b) // refused and sent again
	reply := func(batch, status, action string) []byte {
		return []byte("ISA*00*          *00*          *ZZ*330897513      *ZZ*PRETENDBILL    *261230*1500*^*00501*000000001*0*T*:~GS*HN*OA*P*20261230*1500*1*X*005010X214~ST*277*0001*005010X214~HL*1**20*1~NM1*PR*2*P~HL*2*1*21*1~TRN*2*" + batch + "~HL*3*2*PT~TRN*2*" + id + "~STC*" + status + "*20261230*" + action + "~SE*9*0001~GE*1*1~IEA*1*000000001~")
	}
	// A late refusal of the first sending is old news.
	w.srv.Drop("a.277", reply(w.rec("2001").Attempts[0].BatchRef, "A7:500:PW", "U"))
	if _, err := w.Poll(b); err != nil {
		t.Fatal(err)
	}
	w.want("2001", Sent, "", 2)
	// One that names no sending could mean either, so a person looks.
	w.srv.Drop("b.277", reply("UNKNOWN", "A2:20", "WQ"))
	p, err := w.Poll(b)
	if err != nil || len(p.Problems) != 1 {
		t.Fatal(p.Problems, err)
	}
	w.want("2001", NeedsPerson, "could not be understood", 2)
}

func TestLateAcceptanceOfAnOldSending(t *testing.T) {
	w := start(t)
	w.house.Refuse[claimID("2001")] = &pretend.Refusal{By: "clearinghouse", Status: "A7:500:PW", Times: 1}
	b := only(sample.Batch(), "2001")
	w.send(b)
	b.Trips[0].Origin.Address.Zip = "77034"
	w.poll(b)
	r := w.rec("2001")
	r.Attempts[0].Answers = append(r.Attempts[0].Answers, Answer{Kind: "277CA", From: "payer", Status: x12.Accepted})
	w.poll(b)
	w.want("2001", NeedsPerson, "paid twice", 2)
	if _, err := w.Release(b, r.ClaimID, false); err == nil {
		t.Error("released a claim the payer had accepted")
	}
}

func TestStrangeRepliesAreReported(t *testing.T) {
	w := start(t)
	w.send(only(sample.Batch(), "2001"))
	w.srv.Drop("hello.txt", []byte("hi"))
	w.srv.Drop("9_x_999.999", []byte("ISA*cut off"))
	w.srv.Drop("9_EDI_STATUS_20261230.txt", []byte("    123456789 1234567890  LMSOMEONEELSE1"+strings.Repeat(" ", 102)+"ACCEPTED  ok"))
	p := w.poll(only(sample.Batch(), "2001"))
	if len(p.Problems) != 3 {
		t.Errorf("%q", p.Problems)
	}
	w.want("2001", PayerTook, "", 1)
}

func TestSilentClaimsAreListed(t *testing.T) {
	w := start(t)
	w.house.SilentOn[claimID("2001")] = true
	w.send(only(sample.Batch(), "2001"))
	p := w.poll(only(sample.Batch(), "2001"))
	if len(p.Summary.NoAnswerYet) != 0 {
		t.Error("too early to complain")
	}
	w.clock = w.clock.Add(25 * time.Hour)
	if s := w.Summary(); len(s.NoAnswerYet) != 1 || !strings.Contains(s.NoAnswerYet[0].Reason, "format passed") {
		t.Errorf("%+v", s)
	}
}

func TestReleaseRefusals(t *testing.T) {
	w := start(t)
	w.send(only(sample.Batch(), "2001"))
	if _, err := w.Release(sample.Batch(), "NOPE", false); err == nil {
		t.Error("released an unknown claim")
	}
	if _, err := w.Release(sample.Batch(), w.rec("2001").ClaimID, true); err == nil || !strings.Contains(err.Error(), "less than a day ago") {
		t.Error("released a claim that is on its way: ", err)
	}
}

func TestStateFileIsPrivateAndChecked(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s", "state.json")
	s, err := OpenStore(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if st, _ := os.Stat(p); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Error(st.Mode())
	}
	os.WriteFile(p, []byte("{broken"), 0o600)
	if _, err := OpenStore(p); err == nil {
		t.Error("a broken state file was accepted")
	}
	if _, err := os.Stat(p + ".lock"); err == nil {
		t.Error("the lock was left behind")
	}
}

// The computer lost power in the middle of a run. Nobody has to delete anything.
func TestALockLeftByADeadProgram(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(p+".lock", []byte("999999999"), 0o600)
	st, err := OpenStore(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(p); err == nil || !strings.Contains(err.Error(), "another run is using") {
		t.Errorf("opened twice: %v", err)
	}
	st.Close()
	if st, err = OpenStore(p); err != nil {
		t.Fatal(err)
	}
	st.Close()
}

// A program that keeps the claims elsewhere may change them between two calls.
func TestClaimsAddedFromOutside(t *testing.T) {
	w := start(t)
	b := only(sample.Batch(), "2001")
	w.send(b)
	rec := w.rec("2001")
	delete(w.Store.Claims, rec.ClaimID)
	if ids := w.PaperOnly(b); len(ids) != 0 {
		t.Fatal(ids)
	}
	w.Store.Claims[rec.ClaimID] = rec
	if r := w.send(b); len(r.Files) != 0 {
		t.Error("sent twice")
	}
}

// Money from the patient, or a stay charted later, does not stop a correction, and is
// no correction by itself.
func TestWhatMayComeWithACorrection(t *testing.T) {
	for _, right := range []bool{true, false} {
		w := start(t)
		w.house.Members = sample.Members()
		w.send(only(sample.Batch(), "2002"))
		b := only(sample.WithEligibility(), "2002")
		if !right {
			b = only(sample.Batch(), "2002")
		}
		b.Trips[0].PatientPaidCents = 2500
		w.poll(b)
		if rec := w.rec("2002"); (len(rec.Attempts) == 2) != right || right && rec.last().Claim.PatientPaid != 2500 {
			t.Errorf("%v: %d sendings, %s", right, len(rec.Attempts), rec.Reason)
		}
	}
}

// The claim with the least time comes first, then the one with the most money.
func TestWhatComesFirst(t *testing.T) {
	w := start(t)
	w.send(sample.Batch())
	ids := []string{}
	for id, rec := range w.Store.Claims {
		ids = append(ids, id)
		rec.last().Claim.FilingDeadline = "2027-12-21"
	}
	if len(ids) < 4 {
		t.Fatal(len(ids))
	}
	w.Store.Claims[ids[0]].last().Claim.FilingDeadline = "2027-01-13"
	w.Store.Claims[ids[1]].last().Claim.FilingDeadline = "2027-01-04"
	w.Store.Claims[ids[2]].last().Claim.FilingDeadline = "2026-12-20" // nothing left to hurry for
	w.clock = w.clock.Add(30 * time.Hour)
	l := w.Summary().NoAnswerYet
	if len(l) != len(ids) || l[0].ClaimID != ids[1] || l[1].ClaimID != ids[0] || !l[0].Hurry || !l[1].Hurry || l[2].Hurry || l[0].FileBy != "2027-01-04" {
		t.Errorf("%+v", l)
	}
	for i := 3; i < len(l); i++ {
		if l[i].ChargeCents > l[i-1].ChargeCents {
			t.Errorf("%d before %d", l[i-1].ChargeCents, l[i].ChargeCents)
		}
	}
}
