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
	PDF     string   `json:"pdf"`
	Form    string   `json:"form"` // what mailed takes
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
		p := PrintedForm{c.ClaimID, c.TripID, len(f.Pages), filepath.Join(dir, c.ClaimID+".pdf"), filepath.Join(dir, c.ClaimID+".json"), f.ByHand}
		raw, err := json.MarshalIndent(f, "", " ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(p.PDF, paper.PDF(f.Pages, o.Offset), 0o600); err != nil {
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
