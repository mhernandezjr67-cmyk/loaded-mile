package desk

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/packets/bundle"
	"loadedmile/packets/door"
	"loadedmile/packets/paper"
)

//go:embed schema.sql
var schema string

type Desk struct {
	DB   *pgxpool.Pool
	Set  *Setup
	Now  func() time.Time
	Door *door.Door // who gets in. Without one, everybody on this computer
	src  *source
}

func New(db *pgxpool.Pool, set *Setup, now func() time.Time) *Desk {
	return &Desk{DB: db, Set: set, Now: now, src: &source{set: set}}
}

// Open connects and keeps every query inside this part's own schema.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	c, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("DATABASE_URL cannot be read")
	}
	c.ConnConfig.RuntimeParams["search_path"] = "packets"
	return pgxpool.NewWithConfig(ctx, c)
}

func Migrate(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, "SELECT pg_advisory_xact_lock(727101);"+schema)
	return err
}

// No is an answer that says no. Code is stable and Text is for people.
type No struct {
	Status int
	Code   string
	Text   string
}

func (n *No) Error() string { return n.Text }

func no(status int, code, format string, a ...any) error {
	return &No{status, code, fmt.Sprintf(format, a...)}
}

func newID(kind string) string { return kind + "-" + rand.Text()[:12] }

// Letter is a letter as the billing program hands it to the gateway.
type Letter struct {
	LetterID    string `json:"letter_id"`
	Kind        string `json:"kind"`
	AgencyID    string `json:"agency_id"`
	NPI         string `json:"npi"`
	ClaimNumber string `json:"claim_number"`
	PayerID     string `json:"office_ally_payer_id"`
	PayerClaim  string `json:"payer_claim_number,omitempty"`
	AmountCents int64  `json:"amount_cents"`
	Text        string `json:"text"`
}

// Doubt is something a person has to look at. ID changes when the paper changes, so an old answer never covers a new paper.
type Doubt struct {
	ID    string `json:"doubt_id"`
	Kind  string `json:"kind"`
	Trip  string `json:"trip_id"`
	Text  string `json:"text"`
	Quote string `json:"quote,omitempty"`
}

// Lack is a paper that a letter promises and nobody has.
type Lack struct {
	Kind      string `json:"kind"`
	Date      string `json:"date"`
	TripID    string `json:"trip_id"`
	Reference string `json:"reference"`
	Why       string `json:"why"`
}

type Packet struct {
	PacketID string        `json:"packet_id"`
	AgencyID string        `json:"agency_id"`
	LetterID string        `json:"letter_id"`
	Status   string        `json:"status"` // waiting, ready, or nothing when the letter promises no papers
	Letter   Letter        `json:"letter"`
	Missing  []Lack        `json:"missing"`
	Doubts   []Doubt       `json:"doubts"`
	Items    []bundle.Item `json:"items"`
	Pages    int           `json:"pages"`
	SHA256   string        `json:"sha256"`
	AskedAt  time.Time     `json:"asked_at"`
	MadeAt   *time.Time    `json:"made_at"`
}

const packetCols = `packet_id, agency_id, letter_id, status, letter, missing, doubts, items, pages, sha256, asked_at, made_at`

func scanPacket(r pgx.CollectableRow) (p Packet, err error) {
	return p, r.Scan(&p.PacketID, &p.AgencyID, &p.LetterID, &p.Status, &p.Letter, &p.Missing, &p.Doubts, &p.Items, &p.Pages, &p.SHA256, &p.AskedAt, &p.MadeAt)
}

// Get reads one packet, with its PDF when it is ready.
func (d *Desk) Get(ctx context.Context, agency, letter string) (*Packet, []byte, error) {
	rows, err := d.DB.Query(ctx, `SELECT `+packetCols+` FROM packets WHERE agency_id=$1 AND letter_id=$2`, agency, letter)
	if err != nil {
		return nil, nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, scanPacket)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, no(404, "not_found", "Nobody has asked for papers for this letter.")
	} else if err != nil {
		return nil, nil, err
	}
	var pdf []byte
	err = d.DB.QueryRow(ctx, `SELECT coalesce(pdf,'') FROM packets WHERE agency_id=$1 AND letter_id=$2`, agency, letter).Scan(&pdf)
	return &p, pdf, err
}

