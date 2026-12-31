package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/packets/bundle"
	"loadedmile/packets/edi"
	"loadedmile/packets/paper"
)

// Request is one claim about which a payer wants papers.
type Request struct {
	RequestID string     `json:"request_id"`
	AgencyID  string     `json:"agency_id"`
	Ask       edi.Ask    `json:"ask"`
	FileName  string     `json:"file_name"`
	AddedBy   string     `json:"added_by"`
	AddedAt   time.Time  `json:"added_at"`
	ClosedAt  *time.Time `json:"closed_at"`
	ClosedBy  string     `json:"closed_by"`
	ClosedWhy string     `json:"closed_why"`
	State     string     `json:"state"` // open, made, answered, look or closed
	DaysLeft  *int       `json:"days_left"`
	CanWrite  bool       `json:"can_write"` // this payer's way of taking files is in the setup
	Files     []File     `json:"files"`
}

// File is one attachment file for one claim.
type File struct {
	AttachmentID string    `json:"attachment_id"`
	Number       int64     `json:"number"`
	AgencyID     string    `json:"agency_id"`
	RequestID    string    `json:"request_id"`
	PayerID      string    `json:"payer_id"`
	TripID       string    `json:"trip_id"`
	ClaimNumber  string    `json:"claim_number"`
	Papers       []Sent    `json:"papers"`
	Notes        []string  `json:"notes"`
	Size         int       `json:"size"`
	SHA256       string    `json:"sha256"`
	MadeBy       string    `json:"made_by"`
	MadeAt       time.Time `json:"made_at"`
	State        string    `json:"state"` // made, uploaded, arrived, look, refused or dropped
	News         []News    `json:"news"`
}

type Sent struct {
	Title   string `json:"title"`
	Date    string `json:"date"`
	Pages   int    `json:"pages"`
	SHA256  string `json:"sha256"`
	Control string `json:"control_number"` // for PWK06 of the claim. "" in an answer, which goes under the payer's own number
	Asked   string `json:"asked"`          // the code of the payer's question
}

type News struct {
	State  string    `json:"state"`
	Source string    `json:"source"`
	Words  string    `json:"words"`
	By     string    `json:"by"`
	At     time.Time `json:"at"`
}

// TakeRequests keeps what a payer asks for in a 277 file. The same file twice counts once.
func (d *Desk) TakeRequests(ctx context.Context, agency, by, name string, raw []byte) (found, fresh int, err error) {
	a := d.Set.agency(agency)
	if a == nil || strings.TrimSpace(by) == "" {
		return 0, 0, no(400, "missing", "Say which agency, and who adds the file.")
	}
	asks, err := edi.ReadAsks(raw)
	if err != nil {
		return 0, 0, no(400, "bad_file", "%s", sentence(err.Error()))
	}
	for _, x := range asks {
		if x.NPI != "" && x.NPI != a.NPI {
			return 0, 0, no(400, "other_agency", "The file asks agency number %s for claim %s. %s has %s. Nothing was added.", x.NPI, x.PayerClaim, a.Name, or(a.NPI, "none"))
		}
		if x.PayerClaim == "" {
			return 0, 0, no(400, "bad_file", "A claim in the file has no number to answer to. Nothing was added.")
		}
	}
	return len(asks), fresh, pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		for _, x := range asks {
			var due *string
			if x.Due != "" {
				due = &x.Due
			}
			same := sha256.Sum256(js(x))
			tag, err := tx.Exec(ctx, `INSERT INTO requests (request_id, agency_id, same, ask, due, file_name, added_by, added_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT (agency_id, same) DO NOTHING`,
				newID("ASK"), agency, hex.EncodeToString(same[:]), js(x), due, name, strings.TrimSpace(by), d.Now())
			if err != nil {
				return err
			}
			fresh += int(tag.RowsAffected())
		}
		return nil
	})
}

func sentence(s string) string { return strings.ToUpper(s[:1]) + strings.TrimSuffix(s[1:], ".") + "." }

// Requests lists what payers ask for: what is due first comes first. Without all, only what still needs a person.
func (d *Desk) Requests(ctx context.Context, agency string, all bool) ([]Request, error) {
	return d.requests(ctx, d.DB, agency, all)
}

