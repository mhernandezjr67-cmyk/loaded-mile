package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/gateway/letter"
)

// Letter is what the billing program hands over. The same letter_id is one letter, however often it comes.
type Letter struct {
	LetterID    string `json:"letter_id"`
	Kind        string `json:"kind"` // appeal, records, question, refund, paper_request or bank_question
	AgencyID    string `json:"agency_id"`
	NPI         string `json:"npi"`
	ClaimNumber string `json:"claim_number"`
	PayerID     string `json:"office_ally_payer_id"`
	PayerClaim  string `json:"payer_claim_number,omitempty"`
	AmountCents int64  `json:"amount_cents"`
	Text        string `json:"text"`
}

var subjects = map[string]string{"appeal": "Appeal of a claim decision", "records": "Records you asked for", "question": "Question about a claim", "refund": "Refund of an overpayment", "paper_request": "Request for a signed document", "bank_question": "Question about a payment"}

const faxTries = 4

// TakeLetter keeps a letter and answers at once. Sending happens after that, so a busy fax line never holds up billing.
func (h *Hub) TakeLetter(ctx context.Context, l Letter) error {
	if l.LetterID == "" || h.Set.agency(l.AgencyID) == nil {
		return no(400, "missing", "A letter needs a letter_id and an agency we know.")
	}
	if subjects[l.Kind] == "" {
		return no(400, "unknown_kind", "There is no kind of letter called %q.", l.Kind)
	}
	if strings.TrimSpace(l.Text) == "" {
		return no(400, "empty", "The letter has no text.")
	}
	raw, _ := json.Marshal(l)
	return h.tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO letters (letter_id, agency_id, kind, body, received_at, since, status, next_at) VALUES ($1,$2,$3,$4,$5,$5,'waiting',$5) ON CONFLICT DO NOTHING`, l.LetterID, l.AgencyID, l.Kind, raw, h.Now())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return h.note(ctx, tx, l.LetterID, "the billing program", "handed over")
		}
		var had []byte
		if err := tx.QueryRow(ctx, `SELECT body FROM letters WHERE letter_id=$1`, l.LetterID).Scan(&had); err != nil {
			return err
		}
		var old Letter
		if err := json.Unmarshal(had, &old); err != nil {
			return err
		}
		if !reflect.DeepEqual(old, l) {
			return no(409, "letter_changed", "Letter %s was handed over before with other words. Give the new one a number of its own.", l.LetterID)
		}
		return nil
	})
}

func (h *Hub) note(ctx context.Context, tx pgx.Tx, id, by, what string) error {
	_, err := tx.Exec(ctx, `INSERT INTO letter_history (letter_id, at, by, what) VALUES ($1,$2,$3,$4)`, id, h.Now(), by, what)
	return err
}

type row struct {
	ID, Agency, Status, Channel, SentTo, Ref string
	Body, Doc, Enclosure                     []byte
	Enclosed                                 []string
	Pages, Tries, Round                      int
}

// deliver moves every letter that is due by one step.
func (h *Hub) deliver(ctx context.Context) (did int, err error) {
	if h.Quiet || h.Set.Carrier == "" {
		return 0, nil
	}
	for range 500 {
		var r row
		now := h.Now()
		err := h.DB.QueryRow(ctx, `UPDATE letters SET next_at=$2 WHERE letter_id = (SELECT letter_id FROM letters WHERE next_at <= $1 ORDER BY next_at, letter_id LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING letter_id, agency_id, status, channel, sent_to, carrier_ref, body, coalesce(document,''), enclosure, enclosed, pages, tries, round`, now, now.Add(5*time.Minute)).
			Scan(&r.ID, &r.Agency, &r.Status, &r.Channel, &r.SentTo, &r.Ref, &r.Body, &r.Doc, &r.Enclosure, &r.Enclosed, &r.Pages, &r.Tries, &r.Round)
		if errors.Is(err, pgx.ErrNoRows) {
			return did, nil
		} else if err != nil {
			return did, err
		}
		if r.Status == "sent" {
			err = h.look(ctx, r)
		} else {
			err = h.send(ctx, r)
		}
		if err != nil {
			return did, fmt.Errorf("letter %s: %w", r.ID, err)
		}
		did++
	}
	return did, nil
}

// set changes a letter only when it is still as it was read: a person may have sent it elsewhere in the meantime.
func (h *Hub) set(ctx context.Context, r row, by, what, sql string, args ...any) error {
	return h.tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE letters SET `+sql+` WHERE letter_id=$1 AND round=$2 AND status=$3`, append([]any{r.ID, r.Round, r.Status}, args...)...)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return h.note(ctx, tx, r.ID, by, what)
	})
}