func (d *Desk) List(ctx context.Context, agency, status string) ([]Packet, error) {
	rows, err := d.DB.Query(ctx, `SELECT `+packetCols+` FROM packets WHERE agency_id=$1 AND ($2='' OR status=$2) ORDER BY asked_at DESC, letter_id LIMIT 200`, agency, status)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, scanPacket)
	if out == nil {
		out = []Packet{}
	}
	return out, err
}

type part struct {
	bundle.Part
	trip, kind string
}

// Enclose gives the papers a letter promises, or says what is still needed. Asking again is always safe:
// a finished packet stays as it is, byte for byte.
func (d *Desk) Enclose(ctx context.Context, l Letter) (*Packet, []byte, error) {
	a := d.Set.agency(l.AgencyID)
	if l.LetterID == "" || a == nil {
		return nil, nil, no(400, "missing", "A letter needs a letter_id and an agency we know.")
	}
	old, pdf, err := d.Get(ctx, l.AgencyID, l.LetterID)
	var n *No
	switch {
	case errors.As(err, &n):
		old = &Packet{PacketID: newID("PK"), AskedAt: d.Now()}
	case err != nil:
		return nil, nil, err
	case !reflect.DeepEqual(old.Letter, l):
		return nil, nil, no(409, "letter_changed", "Letter %s was here before with other words.", l.LetterID)
	case old.Status != "waiting":
		return old, pdf, nil
	}
	p := &Packet{PacketID: old.PacketID, AgencyID: l.AgencyID, LetterID: l.LetterID, Letter: l, Status: "waiting", Missing: []Lack{}, Doubts: []Doubt{}, Items: []bundle.Item{}, AskedAt: old.AskedAt}
	parts, err := d.gather(ctx, a, p)
	if err != nil {
		return nil, nil, err
	}
	now := d.Now()
	switch {
	case len(p.Missing)+len(p.Doubts) > 0:
		pdf = nil
	case len(parts) == 0:
		p.Status, pdf = "nothing", nil
	default:
		about := []paper.Fact{{Name: "From", Value: a.Name}, {Name: "NPI", Value: a.NPI}, {Name: "Letter", Value: l.LetterID}, {Name: "Our claim number", Value: l.ClaimNumber}, {Name: "Your claim number", Value: l.PayerClaim}, {Name: "Put together on", Value: now.In(a.zone).Format(time.DateOnly)}}
		about = slices.DeleteFunc(about, func(f paper.Fact) bool { return f.Value == "" })
		list := make([]bundle.Part, len(parts))
		for i := range parts {
			list[i] = parts[i].Part
		}
		if pdf, p.Items, p.Pages, err = bundle.Bind(p.PacketID, "Enclosed papers", about, list, d.Set.MadeUp, now); err != nil {
			return nil, nil, err
		}
		p.Status, p.SHA256, p.MadeAt = "ready", bundle.Sum(pdf), &now
	}
	err = pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		// Two that ask at the same moment must get the same papers.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, l.AgencyID+"/"+l.LetterID); err != nil {
			return err
		}
		var was string
		if err := tx.QueryRow(ctx, `SELECT status FROM packets WHERE agency_id=$1 AND letter_id=$2`, l.AgencyID, l.LetterID).Scan(&was); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if was != "" && was != "waiting" {
			return errRace
		}
		if _, err := tx.Exec(ctx, `INSERT INTO packets (agency_id, letter_id, packet_id, letter, status, missing, doubts, items, pdf, pages, sha256, asked_at, made_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
			ON CONFLICT (agency_id, letter_id) DO UPDATE SET packet_id=excluded.packet_id, status=excluded.status, missing=excluded.missing, doubts=excluded.doubts, items=excluded.items, pdf=excluded.pdf, pages=excluded.pages, sha256=excluded.sha256, made_at=excluded.made_at`,
			p.AgencyID, p.LetterID, p.PacketID, js(p.Letter), p.Status, js(p.Missing), js(p.Doubts), js(p.Items), pdf, p.Pages, p.SHA256, p.AskedAt, p.MadeAt); err != nil {
			return err
		}
		if p.Status != "ready" {
			return nil
		}
		trips := map[string][]string{}
		for _, x := range parts {
			trips[x.trip] = append(trips[x.trip], x.Title+" of "+x.Date)
		}
		for trip, papers := range trips {
			if _, err := tx.Exec(ctx, `INSERT INTO releases (agency_id, trip_id, letter_id, packet_id, payer_id, purpose, papers, sha256, at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, p.AgencyID, trip, p.LetterID, p.PacketID, l.PayerID, l.Kind, papers, p.SHA256, now); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, errRace) {
		return d.Get(ctx, l.AgencyID, l.LetterID)
	}
	return p, pdf, err
}

var errRace = errors.New("somebody else finished it")

func js(v any) []byte { raw, _ := json.Marshal(v); return raw }

func words(kind string) string { return strings.ReplaceAll(kind, "_", " ") }

type decision struct {
	Action, Subject, Trip string
	Kinds                 []string
}

// gather finds every paper that the letter promises.
func (d *Desk) gather(ctx context.Context, a *Agency, p *Packet) ([]part, error) {
	rows, err := d.DB.Query(ctx, `SELECT action, subject, trip_id, kinds FROM decisions WHERE agency_id=$1 AND letter_id=$2 ORDER BY decision_id`, p.AgencyID, p.LetterID)
	if err != nil {
		return nil, err
	}
	said, err := pgx.CollectRows(rows, pgx.RowToStructByPos[decision])
	if err != nil {
		return nil, err
	}
	list, vague := Promises(p.Letter.Text)
	compared := map[string]bool{}
	for _, x := range said {
		switch x.Action {
		case "compared":
			compared[x.Subject] = true
		case "choose":
			vague = false
			for _, k := range x.Kinds {
				if !slices.ContainsFunc(list, func(y Promise) bool { return y.Kind == k && y.TripID == x.Trip }) {
					list = append(list, Promise{Kind: k, TripID: x.Trip, DocumentID: x.Trip + "-" + k})
				}
			}
		}
	}
	if vague {
		p.Missing = append(p.Missing, Lack{Why: "The letter speaks of papers that are with it, and does not say which. Choose them."})
		return nil, nil
	}
	var out []part
	for _, x := range list {
		got, why, doubts, err := d.find(ctx, a, x)
		if err != nil {
			return nil, err
		}
		if m := names.FindStringSubmatch(p.Letter.Text); got != nil && got.who != nil && m != nil && otherPerson(m[1], *got.who) {
			doubts = append(doubts, Doubt{Text: fmt.Sprintf("The letter is about %s, and this paper names %s. Make sure it is the same person.", m[1], or(*got.who, "nobody"))})
		}
		if got == nil {
			p.Missing = append(p.Missing, Lack{Kind: x.Kind, Date: x.Date, TripID: x.TripID, Reference: x.DocumentID, Why: why})
			continue
		}
		for _, q := range doubts {
			q.Kind, q.Trip = x.Kind, x.TripID
			q.ID = bundle.Sum([]byte(x.DocumentID + "|" + got.key + "|" + q.Text + "|" + q.Quote))[:16]
			if !compared[q.ID] {
				p.Doubts = append(p.Doubts, q)
			}
		}
		out = append(out, got.part)
	}
	return out, nil
}

type found struct {
	part
	key string  // changes when the paper changes
	who *string // the patient on it, when the program can read that
}

// find gets one paper: printed from the crew's or the dispatcher's own record, or added by a person.
func (d *Desk) find(ctx context.Context, a *Agency, x Promise) (*found, string, []Doubt, error) {
	why := "Nobody has added it yet."
	if slices.Contains(Printable, x.Kind) && x.TripID != "" {
		pr, reason, err := d.src.print(ctx, a, x.TripID, x.Kind)
		if err != nil {
			return nil, "", nil, err
		}
		if pr != nil {
			var doubts []Doubt
			for _, s := range pr.Doubts {
				doubts = append(doubts, Doubt{Text: s})
			}
			if x.Date != "" && x.Date != pr.Date && x.Kind != "signature" {
				doubts = append(doubts, Doubt{Text: fmt.Sprintf("The letter says the paper is of %s. The paper says %s.", x.Date, pr.Date)})
			}
			for _, q := range x.Quotes {
				if s := d.quoted(ctx, a, x, pr.Text, q); s != "" {
					doubts = append(doubts, Doubt{Text: s, Quote: q})
				}
			}
			where := "The crew's chart"
			if x.Kind == "dispatch_record" {
				where = "The dispatch system"
			}
			return &found{part{bundle.Part{Title: pr.Title, Date: pr.Date, Source: where, PDF: pr.PDF, Pages: pr.Pages}, x.TripID, x.Kind}, bundle.Sum(pr.PDF), &pr.Who}, "", doubts, nil
		}
		if doc, pdf, err := d.added(ctx, a, x); err != nil || doc != nil {
			return doc.found(pdf, x), "", doc.doubts(x), err
		}
		return nil, strings.ToUpper(reason[:1]) + reason[1:] + ".", nil, nil
	}
	doc, pdf, err := d.added(ctx, a, x)
	if err != nil || doc != nil {
		return doc.found(pdf, x), "", doc.doubts(x), err
	}
	return nil, why, nil, nil
}

// The billing program sums up a dispatch record in one of two sentences. They are checked against the record itself.
func (d *Desk) quoted(ctx context.Context, a *Agency, x Promise, text, quote string) string {
	if strings.Contains(flat(text), flat(quote)) {
		return ""
	}
	if x.Kind == "dispatch_record" {
		if c, err := d.src.call(ctx, a, x.TripID); err == nil && c != nil {
			switch {
			case quote == "The call was answered at once as an emergency." && c.Trip.Priority == "emergency", quote == "The ride was booked ahead." && c.Trip.Priority == "scheduled":
				return ""
			}
		}
	}
	return "The letter quotes words that are not on the paper. Read both. If the letter is wrong, do not send it."
}

// Doc is a paper that a person added.
type Doc struct {
	DocumentID string     `json:"document_id"`
	AgencyID   string     `json:"agency_id"`
	TripID     string     `json:"trip_id"`
	Kind       string     `json:"kind"`
	Reference  string     `json:"reference"`
	Title      string     `json:"title"`
	Date       string     `json:"date"`
	Signer     string     `json:"signer"`
	FileName   string     `json:"file_name"`
	Pages      int        `json:"pages"`
	SHA256     string     `json:"sha256"`
	AddedBy    string     `json:"added_by"`
	AddedAt    time.Time  `json:"added_at"`
	RemovedAt  *time.Time `json:"removed_at"`
	RemovedBy  string     `json:"removed_by"`
	RemovedWhy string     `json:"removed_why"`
}

const docCols = `document_id, agency_id, trip_id, kind, reference, title, date::text, signer, file_name, pages, sha256, added_by, added_at, removed_at, removed_by, removed_why`

func (d *Desk) added(ctx context.Context, a *Agency, x Promise) (*Doc, []byte, error) {
	rows, err := d.DB.Query(ctx, `SELECT `+docCols+` FROM documents WHERE agency_id=$1 AND kind=$2 AND removed_at IS NULL AND (($3 <> '' AND trip_id=$3) OR ($3 = '' AND trip_id='' AND reference=$4)) ORDER BY added_at DESC, document_id LIMIT 1`, a.AgencyID, x.Kind, x.TripID, x.DocumentID)
	if err != nil {
		return nil, nil, err
	}
	doc, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Doc])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}
	var pdf []byte
	err = d.DB.QueryRow(ctx, `SELECT pdf FROM documents WHERE document_id=$1`, doc.DocumentID).Scan(&pdf)
	return &doc, pdf, err
}

func (doc *Doc) found(pdf []byte, x Promise) *found {
	if doc == nil {
		return nil
	}
	return &found{part{bundle.Part{Title: doc.Title, Date: doc.Date, Source: "Added by " + doc.AddedBy + " on " + doc.AddedAt.Format(time.DateOnly), PDF: pdf, Pages: doc.Pages}, x.TripID, x.Kind}, doc.SHA256, nil}
}

// doubts compares what the letter says about a paper with what the person who added it read on it.
func (doc *Doc) doubts(x Promise) (out []Doubt) {
	if doc == nil {
		return nil
	}
	if x.Date != "" && x.Date != doc.Date {
		out = append(out, Doubt{Text: fmt.Sprintf("The letter says the paper is of %s. The person who added it read %s on it.", x.Date, doc.Date)})
	}
	for _, q := range x.Quotes {
		// "<signer> certified that other transport was unsafe." is how the billing program sums up a certification.
		if name, ok := strings.CutSuffix(q, " certified that other transport was unsafe."); ok && x.Kind == "physician_certification" && doc.Signer != "" && strings.EqualFold(flat(name), flat(doc.Signer)) {
			continue
		}
		if x.Kind == "authorization_not_needed" || x.Kind == "contract" { // a rule or a sum of the billing program, not words of the paper
			continue
		}
		out = append(out, Doubt{Text: "Compare these words of the letter with the paper.", Quote: q})
	}
	return
}

var kinds = []string{"run_report", "signature", "mileage_record", "dispatch_record", "physician_certification", "certification_attempts", "prior_authorization", "authorization_not_needed", "filing_acceptance", "eligibility", "contract", "abn", "denial", "facility_records", "crew_certificates", "vehicle_license", "other"}

// Kinds are the papers a letter can promise.
func Kinds() []string { return kinds }

// Add keeps a paper. The person says what they read on it.
func (d *Desk) Add(ctx context.Context, doc Doc, raw []byte) (*Doc, error) {
	doc.AddedBy, doc.Title, doc.Signer = strings.TrimSpace(doc.AddedBy), strings.TrimSpace(doc.Title), strings.TrimSpace(doc.Signer)
	if d.Set.agency(doc.AgencyID) == nil {
		return nil, no(400, "no_agency", "There is no such agency.")
	}
	if !slices.Contains(kinds, doc.Kind) {
		return nil, no(400, "bad_kind", "The kind is one of: %s.", strings.Join(kinds, ", "))
	}
	if doc.AddedBy == "" {
		return nil, no(400, "missing", "Say who adds the paper.")
	}
	if doc.TripID == "" && doc.Reference == "" {
		return nil, no(400, "missing", "Say which trip the paper belongs to, or the number the letter uses for it.")
	}
	if _, err := time.Parse(time.DateOnly, doc.Date); err != nil {
		return nil, no(400, "bad_date", "Give the date that stands on the paper, as YYYY-MM-DD.")
	}
	if doc.Kind == "physician_certification" && doc.Signer == "" {
		return nil, no(400, "missing", "Say who signed the certification, as it stands on the paper.")
	}
	if doc.Title == "" {
		doc.Title = strings.ToUpper(doc.Kind[:1]) + words(doc.Kind[1:])
	}
	pdf, pages, err := bundle.ToPDF(raw)
	if err != nil {
		return nil, no(400, "bad_file", "%s", strings.ToUpper(err.Error()[:1])+err.Error()[1:]+".")
	}
	doc.DocumentID, doc.Pages, doc.SHA256, doc.AddedAt = newID("DOC"), pages, bundle.Sum(raw), d.Now()
	return &doc, pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		var same string
		err := tx.QueryRow(ctx, `SELECT document_id FROM documents WHERE agency_id=$1 AND trip_id=$2 AND kind=$3 AND sha256=$4 AND removed_at IS NULL LIMIT 1`, doc.AgencyID, doc.TripID, doc.Kind, doc.SHA256).Scan(&same)
		if err == nil {
			return no(409, "already_there", "The same file is already there (%s).", same)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO documents (document_id, agency_id, trip_id, kind, reference, title, date, signer, file_name, pdf, pages, sha256, added_by, added_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
			doc.DocumentID, doc.AgencyID, doc.TripID, doc.Kind, doc.Reference, doc.Title, doc.Date, doc.Signer, doc.FileName, pdf, doc.Pages, doc.SHA256, doc.AddedBy, doc.AddedAt)
		return err
	})
}

func (d *Desk) Docs(ctx context.Context, agency, trip string) ([]Doc, error) {
	rows, err := d.DB.Query(ctx, `SELECT `+docCols+` FROM documents WHERE agency_id=$1 AND ($2='' OR trip_id=$2) ORDER BY added_at DESC, document_id LIMIT 500`, agency, trip)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Doc])
	if out == nil {
		out = []Doc{}
	}
	return out, err
}

func (d *Desk) DocFile(ctx context.Context, agency, id string) (pdf []byte, err error) {
	err = d.DB.QueryRow(ctx, `SELECT pdf FROM documents WHERE agency_id=$1 AND document_id=$2`, agency, id).Scan(&pdf)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "not_found", "There is no such paper.")
	}
	return
}

// Remove takes a paper out. It stays stored with the reason.
func (d *Desk) Remove(ctx context.Context, agency, id, by, why string) error {
	if strings.TrimSpace(by) == "" || strings.TrimSpace(why) == "" {
		return no(400, "missing", "Say who takes the paper out, and why.")
	}
	tag, err := d.DB.Exec(ctx, `UPDATE documents SET removed_at=$3, removed_by=$4, removed_why=$5 WHERE agency_id=$1 AND document_id=$2 AND removed_at IS NULL`, agency, id, d.Now(), by, why)
	if err == nil && tag.RowsAffected() == 0 {
		return no(404, "not_found", "There is no such paper.")
	}
	return err
}

// Decide keeps a person's word about a letter, and tries again to bind it.
func (d *Desk) Decide(ctx context.Context, agency, letter, by, action, subject, trip string, want []string, note string) (*Packet, error) {
	by, note = strings.TrimSpace(by), strings.TrimSpace(note)
	if by == "" || note == "" {
		return nil, no(400, "missing", "Say who decides this, and what you looked at.")
	}
	p, _, err := d.Get(ctx, agency, letter)
	if err != nil {
		return nil, err
	}
	if p.Status != "waiting" {
		return nil, no(409, "not_waiting", "This letter does not wait for anything.")
	}
	switch action {
	case "compared":
		if !slices.ContainsFunc(p.Doubts, func(q Doubt) bool { return q.ID == subject }) {
			return nil, no(409, "changed", "This has changed since you opened it. Look again.")
		}
	case "choose":
		if trip == "" || len(want) == 0 {
			return nil, no(400, "missing", "Choose a trip and at least one paper.")
		}
		for _, k := range want {
			if !slices.Contains(kinds, k) {
				return nil, no(400, "bad_kind", "There is no paper called %q.", k)
			}
		}
	default:
		return nil, no(400, "bad_action", "The action is compared or choose.")
	}
	if want == nil {
		want = []string{}
	}
	if _, err := d.DB.Exec(ctx, `INSERT INTO decisions (agency_id, letter_id, action, subject, trip_id, kinds, by, at, note) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, agency, letter, action, subject, trip, want, by, d.Now(), note); err != nil {
		return nil, err
	}
	p, _, err = d.Enclose(ctx, p.Letter)
	return p, err
}

