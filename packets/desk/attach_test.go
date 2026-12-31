package desk

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/packets/bundle"
	"loadedmile/packets/edi"
)

// payerFile writes an X12 file of a made-up payer around one transaction.
func payerFile(kind, guide string, body ...string) []byte {
	body = append(body, "SE*"+strconv.Itoa(len(body)+1)+"*0001")
	return []byte("ISA*00*          *00*          *ZZ*MADEUP         *ZZ*BAYTEST        *261229*1200*^*00602*000000009*0*T*:~GS*" + kind + "*MADEUP*BAYTEST*20261229*1200*9*X*" + guide + "~" + strings.Join(body, "~") + "~GE*1*9~IEA*1*000000009~")
}

func asks(name, claim, due string, wants ...string) []byte {
	body := []string{"ST*277*0001*006020X313", "BHT*0085*48*R" + claim + "*20261229*1200*RQ", "HL*1**20*1", "NM1*PR*2*MADE-UP HEALTH PLAN*****PI*47163", "HL*2*1*21*1", "NM1*41*2*BAY EMS*****46*BAYTEST", "HL*3*2*19*1", "NM1*1P*2*BAY EMS*****XX*1234567893",
		"HL*4*3*PT", "NM1*QC*1*" + name + "****MI*0T25", "TRN*1*" + claim}
	for _, w := range wants {
		body = append(body, "STC*R4:"+w+"::LOI*20261229")
	}
	return payerFile("HN", "006020X313", append(body, "REF*EJ*CLM-1", "DTP*472*D8*20261228", "DTP*106*D8*"+due)...)
}

func (b *bench) electronic(change func(p *edi.Payer)) {
	a := b.Set.agency("BAY")
	a.NPI, a.Street, a.City, a.State, a.ZIP = "1234567893", "100 Made Up Road", "Corpus Christi", "TX", "78401"
	p := edi.Payer{PayerID: "47163", Name: "Made-up Health Plan", OfficeAlly: "OA9", Sender: "BAYTEST", Receiver: "MADEUP"}
	if change != nil {
		change(&p)
	}
	if err := p.Check(); err != nil {
		b.t.Fatal(err)
	}
	a.Payers = []edi.Payer{p}
}

func (b *bench) take(raw []byte) []Request {
	b.t.Helper()
	if _, _, err := b.TakeRequests(context.Background(), "BAY", "Pat", "277.txt", raw); err != nil {
		b.t.Fatal(err)
	}
	return b.open(false)
}

func (b *bench) open(all bool) []Request {
	b.t.Helper()
	list, err := b.Requests(context.Background(), "BAY", all)
	if err != nil {
		b.t.Fatal(err)
	}
	return list
}

func code(err error) string {
	var n *No
	if errors.As(err, &n) {
		return n.Code
	}
	return fmt.Sprint(err)
}

// inside gives the segments of a file without the papers, and the papers.
func inside(t *testing.T, raw []byte) (string, [][]byte) {
	t.Helper()
	f, err := edi.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	var papers [][]byte
	for _, s := range f[0].Segments {
		if s[0] == "BDS" {
			pdf, err := base64.StdEncoding.DecodeString(s.At(3))
			if err != nil {
				t.Fatal(err)
			}
			papers, s = append(papers, pdf), s[:2]
		}
		lines = append(lines, strings.Join(s, "*"))
	}
	return strings.Join(lines, "\n"), papers
}

