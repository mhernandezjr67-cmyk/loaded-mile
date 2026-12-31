package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"loadedmile/claims/engine"
	"loadedmile/claims/flow"
	"loadedmile/claims/paper"
)

// Printed is what print reports.
type Printed struct {
	Forms      []PrintedForm     `json:"forms"`
	NotPrinted []flow.NotPrinted `json:"not_printed"`
}

// PrintedForm is one claim that became a PDF.
type PrintedForm struct {
	ClaimID string   `json:"claim_id"`
	TripID  string   `json:"trip_id"`
	Sheets  int      `json:"sheets"`
	PDF     string   `json:"pdf,omitempty"`
	Boxes   string   `json:"boxes,omitempty"` // a hospital's claim: a text that says what goes in each box of the UB-04
	Form    string   `json:"form"`            // what mailed takes
	ByHand  []string `json:"by_hand"`
}

func readOffice(path string) (*paper.Office, error) {
	if path == "" {
		return nil, fmt.Errorf("-office is missing. It names the payers' mailing addresses and who signs")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	o, d := &paper.Office{}, json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(o); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return o, nil
}

func printForms(r *flow.Runner, b *engine.Batch, o *paper.Office, claims, dir string, notReceived bool) (*Printed, error) {
	ids := strings.FieldsFunc(claims, func(c rune) bool { return c == ',' || c == ' ' })
	if len(ids) == 0 || dir == "" {
		return nil, fmt.Errorf("-claim and -out are both needed. -claim takes several, with commas, or paper-only")
	}
	if claims == "paper-only" {
		ids = r.PaperOnly(b)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	res := &Printed{Forms: []PrintedForm{}}
	list, no := r.Paper(b, ids, notReceived)
	res.NotPrinted = no
	for _, c := range list {
		f := paper.Fill(c, o, b.AsOf)
		if len(f.Errors) > 0 {
			res.NotPrinted = append(res.NotPrinted, flow.NotPrinted{ClaimID: c.ClaimID, Reason: strings.Join(f.Errors, " ")})
			continue
		}
		p := PrintedForm{ClaimID: c.ClaimID, TripID: c.TripID, Sheets: len(f.Pages), Form: filepath.Join(dir, c.ClaimID+".json"), ByHand: f.ByHand}
		body := []byte{}
		if len(f.Boxes) > 0 {
			p.Sheets, p.Boxes, body = 1, filepath.Join(dir, c.ClaimID+".txt"), []byte(f.Sheet())
		} else {
			p.PDF, body = filepath.Join(dir, c.ClaimID+".pdf"), paper.PDF(f.Pages, o.Offset)
		}
		raw, err := json.MarshalIndent(f, "", " ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(p.PDF+p.Boxes, body, 0o600); err != nil {
			return nil, err
		}
		if err := os.WriteFile(p.Form, raw, 0o600); err != nil {
			return nil, err
		}
		res.Forms = append(res.Forms, p)
	}
	return res, nil
}

func mailed(r *flow.Runner, file, by string, notReceived bool) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("-file: %w", err)
	}
	f := &paper.Form{}
	if err := json.Unmarshal(raw, f); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return r.Mailed(f.Claim, by, notReceived)
}

// reopen writes each request to a text file of its own, ready to sign.
func reopen(r *flow.Runner, b *engine.Batch, fixes []flow.Correction, o *paper.Office, by, dir string, again bool) (*flow.ReopenResult, error) {
	if dir == "" {
		return nil, fmt.Errorf("-out is missing")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	phones := map[string]string{}
	if o != nil {
		for id, a := range o.Agencies {
			phones[id] = a.Phone
		}
	}
	res, err := r.Reopen(b, fixes, by, phones, again)
	if err != nil {
		return nil, err
	}
	for i := range res.Requests {
		q := &res.Requests[i]
		q.File = filepath.Join(dir, q.ClaimID+"-reopen.txt")
		if err := os.WriteFile(q.File, []byte(q.Text), 0o600); err != nil {
			return nil, err
		}
	}
	return res, nil
}
