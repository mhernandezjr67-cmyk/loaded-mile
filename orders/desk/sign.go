package desk

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/orders/need"
)

// Statement is a certification and how it stands.
type Statement struct {
	ID         string
	Order      string
	Patient    string
	Words      string
	Hash       string
	Physician  bool // only the attending physician may sign
	Before     bool
	Made       time.Time
	Void       *time.Time
	VoidWhy    string
	Signed     *time.Time
	Signer     *need.Signer
	How        string
	Oath       string
	SignedHash string
	Late       string
	Good       *string
	Refused    *time.Time
	RefusedBy  string
	RefusedWhy string
	PCS        string
}

// State says it in one word: open, signed, refused or void.
func (s *Statement) State() string {
	switch {
	case s.Signed != nil:
		return "signed"
	case s.Void != nil:
		return "void"
	case s.Refused != nil:
		return "refused"
	}
	return "open"
}

const statementColumns = "statement_id, order_id, patient_id, words, words_hash, physician_only, before_ride, made_at, void_at, void_why, signed_at, signer, how, oath, signed_hash, late, good_until::text, refused_at, refused_by, refused_why, pcs_id"

func scanStatement(loc *time.Location) func(pgx.CollectableRow) (Statement, error) {
	return func(r pgx.CollectableRow) (s Statement, err error) {
		var g []byte
		if err = r.Scan(&s.ID, &s.Order, &s.Patient, &s.Words, &s.Hash, &s.Physician, &s.Before, &s.Made, &s.Void, &s.VoidWhy, &s.Signed, &g, &s.How, &s.Oath, &s.SignedHash, &s.Late, &s.Good, &s.Refused, &s.RefusedBy, &s.RefusedWhy, &s.PCS); err != nil {
			return s, err
		}
		if g != nil {
			s.Signer = &need.Signer{}
			err = json.Unmarshal(g, s.Signer)
		}
		for _, x := range []*time.Time{&s.Made, s.Void, s.Signed, s.Refused} {
			if x != nil {
				*x = x.In(loc)
			}
		}
		return s, err
	}
}

func (t *Tx) statement(id string) (*Statement, error) {
	rows, err := t.Query(t.ctx, "SELECT "+statementColumns+" FROM statements WHERE agency_id=$1 AND statement_id=$2 FOR UPDATE", t.Agency.ID, id)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, scanStatement(t.Now.Location()))
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, ErrNotFound
	}
	return &l[0], nil
}

// Physician is a doctor without a login.
type Physician struct {
	ID, Name, Credential, NPI, Email string
}

// AddPhysician writes down a patient's attending physician, whose mail address gets the links.
func (s *Service) AddPhysician(ctx context.Context, p *Person, h Physician) (id string, err error) {
	if p == nil {
		return "", ErrNotFound
	}
	h.Email, h.Name = strings.ToLower(strings.TrimSpace(h.Email)), strings.Join(strings.Fields(h.Name), " ")
	if !text(h.Name, 3, 100) || !need.Physician(h.Credential) || !npi(h.NPI) || !text(h.Email, 5, 200) || strings.Count(h.Email, "@") != 1 || strings.ContainsAny(h.Email, " ,;<>\"") {
		return "", bad("bad_physician", "A physician needs a full name, MD or DO, a correct NPI and their own work email address.")
	}
	id = newID("PHY-")
	return id, s.In(ctx, p.Agency, func(t *Tx) error {
		if err := t.exec("INSERT INTO physicians (agency_id, physician_id, facility_id, name, credential, npi, email, by_whom, at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)", p.Agency, id, p.Facility, h.Name, h.Credential, h.NPI, h.Email, p.Name, t.Now); err != nil {
			return err
		}
		return t.log(p.Facility, p.Name, "Wrote down the physician "+h.Name+", "+h.Email, id)
	})
}