func TestAPayerAsksAndGetsItsPapers(t *testing.T) {
	b := start(t)
	b.electronic(nil)
	ctx := context.Background()
	raw := asks("HARGROVE*DENISE", "PC-1", "20270105", "67796-3", "52017-1")
	list := b.take(raw)
	if len(list) != 1 || list[0].State != "open" || *list[0].DaysLeft != 6 || !list[0].CanWrite || list[0].Ask.Wants[0].Kinds[0] != "run_report" {
		t.Fatalf("%+v", list)
	}
	if found, fresh, err := b.TakeRequests(ctx, "BAY", "Pat", "again.txt", raw); err != nil || found != 1 || fresh != 0 {
		t.Fatal("the same file counted twice", found, fresh, err)
	}
	id := list[0].RequestID
	x := Attach{CallerID: "1", AgencyID: "BAY", By: "Pat", TripID: trip, Answers: []Choice{{Kinds: []string{"run_report"}}, {Kinds: []string{"physician_certification"}}}}
	if _, err := b.MakeFile(ctx, x, id); code(err) != "not_there" {
		t.Fatal("a paper that nobody has was sent", err)
	}
	for what, bad := range map[string]func(x *Attach){"one question left out": func(x *Attach) { x.Answers = x.Answers[:1] }, "an empty answer": func(x *Attach) { x.Answers[1] = Choice{} }, "nobody": func(x *Attach) { x.By = " " }, "no trip": func(x *Attach) { x.TripID = "" }} {
		y := x
		y.Answers = append([]Choice{}, x.Answers...)
		bad(&y)
		if _, err := b.MakeFile(ctx, y, id); code(err) != "missing" {
			t.Errorf("%s: %v", what, err)
		}
	}
	x.Answers[1] = Choice{None: "An emergency needs no certification."}
	f, err := b.MakeFile(ctx, x, id)
	if err != nil || f.State != "made" || len(f.Papers) != 1 || f.Papers[0].Asked != "67796-3" || f.Papers[0].Control != "" || len(f.Notes) != 1 || !strings.Contains(f.Notes[0], "An emergency needs no") {
		t.Fatalf("%+v %v", f, err)
	}
	out, err := b.FileRaw(ctx, "BAY", f.AttachmentID)
	if err != nil || bundle.Sum(out) != f.SHA256 || len(out) != f.Size {
		t.Fatal(err)
	}
	segs, papers := inside(t, out)
	want, err := b.Print(ctx, "BAY", trip, "run_report")
	if err != nil || len(papers) != 1 || !bytes.Equal(papers[0], want) {
		t.Fatal("the paper in the file is not the paper", err)
	}
	for _, s := range []string{"*T*:", "BGN*11*" + f.AttachmentID, "NM1*QC*1*HARGROVE*DENISE****MI*0T25", "REF*X1*CLM-1", "DTP*472*D8*20261228", "TRN*2*PC-1\nSTC*R4:67796-3::LOI*20261229"} {
		if !strings.Contains(segs, s) {
			t.Errorf("no %q in\n%s", s, segs)
		}
	}
	// Pressing twice makes one file. Another person cannot make a second one.
	if again, err := b.MakeFile(ctx, x, id); err != nil || again.AttachmentID != f.AttachmentID {
		t.Fatal(again, err)
	}
	x.CallerID = "2"
	if _, err := b.MakeFile(ctx, x, id); code(err) != "already_there" {
		t.Fatal(err)
	}
	if rel, _ := b.Releases(ctx, "BAY", trip, 0); len(rel) != 0 {
		t.Fatal("a file that nobody uploaded stands in the list of disclosures")
	}
	if _, err := b.Tell(ctx, "BAY", f.AttachmentID, "Pat", "arrived", "seen"); code(err) != "too_early" {
		t.Fatal(err)
	}
	if f, err = b.Tell(ctx, "BAY", f.AttachmentID, "Pat", "uploaded", ""); err != nil || f.State != "uploaded" {
		t.Fatal(f, err)
	}
	if rel, _ := b.Releases(ctx, "BAY", trip, 0); len(rel) != 1 || rel[0].Purpose != "claim_attachment" || rel[0].PayerID != "OA9" || rel[0].LetterID != f.AttachmentID || rel[0].SHA256 != f.SHA256 {
		t.Fatalf("%+v", rel)
	}
	if n := len(b.open(false)); n != 0 {
		t.Fatal(n, "requests still wait")
	}
	if _, err := b.Tell(ctx, "BAY", f.AttachmentID, "Pat", "dropped", "wrong"); code(err) != "too_late" {
		t.Fatal(err)
	}
	// The payer refuses the file, so the request is open again and a new file can be made.
	no999 := func(n int64, verdict string) []byte {
		return payerFile("FA", "005010X231A1", "ST*999*0001*005010X231A1", "AK1*PI*"+strconv.FormatInt(n, 10), "AK2*275*0001", "IK5*"+verdict, "AK9*"+verdict+"*1*1*0")
	}
	for range 2 {
		heard, err := b.TakeReplies(ctx, "BAY", "Pat", no999(f.Number, "R"))
		if err != nil || len(heard) != 1 || heard[0].AttachmentID != f.AttachmentID || heard[0].State != "refused" {
			t.Fatalf("%+v %v", heard, err)
		}
	}
	if list = b.open(false); len(list) != 1 || list[0].State != "open" || list[0].Files[0].State != "refused" || len(list[0].Files[0].News) != 2 {
		t.Fatalf("%+v", list)
	}
	// Good news that comes late does not undo a refusal.
	if _, err := b.TakeReplies(ctx, "BAY", "Pat", no999(f.Number, "A")); err != nil || b.open(false)[0].Files[0].State != "refused" {
		t.Fatal(err)
	}
	g, err := b.MakeFile(ctx, x, id)
	if err != nil || g.Number <= f.Number {
		t.Fatal(g, err)
	}
	if _, err := b.FileRaw(ctx, "CFA", g.AttachmentID); code(err) != "not_found" {
		t.Fatal("another agency can read the file", err)
	}
	if _, err := b.Tell(ctx, "BAY", f.AttachmentID, "Pat", "arrived", "no"); code(err) != "too_late" {
		t.Fatal(err)
	}
	if g, err = b.Tell(ctx, "BAY", g.AttachmentID, "Pat", "dropped", "wrong paper"); err != nil || g.State != "dropped" || b.open(false)[0].State != "open" {
		t.Fatal(g, err)
	}
	// The answer comes before anybody says that the file was uploaded: it left all the same.
	x.CallerID = "3"
	if g, err = b.MakeFile(ctx, x, id); err != nil {
		t.Fatal(err)
	}
	if _, err := b.TakeReplies(ctx, "BAY", "Pat", no999(g.Number, "A")); err != nil {
		t.Fatal(err)
	}
	if rel, _ := b.Releases(ctx, "BAY", trip, 0); len(rel) != 2 {
		t.Fatalf("%+v", rel)
	}
	if list = b.open(true); len(list) != 1 || list[0].State != "answered" || len(list[0].Files) != 3 {
		t.Fatalf("%+v", list)
	}
	// A remark stays until somebody settles it. That the envelope arrived (TA1) says nothing about it, and may come later.
	if _, err := b.TakeReplies(ctx, "BAY", "Pat", no999(g.Number, "E")); err != nil || b.open(false)[0].State != "look" {
		t.Fatal(err)
	}
	ta1 := []byte(fmt.Sprintf("ISA*00*          *00*          *ZZ*MADEUP         *ZZ*BAYTEST        *261229*1200*^*00602*000000009*0*T*:~TA1*%09d*261231*0130*A*000~IEA*0*000000009~", g.Number))
	if _, err := b.TakeReplies(ctx, "BAY", "Pat", ta1); err != nil || b.open(false)[0].State != "look" {
		t.Fatal(err)
	}
	if g, err = b.Tell(ctx, "BAY", g.AttachmentID, "Pat", "arrived", "The website shows it."); err != nil || g.State != "arrived" {
		t.Fatal(g, err)
	}
	// An answer that names another file by its name is not ours, whatever its number.
	other := payerFile("AG", "006020X257", "ST*824*0001*006020X257", "BGN*11*X*20261231***SOMEBODY-ELSE", "OTI*TR*TN*PC-1*****"+strconv.FormatInt(g.Number, 10))
	if heard, err := b.TakeReplies(ctx, "BAY", "Pat", other); err != nil || heard[0].AttachmentID != "" {
		t.Fatal(heard, err)
	}
	heard, err := b.TakeReplies(ctx, "BAY", "Pat", no999(777, "A"))
	if err != nil || heard[0].AttachmentID != "" {
		t.Fatal("an answer about an unknown file was placed", heard, err)
	}
	if heard, err := b.TakeReplies(ctx, "CFA", "Pat", no999(g.Number, "R")); err != nil || heard[0].AttachmentID != "" {
		t.Fatal("an answer was placed at another agency", heard, err)
	}
	for _, s := range []string{`UPDATE attachments SET trip_id='x'`, `DELETE FROM attachments`, `UPDATE attachment_news SET state='arrived'`, `DELETE FROM attachment_news`, `UPDATE requests SET ask='{}'`, `DELETE FROM requests`} {
		if _, err := b.DB.Exec(ctx, s); err == nil {
			t.Errorf("possible: %s", s)
		}
	}
}