// Release is one line of what was handed over for sending.
type Release struct {
	Seq      int64     `json:"seq"`
	AgencyID string    `json:"agency_id"`
	TripID   string    `json:"trip_id"`
	LetterID string    `json:"letter_id"`
	PacketID string    `json:"packet_id"`
	PayerID  string    `json:"office_ally_payer_id"`
	Purpose  string    `json:"purpose"`
	Papers   []string  `json:"papers"`
	SHA256   string    `json:"sha256"`
	At       time.Time `json:"at"`
}

func (d *Desk) Releases(ctx context.Context, agency, trip string, after int64) ([]Release, error) {
	rows, err := d.DB.Query(ctx, `SELECT seq, agency_id, trip_id, letter_id, packet_id, payer_id, purpose, papers, sha256, at FROM releases WHERE agency_id=$1 AND ($2='' OR trip_id=$2) AND seq>$3 ORDER BY seq LIMIT 1000`, agency, trip, after)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Release])
	if out == nil {
		out = []Release{}
	}
	return out, err
}

// Answer writes a letter that sends records, in the same words the billing program uses, and gives it to the gateway.
type Answer struct {
	RequestID   string   `json:"request_id"` // the caller's own number, so that pressing twice sends once
	AgencyID    string   `json:"agency_id"`
	By          string   `json:"by"`
	TripID      string   `json:"trip_id"`
	PayerID     string   `json:"office_ally_payer_id"`
	ClaimNumber string   `json:"claim_number"`
	PayerClaim  string   `json:"payer_claim_number"`
	Kinds       []string `json:"kinds"`
	Words       string   `json:"words"`
}

