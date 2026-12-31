package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"loadedmile/app/parts"
)

// Mailroom is where scans of payment notices wait.
type Mailroom struct {
	url string
	web *http.Client
}

// Scan is one payment notice the mailroom has read.
type Scan struct {
	Doc      string `json:"doc_id"`
	AgencyID string `json:"agency_id"`
	Payer    string `json:"payer_name"` // as printed
	PayerID  string `json:"payer_id"`   // ours, when the name is one we know
	Number   string `json:"number"`
	Date     string `json:"date"`
	Total    int64  `json:"total_cents"`
	Received string `json:"received_on"`
	Hints    []Hint `json:"lines"`
}

// Scans lists payment notices whose reading is settled. The amounts are what a
// machine read off paper: they fill the form in, and a person says yes to each.
func (m *Mailroom) Scans(ctx context.Context, set *parts.Setup) ([]Scan, error) {
	if m == nil || m.url == "" {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, "GET", m.url+"/api/documents", nil)
	if err != nil {
		return nil, err
	}
	if key := os.Getenv("LM_MAILROOM_KEY"); key != "" {
		req.SetBasicAuth("paperpay", key)
	}
	resp, err := m.web.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the mailroom cannot be reached: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("the mailroom answers %d", resp.StatusCode)
	}
	var in struct {
		Documents []struct {
			Doc    string `json:"doc_id"`
			Status string `json:"status"`
			Kind   string `json:"kind"`
			Source struct {
				Received string `json:"received_on"`
			} `json:"source"`
			Match struct {
				AgencyID string `json:"agency_id"`
			} `json:"match"`
			Facts []struct {
				Name  string `json:"name"`
				Value any    `json:"value"`
			} `json:"facts"`
			Lines []struct {
				AgencyID string `json:"agency_id"`
				Hint
			} `json:"payment_lines"`
		} `json:"documents"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("the mailroom's list cannot be read: %w", err)
	}
	out := []Scan{}
	for _, x := range in.Documents {
		if x.Kind != "payment_statement" || x.Status == "review" { // a person in the mailroom has that one first
			continue
		}
		s := Scan{Doc: x.Doc, AgencyID: x.Match.AgencyID, Received: x.Source.Received, Hints: []Hint{}}
		for _, l := range x.Lines {
			if s.AgencyID == "" {
				s.AgencyID = l.AgencyID
			}
			s.Hints = append(s.Hints, l.Hint)
		}
		for _, f := range x.Facts {
			switch v := f.Value.(type) {
			case string:
				switch f.Name {
				case "payer_name":
					s.Payer = v
				case "payment_number":
					s.Number = strings.ToUpper(strings.ReplaceAll(v, " ", ""))
				case "payment_date":
					s.Date = v
				}
			case float64:
				if f.Name == "total_paid_cents" {
					s.Total = int64(v)
				}
			}
		}
		for i := range set.Agencies {
			if set.Agencies[i].AgencyID != s.AgencyID {
				continue
			}
			for _, p := range set.Agencies[i].Payers {
				if letters(p.Name) == letters(s.Payer) {
					s.PayerID = p.PayerID
				}
			}
		}
		out = append(out, s)
	}
	return out, nil
}

func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToUpper(s))
}

func newMailroom(url string) *Mailroom {
	return &Mailroom{url: strings.TrimRight(url, "/"), web: &http.Client{Timeout: 10 * time.Second}}
}