func (h *Hub) toPerson(ctx context.Context, r row, why string) error {
	return h.tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE letters SET status='needs_person', next_at=NULL, why=$4 WHERE letter_id=$1 AND round=$2 AND status=$3`, r.ID, r.Round, r.Status, why)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if err := h.note(ctx, tx, r.ID, "the program", why); err != nil {
			return err
		}
		return h.ask(ctx, tx, r.Agency, "letter", "letter:"+r.ID, why)
	})
}

// late tells a person about letters that hang. The program keeps trying meanwhile.
func (h *Hub) late(ctx context.Context) error {
	if h.Quiet || h.Set.Carrier == "" {
		return nil
	}
	rows, err := h.DB.Query(ctx, `SELECT letter_id, agency_id, channel, since FROM letters l WHERE status IN ('waiting','sent') AND since < CASE channel WHEN 'mail' THEN $1::timestamptz ELSE $2::timestamptz END
		AND NOT EXISTS (SELECT 1 FROM questions q WHERE q.agency_id=l.agency_id AND q.kind='letter' AND q.subject='letter:'||l.letter_id AND q.closed_at IS NULL)`, h.Now().Add(-21*24*time.Hour), h.Now().Add(-24*time.Hour))
	if err != nil {
		return err
	}
	type slow struct {
		ID, Agency, Channel string
		Since               time.Time
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[slow])
	if err != nil {
		return err
	}
	return h.tx(ctx, func(tx pgx.Tx) error {
		for _, l := range list {
			if err := h.ask(ctx, tx, l.Agency, "letter", "letter:"+l.ID, fmt.Sprintf("Letter %s has been under way by %s since %s, and nobody can say that it arrived. The program keeps trying. Call the receiver, or send it another way.", l.ID, or(l.Channel, "fax or mail"), l.Since.Format(time.DateOnly))); err != nil {
				return err
			}
		}
		return nil
	})
}

func (h *Hub) send(ctx context.Context, r row) error {
	var l Letter
	if err := json.Unmarshal(r.Body, &l); err != nil {
		return err
	}
	ag := h.Set.agency(r.Agency)
	if ag == nil {
		return h.toPerson(ctx, r, "The agency of this letter is no longer in the setup.")
	}
	if len(r.Doc) == 0 { // find the way, get the papers, and print the letter
		name, reach, why := ag.receiver(l)
		channel, to := r.Channel, r.SentTo // a person may have said where it goes
		if channel == "" {
			if why != "" {
				return h.toPerson(ctx, r, why)
			}
			channel, to = "fax", reach.Fax
			if to == "" {
				channel, to = "mail", strings.Join(reach.Mail, "\n")
			}
			if to == "" {
				return h.toPerson(ctx, r, fmt.Sprintf("There is no fax number and no address for %s.", name))
			}
		}
		if r.Enclosure == nil {
			if ready, err := h.papers(ctx, &r, l); err != nil || !ready {
				return err
			}
		}
		doc, pages, err := h.print(ag, l, or(name, "To whom it may concern"), channel, to, r.Enclosure, r.Enclosed)
		if err != nil {
			return h.toPerson(ctx, r, "The letter could not be printed: "+err.Error())
		}
		sum := sha256.Sum256(doc)
		if err := h.set(ctx, r, "the program", "printed for "+channel, `channel=$4, sent_to=$5, document=$6, sha256=$7, pages=$8, enclosure=$9, enclosed=$10, tries=0`, channel, to, doc, hex.EncodeToString(sum[:]), pages, r.Enclosure, r.Enclosed); err != nil {
			return err
		}
		if err := h.tx(ctx, func(tx pgx.Tx) error {
			return h.settle(ctx, tx, r.Agency, "letter", "letter:"+r.ID, "the program", "Everything it needs is there.")
		}); err != nil {
			return err
		}
		r.Channel, r.SentTo, r.Doc, r.Pages, r.Tries = channel, to, doc, pages, 0
	}
	// The key is the same after a crash, so the carrier knows a job it already has.
	key := fmt.Sprintf("%s/%d/%s/%d", r.ID, r.Round, r.Channel, r.Tries+1)
	ref, err := h.submit(ctx, key, r)
	h.crash("after a letter left")
	if err != nil {
		var n *No
		if errors.As(err, &n) && n.Status < 500 {
			return h.toPerson(ctx, r, "The mail and fax service refused the letter: "+n.Text)
		}
		return h.set(ctx, r, "the program", "the service did not answer", `next_at=$4`, h.Now().Add(15*time.Minute))
	}
	return h.set(ctx, r, "the program", fmt.Sprintf("handed to the %s service, try %d", r.Channel, r.Tries+1), `status='sent', carrier_ref=$4, tries=$5, next_at=$6`, ref, r.Tries+1, h.Now().Add(map[string]time.Duration{"fax": 10 * time.Minute, "mail": 24 * time.Hour}[r.Channel]))
}

// says finds letters that speak of papers which come with them.
var says = regexp.MustCompile(`(?i)\b(enclosed?|enclosures?|attached|with this letter)\b`)

// papers gets what the letter says is enclosed. Not ready means it waits, and a person knows why.
func (h *Hub) papers(ctx context.Context, r *row, l Letter) (ready bool, err error) {
	r.Enclosure, r.Enclosed = []byte{}, []string{}
	if l.Kind == "paper_request" || l.Kind == "bank_question" {
		return true, nil
	}
	if h.Set.Packets == "" {
		if says.MatchString(l.Text) {
			return false, h.toPerson(ctx, *r, "The letter says that papers are enclosed, and there is nothing connected that could add them. Send it by hand with its papers, and close it here.")
		}
		return true, nil
	}
	var out struct {
		Pages int    `json:"pages"`
		PDF   []byte `json:"pdf"`
		SHA   string `json:"sha256"`
		Items []struct {
			Title string `json:"title"`
			Date  string `json:"date"`
		} `json:"items"`
	}
	err = call(ctx, "POST", strings.TrimSuffix(h.Set.Packets, "/")+"/enclosures", l, &out)
	var n *No
	switch {
	case errors.As(err, &n) && n.Status == 422:
		var said struct{ Message string }
		json.Unmarshal([]byte(n.Text), &said)
		return false, h.tx(ctx, func(tx pgx.Tx) error { // it goes on by itself as soon as the papers are there
			if _, err := tx.Exec(ctx, `UPDATE letters SET next_at=$2, since=$3 WHERE letter_id=$1 AND round=$4`, r.ID, h.Now().Add(5*time.Minute), h.Now(), r.Round); err != nil {
				return err
			}
			return h.ask(ctx, tx, r.Agency, "letter", "letter:"+r.ID, "Letter "+r.ID+" waits for its papers. "+or(said.Message, "Look in the packets part.")+" Add them on the packets page, and it goes out by itself.")
		})
	case errors.As(err, &n) && n.Status < 500:
		return false, h.toPerson(ctx, *r, "The packets part refused the letter: "+n.Text)
	case err != nil:
		return false, h.set(ctx, *r, "the program", "the packets part did not answer", `next_at=$4`, h.Now().Add(15*time.Minute))
	}
	if sum := sha256.Sum256(out.PDF); out.Pages > 0 && hex.EncodeToString(sum[:]) != out.SHA {
		return false, h.set(ctx, *r, "the program", "the papers arrived damaged", `next_at=$4`, h.Now().Add(15*time.Minute))
	}
	if out.Pages == 0 && says.MatchString(l.Text) {
		return false, h.toPerson(ctx, *r, "The letter says that papers are enclosed, and the packets part found none.")
	}
	if out.Pages > 0 {
		r.Enclosure = out.PDF
		for _, x := range out.Items {
			r.Enclosed = append(r.Enclosed, strings.TrimSpace(x.Title+", "+x.Date))
		}
	}
	return true, nil
}

// print makes the letter, with its papers behind it.
func (h *Hub) print(ag *Agency, l Letter, name, channel, to string, papers []byte, enclosed []string) ([]byte, int, error) {
	from := append([]string{ag.Name}, ag.Address...)
	from = append(from, "Phone "+ag.Phone, "NPI "+ag.NPI)
	addr := []string{name}
	if channel == "mail" {
		addr = append(addr, strings.Split(to, "\n")...)
	} else {
		addr = append(addr, "Fax "+to)
	}
	about := [][2]string{{"Our claim number", l.ClaimNumber}, {"Your claim number", l.PayerClaim}, {"Letter", l.LetterID}}
	switch l.Kind {
	case "paper_request":
		about[0][0] = "Trip"
	case "bank_question":
		about[0][0] = "Payment number"
	}
	if l.AmountCents != 0 {
		about = append(about, [2]string{"Amount", fmt.Sprintf("$%d.%02d", l.AmountCents/100, l.AmountCents%100)})
	}
	text := l.Text
	if l.Kind == "paper_request" { // the billing program names only the paper it needs
		what := map[string]string{"signature": "a signature of the patient, or of someone who may sign for the patient", "physician_certification": "a physician certification statement (PCS)"}[l.Text]
		text = "Please send us " + or(what, l.Text) + " for this ambulance trip.\n\nIt has to be signed and dated by the person who may sign it. If you cannot get it, please tell us why."
	}
	return letter.Sheet{From: from, To: addr, Date: h.today(), Subject: subjects[l.Kind], About: about, Text: text, Fax: channel == "fax", Enclosed: enclosed, Papers: papers}.Whole()
}

// look asks the service what became of a letter.
func (h *Hub) look(ctx context.Context, r row) error {
	st, err := h.status(ctx, r.Ref)
	if err != nil {
		return h.set(ctx, r, "the program", "the service did not answer", `next_at=$4`, h.Now().Add(time.Hour))
	}
	again := func(what string, wait time.Duration) error {
		return h.set(ctx, r, "the "+r.Channel+" service", what, `status='waiting', next_at=$4`, h.Now().Add(wait))
	}
	switch {
	case st.State == "delivered" && (r.Channel == "mail" || st.Pages == r.Pages):
		at := st.At
		if at.IsZero() {
			at = h.Now()
		}
		return h.tx(ctx, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE letters SET status='delivered', delivered_at=$2, next_at=NULL, why='' WHERE letter_id=$1 AND round=$3 AND status='sent'`, r.ID, at, r.Round)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			if err := h.settle(ctx, tx, r.Agency, "letter", "letter:"+r.ID, "the program", "It arrived."); err != nil {
				return err
			}
			return h.note(ctx, tx, r.ID, "the "+r.Channel+" service", fmt.Sprintf("delivered, %d pages", r.Pages))
		})
	case st.State == "queued":
		wait := map[string]time.Duration{"fax": 20 * time.Minute, "mail": 24 * time.Hour}[r.Channel]
		_, err := h.DB.Exec(ctx, `UPDATE letters SET next_at=$2 WHERE letter_id=$1 AND round=$3 AND status='sent'`, r.ID, h.Now().Add(wait), r.Round)
		return err
	case r.Channel == "mail":
		return h.toPerson(ctx, r, "The letter came back: "+or(st.Why, "no reason given")+". Find the right address.")
	}
	what := or(st.Why, st.State)
	if st.State == "delivered" {
		what = fmt.Sprintf("only %d of %d pages arrived", st.Pages, r.Pages)
	}
	if st.State != "wrong_number" && r.Tries < faxTries {
		return again(what, []time.Duration{0, 10 * time.Minute, time.Hour, 6 * time.Hour}[r.Tries])
	}
	// The fax does not work. Send it by post when we have an address.
	var l Letter
	if err := json.Unmarshal(r.Body, &l); err != nil {
		return err
	}
	ag := h.Set.agency(r.Agency)
	if ag != nil {
		if _, reach, _ := ag.receiver(l); len(reach.Mail) > 0 {
			return h.set(ctx, r, "the program", "the fax failed ("+what+"), so it goes by mail", `status='waiting', channel='mail', sent_to=$4, document=NULL, tries=0, next_at=$5, since=$5`, strings.Join(reach.Mail, "\n"), h.Now())
		}
	}
	return h.toPerson(ctx, r, "The fax could not be delivered ("+what+"), and there is no address to mail it to.")
}

