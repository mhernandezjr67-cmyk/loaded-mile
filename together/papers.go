package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"loadedmile/app/world"
)

// mailDesk: the made-up world says "this form arrived today", and this
// file prints it, signs it, scans it crooked and noisy, and drops the picture
// into the real mailroom's inbox. The mailroom reads it with its own eyes. Only
// what comes out of the mailroom reaches app.
type mailDesk struct {
	bin, dir string // the mailroom's program, and its folders
	from     string // where the made-up world puts its forms
	w        *world.World
	helping  map[string]bool
	office   *office
	drawn    map[string]string // the picture's fingerprint to its trip
	kind     map[string]string // and to what it is
	seen     map[string]bool
	leave    bool           // the clerk has gone home
	waiting  bool           // a paper came before we knew the trip
	Count    map[string]int `json:"papers"`
	Wrong    []string       `json:"tied_to_a_wrong_trip"`
}

func newMailDesk(bin, dir, from string, w *world.World, helping map[string]bool) *mailDesk {
	return &mailDesk{bin: bin, dir: dir, from: from, w: w, helping: helping, drawn: map[string]string{}, kind: map[string]string{}, seen: map[string]bool{}, Count: map[string]int{}}
}

func (m *mailDesk) out() string { return filepath.Join(m.dir, "out") }

type bookTrip struct {
	Agency      string            `json:"agency_id"`
	Trip        string            `json:"trip_id"`
	Claim       string            `json:"claim_id,omitempty"`
	Patient     map[string]string `json:"patient"`
	Day         string            `json:"service_date"`
	Origin      string            `json:"origin,omitempty"`
	Destination string            `json:"destination,omitempty"`
}

