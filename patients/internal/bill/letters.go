package bill

import (
	"context"
	"embed"
	"html/template"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/patients/internal/i18n"
	"loadedmile/patients/internal/qr"
)

//go:embed letters.html
var letterFiles embed.FS

var letters = template.Must(template.New("").Funcs(template.FuncMap{
	"t": i18n.T, "money": Dollars, "day": i18n.Day,
	"lines": func(s string) []string { return strings.Split(s, "\n") },
	"code":  ShowCode,
}).ParseFS(letterFiles, "letters.html"))

// ShowCode splits a bill code so it is easy to read: ABCDE-FGHJK.
func ShowCode(c string) string {
	if len(c) == 10 {
		return c[:5] + "-" + c[5:]
	}
	return c
}

// Message is one letter, email or text.
type Message struct {
	ID, Kind, Channel, SendTo, Subject, Body, Status string
	CreatedOn                                        time.Time
	Envelope                                         string // when it went out with others
}

func (t *Tx) messages(trip string) (out []Message, err error) {
	err = collect(t, &out, `SELECT message_id, kind, channel, send_to, subject, body, status, created_on, coalesce(envelope_id,'') FROM messages
		WHERE agency_id=$1 AND trip_id=$2 ORDER BY created_at DESC, message_id`, t.Agency.ID, trip)
	return
}

// addressee is the only person a bill may be addressed to.
func (a *Account) addressee(lang string) string {
	switch a.BillTo {
	case "guardian":
		return i18n.T(lang, "letter.guardian", a.Guardian, a.PatientName())
	case "estate":
		return i18n.T(lang, "letter.estate", a.PatientName(), a.EstateRep)
	}
	return a.PatientName()
}

func (t *Tx) send(a *Account, kind, key, page string, data map[string]any) error {
	_, err := t.sendCount(a, kind, key, page, data)
	return err
}

// sendCount writes one notice in the patient's language for each way we may
// reach them. Bills and answers always go by mail. Emails and texts carry no
// health or trip details, only that there is something to see.
func (t *Tx) sendCount(a *Account, kind, key, page string, data map[string]any) (int, error) {
	lang := a.Language
	d := map[string]any{"L": lang, "A": a, "Agency": t.Agency, "To": a.addressee(lang), "Today": t.Today,
		"Site": t.svc.SiteURL, "Page": page, "Final": false}
	for k, v := range data {
		d[k] = v
	}
	link := t.svc.SiteURL + "/?code=" + a.Code + "&lang=" + lang
	type out struct{ channel, to, subject, body string }
	var outs []out
	if a.Address.Line1 != "" && kind != "reminder" && kind != "receipt" {
		var err error
		if d["Scan"], err = qr.SVG(link, i18n.T(lang, "letter.scan")); err != nil {
			slog.Error("no code to scan on a letter", "trip", a.TripID, "error", err) // the address is printed too
		}
		var b strings.Builder
		if err := letters.ExecuteTemplate(&b, "letter", d); err != nil {
			return 0, err
		}
		outs = append(outs, out{"mail", d["To"].(string) + "\n" + a.Address.String(), i18n.T(lang, "letter.subject."+page), b.String()})
	}
	if a.EmailOK && a.Email != "" {
		outs = append(outs, out{"email", a.Email, i18n.T(lang, "email.subject."+page, t.Agency.Name),
			i18n.T(lang, "email.body."+page, t.Agency.Name) + "\n\n" + link + "\n\n" + i18n.T(lang, "email.foot", t.Agency.Phone)})
	}
	if a.TextOK && a.Phone != "" && kind != "receipt" {
		outs = append(outs, out{"text", a.Phone, "", i18n.T(lang, "text."+page, t.Agency.Name, link)})
	}
	n := 0
	for _, o := range outs {
		tag, err := t.Exec(t.ctx, `INSERT INTO messages (message_id, agency_id, trip_id, kind, channel, language, send_to, subject, body, once_key, created_on, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) ON CONFLICT (agency_id, once_key) DO NOTHING`,
			NewID("msg"), t.Agency.ID, a.TripID, kind, o.channel, lang, o.to, o.subject, o.body, key+":"+o.channel, t.Today, t.Now)
		if err != nil {
			return n, err
		}
		n += int(tag.RowsAffected())
	}
	return n, nil
}