// npi checks a physician's number: its last digit is worked out from the others.
func npi(n string) bool {
	if len(n) != 10 || n[0] != '1' && n[0] != '2' || strings.Trim(n, "0123456789") != "" {
		return false
	}
	sum := 24
	for i := range 9 {
		d := int(n[8-i] - '0')
		if i%2 == 0 {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return (10-sum%10)%10 == int(n[9]-'0')
}

const linkFor = 7 * 24 * time.Hour

// ask sends a physician a link to one certification. Older links to it end.
func (t *Tx) ask(statement, physician, who, note string) error {
	var name, email string
	ok, err := t.one("SELECT name, email FROM physicians WHERE agency_id=$1 AND physician_id=$2 AND active", []any{t.Agency.ID, physician}, &name, &email)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	token := newToken()
	if err := t.exec("UPDATE links SET ends_at=$3 WHERE agency_id=$1 AND statement_id=$2 AND ends_at > $3", t.Agency.ID, statement, t.Now); err != nil {
		return err
	}
	if err := t.exec("INSERT INTO links (token_hash, agency_id, statement_id, physician_id, email, made_at, ends_at) VALUES ($1,$2,$3,$4,$5,$6,$7)", hash([]byte(token)), t.Agency.ID, statement, physician, email, t.Now, t.Now.Add(linkFor)); err != nil {
		return err
	}
	n, err := t.try(statement, "email", name+", "+email, who, note)
	if err != nil {
		return err
	}
	// The mail names no patient, because mail is read by others too.
	return t.tell(fmt.Sprintf("mail-%s-%d", statement, n), "mail", map[string]any{"to": email, "subject": "A patient of yours needs your signature for a ride",
		"text": fmt.Sprintf("%s,\n\na patient of yours rides with %s, and Medicare asks for your certification. Please read it, and sign it only if it is right:\n\n%s/sign/%s\n\nThe link works until %s and only for you. Questions: %s.", name, t.Agency.Name, t.site, token, t.Now.Add(linkFor).Format("January 2, 3:04 PM"), t.Agency.Phone)})
}

// try writes down that somebody was asked.
func (t *Tx) try(statement, how, whom, who, note string) (n int, err error) {
	if err = t.QueryRow(t.ctx, "SELECT count(*)+1 FROM tries WHERE agency_id=$1 AND statement_id=$2", t.Agency.ID, statement).Scan(&n); err != nil {
		return 0, err
	}
	return n, t.exec("INSERT INTO tries (agency_id, statement_id, n, at, how, whom, by_whom, note) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)", t.Agency.ID, statement, n, t.Now, how, whom, who, note)
}

// AskPhysician sends the link, and remembers the physician for this patient.
func (s *Service) AskPhysician(ctx context.Context, p *Person, statement, physician string) error {
	if p == nil {
		return ErrNotFound
	}
	return s.In(ctx, p.Agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		x, o, err := t.both(statement, p.Facility)
		if err != nil {
			return err
		}
		if x.State() != "open" {
			return clash("not_open", "This certification does not wait for a signature anymore.")
		}
		var mine bool
		if _, err := t.one("SELECT true FROM physicians WHERE agency_id=$1 AND physician_id=$2 AND facility_id=$3 AND active", []any{p.Agency, physician, p.Facility}, &mine); err != nil {
			return err
		}
		if !mine {
			return ErrNotFound
		}
		var lately int
		if err := t.QueryRow(ctx, "SELECT count(*) FROM links WHERE agency_id=$1 AND statement_id=$2 AND made_at > $3", p.Agency, statement, t.Now.Add(-time.Hour)).Scan(&lately); err != nil {
			return err
		}
		if lately >= 3 {
			return clash("too_many", "Three links went out within the hour. Wait a little, or call the physician's office.")
		}
		if err := t.exec("UPDATE patients SET physician_id=$3 WHERE agency_id=$1 AND patient_id=$2", p.Agency, o.Patient, physician); err != nil {
			return err
		}
		return t.ask(statement, physician, p.Name, "")
	})
}

// both finds a certification with its order, only at the facility when one is named.
func (t *Tx) both(statement, facility string) (*Statement, *Order, error) {
	x, err := t.statement(statement)
	if err != nil {
		return nil, nil, err
	}
	o, err := t.order(x.Order, facility)
	return x, o, err
}

// done is when the first way of an order ended, zero while none has.
func (t *Tx) done(order string) (time.Time, error) {
	var at *time.Time
	if err := t.QueryRow(t.ctx, "SELECT min(done_at) FROM rides WHERE agency_id=$1 AND order_id=$2 AND status='completed'", t.Agency.ID, order).Scan(&at); err != nil || at == nil {
		return time.Time{}, err
	}
	return at.In(t.Now.Location()), nil
}

// over is when the rides ended that a signature of this moment is for, zero while one is still to come.
// The physician who signs in the middle of a series covers the rest of it.
func (t *Tx) over(o *Order, how string, at time.Time) (time.Time, error) {
	done, err := t.done(o.ID)
	if err != nil || done.IsZero() || !o.Paper.Physician {
		return done, err
	}
	days, today := o.Days(), at.Format(time.DateOnly)
	switch last := days[len(days)-1]; {
	case last > today, last == today && how == "paper": // a paper has a day and no time
		return time.Time{}, nil
	case last < today:
		return done, nil
	}
	var ended *time.Time
	if err := t.QueryRow(t.ctx, "SELECT min(done_at) FROM rides WHERE agency_id=$1 AND order_id=$2 AND status='completed' AND day=$3::date", t.Agency.ID, o.ID, today).Scan(&ended); err != nil || ended == nil {
		return time.Time{}, err
	}
	return done, nil
}

// Signing is what somebody does on the page with the certification.
type Signing struct {
	Typed  string // the name, typed as a signature
	Hash   string // of the words that were on the page
	Agree  bool
	Signer need.Signer // employer, first hand, why not the physician
}

// signs puts a signature on a certification, and tells dispatch and the others.
func (t *Tx) signs(x *Statement, o *Order, s need.Signer, how string, at time.Time) error {
	done, err := t.over(o, how, at)
	if err != nil {
		return err
	}
	if why := need.MaySign(o.Paper, s, t.Now, o.Pickup, done); why != "" {
		return clash("may_not", "%s", why)
	}
	oath, late := need.Oath(s), need.Lateness(s, at, done)
	days := o.Days()
	good := need.Good(o.Paper, at.Format(time.DateOnly), days[len(days)-1])
	// What was signed, by whom and when, in one fingerprint. If a letter changes later, it no longer fits.
	seal := hex.EncodeToString(hash([]byte(strings.Join([]string{x.ID, x.Words, oath, s.Name, s.Credential, how, at.UTC().Format(time.RFC3339)}, "\n"))))
	if err := t.exec("UPDATE statements SET signed_at=$3, signer=$4, how=$5, oath=$6, signed_hash=$7, late=$8, good_until=$9::date, refused_at=NULL WHERE agency_id=$1 AND statement_id=$2", t.Agency.ID, x.ID, at, mustJSON(s), how, oath, seal, late.Say, good); err != nil {
		return err
	}
	if err := t.log(o.Facility, s.Name, map[string]string{"login": "Signed the certification", "link": "Signed the certification with a link", "paper": "Signed the certification on paper"}[how], o.ID); err != nil {
		return err
	}
	return nil
}

// ready checks a signature on a page before it counts.
func ready(x *Statement, g *Signing, name string) error {
	same := func(a, b string) bool {
		return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
	}
	switch {
	case x.State() == "signed":
		return clash("signed", "This certification is signed already.")
	case x.State() != "open":
		return clash("not_open", "This certification does not count anymore.")
	case g.Hash != x.Hash:
		return clash("changed", "The words are not the ones you read. Open the page again.")
	case !g.Agree:
		return bad("not_agreed", "Tick that you read it and that it is right.")
	case !same(g.Typed, name):
		return bad("not_your_name", "Type your name as it is written here: %s.", name)
	}
	return nil
}

// Sign is a signature by somebody who is signed in.
func (s *Service) Sign(ctx context.Context, p *Person, statement string, g Signing) error {
	if p == nil {
		return ErrNotFound
	}
	return s.In(ctx, p.Agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		x, o, err := t.both(statement, p.Facility)
		if err != nil {
			return err
		}
		if x.Signed != nil && x.How == "login" && x.Signer.Name == p.Name && g.Hash == x.Hash {
			return nil // pressed twice
		}
		if err := ready(x, &g, p.Name); err != nil {
			return err
		}
		g.Signer.Name, g.Signer.Credential = p.Name, p.Credential
		return t.signs(x, o, g.Signer, "login", t.Now.Truncate(time.Second))
	})
}

