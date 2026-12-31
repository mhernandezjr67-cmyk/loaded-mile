package desk

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/charting/sample"
	"loadedmile/charting/server"
	"loadedmile/charting/setup"

	"loadedmile/packets/bundle"
	"loadedmile/packets/door"
	"loadedmile/packets/pass"
	"loadedmile/packets/record"
)

// scratch makes an empty database on the server in TEST_DATABASE_URL and drops it afterwards.
// A user who may not make databases gets the one named there, but only if no packets live in it.
func scratch(t *testing.T) *pgxpool.Pool {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("set TEST_DATABASE_URL to a PostgreSQL server")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(base)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = "packets"
	name := fmt.Sprintf("packets_test_%d", time.Now().UnixNano())
	undo := "DROP DATABASE " + name + " WITH (FORCE)"
	var no *pgconn.PgError
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err == nil {
		cfg.ConnConfig.Database = name
	} else if errors.As(err, &no) && no.Code == "42501" {
		var there bool
		if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname='packets')").Scan(&there); err != nil || there {
			t.Fatalf("this user may not make databases, and the one it has already holds packets (%v)", err)
		}
		undo = "DROP SCHEMA IF EXISTS packets CASCADE"
	} else {
		t.Fatal(err)
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		if _, err := admin.Exec(ctx, undo); err != nil {
			t.Error(err)
		}
		admin.Close(ctx)
	})
	for range 2 {
		if err := Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

type bench struct {
	*Desk
	t     *testing.T
	store *server.Store
	calls map[string]string // dispatch's answers by trip
	down  bool
	got   []Letter // what the gateway was given
}

// start runs the real charting server with its sample charts beside a small dispatch and gateway.
func start(t *testing.T) *bench {
	b := &bench{t: t, calls: map[string]string{}}
	f, err := setup.Read(sample.Setup)
	if err != nil {
		t.Fatal(err)
	}
	if b.store, err = server.Open(t.TempDir(), f); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.store.Close() })
	for _, c := range sample.Charts() {
		b.chart(c)
	}
	srv, err := server.New(b.store, f, fstest.MapFS{"index.html": {}, "sw.js": {}, "chart.wasm": {}, "wasm_exec.js": {}})
	if err != nil {
		t.Fatal(err)
	}
	serve := func(h http.Handler) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if b.down {
				http.Error(w, "down", 503)
				return
			}
			h.ServeHTTP(w, r)
		}))
		t.Cleanup(s.Close)
		return s.URL
	}
	set := &Setup{MadeUp: true, User: "BILL-1", PIN: "135791", Charting: serve(srv.Handler())}
	set.Dispatch = serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x, ok := b.calls[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
		if !ok {
			http.Error(w, "{}", 404)
			return
		}
		io.WriteString(w, x)
	}))
	set.Gateway = serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var l Letter
		json.NewDecoder(r.Body).Decode(&l)
		b.got = append(b.got, l)
		io.WriteString(w, `{"received":true}`)
	}))
	for _, id := range []string{"BAY", "CFA", "NLM"} {
		set.Agencies = append(set.Agencies, Agency{Agency: record.Agency{AgencyID: id, Name: id + " EMS", NPI: "1"}, ChartingID: id, DispatchID: id, zone: time.FixedZone("CST", -6*3600)})
	}
	start, ticks := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC), atomic.Int64{} // many ask at once
	b.Desk = New(scratch(t), set, func() time.Time { return start.Add(time.Duration(ticks.Add(1)) * time.Second) })
	return b
}

func (b *bench) chart(c *sample.Script) {
	b.t.Helper()
	var raw []json.RawMessage
	for _, e := range c.Events {
		x, _ := json.Marshal(e)
		raw = append(raw, x)
	}
	res, err := b.store.Add(&server.Person{UserID: c.User, Name: "Sample Medic", Role: "crew", AgencyIDs: []string{c.Agency}}, raw, 0)
	if err != nil {
		b.t.Fatal(err)
	}
	for _, r := range res {
		if r.Status == "refused" {
			b.t.Fatal(r)
		}
	}
}

const trip = "261228-SMPLA1" // Denise Hargrove, chest pain, finished and corrected once