// Resolve is a person's answer about a stuck letter.
func (h *Hub) Resolve(ctx context.Context, agency, id, by, action, note, fax string, mail []string) error {
	if strings.TrimSpace(by) == "" || strings.TrimSpace(note) == "" {
		return no(400, "missing", "Say who settles this, and how.")
	}
	return h.tx(ctx, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM letters WHERE letter_id=$1 AND agency_id=$2 FOR UPDATE`, id, agency).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "not_found", "There is no such letter.")
		} else if err != nil {
			return err
		}
		var open int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM questions WHERE agency_id=$1 AND kind='letter' AND subject=$2 AND closed_at IS NULL`, agency, "letter:"+id).Scan(&open); err != nil {
			return err
		}
		if open == 0 {
			return no(409, "not_stuck", "This letter is %s. It does not wait for a person.", strings.ReplaceAll(status, "_", " "))
		}
		switch action {
		case "close":
			if _, err := tx.Exec(ctx, `UPDATE letters SET status='closed', next_at=NULL, round=round+1 WHERE letter_id=$1`, id); err != nil {
				return err
			}
		case "send":
			channel, to := "fax", strings.TrimSpace(fax)
			if to == "" {
				channel, to = "mail", strings.Join(mail, "\n")
			}
			if strings.TrimSpace(to) == "" {
				return no(400, "missing", "Give a fax number or an address.")
			}
			if h.Set.agency(agency) == nil {
				return no(409, "no_agency", "This agency is no longer in the setup.")
			}
			if _, err := tx.Exec(ctx, `UPDATE letters SET status='waiting', channel=$2, sent_to=$3, document=NULL, tries=0, round=round+1, next_at=$4, since=$4, carrier_ref='', why='' WHERE letter_id=$1`, id, channel, to, h.Now()); err != nil {
				return err
			}
		default:
			return no(400, "bad_action", "The action is send or close.")
		}
		if err := h.note(ctx, tx, id, by, action+": "+note); err != nil {
			return err
		}
		return h.settle(ctx, tx, agency, "letter", "letter:"+id, by, note)
	})
}