// Refuse says that a certification is not right. The office hears of it.
func (s *Service) refuse(t *Tx, x *Statement, o *Order, who, why string) error {
	if !text(why, 5, 500) {
		return bad("no_reason", "Say what is not right.")
	}
	if x.State() != "open" {
		return clash("not_open", "This certification does not wait for a signature anymore.")
	}
	if err := t.exec("UPDATE statements SET refused_at=$3, refused_by=$4, refused_why=$5 WHERE agency_id=$1 AND statement_id=$2", t.Agency.ID, x.ID, t.Now, who, strings.TrimSpace(why)); err != nil {
		return err
	}
	return t.log(o.Facility, who, "Did not sign, because: "+strings.TrimSpace(why), o.ID)
}

// Refuse is for somebody who is signed in.
func (s *Service) Refuse(ctx context.Context, p *Person, statement, why string) error {
	if p == nil {
		return ErrNotFound
	}
	return s.In(ctx, p.Agency, func(t *Tx) error {
		x, o, err := t.both(statement, p.Facility)
		if err != nil {
			return err
		}
		return s.refuse(t, x, o, p.Name, why)
	})
}

var tokenForm = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// Linked is what a physician sees who opened a link.
type Linked struct {
	Agency    *Agency
	Statement *Statement
	Name      string // the physician's
	Words     string // of the letters behind the name
}