func appeal(id, body string) Letter {
	return Letter{LetterID: id, Kind: "appeal", AgencyID: "BAY", ClaimNumber: "C1", PayerID: "P1", Text: "Plan Appeals\n\nPatient: DENISE HARGROVE, member 0T25\n\nWe ask you to review your denial.\n\nFrom the records enclosed:\n" + body + "\nPlease correct the payment.\n\n______________________\nName and signature of the person approving this appeal\n"}
}

func (b *bench) ask(l Letter) (*Packet, []byte) {
	b.t.Helper()
	p, raw, err := b.Enclose(context.Background(), l)
	if err != nil {
		b.t.Fatal(err)
	}
	return p, raw
}

func text(t *testing.T, pdf []byte) string {
	t.Helper()
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext is not here (package poppler-utils)")
	}
	f := filepath.Join(t.TempDir(), "x.pdf")
	os.WriteFile(f, pdf, 0o600)
	out, err := exec.Command("pdftotext", "-layout", f, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func picture() []byte {
	m := image.NewGray(image.Rect(0, 0, 600, 800))
	for i := range m.Pix {
		m.Pix[i] = 255
	}
	for x := 100; x < 500; x++ {
		m.Set(x, 400, color.Black)
	}
	var b bytes.Buffer
	png.Encode(&b, m)
	return b.Bytes()
}

// Letters as the payments part really writes them, one for each mix of papers.
func TestRealLetters(t *testing.T) {
	raw, err := os.ReadFile("testdata/letters.txt")
	if err != nil {
		t.Fatal(err)
	}
	list := strings.Split(string(raw), "=====\n")
	if len(list) < 4 {
		t.Fatal(len(list))
	}
	for _, l := range list {
		got, vague := Promises(l)
		n := strings.Count(l, "\n- ")
		if vague || n == 0 || len(got) != n {
			t.Fatalf("%d of %d papers read from\n%s", len(got), n, l)
		}
		for _, p := range got {
			if p.Date == "" || (p.TripID == "") == strings.Contains(p.DocumentID, "-"+p.Kind) {
				t.Fatalf("%+v", p)
			}
			for _, q := range p.Quotes {
				if q == "" || strings.HasSuffix(q, `"`) || !strings.Contains(l, q) {
					t.Fatalf("%q", q)
				}
			}
		}
	}
	// A narrative of several lines, with quotes inside, and words of the approver behind it.
	got, _ := Promises("From the records enclosed:\n- Run report of 2026-01-02 (T-1-run_report-1): \"He said \"help\"\n- pain 7 of 10\n\nMoved by stretcher\"; \"Second\"\n- Signature of 2026-01-02 (T-1-signature-3)\n\nPlease correct the payment.\n\nHe wrote \"yes\"\n")
	if len(got) != 2 || got[0].TripID != "T-1" || len(got[0].Quotes) != 2 || got[0].Quotes[0] != "He said \"help\"\n- pain 7 of 10\n\nMoved by stretcher" || got[1].Kind != "signature" {
		t.Fatalf("%+v", got)
	}
	for s, want := range map[string]bool{"Where does this claim stand?": false, "The run report is attached.": true, "Enclosed please find the PCS": true, "The records are with this letter": true, "We closed the account": false} {
		if _, vague := Promises(s); vague != want {
			t.Errorf("%q: %v", s, vague)
		}
	}
}

func TestAnAppealGetsItsPapers(t *testing.T) {
	b := start(t)
	l := appeal("L1", "- Run report of 2026-12-28 ("+trip+"-run_report-1): \"Found a 68-year-old woman sitting on the couch, alert, rubbing her chest.\"\n- Signature of 2026-12-28 ("+trip+"-signature-2)\n")
	p, raw := b.ask(l)
	if p.Status != "ready" || p.Pages != 1+4+1 || len(p.Items) != 2 {
		t.Fatalf("%+v", p)
	}
	got := text(t, raw)
	for _, w := range []string{"Denise", "Hargrove", "Nitroglycerin", "Jude Okafor", "Read the wrong line of the odometer log", "MADE-UP DATA", p.PacketID + " page 6 of 6", "Permission to Treat"} {
		if !strings.Contains(strings.Join(strings.Fields(got), " "), w) {
			t.Errorf("missing %q", w)
		}
	}
	// Asking again gives the same bytes, also while charting is down.
	b.down = true
	if _, again := b.ask(l); !bytes.Equal(raw, again) {
		t.Fatal("the same letter got other papers")
	}
	l.Text += "."
	if _, _, err := b.Enclose(context.Background(), l); err == nil {
		t.Fatal("a changed letter kept its number")
	}
	rel, err := b.Releases(context.Background(), "BAY", trip, 0)
	if err != nil || len(rel) != 1 || len(rel[0].Papers) != 2 || rel[0].SHA256 != bundle.Sum(raw) {
		t.Fatalf("%+v %v", rel, err)
	}
	if _, err := b.DB.Exec(context.Background(), `UPDATE packets SET pages=1`); err == nil {
		t.Fatal("a finished packet could be changed")
	}
	if _, err := b.DB.Exec(context.Background(), `DELETE FROM releases`); err == nil {
		t.Fatal("a release could be erased")
	}
}

func TestALetterWaitsForAPaper(t *testing.T) {
	b := start(t)
	ctx := context.Background()
	l := appeal("L1", "- Run report of 2026-12-28 ("+trip+"-run_report-1)\n- Physician certification of 2026-12-27 ("+trip+"-physician_certification-2): \"Mara Voss certified that other transport was unsafe.\"\n")
	p, raw := b.ask(l)
	if p.Status != "waiting" || raw != nil || len(p.Missing) != 1 || p.Missing[0].Kind != "physician_certification" {
		t.Fatalf("%+v", p)
	}
	add := func(d Doc) (*Doc, error) { return b.Add(ctx, d, picture()) }
	pcs := Doc{AgencyID: "BAY", TripID: trip, Kind: "physician_certification", Date: "2026-12-27", Signer: "Mara Voss", AddedBy: "Pat", FileName: "pcs.png"}
	for what, bad := range map[string]func(*Doc){"nobody": func(d *Doc) { d.AddedBy = " " }, "no signer": func(d *Doc) { d.Signer = "" }, "no date": func(d *Doc) { d.Date = "yesterday" }, "no trip": func(d *Doc) { d.TripID = "" }, "kind": func(d *Doc) { d.Kind = "poem" }, "agency": func(d *Doc) { d.AgencyID = "X" }} {
		d := pcs
		bad(&d)
		if _, err := add(d); err == nil {
			t.Errorf("%s: accepted", what)
		}
	}
	for what, raw := range map[string][]byte{"text": []byte("hello"), "broken": []byte("%PDF-1.7\nrubbish"), "small": []byte("\x89PNG\r\n\x1a\n")} {
		if _, err := b.Add(ctx, pcs, raw); err == nil {
			t.Errorf("a %s file was accepted", what)
		}
	}
	other := pcs // the same paper for another agency helps nobody here
	other.AgencyID = "CFA"
	if _, err := add(other); err != nil {
		t.Fatal(err)
	}
	if p, _ = b.ask(l); p.Status != "waiting" {
		t.Fatal("a paper of another agency was used")
	}
	wrong := pcs
	wrong.Signer = "Somebody Else"
	w, err := add(wrong)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ = b.ask(l); p.Status != "waiting" || len(p.Doubts) != 1 {
		t.Fatalf("the letter names another signer than the paper: %+v", p)
	}
	if _, err := add(pcs); err == nil {
		t.Fatal("the same file was added twice")
	}
	if err := b.Remove(ctx, "BAY", w.DocumentID, "Pat", "read the name wrong"); err != nil {
		t.Fatal(err)
	}
	if p, _ = b.ask(l); p.Status != "waiting" || len(p.Missing) != 1 {
		t.Fatalf("a paper that was taken out was used: %+v", p)
	}
	if _, err := add(pcs); err != nil {
		t.Fatal(err)
	}
	if p, raw = b.ask(l); p.Status != "ready" || p.Pages != 6 || raw == nil {
		t.Fatalf("%+v", p)
	}
}

func TestDoubtsNeedAPerson(t *testing.T) {
	b := start(t)
	ctx := context.Background()
	l := appeal("L1", "- Run report of 2026-12-28 ("+trip+"-run_report-1): \"She could not stand at all.\"\n")
	l.Text = strings.Replace(l.Text, "DENISE HARGROVE", "JOHN HARGROVE", 1)
	p, _ := b.ask(l)
	if p.Status != "waiting" || len(p.Doubts) != 2 {
		t.Fatalf("%+v", p)
	}
	for _, q := range p.Doubts {
		if _, err := b.Decide(ctx, "BAY", "L1", "", "compared", q.ID, "", nil, "x"); err == nil {
			t.Fatal("decided by nobody")
		}
		if _, err := b.Decide(ctx, "BAY", "L1", "Pat", "compared", "0000", "", nil, "x"); err == nil {
			t.Fatal("a doubt that does not exist was settled")
		}
		var err error
		if p, err = b.Decide(ctx, "BAY", "L1", "Pat", "compared", q.ID, "", nil, "same person, called the hospital"); err != nil {
			t.Fatal(err)
		}
	}
	if p.Status != "ready" {
		t.Fatalf("%+v", p)
	}
	for _, x := range [][2]string{{"DENISE HARGROVE", "Denise A. Hargrove"}, {"OTIS RAVENEL", "Otis Ravenel"}, {"JOSE NUNEZ", "José Núñez"}, {"MCDONALD ANN", "Ann Mc Donald"}, {"", "Anybody"}} {
		if otherPerson(x[0], x[1]) != (x[0] == "MCDONALD ANN") { // two spellings that cannot be told go to a person
			t.Errorf("%v", x)
		}
	}
	for _, x := range [][2]string{{"JOHN HARGROVE", "Denise Hargrove"}, {"ANN LEE", ""}, {"ANN LEE", "Ann Li"}} {
		if !otherPerson(x[0], x[1]) {
			t.Errorf("%v taken for one person", x)
		}
	}
}

func TestChartsThatMayNotGoOut(t *testing.T) {
	b := start(t)
	open := sample.New("BAY", "261229-OPEN01", "BAY-101", time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)).Set("patient/last_name", "Hargrove", "patient/first_name", "Denise", "trip/service_date", "2026-12-29")
	b.chart(open)
	for _, id := range []string{"261229-OPEN01", "261229-NOTHING", "261229-SMPLB2/../" + trip} {
		if p, _ := b.ask(appeal("L"+id, "- Run report of 2026-12-29 ("+id+"-run_report-1)\n")); p.Status != "waiting" || len(p.Missing) != 1 {
			t.Fatalf("%s: %+v", id, p)
		}
	}
	// A finished chart with an entry that arrived later and that nobody has decided about.
	day := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	late := sample.New("BAY", "261229-LATE01", "BAY-101", day).Set("patient/last_name", "Hargrove", "trip/service_date", "2026-12-29").Close("done")
	b.chart(late)
	second := sample.New("BAY", "261229-LATE01", "BAY-102", day)
	second.Device = "other-tablet"
	b.chart(second.Set("patient/first_name", "Hector"))
	if p, _ := b.ask(appeal("LL1", "- Run report of 2026-12-29 (261229-LATE01-run_report-1)\n")); p.Status != "waiting" || len(p.Missing) != 1 || !strings.Contains(p.Missing[0].Why, "late entry") {
		t.Fatalf("%+v", p)
	}
	// The letter gives another day than the chart.
	if p, _ := b.ask(appeal("LD1", "- Run report of 2026-12-27 ("+trip+"-run_report-1)\n")); p.Status != "waiting" || len(p.Doubts) != 1 {
		t.Fatalf("%+v", p)
	}
	// A chart of another agency.
	l := appeal("LX", "- Run report of 2026-12-28 ("+trip+"-run_report-1)\n")
	l.AgencyID = "CFA"
	if p, _ := b.ask(l); p.Status != "waiting" {
		t.Fatalf("%+v", p)
	}
	b.down = true
	if _, _, err := b.Enclose(context.Background(), appeal("LD", "- Run report of 2026-12-28 ("+trip+"-run_report-1)\n")); !errors.Is(err, ErrLater) {
		t.Fatalf("charting is down, and we said %v", err)
	}
}