func TestRequestsThatDoNotFit(t *testing.T) {
	b := start(t)
	b.electronic(nil)
	ctx := context.Background()
	kinds := []Choice{{Kinds: []string{"run_report"}}}
	x := Attach{CallerID: "1", AgencyID: "BAY", By: "Pat", TripID: trip, Answers: kinds}
	list := b.take(asks("OTHER*PERSON", "PC-2", "20261230", "67796-3"))
	if *list[0].DaysLeft != 0 {
		t.Fatal(*list[0].DaysLeft)
	}
	_, err := b.MakeFile(ctx, x, list[0].RequestID)
	if code(err) != "compare" || !strings.Contains(err.Error(), "OTHER") && !strings.Contains(err.Error(), "PERSON OTHER") {
		t.Fatal("papers of another patient were sent", err)
	}
	x.Compared = "She was OTHER before she married, the birth date fits."
	f, err := b.MakeFile(ctx, x, list[0].RequestID)
	if err != nil || len(f.Notes) != 1 || !strings.Contains(f.Notes[0], "before she married") {
		t.Fatal(f, err)
	}
	// Another day.
	x.CallerID, x.Compared = "2", ""
	raw := bytes.ReplaceAll(asks("HARGROVE*DENISE", "PC-3", "20261229", "67796-3"), []byte("472*D8*20261228"), []byte("472*D8*20261227"))
	list = b.take(raw)
	if list[0].Ask.PayerClaim != "PC-3" || *list[0].DaysLeft != -1 {
		t.Fatalf("what is due first comes first: %+v", list[0])
	}
	if _, err := b.MakeFile(ctx, x, list[0].RequestID); code(err) != "compare" {
		t.Fatal(err)
	}
	x.TripID = "NO-SUCH-TRIP"
	if _, err := b.MakeFile(ctx, x, list[0].RequestID); code(err) != "not_there" {
		t.Fatal(err)
	}
	x.TripID = trip
	b.down = true
	if _, err := b.MakeFile(ctx, x, list[0].RequestID); !errors.Is(err, ErrLater) {
		t.Fatal(err)
	}
	b.down = false
	if err := b.Close(ctx, "BAY", list[0].RequestID, "Pat", "Sent by fax on the 29th"); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(ctx, "BAY", list[0].RequestID, "Pat", "again"); code(err) != "not_found" {
		t.Fatal(err)
	}
	if _, err := b.DB.Exec(ctx, `UPDATE requests SET closed_why='x' WHERE closed_at IS NOT NULL`); err == nil {
		t.Fatal("why a request was closed could be changed")
	}
	if _, _, err := b.TakeRequests(ctx, "BAY", "Pat", "x", asks("HARGROVE*DENISE", "", "20270101", "67796-3")); code(err) != "bad_file" {
		t.Fatal("a claim without a number cannot be answered", err)
	}
	if _, err := b.MakeFile(ctx, x, list[0].RequestID); code(err) != "closed" {
		t.Fatal(err)
	}
	// A file for another agency, for a payer the setup does not know, and a file that is something else.
	if _, _, err := b.TakeRequests(ctx, "CFA", "Pat", "x", raw); code(err) != "other_agency" {
		t.Fatal(err)
	}
	if _, _, err := b.TakeRequests(ctx, "BAY", "Pat", "x", []byte("hello")); code(err) != "bad_file" {
		t.Fatal(err)
	}
	list = b.take(bytes.ReplaceAll(asks("HARGROVE*DENISE", "PC-4", "20270101", "67796-3"), []byte("PI*47163"), []byte("PI*OTHER")))
	for _, q := range list {
		if q.Ask.PayerClaim == "PC-4" {
			if _, err := b.MakeFile(ctx, x, q.RequestID); q.CanWrite || code(err) != "payer_unknown" {
				t.Fatal(q.CanWrite, err)
			}
		}
	}
	if _, err := b.Requests(ctx, "XYZ", true); err == nil {
		t.Fatal("an unknown agency has requests")
	}
}