// PatientView is what the website shows.
type PatientView struct {
	Agency  Agency
	A       *Account
	Offers  []Offer
	Letters []Message
	Photos  int     // that wait with an open request
	Others  []OneOf // the person's other bills
	Today   time.Time
}

func (s *Service) View(ctx context.Context, agencyID, trip string) (v PatientView, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		a, err := t.Account(trip)
		if err != nil {
			return err
		}
		all, err := t.messages(trip)
		if err == nil {
			err = t.QueryRow(ctx, "SELECT count(*) FROM photos p JOIN requests r USING (request_id) WHERE p.agency_id=$1 AND p.trip_id=$2 AND r.status <> 'done'", agencyID, trip).Scan(&v.Photos)
		}
		if err != nil {
			return err
		}
		v = PatientView{Agency: t.Agency, A: a, Today: t.Today, Photos: v.Photos}
		if v.Others, err = t.others(a); err != nil {
			return err
		}
		for _, m := range all {
			if m.Channel == "mail" && m.Status != "cancelled" {
				v.Letters = append(v.Letters, m)
			}
		}
		if !a.Paused() && a.Plan == nil && a.Status == "open" {
			v.Offers = t.Offers(a)
		}
		return nil
	})
	return
}

// Letter returns one letter from the signed-in trip.
func (s *Service) Letter(ctx context.Context, agencyID, trip, id string) (body string, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		err := t.QueryRow(ctx, `SELECT body FROM messages WHERE agency_id=$1 AND trip_id=$2 AND message_id=$3 AND channel='mail'`, agencyID, trip, id).Scan(&body)
		if err == pgx.ErrNoRows { // or the cover of an envelope that this bill was in
			err = t.QueryRow(ctx, `SELECT cover FROM envelopes e WHERE envelope_id=$3 AND EXISTS (SELECT 1 FROM messages m WHERE m.agency_id=$1 AND m.trip_id=$2 AND m.envelope_id=e.envelope_id)`, agencyID, trip, id).Scan(&body)
		}
		if err == pgx.ErrNoRows {
			return notFound("letter")
		}
		return err
	})
	return
}

// MathLine is one step from the full charge to what is owed.
type MathLine struct {
	Key   string
	Cents int64
	Sum   bool
}

// Math explains the balance. The lines always add up.
func (a *Account) Math() []MathLine {
	m := a.Source.Amounts
	out := []MathLine{{"bill.charge", m.Charge, true}}
	add := func(key string, cents int64) {
		if cents != 0 {
			out = append(out, MathLine{key, cents, false})
		}
	}
	add("bill.ins", -m.InsurancePaid)
	add("bill.adj", -(m.Charge - m.InsurancePaid - a.Billable))
	off := a.Balance - a.Billable + a.Paid // write-offs are below zero
	add("bill.off", off)
	add("bill.paid", -a.Paid)
	return append(out, MathLine{"bill.left", a.Balance, true})
}

// Credit is what the patient paid beyond what is owed.
func (a *Account) Credit() int64 { return a.refundable() }

// All is what the person owes on every bill that can be paid now.
func (v PatientView) All() (total int64) {
	if payable(v.A) == nil {
		total = v.A.Balance
	}
	for _, o := range v.Others {
		if o.Cents > 0 && !o.Paused {
			total += o.Cents
		}
	}
	return
}

// MoreToPay says whether another bill can be paid too.
func (v PatientView) MoreToPay() bool {
	return v.All() > max(0, v.A.Balance) || v.A.Paused() && v.All() > 0
}