type LetterView struct {
	LetterID    string     `json:"letter_id"`
	AgencyID    string     `json:"agency_id"`
	Kind        string     `json:"kind"`
	Status      string     `json:"status"`
	Channel     string     `json:"channel"`
	SentTo      string     `json:"sent_to"`
	SHA256      string     `json:"sha256"`
	Pages       int        `json:"pages"`
	CarrierRef  string     `json:"carrier_ref"`
	ReceivedAt  time.Time  `json:"received_at"`
	DeliveredAt *time.Time `json:"delivered_at"`
	Why         string     `json:"why"`
	History     []Entry    `json:"history,omitempty"`
}

type Entry struct {
	At   time.Time `json:"at"`
	By   string    `json:"by"`
	What string    `json:"what"`
}

const letterCols = `letter_id, agency_id, kind, status, channel, sent_to, sha256, pages, carrier_ref, received_at, delivered_at, why`

func scanLetter(r pgx.CollectableRow) (v LetterView, err error) {
	return v, r.Scan(&v.LetterID, &v.AgencyID, &v.Kind, &v.Status, &v.Channel, &v.SentTo, &v.SHA256, &v.Pages, &v.CarrierRef, &v.ReceivedAt, &v.DeliveredAt, &v.Why)
}

func (h *Hub) Letters(ctx context.Context, agency, status string) ([]LetterView, error) {
	rows, err := h.DB.Query(ctx, `SELECT `+letterCols+` FROM letters WHERE agency_id=$1 AND ($2='' OR status=$2) ORDER BY received_at DESC, letter_id LIMIT 500`, agency, status)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, scanLetter)
	if out == nil {
		out = []LetterView{}
	}
	return out, err
}

