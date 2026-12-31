package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Protocols talks to the protocols part. Phones carry the medical director's book, so that
// a crew can open it with no signal, and say who has read what.
type Protocols struct {
	URL, Key string
	HTTP     *http.Client
}

// Page is one document of the book, as the protocols part gives it.
type Page struct {
	DocID   string       `json:"doc_id"`
	Kind    string       `json:"kind"`
	Section string       `json:"section"`
	Title   string       `json:"title"`
	Levels  []string     `json:"levels"`
	LastDay string       `json:"last_day"`
	Version *PageVersion `json:"version"` // counts now
	Next    *PageVersion `json:"next"`    // counts from a later day
	ReadAt  *time.Time   `json:"read_at"`
	ReadBy  string       `json:"read_by"` // empty when this person need not read it
}

// PageVersion is what a phone needs of a version.
type PageVersion struct {
	VersionID string `json:"version_id"`
	Number    int    `json:"number"`
	Text      string `json:"text"`
	Questions []struct {
		Ask     string   `json:"ask"`
		Options []string `json:"options"`
		Right   int      `json:"right"`
	} `json:"questions"`
	From     string `json:"from_date"`
	Change   string `json:"change"`
	MustRead bool   `json:"must_read"`
	Name     string `json:"signed_name"`
	File     string `json:"file"`
}

// Book is what a phone keeps.
type Book struct {
	Tag   string `json:"tag"` // changes whenever a phone has to fetch the book again
	Day   string `json:"day"`
	Pages []Page `json:"pages"`
}

