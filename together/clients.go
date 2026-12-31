package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// office is the real clients part: its pages for the agencies, its reading of
// app's books, and the month end. People sign in to it with a password and a
// code, as they would.
type office struct {
	bin, dsn, app, setup, at string
	agencies                 []string
	now                      func() time.Time
	keys                     map[string]string // by agency, for the statements
	people                   map[string]*login
	Count                    map[string]int `json:"done"`
}

type login struct {
	email, password, secret string
	browser                 *http.Client
	since                   time.Time
}

func (o *office) run(ctx context.Context, args ...string) (string, error) {
	c := exec.CommandContext(ctx, o.bin, args...)
	c.Env = append(os.Environ(), "DATABASE_URL="+o.dsn, "APP_DATABASE_URL="+o.app)
	var bad bytes.Buffer
	c.Stderr = &bad
	out, err := c.Output()
	if err != nil {
		return "", fmt.Errorf("clients %s: %w: %s", args[0], err, bad.String())
	}
	return strings.TrimSpace(string(out)), nil
}

func openOffice(ctx context.Context, o *office, names map[string]string) error {
	o.keys, o.people, o.Count = map[string]string{}, map[string]*login{}, map[string]int{}
	if _, err := o.run(ctx, "migrate"); err != nil {
		return err
	}
	add := func(who, email, name, role string, at string) error {
		out, err := o.run(ctx, "add-person", "-email", email, "-name", name, "-role", role, "-agencies", at)
		if err != nil {
			return err
		}
		l := &login{email: email}
		for _, s := range strings.Split(out, "\n") {
			if v, ok := strings.CutPrefix(s, "Password: "); ok {
				l.password = v
			} else if v, ok := strings.CutPrefix(s, "Authenticator secret: "); ok {
				l.secret = v
			}
		}
		o.people[who] = l
		return nil
	}
	for _, a := range o.agencies {
		if _, err := o.run(ctx, "add-agency", "-id", a, "-name", names[a], "-first", "2026-03"); err != nil {
			return err
		}
		key, err := o.run(ctx, "add-key", a, "together")
		if err != nil {
			return err
		}
		o.keys[a] = key
		if err := add(a, "station@"+strings.ToLower(a)+".example", "Sam Station", "agency_staff", a); err != nil {
			return err
		}
	}
	return add("biller", "bea@billing.example", "Bea Biller", "biller", strings.Join(o.agencies, ","))
}

// pull brings app's trips, money and paper requests over.
func (o *office) pull(ctx context.Context) error {
	_, err := o.run(ctx, "pull", "-setup", o.setup)
	if err == nil {
		o.Count["times it read app's books"]++
	}
	return err
}

// code is what an authenticator app shows.
func code(secret string, at time.Time) string {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		return ""
	}
	m := hmac.New(sha1.New, key)
	binary.Write(m, binary.BigEndian, at.Unix()/30) //nolint:errcheck // a hash never fails
	h := m.Sum(nil)
	n := h[len(h)-1] & 15
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(h[n:])&0x7fffffff%1000000)
}

// as gives the browser of one signed-in person.
func (o *office) as(who string) (*http.Client, error) {
	l, now := o.people[who], o.now()
	if l.browser != nil && now.Equal(l.since) {
		return l.browser, nil
	}
	jar, _ := cookiejar.New(nil)
	b := &http.Client{Jar: jar, Timeout: time.Minute}
	resp, err := b.PostForm(o.at+"/signin", url.Values{"email": {l.email}, "password": {l.password}, "code": {code(l.secret, now)}})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || bytes.Contains(raw, []byte(`name="password"`)) {
		return nil, fmt.Errorf("%s cannot sign in at the agency pages: %d: %s", l.email, resp.StatusCode, plain(raw))
	}
	l.browser, l.since = b, now
	o.Count["sign-ins"]++
	return b, nil
}

var tags = regexp.MustCompile(`(?s)<style.*?</style>|<[^>]*>|\s+`)

func plain(page []byte) string {
	s := strings.Join(strings.Fields(tags.ReplaceAllString(string(page), " ")), " ")
	return s[:min(len(s), 300)]
}

// request finds what we asked an agency about one trip and where that stands.
func (o *office) request(ctx context.Context, agency, trip, only string) (id, status string, err error) {
	c, err := pgx.Connect(ctx, o.dsn)
	if err != nil {
		return "", "", err
	}
	defer c.Close(ctx)
	err = pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('clients.agency_id', $1, true)", agency); err != nil {
			return err
		}
		return tx.QueryRow(ctx, "SELECT request_id, status FROM clients.requests WHERE agency_id=$1 AND trip_id=$2 AND $3 IN ('', request_id) ORDER BY status IN ('open','sent') DESC, asked_on DESC LIMIT 1", agency, trip, only).Scan(&id, &status)
	})
	if err == pgx.ErrNoRows {
		return "", "", nil
	}
	return id, status, err
}