func (h *Hub) OneLetter(ctx context.Context, agency, id string) (*LetterView, []byte, error) {
	rows, err := h.DB.Query(ctx, `SELECT `+letterCols+` FROM letters WHERE agency_id=$1 AND letter_id=$2`, agency, id)
	if err != nil {
		return nil, nil, err
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanLetter)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, no(404, "not_found", "There is no such letter.")
	} else if err != nil {
		return nil, nil, err
	}
	if rows, err = h.DB.Query(ctx, `SELECT at, by, what FROM letter_history WHERE letter_id=$1 ORDER BY entry_id`, id); err != nil {
		return nil, nil, err
	}
	if v.History, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Entry]); err != nil {
		return nil, nil, err
	}
	var doc []byte
	err = h.DB.QueryRow(ctx, `SELECT coalesce(document,'') FROM letters WHERE letter_id=$1`, id).Scan(&doc)
	return &v, doc, err
}

// ---- the mail and fax service ----

type Status struct {
	State string    `json:"state"` // queued, delivered, busy, no_answer, failed, wrong_number or returned
	Pages int       `json:"pages"`
	At    time.Time `json:"at"`
	Why   string    `json:"why"`
}

func (h *Hub) carrier(ctx context.Context, method, path string, in, out any) error {
	return call(ctx, method, strings.TrimSuffix(h.Set.Carrier, "/")+path, in, out)
}

func call(ctx context.Context, method, url string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 100<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return no(resp.StatusCode, "carrier", "%s", strings.TrimSpace(string(raw[:min(len(raw), 2000)])))
	}
	return json.Unmarshal(raw, out)
}

func (h *Hub) submit(ctx context.Context, key string, r row) (string, error) {
	var out struct {
		Ref string `json:"ref"`
	}
	err := h.carrier(ctx, "POST", "/jobs", map[string]any{"key": key, "channel": r.Channel, "to": r.SentTo, "pages": r.Pages, "pdf": base64.StdEncoding.EncodeToString(r.Doc)}, &out)
	if err == nil && out.Ref == "" {
		err = errors.New("the service gave no number for the job")
	}
	return out.Ref, err
}

func (h *Hub) status(ctx context.Context, ref string) (s Status, err error) {
	return s, h.carrier(ctx, "GET", "/jobs/"+url.PathEscape(ref), nil, &s)
}

var client = &http.Client{Timeout: 40 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func or(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func (h *Hub) today() string { return h.Now().Format(time.DateOnly) }