// querier is the pool, or a transaction. Inside a transaction nothing may ask the pool for a second connection:
// a few people at the same moment would wait for each other for ever.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (d *Desk) requests(ctx context.Context, db querier, agency string, all bool) ([]Request, error) {
	a := d.Set.agency(agency)
	if a == nil {
		return nil, no(400, "no_agency", "There is no such agency.")
	}
	rows, err := db.Query(ctx, `SELECT request_id, agency_id, ask, file_name, added_by, added_at, closed_at, closed_by, closed_why FROM requests WHERE agency_id=$1 AND ($2 OR closed_at IS NULL) ORDER BY closed_at IS NOT NULL, due NULLS LAST, added_at, request_id`, agency, all)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x Request, err error) {
		return x, r.Scan(&x.RequestID, &x.AgencyID, &x.Ask, &x.FileName, &x.AddedBy, &x.AddedAt, &x.ClosedAt, &x.ClosedBy, &x.ClosedWhy)
	})
	if err != nil {
		return nil, err
	}
	files, err := d.files(ctx, db, agency, "request_id <> ''", "")
	if err != nil {
		return nil, err
	}
	of := map[string][]File{}
	for _, f := range files {
		of[f.RequestID] = append(of[f.RequestID], f)
	}
	today, _ := time.Parse(time.DateOnly, d.Now().In(a.zone).Format(time.DateOnly))
	out := []Request{}
	for _, x := range list {
		x.Files, x.State, x.CanWrite = of[x.RequestID], "open", a.payer(x.Ask.PayerID) != nil
		if x.Files == nil {
			x.Files = []File{}
		}
		for _, f := range x.Files {
			switch f.State {
			case "made", "look":
				x.State = f.State
			case "uploaded", "arrived":
				x.State = "answered"
			}
		}
		if x.ClosedAt != nil {
			x.State = "closed"
		}
		if due, err := time.Parse(time.DateOnly, x.Ask.Due); err == nil {
			n := int(due.Sub(today).Hours() / 24)
			x.DaysLeft = &n
		}
		if all || x.State != "answered" {
			out = append(out, x)
		}
	}
	return out, nil
}

func (d *Desk) request(ctx context.Context, db querier, agency, id string) (*Request, error) {
	list, err := d.requests(ctx, db, agency, true)
	if err != nil {
		return nil, err
	}
	for _, x := range list {
		if x.RequestID == id {
			return &x, nil
		}
	}
	return nil, no(404, "not_found", "There is no such request.")
}

// Close puts a request away without a file, because it was answered another way or needs no answer.
func (d *Desk) Close(ctx context.Context, agency, id, by, why string) error {
	if strings.TrimSpace(by) == "" || strings.TrimSpace(why) == "" {
		return no(400, "missing", "Say who closes this, and why.")
	}
	tag, err := d.DB.Exec(ctx, `UPDATE requests SET closed_at=$3, closed_by=$4, closed_why=$5 WHERE agency_id=$1 AND request_id=$2 AND closed_at IS NULL`, agency, id, d.Now(), by, why)
	if err == nil && tag.RowsAffected() == 0 {
		return no(404, "not_found", "There is no such open request.")
	}
	return err
}

// Attach is what a person wants in a file.
type Attach struct {
	CallerID string `json:"request_id"` // the caller's own number, so that pressing twice makes one file
	AgencyID string `json:"agency_id"`
	By       string `json:"by"`
	TripID   string `json:"trip_id"`
	Compared string `json:"compared"` // what a person found, when something does not fit
	// An answer to a request: one entry for each thing the payer asked for, in its order.
	Answers []Choice `json:"answers"`
	// Papers for a claim about which nobody asked yet.
	PayerID     string   `json:"payer_id"`
	ClaimNumber string   `json:"claim_number"`
	MemberID    string   `json:"member_id"`
	Kinds       []string `json:"kinds"`
}

// Choice says which papers answer one question of the payer, or why none does.
type Choice struct {
	Kinds []string `json:"kinds"`
	None  string   `json:"none"`
}