// link finds what a token opens and runs f with it. A link that ended or was used opens nothing.
func (s *Service) link(ctx context.Context, token string, f func(t *Tx, x *Statement, o *Order, h *Physician) error) error {
	gone := &Problem{404, "link", "This link does not work anymore. Ask the facility for a new one."}
	if !tokenForm.MatchString(token) {
		return gone
	}
	var agency, statement, physician string
	var used, ended bool
	err := s.DB.QueryRow(ctx, "SELECT agency_id, statement_id, physician_id, used_at IS NOT NULL, ends_at <= $2 FROM links WHERE token_hash=$1", hash([]byte(token)), s.Clock()).Scan(&agency, &statement, &physician, &used, &ended)
	if err == pgx.ErrNoRows {
		return gone
	}
	if err != nil {
		return err
	}
	if used {
		return &Problem{410, "used", "Your answer is here already. Thank you."}
	}
	if ended {
		return gone
	}
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		x, o, err := t.both(statement, "")
		if err != nil {
			return err
		}
		h := &Physician{}
		ok, err := t.one("SELECT physician_id, name, credential, npi, email FROM physicians WHERE agency_id=$1 AND physician_id=$2 AND active", []any{agency, physician}, &h.ID, &h.Name, &h.Credential, &h.NPI, &h.Email)
		if err != nil {
			return err
		}
		if !ok || x.State() != "open" {
			return gone
		}
		return f(t, x, o, h)
	})
}

// Linked opens a link to read.
func (s *Service) Linked(ctx context.Context, token string) (l *Linked, err error) {
	err = s.link(ctx, token, func(t *Tx, x *Statement, _ *Order, h *Physician) error {
		l = &Linked{t.Agency, x, h.Name, credentialWords(h.Credential)}
		return nil
	})
	return l, err
}

// SignLinked is a physician's signature through a link. The link works once.
func (s *Service) SignLinked(ctx context.Context, token string, g Signing) error {
	return s.link(ctx, token, func(t *Tx, x *Statement, o *Order, h *Physician) error {
		if err := ready(x, &g, h.Name); err != nil {
			return err
		}
		if err := t.exec("UPDATE links SET used_at=$2 WHERE token_hash=$1", hash([]byte(token)), t.Now); err != nil {
			return err
		}
		return t.signs(x, o, need.Signer{Name: h.Name, Credential: h.Credential, Employer: "physician", FirstHand: true}, "link", t.Now.Truncate(time.Second))
	})
}

// RefuseLinked is a physician who does not agree.
func (s *Service) RefuseLinked(ctx context.Context, token, why string) error {
	return s.link(ctx, token, func(t *Tx, x *Statement, o *Order, h *Physician) error {
		if err := s.refuse(t, x, o, h.Name, why); err != nil {
			return err
		}
		return t.exec("UPDATE links SET used_at=$2 WHERE token_hash=$1", hash([]byte(token)), t.Now)
	})
}

// PaperCame is for the office: the certification was printed, signed by hand and sent back.
func (s *Service) PaperCame(ctx context.Context, o *Office, agency, statement string, g need.Signer, on string) error {
	if err := o.must(agency, "work"); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		x, r, err := t.both(statement, "")
		if err != nil {
			return err
		}
		at, err := time.ParseInLocation(time.DateOnly, on, t.Now.Location())
		switch {
		case err != nil || at.After(t.Now) || on < x.Made.Format(time.DateOnly):
			return bad("bad_date", "Write the day beside the signature. It cannot be before the paper was printed, %s, or after today.", x.Made.Format("January 2"))
		case x.State() == "signed":
			return clash("signed", "This certification is signed already.")
		case x.State() == "void":
			return clash("not_open", "This certification does not count anymore.")
		case !text(g.Name, 3, 100):
			return bad("no_name", "Write the name of who signed.")
		}
		// A paper has a day and no time. Noon stands for it, and never a time after now.
		if at = at.Add(12 * time.Hour); at.After(t.Now) {
			at = t.Now.Truncate(time.Second)
		}
		if err := t.signs(x, r, g, "paper", at); err != nil {
			return err
		}
		return t.log("", o.Name, "Took in the signed paper", r.ID)
	})
}

// AddTry is for the office: a call, a fax or a certified letter that somebody sent by hand.
func (s *Service) AddTry(ctx context.Context, o *Office, agency, statement, how, whom, note string) error {
	if err := o.must(agency, "work"); err != nil {
		return err
	}
	if how != "phone" && how != "fax" && how != "certified_mail" || !text(whom, 2, 150) || !text(note, 3, 300) {
		return bad("bad_try", "Say how and whom you asked, and what came of it. For certified mail, write the number on the receipt.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.lock(); err != nil {
			return err
		}
		x, _, err := t.both(statement, "")
		if err != nil {
			return err
		}
		if x.State() == "signed" || x.State() == "void" {
			return clash("not_open", "This certification does not wait for a signature anymore.")
		}
		_, err = t.try(statement, how, strings.TrimSpace(whom), o.Name, strings.TrimSpace(note))
		return err
	})
}