func (p *Protocols) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	r, err := http.NewRequestWithContext(ctx, method, p.URL+path, body)
	if err != nil {
		return err
	}
	if p.Key != "" {
		r.SetBasicAuth("crew", p.Key)
	}
	res, err := p.HTTP.Do(r)
	if err != nil {
		return fmt.Errorf("protocols cannot be reached: %w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("protocols cannot be reached: %w", err)
	}
	switch {
	case res.StatusCode == 401:
		return errors.New("protocols does not let this program in; LM_PROTOCOLS_KEY must be the same in both")
	case res.StatusCode >= 500:
		return fmt.Errorf("protocols has a problem: status %d", res.StatusCode)
	case res.StatusCode >= 400:
		var e struct{ Code, Error string }
		if json.Unmarshal(b, &e) != nil || e.Code == "" {
			return fmt.Errorf("protocols gave an answer that makes no sense: status %d", res.StatusCode)
		}
		return &Refused{res.StatusCode, e.Code, e.Error}
	}
	if raw, ok := out.(*[]byte); ok {
		*raw = b
		return nil
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

func (p *Protocols) book(ctx context.Context, agency, staff string) (*Book, error) {
	var in struct {
		Day       string
		Documents []Page
	}
	if err := p.call(ctx, "GET", "/api/v1/book?agency_id="+url.QueryEscape(agency)+"&staff_id="+url.QueryEscape(staff), nil, &in); err != nil {
		return nil, err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", in.Day)
	for _, d := range in.Documents {
		fmt.Fprintf(h, "%q %q %q %q %q", d.DocID, d.Section, d.Title, d.Levels, d.LastDay)
		for _, v := range []*PageVersion{d.Version, d.Next} {
			if v != nil {
				fmt.Fprintf(h, " %q", v.VersionID)
			}
		}
		fmt.Fprintln(h)
	}
	if in.Documents == nil {
		in.Documents = []Page{}
	}
	return &Book{Tag: fmt.Sprintf("%x", h.Sum(nil)[:8]), Day: in.Day, Pages: in.Documents}, nil
}

// refreshBook asks once a minute whether an agency's book has changed. While protocols is
// away the phones keep what they have.
func (s *Server) refreshBook(ctx context.Context, agency string) error {
	if s.Protocols == nil {
		return nil
	}
	now := s.Now()
	s.mu.Lock()
	b := s.books[agency]
	s.mu.Unlock()
	if !b.asked.IsZero() && now.Sub(b.asked) < time.Minute && !now.Before(b.asked) {
		return nil
	}
	got, err := s.Protocols.book(ctx, agency, "")
	b.asked = now
	switch {
	case err == nil:
		b.tag = got.Tag
	case refused(err) != nil: // it does not know this agency yet
		b.tag, err = "", nil
	}
	s.mu.Lock()
	s.books[agency] = b
	s.mu.Unlock()
	return err
}

type bookSeen struct {
	tag   string
	asked time.Time
}

func (s *Server) bookTag(agency string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.books[agency].tag
}

// relayReads tells protocols who has read what.
func (s *Server) relayReads(ctx context.Context, agency string) error {
	if s.Protocols == nil {
		return nil
	}
	type one struct {
		ID      string    `json:"-"`
		StaffID string    `json:"staff_id"`
		Version string    `json:"version_id"`
		Answers []int     `json:"answers"`
		At      time.Time `json:"read_at"`
	}
	rows, err := s.DB.Query(ctx, `SELECT action_id::text, staff_id, version_id, answers, at FROM crew.reads WHERE agency_id=$1 AND state='taken' ORDER BY at LIMIT 200`, agency)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x one, err error) {
		return x, r.Scan(&x.ID, &x.StaffID, &x.Version, &x.Answers, &x.At)
	})
	if err != nil {
		return err
	}
	for _, x := range list {
		state, detail := "sent", ""
		if err := s.Protocols.call(ctx, "POST", "/api/v1/read?agency_id="+url.QueryEscape(agency), x, nil); err != nil {
			r := refused(err)
			if r == nil {
				return err // it stays in line
			}
			state, detail = "refused", strings.TrimSuffix(r.Message, ".")
		}
		if _, err := s.DB.Exec(ctx, `UPDATE crew.reads SET state=$2, detail=$3 WHERE action_id::text=$1`, x.ID, state, detail); err != nil {
			return err
		}
	}
	return nil
}

// myBook is the book for one person's phone, with what they still have to read. What they
// confirmed and protocols does not have yet counts as read.
func (s *Server) myBook(ctx context.Context, p *Person) (*Book, error) {
	if s.Protocols == nil {
		return nil, problem{404, "no_book", "There is no book of protocols here."}
	}
	b, err := s.Protocols.book(ctx, p.AgencyID, p.StaffID)
	if r := refused(err); r != nil {
		return nil, problem{404, "no_book", r.Message}
	}
	if err != nil {
		return nil, problem{503, "book_away", "The book of protocols cannot be read right now."}
	}
	rows, err := s.DB.Query(ctx, `SELECT version_id, at FROM crew.reads WHERE agency_id=$1 AND staff_id=$2 AND state='taken'`, p.AgencyID, p.StaffID)
	if err != nil {
		return nil, err
	}
	mine := map[string]time.Time{}
	var v string
	var at time.Time
	if _, err := pgx.ForEachRow(rows, []any{&v, &at}, func() error { mine[v] = at; return nil }); err != nil {
		return nil, err
	}
	for i := range b.Pages {
		x := &b.Pages[i]
		ask := x.Version
		if x.Next != nil && x.Next.MustRead {
			ask = x.Next
		}
		if ask != nil && x.ReadAt == nil {
			if t, ok := mine[ask.VersionID]; ok {
				x.ReadAt = &t
			}
		}
	}
	return b, nil
}

// pageFile is the PDF that goes with a version.
func (s *Server) pageFile(ctx context.Context, p *Person, version string) ([]byte, error) {
	if s.Protocols == nil {
		return nil, problem{404, "no_book", "There is no book of protocols here."}
	}
	var b []byte
	err := s.Protocols.call(ctx, "GET", "/api/v1/file?agency_id="+url.QueryEscape(p.AgencyID)+"&version_id="+url.QueryEscape(version), nil, &b)
	if r := refused(err); r != nil {
		return nil, problem{404, "no_file", "There is no such file."}
	}
	if err != nil {
		return nil, problem{503, "book_away", "The book of protocols cannot be read right now."}
	}
	return b, nil
}