// send is the agency's own person answering the request on the agency's pages.
func (o *office) send(agency, request, name string, page []byte) error {
	b, err := o.as(agency)
	if err != nil {
		return err
	}
	var form bytes.Buffer
	m := multipart.NewWriter(&form)
	w, _ := m.CreateFormFile("file", name)
	w.Write(page)                               //nolint:errcheck // to memory
	m.WriteField("note", "Found in the truck.") //nolint:errcheck // to memory
	m.Close()
	resp, err := b.Post(o.at+"/a/"+agency+"/papers/"+url.PathEscape(request)+"/send", m.FormDataContentType(), &form)
	return opened("sending the paper", resp, err)
}

// take is our biller, who looks at it and passes it on to the mailroom.
func (o *office) take(agency, request string) error {
	b, err := o.as("biller")
	if err != nil {
		return err
	}
	resp, err := b.PostForm(o.at+"/a/"+agency+"/papers/"+url.PathEscape(request)+"/decide", url.Values{"do": {"accept"}})
	return opened("taking the paper", resp, err)
}

func opened(what string, resp *http.Response, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: %d: %s", what, resp.StatusCode, plain(raw))
	}
	return nil
}

// ---- the month end ----

type statement struct {
	Month   string           `json:"month"`
	Opening int64            `json:"opening_cents"`
	Moves   map[string]int64 `json:"moves_cents"`
	Closing int64            `json:"closing_cents"`
	Late    int              `json:"late_count"`
}

func (o *office) statement(agency, month string) (*statement, error) {
	req, _ := http.NewRequest("GET", o.at+"/v1/statements/"+month, nil)
	req.Header.Set("Authorization", "Bearer "+o.keys[agency])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("the statement of %s for %s: %d: %s", agency, month, resp.StatusCode, raw)
	}
	s := &statement{}
	return s, json.Unmarshal(raw, s)
}

// compare holds the statements against app's books. A statement never changes, so
// a month may hold money of an earlier one. What must agree is every total since
// the first day, and each month must begin where the last one ended.
func (o *office) compare(ctx context.Context, last string) (wrong []string, months int, err error) {
	c, err := pgx.Connect(ctx, o.app)
	if err != nil {
		return nil, 0, err
	}
	defer c.Close(ctx)
	names := map[string]string{"charges": "charge", "payer_cash_due": "payer_payment", "card_payments": "patient_payment", "contractual": "contractual", "written_off": "written_off", "collections": "collections"}
	for _, a := range o.agencies {
		want, got := map[string]int64{}, map[string]int64{}
		var owed int64
		if err := pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", a); err != nil {
				return err
			}
			// Money that only moves between the bank and what payers owe us is no business of a trip.
			rows, err := tx.Query(ctx, `SELECT CASE WHEN x.kind IN ('refund_to_payer','refund_after_review') AND e.account='bank' THEN 'payer_cash_due' ELSE e.account END, sum(e.cents)::bigint
				FROM app.entries e JOIN app.txns x USING (agency_id, txn_id) WHERE e.agency_id=$1 AND e.trip_id <> '' AND x.date < ($2 || '-01')::date + interval '1 month' GROUP BY 1`, a, last)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var k string
				var v int64
				if err := rows.Scan(&k, &v); err != nil {
					return err
				}
				if k == "owed" {
					owed = v
				} else if n := names[k]; n != "" {
					if k == "charges" {
						v = -v
					}
					want[n] += v
				}
			}
			return rows.Err()
		}); err != nil {
			return nil, months, err
		}
		end := int64(0)
		for m := "2026-03"; m <= last; m = nextMonth(m) {
			s, err := o.statement(a, m)
			if err != nil {
				return nil, months, err
			}
			months++
			if s.Opening != end {
				wrong = append(wrong, fmt.Sprintf("%s %s begins at %s, and the month before ended at %s", a, m, money(s.Opening), money(end)))
			}
			end = s.Closing
			o.Count["money entries that came after their month was closed"] += s.Late
			for k, v := range s.Moves {
				got[k] += v
			}
		}
		if end != owed {
			wrong = append(wrong, fmt.Sprintf("%s ends %s with %s owed; app's books say %s", a, last, money(end), money(owed)))
		}
		keys := []string{}
		for _, k := range names {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if got[k] != want[k] {
				wrong = append(wrong, fmt.Sprintf("%s %s: the statements add up to %s, app's books to %s", a, k, money(got[k]), money(want[k])))
			}
		}
	}
	return wrong, months, nil
}

func nextMonth(m string) string {
	t, _ := time.Parse("2006-01", m)
	return t.AddDate(0, 1, 0).Format("2006-01")
}

func money(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	return fmt.Sprintf("%s$%d.%02d", sign, c/100, c%100)
}