// MakeFile writes the file for one claim. ask is a request's number, or "" when nobody asked.
func (d *Desk) MakeFile(ctx context.Context, x Attach, ask string) (*File, error) {
	a := d.Set.agency(x.AgencyID)
	x.By, x.TripID, x.Compared = strings.TrimSpace(x.By), strings.TrimSpace(x.TripID), strings.TrimSpace(x.Compared)
	if a == nil || x.By == "" || x.CallerID == "" || x.TripID == "" {
		return nil, no(400, "missing", "Needed: request_id, agency_id, trip_id and who does it.")
	}
	if done, err := d.files(ctx, d.DB, x.AgencyID, "caller_id = $2", x.CallerID); err != nil {
		return nil, err
	} else if len(done) == 1 {
		if done[0].RequestID != ask || done[0].TripID != x.TripID {
			return nil, no(409, "used", "This request_id was used for another file.")
		}
		return &done[0], nil
	}
	out := edi.Attachment{ID: "LM" + newID("")[1:], At: d.Now().In(a.zone), Provider: a.provider(),
		Patient: edi.Person{MemberID: strings.TrimSpace(x.MemberID)}, ClaimNumber: strings.TrimSpace(x.ClaimNumber)}
	f := File{AttachmentID: out.ID, AgencyID: a.AgencyID, RequestID: ask, PayerID: x.PayerID, TripID: x.TripID, MadeBy: x.By, MadeAt: d.Now(), Papers: []Sent{}, Notes: []string{}}
	type item struct {
		kind string
		want *edi.Want
	}
	var items []item
	if ask != "" {
		q, err := d.request(ctx, d.DB, x.AgencyID, ask)
		if err != nil {
			return nil, err
		}
		if err := q.free(); err != nil {
			return nil, err
		}
		if len(x.Answers) != len(q.Ask.Wants) {
			return nil, no(400, "missing", "The payer asks for %d things. Say for each which papers answer it, or why none does.", len(q.Ask.Wants))
		}
		for i, c := range x.Answers {
			w := q.Ask.Wants[i]
			switch c.None = strings.TrimSpace(c.None); {
			case len(c.Kinds) == 0 && c.None == "":
				return nil, no(400, "missing", "Nothing is chosen for %q. Choose a paper, or say why there is none.", or(w.Name, w.Code))
			case c.None != "":
				f.Notes = append(f.Notes, fmt.Sprintf("Not sent for %s: %s", or(w.Name, "code "+w.Code), c.None))
			}
			for _, k := range c.Kinds {
				items = append(items, item{k, &w})
			}
		}
		out.Ask, out.From, out.To = &q.Ask, q.Ask.From, q.Ask.To
		out.Patient, out.ClaimNumber, f.PayerID = edi.Person{First: q.Ask.First, Last: q.Ask.Last, MemberID: q.Ask.MemberID}, or(q.Ask.ClaimNumber, out.ClaimNumber), q.Ask.PayerID
	} else {
		for _, k := range x.Kinds {
			items = append(items, item{k, nil})
		}
	}
	f.ClaimNumber = out.ClaimNumber
	p := a.payer(f.PayerID)
	switch {
	case p == nil:
		return nil, no(409, "payer_unknown", "The setup does not say how payer %s takes electronic papers. Send them by fax or mail.", or(f.PayerID, "(none)"))
	case len(items) == 0:
		return nil, no(400, "missing", "Choose at least one paper. If there is none to send, close the request and tell the payer.")
	case out.ClaimNumber == "":
		return nil, no(400, "missing", "Give our claim number, as it stands in the claim.")
	}
	out.Payer = *p

	doubts, err := d.whose(ctx, a, x.TripID, &out)
	if err != nil {
		return nil, err
	}
	var parts []bundle.Part
	for _, it := range items {
		if !slices.Contains(kinds, it.kind) {
			return nil, no(400, "bad_kind", "There is no paper called %q.", it.kind)
		}
		got, why, more, err := d.find(ctx, a, Promise{Kind: it.kind, TripID: x.TripID, DocumentID: x.TripID + "-" + it.kind})
		if err != nil {
			return nil, err
		}
		if got == nil {
			return nil, no(409, "not_there", "%s: %s", big(it.kind), why)
		}
		for _, q := range more {
			if s := big(it.kind) + ": " + q.Text; !slices.Contains(doubts, s) {
				doubts = append(doubts, s)
			}
		}
		code, name := edi.CodeFor(it.kind)
		if it.want != nil && it.want.Name != "" {
			code, name = it.want.Code, it.want.Name // the payer's own word for it
		}
		out.Papers = append(out.Papers, edi.Paper{Title: got.Title, Code: code, Name: name, Date: got.Date, Asked: it.want, PDF: got.PDF})
		parts = append(parts, got.Part)
	}
	if len(doubts) > 0 && x.Compared == "" {
		return nil, no(422, "compare", "Look at this first: %s", strings.Join(doubts, " "))
	}
	if len(doubts) > 0 {
		f.Notes = append(f.Notes, "Compared by "+x.By+": "+x.Compared+" ("+strings.Join(doubts, " ")+")")
	}
	if p.Together && len(parts) > 1 {
		about := []paper.Fact{{Name: "From", Value: a.Name}, {Name: "NPI", Value: a.NPI}, {Name: "Our claim number", Value: out.ClaimNumber}}
		pdf, _, pages, err := bundle.Bind(out.ID, "Papers for a claim", about, parts, d.Set.MadeUp, out.At)
		if err != nil {
			return nil, err
		}
		names := make([]string, len(parts))
		for i, x := range parts {
			names[i] = x.Title
		}
		code, name := edi.CodeFor("")
		out.Papers = []edi.Paper{{Title: strings.Join(names, ", "), Code: code, Name: name, Date: out.At.Format(time.DateOnly), Asked: out.Papers[0].Asked, PDF: pdf}}
		parts = []bundle.Part{{Title: out.Papers[0].Title, Date: out.Papers[0].Date, PDF: pdf, Pages: pages}}
	}
	for i := range out.Papers {
		s := Sent{Title: out.Papers[i].Title, Date: out.Papers[i].Date, Pages: parts[i].Pages, SHA256: bundle.Sum(parts[i].PDF)}
		if ask == "" {
			s.Control = fmt.Sprintf("%s%02d", out.ID, i+1)
			out.Papers[i].Control = s.Control
		} else {
			s.Asked = out.Papers[i].Asked.Code
		}
		f.Papers = append(f.Papers, s)
	}
	err = pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		// Two people who answer the same request at the same moment must not make two files.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "attach/"+x.AgencyID+"/"+or(ask, x.CallerID)); err != nil {
			return err
		}
		if ask != "" {
			q, err := d.request(ctx, tx, x.AgencyID, ask)
			if err == nil {
				err = q.free()
			}
			if err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, `SELECT nextval(pg_get_serial_sequence('attachments','number'))`).Scan(&f.Number); err != nil {
			return err
		}
		out.Number = f.Number
		raw, err := edi.Write(&out)
		if err != nil {
			return no(409, "cannot_write", "The file cannot be made: %s.", err)
		}
		f.Size, f.SHA256 = len(raw), bundle.Sum(raw)
		_, err = tx.Exec(ctx, `INSERT INTO attachments (attachment_id, number, agency_id, caller_id, request_id, payer_id, trip_id, claim_number, papers, notes, raw, sha256, made_by, made_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
			f.AttachmentID, f.Number, f.AgencyID, x.CallerID, f.RequestID, f.PayerID, f.TripID, f.ClaimNumber, js(f.Papers), js(f.Notes), raw, f.SHA256, f.MadeBy, f.MadeAt)
		return err
	})
	if err != nil {
		return nil, err
	}
	f.State, f.News = "made", []News{}
	return &f, nil
}

func big(kind string) string { return strings.ToUpper(kind[:1]) + words(kind[1:]) }

// free says whether a request may get a new file.
func (q *Request) free() error {
	switch q.State {
	case "closed":
		return no(409, "closed", "This request is closed.")
	case "made":
		return no(409, "already_there", "A file for this request is ready to upload. Drop it first if it is wrong.")
	case "answered", "look":
		return no(409, "already_there", "This request was answered already.")
	}
	return nil
}

// whose fills in who the patient is and when the trip was, and says what does not fit.
func (d *Desk) whose(ctx context.Context, a *Agency, trip string, out *edi.Attachment) (doubts []string, err error) {
	c, _, err := d.src.chart(ctx, a, trip)
	if err != nil {
		return nil, err
	}
	if c == nil {
		if out.Ask == nil || out.From == "" || out.Patient.Last == "" {
			return nil, no(409, "no_chart", "There is no chart for trip %s, so the patient and the day are not known.", trip)
		}
		return []string{fmt.Sprintf("There is no chart for trip %s to compare the patient and the day with.", trip)}, nil
	}
	asked := out.Patient
	if s := strings.TrimSpace(asked.First + " " + asked.Last); s != "" && otherPerson(s, c.Patient()) {
		doubts = append(doubts, fmt.Sprintf("The payer asks about %s. The chart is about %s.", s, or(c.Patient(), "nobody by name")))
	}
	if out.From == "" {
		out.From, out.To = c.ServiceDate, c.ServiceDate
	} else if c.ServiceDate < out.From || c.ServiceDate > out.To {
		doubts = append(doubts, fmt.Sprintf("The payer asks about %s. The trip was on %s.", out.From, c.ServiceDate))
	}
	if asked.Last == "" {
		out.Patient.First, out.Patient.Middle, out.Patient.Last = c.Str("patient", "first_name"), c.Str("patient", "middle_name"), c.Str("patient", "last_name")
	}
	out.Patient.Born = c.Str("patient", "birth_date")
	out.Patient.Sex = map[string]string{"9919001": "F", "9919003": "M"}[c.Code("patient", "sex")]
	return doubts, nil
}

const stateSQL = `coalesce((SELECT state FROM attachment_news n WHERE n.attachment_id=x.attachment_id ORDER BY state='refused' DESC, source='TA1' AND state='arrived', seq DESC LIMIT 1), 'made')`

func (d *Desk) files(ctx context.Context, db querier, agency, where, value string) ([]File, error) {
	args := []any{agency}
	if strings.Contains(where, "$2") {
		args = append(args, value)
	}
	rows, err := db.Query(ctx, `SELECT attachment_id, number, agency_id, request_id, payer_id, trip_id, claim_number, papers, notes, length(raw), sha256, made_by, made_at, `+stateSQL+`,
		coalesce((SELECT jsonb_agg(jsonb_build_object('state',state,'source',source,'words',words,'by',by,'at',at) ORDER BY seq) FROM attachment_news n WHERE n.attachment_id=x.attachment_id), '[]')
		FROM attachments x WHERE agency_id=$1 AND `+where+` ORDER BY number`, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (f File, err error) {
		return f, r.Scan(&f.AttachmentID, &f.Number, &f.AgencyID, &f.RequestID, &f.PayerID, &f.TripID, &f.ClaimNumber, &f.Papers, &f.Notes, &f.Size, &f.SHA256, &f.MadeBy, &f.MadeAt, &f.State, &f.News)
	})
	if out == nil {
		out = []File{}
	}
	return out, err
}

func (d *Desk) Files(ctx context.Context, agency, trip string) ([]File, error) {
	if trip == "" {
		return d.files(ctx, d.DB, agency, "number > (SELECT coalesce(max(number),0) - 500 FROM attachments)", "")
	}
	return d.files(ctx, d.DB, agency, "trip_id = $2", trip)
}

func (d *Desk) FileRaw(ctx context.Context, agency, id string) (raw []byte, err error) {
	err = d.DB.QueryRow(ctx, `SELECT raw FROM attachments WHERE agency_id=$1 AND attachment_id=$2`, agency, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "not_found", "There is no such file.")
	}
	return
}

// Tell keeps what a person says about a file: that they uploaded it, dropped it, or what the payer's website shows.
func (d *Desk) Tell(ctx context.Context, agency, id, by, state, words string) (*File, error) {
	by, words = strings.TrimSpace(by), strings.TrimSpace(words)
	if by == "" || !slices.Contains([]string{"uploaded", "arrived", "refused", "dropped"}, state) {
		return nil, no(400, "missing", "Say who tells this, and one of: uploaded, arrived, refused, dropped.")
	}
	if words == "" && state != "uploaded" {
		return nil, no(400, "missing", "Say how you know, or why.")
	}
	return d.tell(ctx, agency, id, News{State: state, Source: "person", Words: or(words, "Uploaded by hand."), By: by, At: d.Now()}, "person/"+state)
}

func (d *Desk) tell(ctx context.Context, agency, id string, n News, same string) (*File, error) {
	err := pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "file/"+id); err != nil {
			return err
		}
		var state, trip, payer, sum string
		var papers []Sent
		err := tx.QueryRow(ctx, `SELECT `+stateSQL+`, trip_id, payer_id, sha256, papers FROM attachments x WHERE agency_id=$1 AND attachment_id=$2`, agency, id).Scan(&state, &trip, &payer, &sum, &papers)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "not_found", "There is no such file.")
		} else if err != nil {
			return err
		}
		if n.Source == "person" {
			switch {
			case state == "dropped" || state == "refused":
				return no(409, "too_late", "This file is %s already.", state)
			case n.State == "dropped" && state != "made":
				return no(409, "too_late", "This file left already. It cannot be dropped.")
			case n.State == "uploaded" && state != "made":
				return no(409, "too_late", "This file was uploaded already.")
			case state == "made" && n.State != "uploaded" && n.State != "dropped":
				return no(409, "too_early", "This file was not uploaded yet.")
			}
		}
		tag, err := tx.Exec(ctx, `INSERT INTO attachment_news (attachment_id, state, source, words, by, at, same) VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (attachment_id, same) DO NOTHING`, id, n.State, n.Source, n.Words, n.By, n.At, same)
		if err != nil || tag.RowsAffected() == 0 || n.State == "dropped" {
			return err
		}
		// The papers left the house, also when a person forgot to say so and the payer's answer shows it.
		var list []string
		for _, x := range papers {
			list = append(list, x.Title+" of "+x.Date)
		}
		a := d.Set.agency(agency)
		if p := a.payer(payer); p != nil && p.OfficeAlly != "" {
			payer = p.OfficeAlly
		}
		_, err = tx.Exec(ctx, `INSERT INTO releases (agency_id, trip_id, letter_id, packet_id, payer_id, purpose, papers, sha256, at) VALUES ($1,$2,$3,$3,$4,'claim_attachment',$5,$6,$7) ON CONFLICT (packet_id, trip_id) DO NOTHING`, agency, trip, id, payer, list, sum, n.At)
		return err
	})
	if err != nil {
		return nil, err
	}
	list, err := d.files(ctx, d.DB, agency, "attachment_id = $2", id)
	if err != nil {
		return nil, err
	}
	return &list[0], nil
}

// Heard is one answer of a payer, and the file it belongs to.
type Heard struct {
	edi.Reply
	AttachmentID string `json:"attachment_id"` // "" when no file of this agency fits
}

// TakeReplies reads a payer's answers to our files (TA1, 999 or 824).
func (d *Desk) TakeReplies(ctx context.Context, agency, by string, raw []byte) ([]Heard, error) {
	if d.Set.agency(agency) == nil || strings.TrimSpace(by) == "" {
		return nil, no(400, "missing", "Say which agency, and who adds the file.")
	}
	list, err := edi.ReadReplies(raw)
	if err != nil {
		return nil, no(400, "bad_file", "%s", sentence(err.Error()))
	}
	out := []Heard{}
	for _, r := range list {
		h := Heard{Reply: r}
		// Both names must fit when both are there. A number alone could be another program's.
		err := d.DB.QueryRow(ctx, `SELECT attachment_id FROM attachments WHERE agency_id=$1 AND ($2=0 OR number=$2) AND ($3='' OR attachment_id=$3) AND ($2<>0 OR $3<>'')`, agency, r.Number, r.ID).Scan(&h.AttachmentID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if h.AttachmentID != "" {
			body, _ := json.Marshal(r)
			if _, err := d.tell(ctx, agency, h.AttachmentID, News{State: r.State, Source: r.Kind, Words: r.Words, By: by, At: d.Now()}, bundle.Sum(append(raw, body...))); err != nil {
				return nil, err
			}
		}
		out = append(out, h)
	}
	return out, nil
}
