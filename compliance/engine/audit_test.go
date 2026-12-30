package engine_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

func letter(claims ...string) engine.LetterIn {
	return engine.LetterIn{AsOf: "2027-03-05", AgencyID: agency, AgencyName: "Bayline EMS", Sender: engine.Contact{Kind: "mac", Name: "Made-Up Contractor", Address: "PO Box 1"},
		Reference: "ADR-7", LetterDate: "2027-03-01", Received: "2027-03-04", Stage: "after_payment", ClaimIDs: claims}
}

// audited has two claims sent and a letter asking about both.
func audited(t *testing.T) *engine.Book {
	t.Helper()
	b := staffed(t)
	one, two := sample.CrewSigned("1"), sample.Dialysis("2")
	check(t, b, one, two)
	send(t, b, one, two)
	must[engine.CaseView](t)(b.LetterAdd(letter("C-1", "C-2")))
	return b
}

func save(t *testing.T, name string, body []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

var greta = &engine.Shows{LastName: "Vandermolen", FirstName: "Greta", BirthDate: "1961-03-27", DateOfService: sample.Day}

func add(t *testing.T, b *engine.Book, claim, kind, path string, change func(*engine.RecordIn)) (engine.CaseView, error) {
	t.Helper()
	in := engine.RecordIn{AsOf: "2027-03-06", CaseID: "AU-1", ClaimID: claim, Kind: kind, Title: "Record of " + claim, Path: path, MadeOn: sample.Day}
	if claim == "C-1" {
		in.Shows = greta
	} else if claim == "C-2" {
		in.Shows = &engine.Shows{LastName: "Abernathy", FirstName: "Lucille"}
	}
	if change != nil {
		change(&in)
	}
	return b.RecordAdd(in)
}

func TestDueDates(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*engine.LetterIn)
		want   engine.Date
		from   string
	}{
		"Medicare contractor, no date printed": {func(*engine.LetterIn) {}, "2027-04-15", "45 days"},
		"UPIC, no date printed":                {func(in *engine.LetterIn) { in.Sender.Kind = "upic" }, "2027-03-31", "30 days"},
		"a date is printed":                    {func(in *engine.LetterIn) { in.PrintedDue = "2027-04-10" }, "2027-04-10", "which would be 2027-04-15"},
		"a plan, no date printed":              {func(in *engine.LetterIn) { in.Sender.Kind = "plan" }, "", "Ask the sender"},
	} {
		in := letter("C-9")
		c.change(&in)
		v := must[engine.CaseView](t)(staffed(t).LetterAdd(in))
		if v.Due != c.want || !strings.Contains(v.DueWhy, c.from) {
			t.Errorf("%s: due %q from %q", name, v.Due, v.DueWhy)
		}
		if c.want == "" && !strings.Contains(v.Words, "Get one from the sender") {
			t.Errorf("%s: %q", name, v.Words)
		}
	}
}

func TestCountdown(t *testing.T) {
	b := audited(t)
	see := func(on engine.Date) engine.CaseView {
		return must[engine.LettersOut](t)(b.Letters(engine.LettersIn{AsOf: on})).Letters[0]
	}
	for on, want := range map[engine.Date]string{"2027-03-06": "40 days left.", "2027-04-14": "1 day left.", "2027-04-15": "Due today.", "2027-04-17": "2 days late."} {
		if v := see(on); !strings.HasPrefix(v.Words, want) {
			t.Errorf("on %s it says %q, want %q", on, v.Words, want)
		}
	}
	in := engine.LetterExtendIn{Signer: sample.Sign("sam"), CaseID: "AU-1", Due: "2027-05-01", Proof: "call with J. Doe, confirmed by fax"}
	must[engine.CaseView](t)(b.LetterExtend(in))
	if v := see("2027-04-17"); v.Due != "2027-05-01" || *v.DaysLeft != 14 {
		t.Errorf("after an extension: %s, %d days", v.Due, *v.DaysLeft)
	}
}

func TestWhatIsMissing(t *testing.T) {
	v := must[engine.LettersOut](t)(audited(t).Letters(engine.LettersIn{AsOf: "2027-03-06"})).Letters[0]
	var one, two []string
	for _, n := range v.Needs {
		if n.ClaimID == "C-1" {
			one = append(one, n.Kind)
		} else {
			two = append(two, n.Kind)
		}
	}
	slices.Sort(one)
	slices.Sort(two)
	if !slices.Equal(one, []string{"crew_certificates", "dispatch_record", "facility_proof", "mileage_record", "run_report", "signature_form"}) {
		t.Errorf("an emergency the crew signed for needs %v", one)
	}
	if !slices.Equal(two, []string{"crew_certificates", "facility_records", "mileage_record", "physician_certification", "prior_authorization", "run_report", "signature_form"}) {
		t.Errorf("a repeating dialysis trip needs %v", two)
	}
	if len(v.Missing) != len(one)+len(two) {
		t.Errorf("nothing is in yet, but %d are missing", len(v.Missing))
	}
}