// Papers for a claim about which nobody asked: the numbers go into the claim.
func TestPapersWithAClaim(t *testing.T) {
	b := start(t)
	b.electronic(func(p *edi.Payer) { p.Version = "5010" })
	ctx := context.Background()
	if _, err := b.Add(ctx, Doc{AgencyID: "BAY", TripID: trip, Kind: "denial", Date: "2026-12-29", AddedBy: "Pat", FileName: "eob.png"}, picture()); err != nil {
		t.Fatal(err)
	}
	x := Attach{CallerID: "u1", AgencyID: "BAY", By: "Pat", TripID: trip, PayerID: "47163", ClaimNumber: "CLM-9", MemberID: "0T25", Kinds: []string{"denial", "run_report"}}
	f, err := b.MakeFile(ctx, x, "")
	if err != nil || len(f.Papers) != 2 || f.Papers[0].Control == f.Papers[1].Control || !strings.HasPrefix(f.Papers[0].Control, f.AttachmentID) {
		t.Fatalf("%+v %v", f, err)
	}
	raw, _ := b.FileRaw(ctx, "BAY", f.AttachmentID)
	segs, _ := inside(t, raw)
	for _, s := range []string{"005010X210", "BGN*02*", "NM1*QC*1*HARGROVE*DENISE", "REF*EJ*CLM-9", "DTP*472*D8*20261228", "TRN*1*" + f.Papers[0].Control, "TRN*1*" + f.Papers[1].Control} {
		if !strings.Contains(segs, s) {
			t.Errorf("no %q", s)
		}
	}
	for what, bad := range map[string]func(x *Attach){"missing": func(x *Attach) { x.ClaimNumber = "" }, "cannot_write": func(x *Attach) { x.MemberID = "" }, "payer_unknown": func(x *Attach) { x.PayerID = "" }, "bad_kind": func(x *Attach) { x.Kinds = []string{"poem"} }, "no_chart": func(x *Attach) { x.TripID = "NONE" }} {
		y := x
		y.CallerID = what
		bad(&y)
		if _, err := b.MakeFile(ctx, y, ""); code(err) != what {
			t.Errorf("%s: %v", what, err)
		}
	}
	y := x
	y.TripID = "OTHER"
	if _, err := b.MakeFile(ctx, y, ""); code(err) != "used" {
		t.Fatal(err)
	}
	// A payer that takes one paper for a claim gets them bound.
	b.electronic(func(p *edi.Payer) { p.Together = true })
	x.CallerID = "u2"
	if f, err = b.MakeFile(ctx, x, ""); err != nil || len(f.Papers) != 1 || f.Papers[0].Pages != 1+1+4 {
		t.Fatalf("%+v %v", f, err)
	}
	raw, _ = b.FileRaw(ctx, "BAY", f.AttachmentID)
	_, papers := inside(t, raw)
	if s := text(t, papers[0]); !strings.Contains(s, "Hargrove") || !strings.Contains(s, "MADE-UP DATA") {
		t.Fatal("the bound papers are not in the file")
	}
	if list, err := b.Files(ctx, "BAY", trip); err != nil || len(list) != 2 {
		t.Fatal(len(list), err)
	}
	if list, err := b.Files(ctx, "CFA", ""); err != nil || len(list) != 0 {
		t.Fatal(len(list), err)
	}
}