func TestDispatchRecordAndVagueLetters(t *testing.T) {
	b := start(t)
	ctx := context.Background()
	b.calls[trip] = `{"trip":{"trip_id":"` + trip + `","agency_id":"BAY","service_date":"2026-12-28","priority":"emergency","level":"ALS","patient_name":"Denise Hargrove","caller_name":"Nadine","reason":"Chest pain","status":"completed","origin_name":"118 Fenner St","destination_name":"Lakeshore General","created_at":"2026-12-28T20:02:00Z","enroute_at":"2026-12-28T20:04:00Z","miles_loaded_tenths":64,"quote_cents":123456,"billing_gaps":[]},"events":[{"at":"2026-12-28T20:02:00Z","actor":"Dee","kind":"booked","detail":"911 call"},{"at":"2026-12-28T20:03:00Z","actor":"Dee","kind":"billing","detail":"secret price"}]}`
	p, raw := b.ask(appeal("L1", "- Dispatch record of 2026-12-28 ("+trip+"-dispatch_record-2): \"The call was answered at once as an emergency.\"\n"))
	if p.Status != "ready" {
		t.Fatalf("%+v", p)
	}
	got := text(t, raw)
	for _, w := range []string{"14:02", "Chest pain", "911 call", "6.4"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in\n%s", w, got)
		}
	}
	if strings.Contains(got, "secret") || strings.Contains(got, "1234") {
		t.Error("prices were printed")
	}
	if p, _ = b.ask(appeal("L2", "- Dispatch record of 2026-12-28 ("+trip+"-dispatch_record-2): \"The ride was booked ahead.\"\n")); p.Status != "waiting" || len(p.Doubts) != 1 {
		t.Fatalf("the letter says something untrue: %+v", p)
	}
	l := Letter{LetterID: "L3", Kind: "records", AgencyID: "BAY", PayerID: "P1", Text: "The record is attached."}
	if p, _ = b.ask(l); p.Status != "waiting" || p.Missing[0].Kind != "" {
		t.Fatalf("%+v", p)
	}
	p, err := b.Decide(ctx, "BAY", "L3", "Pat", "choose", "", trip, []string{"run_report", "mileage_record"}, "the letter asks for these")
	if err != nil || p.Status != "ready" || len(p.Items) != 2 {
		t.Fatalf("%+v %v", p, err)
	}
	if p, _ = b.ask(Letter{LetterID: "L4", Kind: "question", AgencyID: "BAY", Text: "Where is our payment?"}); p.Status != "nothing" || p.Pages != 0 {
		t.Fatalf("%+v", p)
	}
}