// day scans what came today and lets the mailroom read it. trips is app's list
// of trips, because the mailroom only knows the trips somebody tells it.
func (m *mailDesk) day(ctx context.Context, today string, trips func() ([]bookTrip, error)) error {
	if m.bin == "" {
		return nil
	}
	list, err := filepath.Glob(filepath.Join(m.from, "clear", "*.json"))
	if err != nil {
		return err
	}
	fresh := 0
	for _, path := range list {
		if m.seen[path] {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var d struct {
			Kind  string `json:"kind"`
			Match struct {
				AgencyID string `json:"agency_id"`
				TripID   string `json:"trip_id"`
			} `json:"match"`
			Signature struct {
				On string `json:"signed_on"`
			} `json:"signature"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return err
		}
		i := slices.IndexFunc(m.w.Trips, func(t *world.Truth) bool { return t.TripID == d.Match.TripID })
		if i < 0 {
			return fmt.Errorf("a paper about no trip: %s", path)
		}
		name := strings.TrimSuffix(filepath.Base(path), ".json") + ".png"
		page, err := scan(ctx, form(m.w.Trips[i], d.Kind, d.Signature.On, i), uint64(i+1))
		if err != nil {
			return err
		}
		if fresh++; fresh == 1 {
			if err := again(ctx, func() error { return m.office.pull(ctx) }); err != nil {
				return err
			}
		}
		if err := m.arrive(ctx, today, name, page, d.Match.AgencyID, d.Match.TripID); err != nil {
			return fmt.Errorf("trip %s: %w", d.Match.TripID, err)
		}
		print := fmt.Sprintf("%x", sha256.Sum256(page))
		m.drawn[print], m.kind[print], m.seen[path] = d.Match.TripID, d.Kind, true
		m.Count["scanned: "+paperName(d.Kind)]++
	}
	if fresh == 0 && !m.waiting {
		return nil
	}
	m.waiting = false
	know, err := trips()
	if err != nil {
		return err
	}
	book := map[string]any{"trips": know}
	names := []map[string]string{}
	for _, a := range m.w.Set.Agencies {
		names = append(names, map[string]string{"agency_id": a.AgencyID, "name": a.Billing.Name})
	}
	book["agencies"] = names
	if err := write(m.book(), book); err != nil {
		return err
	}
	if raw, err := exec.CommandContext(ctx, m.bin, "run", "-in", filepath.Join(m.dir, "in"), "-trips", m.book(), "-out", m.out(), "-today", today).CombinedOutput(); err != nil {
		return fmt.Errorf("the mailroom: %w: %s", err, raw)
	}
	if m.leave {
		return nil
	}
	return m.clerk(ctx, today)
}

// arrive brings one picture to the mailroom's inbox: through the agency's own
// pages when we asked the agency for it, and otherwise by fax.
func (m *mailDesk) arrive(ctx context.Context, today, name string, page []byte, agency, trip string) error {
	in := filepath.Join(m.dir, "in")
	id, status, err := m.office.request(ctx, agency, trip, "")
	if err != nil {
		return err
	}
	if status != "open" {
		m.Count["came by fax"]++
		meta, _ := json.Marshal(map[string]string{"channel": "fax", "received_on": today, "agency_id": agency})
		return errors.Join(os.MkdirAll(in, 0o700), os.WriteFile(filepath.Join(in, name+".meta.json"), meta, 0o600), os.WriteFile(filepath.Join(in, name), page, 0o600))
	}
	m.Count["came through the agency's own pages"]++
	print := sha256.Sum256(page)
	return again(ctx, func() error { // the part may be killed between any two steps
		_, status, err := m.office.request(ctx, agency, trip, id)
		switch {
		case err != nil:
			return err
		case status == "open":
			return errors.Join(m.office.send(agency, id, name, page), errors.New("sent, and not taken yet"))
		case status == "sent":
			return errors.Join(m.office.take(agency, id), errors.New("taken, and not at the mailroom yet"))
		}
		list, _ := filepath.Glob(filepath.Join(in, "*.png"))
		for _, f := range list {
			if raw, err := os.ReadFile(f); err == nil && sha256.Sum256(raw) == print {
				return nil
			}
		}
		return errors.New("the clients part did not give the paper to the mailroom")
	})
}

func (m *mailDesk) book() string { return filepath.Join(m.dir, "trips.json") }

func paperName(kind string) string {
	if kind == "pcs" {
		return "physician certification"
	}
	return "patient signature form"
}

type read struct {
	DocID  string `json:"doc_id"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Source struct {
		SHA string `json:"sha256"`
	} `json:"source"`
	Match struct {
		TripID string `json:"trip_id"`
	} `json:"match"`
	Signature *struct {
		Present  string `json:"present"`
		SignedOn string `json:"signed_on"`
	} `json:"signature"`
	Reasons []struct {
		Code string `json:"code"`
	} `json:"reasons"`
}

func papersIn(dir string) ([]read, error) {
	list, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	out := []read{}
	for _, e := range list {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		var d read
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, err
}

// clerk opens the mailroom's own screen for the papers it will not decide.
func (m *mailDesk) clerk(ctx context.Context, today string) error {
	sent, err := papersIn(filepath.Join(m.out(), "clear"))
	if err != nil {
		return err
	}
	for _, d := range sent {
		if m.seen[d.DocID] || strings.HasSuffix(d.DocID, "-form") {
			continue
		}
		m.seen[d.DocID] = true
		m.Count["the mailroom sent on by itself"]++
		if d.Match.TripID != m.drawn[d.Source.SHA] {
			m.Wrong = append(m.Wrong, fmt.Sprintf("%s: %s, and it is about %s", d.DocID, d.Match.TripID, m.drawn[d.Source.SHA]))
		}
	}
	held, err := papersIn(filepath.Join(m.out(), "review"))
	if err != nil || len(held) == 0 {
		return err
	}
	at, shut, err := m.open(ctx, today)
	if err != nil {
		return err
	}
	defer shut()
	raw, err := os.ReadFile(m.book())
	if err != nil {
		return err
	}
	for _, d := range held {
		trip := m.drawn[d.Source.SHA]
		if trip != "" && !bytes.Contains(raw, []byte(`"`+trip+`"`)) {
			m.waiting = true
			m.Count["days a paper waited for its trip"]++
			continue
		}
		i := slices.IndexFunc(m.w.Trips, func(t *world.Truth) bool { return t.TripID == trip })
		if i < 0 {
			return fmt.Errorf("the mailroom has a paper we never sent: %s", d.Source.SHA)
		}
		for _, r := range d.Reasons {
			m.Count["held: "+r.Code]++
		}
		t := m.w.Trips[i]
		say := map[string]any{"action": "release", "by": world.Biller, "trip_id": trip}
		if m.kind[d.Source.SHA] == "pcs" {
			say["kind"], say["facts"] = "pcs", map[string]any{"signer_name": "Oyelaran, Lola", "signature_date": t.PCSDay, "patient_name": t.Person.Last + ", " + t.Person.First}
			if d.Signature == nil || d.Signature.Present != "yes" {
				m.Count["the mailroom saw no signature where there is one"]++
			}
		} else {
			say = map[string]any{"action": "handled", "by": world.Biller, "note": "The patient's signature form."}
		}
		if err := post("http://"+at+"/api/documents/"+url.PathEscape(d.DocID)+"/decision", say, nil); err != nil {
			return fmt.Errorf("deciding %s: %w", d.DocID, err)
		}
		m.seen[d.DocID] = true
		m.Count["a clerk decided"]++
		if m.kind[d.Source.SHA] != "pcs" {
			if err := m.signatureForm(d, t, today); err != nil {
				return err
			}
		}
	}
	return nil
}

// open starts the mailroom's own screen.
func (m *mailDesk) open(ctx context.Context, today string) (at string, shut func(), err error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	at = l.Addr().String()
	l.Close()
	open, stop := context.WithCancel(ctx)
	log := &bytes.Buffer{}
	screen := exec.CommandContext(open, m.bin, "serve", "-addr", at, "-trips", m.book(), "-out", m.out(), "-today", today)
	screen.Stdout, screen.Stderr = log, log
	screen.Cancel = func() error {
		if runtime.GOOS == "windows" { // it knows no such signal
			return screen.Process.Kill()
		}
		return screen.Process.Signal(os.Interrupt)
	}
	screen.WaitDelay = 5 * time.Second
	if err := screen.Start(); err != nil {
		stop()
		return "", nil, err
	}
	shut = func() { stop(); screen.Wait() } //nolint:errcheck // we stopped it
	for range 100 {
		if resp, err := http.Get("http://" + at + "/healthz"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return at, shut, nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	shut()
	return "", nil, fmt.Errorf("the mailroom's screen does not open: %s", log)
}

// leaveOpen keeps the screen open for people. It ends with the run.
func (m *mailDesk) leaveOpen(ctx context.Context, today string) (string, error) {
	if _, err := os.Stat(m.book()); errors.Is(err, fs.ErrNotExist) {
		if err := write(m.book(), map[string]any{"agencies": []any{}, "trips": []any{}}); err != nil {
			return "", err
		}
	}
	at, _, err := m.open(ctx, today)
	return "http://" + at, err
}

// signatureForm stands in for the kind of paper the mailroom does not know yet:
// it can only be closed there, and app can only take it from there (FOUND.md).
func (m *mailDesk) signatureForm(d read, t *world.Truth, today string) error {
	if !m.helping["signature_form"] {
		return nil
	}
	m.Count["signature forms carried to app by hand"]++
	on := today
	if d.Signature != nil && d.Signature.SignedOn != "" {
		on = d.Signature.SignedOn
	}
	raw, _ := json.Marshal(map[string]any{"schema": "loadedmile.mailroom.document/1", "doc_id": d.DocID + "-form", "status": "clear", "kind": "other",
		"source": map[string]any{"channel": "fax", "received_on": today}, "match": map[string]any{"status": "trip", "agency_id": t.Agency, "trip_id": t.TripID},
		"facts": []map[string]any{{"name": "patient_name", "value": t.Person.Last + ", " + t.Person.First}}, "signature": map[string]any{"present": "yes", "how": "ink", "signed_on": on}})
	return replace(filepath.Join(m.out(), "clear", d.DocID+"-form.json"), raw)
}

// ---- drawing and scanning ----

type sheet struct{ b strings.Builder }

func (s *sheet) text(x, y float64, bold bool, size float64, words string) {
	font := "F1"
	if bold {
		font = "F2"
	}
	fmt.Fprintf(&s.b, "BT /%s %.1f Tf %.1f %.1f Td (%s) Tj ET\n", font, size, x, 792-y, strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`).Replace(words))
}

func (s *sheet) rows(y float64, rows ...[2]string) float64 {
	for _, r := range rows {
		s.text(60, y, true, 11, r[0]+":")
		s.text(230, y, false, 11, r[1])
		y += 21
	}
	return y + 10
}

func (s *sheet) para(y float64, words string) float64 {
	line := ""
	for _, w := range strings.Fields(words) {
		if len(line)+len(w) > 84 {
			s.text(60, y, false, 11, line)
			line, y = "", y+15
		}
		line = strings.TrimSpace(line + " " + w)
	}
	s.text(60, y, false, 11, line)
	return y + 26
}

// ink signs on the line.
func (s *sheet) ink(r *rand.Rand, x, y float64) {
	fmt.Fprintf(&s.b, "1.5 w %.1f %.1f m\n", x, 792-y)
	for range 7 {
		x += 15
		fmt.Fprintf(&s.b, "%.1f %.1f %.1f %.1f %.1f %.1f c\n", x-13, 792-y+6+14*r.Float64(), x-4, 792-y-2-6*r.Float64(), x, 792-y-3+8*r.Float64())
	}
	s.b.WriteString("S\n")
}

func (s *sheet) line(x, y, to float64) {
	fmt.Fprintf(&s.b, "0.7 w %.1f %.1f m %.1f %.1f l S\n", x, 792-y, to, 792-y)
}

func usDate(d string) string { return d[5:7] + "/" + d[8:] + "/" + d[:4] }

func form(t *world.Truth, kind, signed string, n int) *sheet {
	s, r := &sheet{}, rand.New(rand.NewPCG(uint64(n), 5))
	p := t.Person
	s.text(180, 772, false, 8, "Made-up sample for testing. Not a real document.")
	who := [][2]string{{"Patient Name", p.Last + ", " + p.First}, {"Date of Birth", usDate(p.Birth)}, {"Date of Transport", usDate(t.Day)}}
	if kind == "pcs" {
		s.text(60, 62, true, 15, []string{"PHYSICIAN CERTIFICATION STATEMENT", "Physician Certification Statement for Ambulance Transportation"}[n%2])
		y := s.rows(104, append(who, [2]string{"Origin", t.From.Name}, [2]string{"Destination", t.To.Name})...)
		y = s.para(y, "Medical reason for ambulance: the patient is confined to bed, cannot sit in a chair and must be moved on a stretcher.")
		y = s.para(y, "I certify that transport by other means is unsafe and that ambulance transportation is medically necessary.")
		s.text(60, y+48, true, 11, "Signature of Attending Physician:")
		s.line(250, y+51, 400)
		s.ink(r, 262, y+46)
		s.text(420, y+48, true, 11, "Date:")
		s.text(455, y+48, false, 11, usDate(signed))
		s.text(60, y+84, false, 11, "Printed name: Lola Oyelaran, MD")
		return s
	}
	s.text(60, 62, true, 15, []string{"PATIENT SIGNATURE FORM", "Ambulance Billing Authorization and Assignment of Benefits"}[n%2])
	y := s.rows(104, who...)
	y = s.para(y, "I ask that payment of my insurance benefits be made for the ambulance service I received. I assign those benefits to the ambulance company and allow it to release what is needed to decide the claim.")
	s.text(60, y+48, true, 11, "Patient Signature:")
	s.line(200, y+51, 350)
	s.ink(r, 212, y+46)
	s.text(380, y+48, true, 11, "Date:")
	s.text(415, y+48, false, 11, usDate(signed))
	return s
}

func (s *sheet) pdf() []byte {
	var b bytes.Buffer
	at := []int{}
	obj := func(body string) {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(at), body)
	}
	b.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R /F2 6 0 R >> >> >>")
	obj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", s.b.Len(), s.b.String()))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold >>")
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, n := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, x)
	return b.Bytes()
}

// scan prints the page and puts it on a scanner: a little crooked, a little
// grey, with specks. There is no text left in it, only a picture.
func scan(ctx context.Context, s *sheet, seed uint64) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "pdftoppm", "-r", "200", "-gray", "-png", "-singlefile", "-")
	cmd.Stdin = bytes.NewReader(s.pdf())
	raw, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("pdftoppm: %w", err)
	}
	in, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	r := rand.New(rand.NewPCG(seed, 9))
	b := in.Bounds()
	out := image.NewGray(b)
	turn := (r.Float64()*3 - 1.5) * math.Pi / 180
	sin, cos := math.Sincos(turn)
	cx, cy := float64(b.Dx())/2, float64(b.Dy())/2
	paper := 225 + r.IntN(25)
	for y := range b.Dy() {
		for x := range b.Dx() {
			dx, dy := float64(x)-cx, float64(y)-cy
			u, v := int(cx+dx*cos+dy*sin), int(cy-dx*sin+dy*cos)
			c := paper
			if u >= 0 && v >= 0 && u < b.Dx() && v < b.Dy() {
				g := color.GrayModel.Convert(in.At(u, v)).(color.Gray)
				c = 30 + int(g.Y)*(paper-30)/255
			}
			c += int(r.NormFloat64() * 7)
			if r.IntN(12000) == 0 {
				c = 60
			}
			out.SetGray(x, y, color.Gray{Y: uint8(max(0, min(255, c)))})
		}
	}
	var w bytes.Buffer
	err = png.Encode(&w, out)
	return w.Bytes(), err
}