func TestRecordsOfTheWrongPatientAreRefused(t *testing.T) {
	b := audited(t)
	page := save(t, "r.txt", []byte("run report"))
	for want, change := range map[string]func(*engine.RecordIn){
		"the name is different":            func(in *engine.RecordIn) { in.Shows = &engine.Shows{LastName: "Vandermolen", FirstName: "Gretchen"} },
		"the birth date is different":      func(in *engine.RecordIn) { s := *greta; s.BirthDate = "1961-03-28"; in.Shows = &s },
		"the date of service is different": func(in *engine.RecordIn) { s := *greta; s.DateOfService = "2026-12-15"; in.Shows = &s },
		"nobody asked for":                 func(in *engine.RecordIn) { in.ClaimID = "C-3" },
		"belongs to one claim":             func(in *engine.RecordIn) { in.ClaimID = "" },
		"cannot be added":                  func(in *engine.RecordIn) { in.Kind = "claim_copy" },
		"could not be opened":              func(in *engine.RecordIn) { in.Path = "/no/such/file" },
	} {
		_, err := add(t, b, "C-1", "run_report", page, change)
		refused(t, err, want)
	}
	_, err := add(t, b, "C-1", "run_report", save(t, "x.bin", []byte{1, 0, 2}), nil)
	refused(t, err, "must be a PDF")
	_, err = add(t, b, "C-1", "run_report", save(t, "x.pdf", []byte("%PDF-1.4 broken")), nil)
	refused(t, err, "could not be opened")
}