// A person sends records. The letter names them the way this program reads, so its own letter finds its papers.
func TestSendingRecords(t *testing.T) {
	b := start(t)
	ctx := context.Background()
	x := Answer{RequestID: "R1", AgencyID: "BAY", By: "Pat", TripID: trip, PayerID: "P1", Kinds: []string{"run_report", "signature"}}
	if _, err := b.Send(ctx, x); err != nil {
		t.Fatal(err)
	}
	if len(b.got) != 1 || b.got[0].Kind != "records" {
		t.Fatalf("%+v", b.got)
	}
	if p, _ := b.ask(b.got[0]); p.Status != "ready" || len(p.Items) != 2 {
		t.Fatalf("%+v", p)
	}
	x.Kinds = []string{"abn"}
	if _, err := b.Send(ctx, x); err == nil {
		t.Fatal("a paper nobody has was promised")
	}
}

func TestTheWeb(t *testing.T) {
	b := start(t)
	s := httptest.NewServer(b.Handler())
	defer s.Close()
	do := func(method, path, host, kind, file, body string) (int, string) {
		req, _ := http.NewRequest(method, s.URL+path, strings.NewReader(body))
		if host != "" {
			req.Host = host
		}
		req.Header.Set("Content-Type", kind)
		if file != "" {
			req.Header.Set("X-File-Name", file)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	j := "application/json"
	letter, _ := json.Marshal(appeal("L1", "- Contract of 2026-01-01 (K-1)\n"))
	for _, c := range []struct {
		method, path, host, kind, file, body string
		want                                 int
	}{
		{"GET", "/healthz", "", "", "", "", 200},
		{"GET", "/healthz", "evil.example", "", "", "", 403},
		{"GET", "/", "", "", "", "", 200},
		{"POST", "/enclosures", "", "text/plain", "", string(letter), 415},
		{"POST", "/enclosures", "", j, "", string(letter), 422},
		{"GET", "/packets/L1/document?agency_id=BAY", "", "", "", "", 404},
		{"POST", "/documents?agency_id=BAY&kind=contract&reference=K-1&date=2026-01-01&by=Pat", "", "", "", string(picture()), 400},
		{"POST", "/documents?agency_id=BAY&kind=contract&reference=K-1&date=2026-01-01&by=Pat", "", "", "k.png", string(picture()), 200},
		{"POST", "/enclosures", "", j, "", string(letter), 200},
		{"GET", "/packets/L1/document?agency_id=BAY", "", "", "", "", 200},
		{"GET", "/packets/L1/document?agency_id=CFA", "", "", "", "", 404},
		{"GET", "/print/run_report?agency_id=BAY&trip_id=" + trip, "", "", "", "", 200},
		{"GET", "/print/run_report?agency_id=CFA&trip_id=" + trip, "", "", "", "", 409},
		{"GET", "/print/secrets?agency_id=BAY&trip_id=" + trip, "", "", "", "", 400},
		{"GET", "/packets/a%00b?agency_id=BAY", "", "", "", "", 400},
		{"POST", "/enclosures", "", j, "", `{"letter_id":"Z","agency_id":"BAY","text":"a\u0000b"}`, 400},
		{"POST", "/documents?agency_id=BAY&kind=contract&reference=K%00&date=2026-01-01&by=Pat", "", "", "k.png", string(picture()), 400},
	} {
		if got, body := do(c.method, c.path, c.host, c.kind, c.file, c.body); got != c.want {
			t.Errorf("%s %s: %d %.300s, want %d", c.method, c.path, got, body, c.want)
		}
	}
}

// Many ask for the same letter at once. All get the same papers, and one release is noted.
func TestTogether(t *testing.T) {
	b := start(t)
	l := appeal("L1", "- Run report of 2026-12-28 ("+trip+"-run_report-1)\n")
	sums := make(chan string, 8)
	for range 8 {
		go func() {
			_, raw, err := b.Enclose(context.Background(), l)
			if err != nil {
				t.Error(err)
			}
			sums <- bundle.Sum(raw)
		}()
	}
	first := <-sums
	for range 7 {
		if x := <-sums; x != first {
			t.Error("two packets for one letter")
		}
	}
	if rel, _ := b.Releases(context.Background(), "BAY", "", 0); len(rel) != 1 {
		t.Error(len(rel))
	}
}

func TestBehindTheSignIn(t *testing.T) {
	b := start(t)
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	os.WriteFile(file, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600)
	const program = "a-long-enough-key-for-programs"
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_PACKETS_KEY", program)
	b.Door = door.FromEnv("packets", "LM_PACKETS_KEY")
	s := httptest.NewServer(b.Handler())
	defer s.Close()
	letter, _ := json.Marshal(appeal("L1", "- Contract of 2026-01-01 (K-1)\n"))
	work, look := map[string][]string{"BAY": {"mail.look", "mail.work"}}, map[string][]string{"BAY": {"mail.look"}}
	for _, c := range []struct {
		who                map[string][]string
		method, path, body string
		want               int
	}{
		{map[string][]string{}, "GET", "/packets?agency_id=BAY", "", 401},
		{nil, "POST", "/enclosures", string(letter), 422},
		{look, "POST", "/enclosures", string(letter), 403},
		{look, "GET", "/packets/L1?agency_id=BAY", "", 200},
		{look, "GET", "/packets/L1?agency_id=CFA", "", 403},
		{look, "GET", "/print/run_report?agency_id=BAY&trip_id=" + trip, "", 200},
		{look, "GET", "/print/run_report?agency_id=NLM&trip_id=" + trip, "", 403},
		{look, "POST", "/documents?agency_id=BAY&kind=contract&reference=K-1&date=2026-01-01&by=Somebody", string(picture()), 403},
		{nil, "POST", "/documents?agency_id=BAY&kind=contract&reference=K-1&date=2026-01-01&by=Somebody", string(picture()), 403},
		{work, "POST", "/documents?agency_id=CFA&kind=contract&reference=K-1&date=2026-01-01&by=Somebody", string(picture()), 403},
		{work, "POST", "/documents?agency_id=BAY&kind=contract&reference=K-1&date=2026-01-01&by=Somebody", string(picture()), 200},
		{nil, "GET", "/releases?agency_id=BAY", "", 200},
	} {
		req, _ := http.NewRequest(c.method, s.URL+c.path, strings.NewReader(c.body))
		if c.who == nil {
			req.SetBasicAuth("gateway", program)
		} else if len(c.who) > 0 {
			req.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "packets", UserID: "ms", Name: "Maya Salinas", May: c.who, Method: c.method, Path: req.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}, "k", key))
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-File-Name", "f.png")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != c.want {
			t.Errorf("%v %s %s: %d %.200s, want %d", c.who, c.method, c.path, resp.StatusCode, raw, c.want)
		}
	}
	docs, err := b.Docs(context.Background(), "BAY", "")
	if err != nil || len(docs) != 1 || docs[0].AddedBy != "Maya Salinas" {
		t.Fatalf("%+v %v", docs, err)
	}
}