// The HL7 document around a paper says who the patient is, as the chart has it.
func TestTheDocumentAroundAPaper(t *testing.T) {
	b := start(t)
	b.electronic(func(p *edi.Payer) { p.Form = "cda" })
	ctx := context.Background()
	id := b.take(asks("HARGROVE*DENISE", "PC-1", "20270105", "18682-5"))[0].RequestID // the payer calls it something else than we do
	f, err := b.MakeFile(ctx, Attach{CallerID: "1", AgencyID: "BAY", By: "Pat", TripID: trip, Answers: []Choice{{Kinds: []string{"run_report"}}}}, id)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := b.FileRaw(ctx, "BAY", f.AttachmentID)
	segs, docs := inside(t, raw)
	pdf, _ := b.Print(ctx, "BAY", trip, "run_report")
	for _, s := range []string{`administrativeGenderCode code="F"`, `birthTime value="19580314"`, `<family>HARGROVE</family>`, `extension="0T25"`, `<code code="18682-5"`, `<low value="20261228"/>`, ">" + base64.StdEncoding.EncodeToString(pdf) + "<"} {
		if !strings.Contains(string(docs[0]), s) {
			t.Errorf("no %.60q in the document", s)
		}
	}
	if strings.Contains(string(docs[0]), "uthenticator") || !strings.Contains(segs, "CAT*AE*HL") {
		t.Error("the document names a signer, or does not say what it is")
	}
}