func threePages(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	pic := func() *bytes.Reader {
		m := image.NewGray(image.Rect(0, 0, 300, 400))
		m.Set(10, 10, color.White)
		var b bytes.Buffer
		if err := jpeg.Encode(&b, m, nil); err != nil {
			t.Fatal(err)
		}
		return bytes.NewReader(b.Bytes())
	}
	c := model.NewDefaultConfiguration()
	if err := api.ImportImages(context.Background(), nil, &out, []io.Reader{pic(), pic(), pic()}, nil, c); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestLockedPDFIsRefused(t *testing.T) {
	var out bytes.Buffer
	if err := api.Encrypt(context.Background(), bytes.NewReader(threePages(t)), &out, model.NewAESConfiguration("open me", "owner", 256)); err != nil {
		t.Fatal(err)
	}
	_, err := add(t, audited(t), "C-1", "run_report", save(t, "locked.pdf", out.Bytes()), nil)
	refused(t, err, "need a password")
}

func TestPacket(t *testing.T) {
	b := audited(t)
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 200, 300)), nil); err != nil {
		t.Fatal(err)
	}
	scan := save(t, "scan.pdf", threePages(t))
	must[engine.CaseView](t)(add(t, b, "C-1", "run_report", scan, nil))
	must[engine.CaseView](t)(add(t, b, "C-1", "signature_form", save(t, "sig.jpg", photo.Bytes()), nil))
	must[engine.CaseView](t)(add(t, b, "C-1", "dispatch_record", save(t, "cad.txt", []byte("Call at 10:58\nUnit rolled 10:59")), nil))
	must[engine.CaseView](t)(add(t, b, "", "crew_certificates", save(t, "certs.txt", []byte("Two certificates")), nil))
	must[engine.CaseView](t)(add(t, b, "C-2", "run_report", save(t, "r2.txt", []byte("Dialysis run report")), func(in *engine.RecordIn) { in.Shows = nil }))
	must[engine.CaseView](t)(add(t, b, "C-2", "mileage_record", scan, func(in *engine.RecordIn) { in.MadeOn = "2027-03-03" }))

	path := filepath.Join(t.TempDir(), "packet.pdf")
	p := must[engine.PacketOut](t)(b.MakePacket(engine.PacketIn{AsOf: "2027-03-10", CaseID: "AU-1", SaveTo: path}))
	if p.Pages != 1+1+3+1+1+1+1+3+1 {
		t.Errorf("the packet has %d pages", p.Pages)
	}
	at := 1
	order := []string{}
	for _, i := range p.Items {
		if i.From != at+1 || i.To < i.From {
			t.Errorf("item %d runs %d to %d, but the one before ended at %d", i.Number, i.From, i.To, at)
		}
		at = i.To
		order = append(order, i.ClaimID+" "+i.Kind)
	}
	if want := []string{"C-1 claim_copy", "C-1 run_report", "C-1 dispatch_record", "C-1 signature_form", "C-2 claim_copy", "C-2 run_report", "C-2 mileage_record", " crew_certificates"}; !slices.Equal(order, want) {
		t.Errorf("the order is %v", order)
	}
	all := strings.Join(p.Acknowledge, "\n")
	for _, want := range []string{"C-1: Proof from the receiving facility", "C-2: Physician certification", "nobody confirmed whose record", "after the letter", "same file as RE-1"} {
		if !strings.Contains(all, want) {
			t.Errorf("the person should be told about %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "Crew certificates") {
		t.Error("the certificates cover the whole case, so they are not missing")
	}

	if tool, err := exec.LookPath("pdftotext"); err == nil {
		text := string(must[[]byte](t)(exec.Command(tool, "-layout", path, "-").Output())) //nolint:gosec // a test tool
		pages := strings.Split(text, "\f")
		if !strings.Contains(pages[0], "ADR-7") || strings.Count(pages[0], "This record was made after the request was received.") != 1 || !strings.Contains(pages[1], "MADE-UP DATA") || !strings.Contains(strings.Join(strings.Fields(pages[7]), " "), "Authorization UTN-77") || !strings.Contains(pages[5], "Unit rolled 10:59") || !strings.Contains(pages[10], "page 11 of 13") {
			t.Errorf("the pages are not where the index says:\n%s", text)
		}
	}

	// It cannot be marked sent until a person approves this very file.
	sent := engine.PacketSentIn{Signer: sample.Sign("sam"), AsOf: "2027-03-12", CaseID: "AU-1", Method: "certified mail", Proof: "9407"}
	_, err := b.PacketSent(sent)
	refused(t, err, "must approve the packet")
	_, err = b.Approve(engine.ApproveIn{Signer: sample.Sign("sam"), ApprovalID: p.ApprovalID, SHA256: p.SHA256})
	refused(t, err, "acknowledge")
	approve(t, b, "sam", p.ApprovalID)
	must[engine.CaseView](t)(add(t, b, "C-1", "facility_proof", save(t, "face.txt", []byte("Admission sheet")), nil))
	_, err = b.PacketSent(sent)
	refused(t, err, "after this packet was made")
	p = must[engine.PacketOut](t)(b.MakePacket(engine.PacketIn{AsOf: "2027-03-11", CaseID: "AU-1", SaveTo: path}))
	_, err = b.PacketSent(sent)
	refused(t, err, "must approve the packet")
	approve(t, b, "sam", p.ApprovalID)
	if v := must[engine.CaseView](t)(b.PacketSent(sent)); v.Status != "sent" || v.DaysLeft != nil {
		t.Errorf("after sending: %+v", v)
	}
	_, err = b.PacketSent(sent)
	refused(t, err, "already sent")

	// Each patient's list of disclosures now shows it, and nobody else's.
	d := must[engine.DisclosuresOut](t)(b.Disclosures(engine.DisclosuresIn{AsOf: "2027-06-01", AgencyID: agency, ClaimID: "C-1"})).Disclosures
	if len(d) != 1 || d[0].To.Name != "Made-Up Contractor" || !strings.Contains(d[0].What, "run report") || d[0].SentOn != "2027-03-12" {
		t.Errorf("the patient's list is %+v", d)
	}
	must[engine.CaseView](t)(b.LetterClose(engine.LetterCloseIn{Signer: sample.Sign("sam"), CaseID: "AU-1", Outcome: "No change to either claim."}))
}

func TestRecordCanBeTakenOutButNotForgotten(t *testing.T) {
	b := audited(t)
	must[engine.CaseView](t)(add(t, b, "C-1", "run_report", save(t, "r.txt", []byte("wrong page")), nil))
	in := engine.RecordRemoveIn{CaseID: "AU-1", RecordID: "RE-1", Reason: "Wrong page scanned."}
	_, err := b.RecordRemove(in)
	refused(t, err, "a person must do this")
	in.Signer = sample.Sign("sam")
	if v := must[engine.CaseView](t)(b.RecordRemove(in)); len(v.Records) != 0 {
		t.Errorf("it is still there: %+v", v.Records)
	}
	if e := must[engine.LogOut](t)(b.Log(engine.LogIn{Action: "record_removed"})).Entries; len(e) != 1 || !strings.Contains(string(e[0].Data), "Wrong page scanned") {
		t.Errorf("the log should say why: %+v", e)
	}
}

func TestChartsUnderAuditMayNotChange(t *testing.T) {
	b := audited(t)
	i := sample.Dialysis("3")
	i.Trip.TripID, i.Note.TripID, i.Claim.TripID, i.Claim.ClaimID = "T-2", "T-2", "T-2", "C-2"
	i.Trip.Necessity.Reason = "a much better reason than before"
	in := sample.Input(i)
	in.Replaces = []engine.Replacement{{AgencyID: agency, ClaimID: "C-2", Replaces: "C-2"}}
	finding(t, must[engine.CheckOut](t)(b.Check(in)).Results[0], "chart_changes", "stop", "Call a lawyer")
	v := must[engine.LettersOut](t)(b.Letters(engine.LettersIn{AsOf: "2027-03-06"})).Letters[0]
	if !strings.Contains(strings.Join(v.Problems, " "), "changed after the letter was opened") {
		t.Errorf("the change should show in the case: %v", v.Problems)
	}
}

func TestSeriousLettersNeedALawyer(t *testing.T) {
	b := staffed(t)
	i := sample.Emergency("1")
	check(t, b, i)
	send(t, b, i)
	in := letter("C-1")
	in.Sender.Kind, in.Demand = "oig", true
	v := must[engine.CaseView](t)(b.LetterAdd(in))
	if !strings.Contains(v.Next[0], "lawyer") {
		t.Errorf("the first step should be a lawyer: %v", v.Next)
	}
	p := must[engine.PacketOut](t)(b.MakePacket(engine.PacketIn{AsOf: "2027-03-10", CaseID: "AU-1", SaveTo: filepath.Join(t.TempDir(), "p.pdf")}))
	if !slices.Contains(p.Acknowledge, "A lawyer has read the letter and this packet.") {
		t.Errorf("the approval should ask about the lawyer: %v", p.Acknowledge)
	}
}

func TestDisclosure(t *testing.T) {
	b := staffed(t)
	op := owe(t, b, "medicare")
	in := engine.DisclosureIn{AsOf: day(5), AgencyID: agency, Kind: "self_disclosure", To: engine.Contact{Kind: "oig", Name: "HHS OIG", Address: "Online"}, Purpose: "Tell OIG what we found", What: "BLS care was billed as ALS.", Overpayments: []string{op.OverpaymentID}}
	d := must[engine.DisclosureOut](t)(b.DisclosureDraft(in))
	if !strings.Contains(d.Text, "$500.00") || !slices.Contains(d.Unverified, "U-self-disclosure") {
		t.Errorf("the draft: %+v", d)
	}
	sent := engine.DisclosureSentIn{Signer: sample.Sign("sam"), AsOf: day(9), DisclosureID: d.DisclosureID, Method: "online form", Proof: "receipt 5"}
	_, err := b.DisclosureSent(sent)
	refused(t, err, "must approve it first")
	_, err = b.Approve(engine.ApproveIn{Signer: sample.Sign("sam"), ApprovalID: d.ApprovalID, SHA256: d.SHA256})
	refused(t, err, "A lawyer has read this")
	_, err = b.Reject(engine.RejectIn{Signer: sample.Sign("maria"), ApprovalID: d.ApprovalID, Reason: "Not ready."})
	refused(t, err, `"disclosures" permission`)
	approve(t, b, "sam", d.ApprovalID)
	must[engine.Disclosure](t)(b.DisclosureSent(sent))
	in.Kind, in.ClaimID = "record_release", ""
	_, err = b.DisclosureDraft(in)
	refused(t, err, "needs the claim_id")
}

func TestToday(t *testing.T) {
	b := audited(t)
	held := sample.Discharge("8")
	held.Note.Narrative = "Patient walked to the stretcher."
	check(t, b, held)
	owe(t, b, "medicare")
	must[engine.FinishOut](t)(b.Finish(engine.FinishIn{Claims: []engine.FinishClaim{{ClaimRef: ref("C-1"), FinishedDate: "2027-02-10", Outcome: "paid", PaidCents: 100}}}))
	out := must[engine.TodayOut](t)(b.Today(engine.TodayIn{AsOf: "2027-03-06"})).Due
	kinds := []string{}
	for _, d := range out {
		kinds = append(kinds, d.Kind)
	}
	if !slices.Equal(kinds, []string{"overpayment", "audit_letter", "claims", "sample", "screening"}) {
		t.Errorf("today should list one of each, soonest first: %v", kinds)
	}
	if *out[0].DaysLeft != -4 || !out[0].Urgent {
		t.Errorf("the overpayment is 4 days late: %+v", out[0])
	}
}