func (d *Desk) Send(ctx context.Context, x Answer) (string, error) {
	a := d.Set.agency(x.AgencyID)
	switch {
	case a == nil || x.RequestID == "" || x.TripID == "" || x.PayerID == "" || len(x.Kinds) == 0:
		return "", no(400, "missing", "Needed: request_id, agency_id, trip_id, office_ally_payer_id and kinds.")
	case strings.TrimSpace(x.By) == "":
		return "", no(400, "missing", "Say who sends the records.")
	case d.Set.Gateway == "":
		return "", no(503, "not_connected", "The gateway is not connected, so nothing can be sent.")
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(x.Words))
	if b.Len() == 0 {
		b.WriteString("You asked for the records of this trip.")
	}
	b.WriteString("\n\nEnclosed:\n")
	for _, k := range x.Kinds {
		if !slices.Contains(kinds, k) {
			return "", no(400, "bad_kind", "There is no paper called %q.", k)
		}
		got, why, _, err := d.find(ctx, a, Promise{Kind: k, TripID: x.TripID, DocumentID: x.TripID + "-" + k})
		if err != nil {
			return "", err
		}
		if got == nil {
			return "", no(409, "not_there", "%s: %s", strings.ToUpper(k[:1])+words(k[1:]), why)
		}
		fmt.Fprintf(&b, "- %s of %s (%s-%s-1)\n", strings.ToUpper(k[:1])+words(k[1:]), got.Date, x.TripID, k)
	}
	l := Letter{LetterID: "records-" + x.RequestID, Kind: "records", AgencyID: x.AgencyID, NPI: a.NPI, ClaimNumber: or(x.ClaimNumber, x.TripID), PayerID: x.PayerID, PayerClaim: x.PayerClaim, Text: b.String()}
	raw, code, err := fetch(ctx, "POST", strings.TrimSuffix(d.Set.Gateway, "/")+"/letters", "program:"+d.Set.GatewayKey, l)
	if err != nil {
		return "", err
	}
	if code != 200 {
		var out struct{ Message string }
		json.Unmarshal(raw, &out)
		return "", no(code, "gateway_refused", "The gateway did not take the letter: %s", or(out.Message, fmt.Sprint(code)))
	}
	return l.LetterID, nil
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Print gives one printed paper.
func (d *Desk) Print(ctx context.Context, agency, trip, kind string) ([]byte, error) {
	a := d.Set.agency(agency)
	if a == nil || trip == "" || !slices.Contains(Printable, kind) {
		return nil, no(400, "missing", "Give an agency_id, a trip_id and one of: %s.", strings.Join(Printable, ", "))
	}
	p, why, err := d.src.print(ctx, a, trip, kind)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, no(409, "not_there", "%s.", strings.ToUpper(why[:1])+why[1:])
	}
	return p.PDF, nil
}