func TestManyPeopleAnswerAtOnce(t *testing.T) {
	b := start(t)
	b.electronic(nil)
	big := b.DB
	// Each person's program is another one, so nothing in memory keeps them apart. They are signed in before it starts.
	people := make([]*Desk, 8)
	for i := range people {
		people[i] = New(big, b.Set, b.Now)
		if _, err := people[i].Print(context.Background(), "BAY", trip, "mileage_record"); err != nil {
			t.Fatal(err)
		}
	}
	for round := range 5 {
		size := int32(3) // fewer connections than people
		if round > 0 {
			size = 16 // and enough for all of them to be in the middle of it together
		}
		cfg := big.Config()
		cfg.MaxConns = size
		ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		db, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		b.DB = db
		claim := fmt.Sprint("PC-", round)
		var id string
		for _, q := range b.take(asks("HARGROVE*DENISE", claim, "20270105", "67796-3")) {
			if q.Ask.PayerClaim == claim {
				id = q.RequestID
			}
		}
		made := make([]error, len(people))
		var wg sync.WaitGroup
		for i, d := range people {
			d.DB = db
			wg.Go(func() {
				_, made[i] = d.MakeFile(ctx, Attach{CallerID: fmt.Sprint(round, i), AgencyID: "BAY", By: "Pat", TripID: trip, Answers: []Choice{{Kinds: []string{"run_report"}}}}, id)
			})
		}
		wg.Wait()
		n := 0
		for _, err := range made {
			if err == nil {
				n++
			} else if code(err) != "already_there" {
				t.Error(err)
			}
		}
		if n != 1 {
			t.Errorf("%d files for one request", n)
		}
		stop()
		db.Close()
	}
	b.DB = big
}

func TestTheSetupOfPayers(t *testing.T) {
	setup := func(agency, payers string) error {
		_, err := Parse([]byte(`{"made_up_data":true,"agencies":[{"agency_id":"A","name":"A EMS"` + agency + `,"attachment_payers":[` + payers + `]}]}`))
		return err
	}
	where := `,"npi":"1234567893","street":"1 Road","city":"Waco","state":"TX","zip":"76701"`
	one := `{"payer_id":"P","name":"Plan","sender_id":"S","receiver_id":"R"}`
	if err := setup(where, one); err != nil {
		t.Fatal(err)
	}
	for what, err := range map[string]error{"twice": setup(where, one+","+one), "need its npi": setup("", one), "name is empty": setup(where, `{"payer_id":"P","sender_id":"S","receiver_id":"R"}`), "receiver_id is empty": setup(where, `{"payer_id":"P","name":"Plan","sender_id":"S"}`)} {
		if err == nil || !strings.Contains(err.Error(), what) {
			t.Errorf("%s: %v", what, err)
		}
	}
}
