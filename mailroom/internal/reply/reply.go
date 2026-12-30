// Package reply drafts the answer to a records request. A draft holds only the
// records that were asked for, for the one trip that was asked about, and is
// never sent by the mailroom.
package reply

import (
	"fmt"
	"strings"
	"time"

	"loadedmile/mailroom/internal/match"
	"loadedmile/mailroom/internal/read"
)

type Enclosure struct {
	RecordType string `json:"record_type"`
	Name       string `json:"name"`
	File       string `json:"file"`
}

// Ask is one record asked for. Type is empty when it is not a known kind.
type Ask struct{ Type, AsRead string }

type Draft struct {
	DocID         string      `json:"doc_id"`
	Status        string      `json:"status"` // ready_to_check or hold
	HoldReasons   []string    `json:"hold_reasons"`
	To            string      `json:"to"`
	Reference     string      `json:"reference_number,omitempty"`
	AgencyID      string      `json:"agency_id"`
	TripID        string      `json:"trip_id"`
	ClaimID       string      `json:"claim_id,omitempty"`
	ReplyBy       string      `json:"reply_by,omitempty"`
	Enclosures    []Enclosure `json:"enclosures"`
	NotOnFile     []string    `json:"not_on_file"`
	NotRecognized []string    `json:"not_recognized"`
	// OnFileNotAsked never appears in the letter. It shows the checker what was
	// left out on purpose.
	OnFileNotAsked []string `json:"on_file_not_asked"`
	Letter         string   `json:"letter"`
}

func long(d string) string {
	t, err := time.Parse(read.Day, d)
	if err != nil {
		return d
	}
	return t.Format("January 2, 2006")
}

// Write drafts a reply. holds are the reasons a person must settle first.
func Write(docID, to, ref, replyBy, today string, t *match.Trip, agency string, asked []Ask, holds []string) *Draft {
	d := &Draft{DocID: docID, Status: "ready_to_check", HoldReasons: holds, To: to, Reference: ref, AgencyID: t.AgencyID, TripID: t.TripID, ClaimID: t.ClaimID,
		ReplyBy: replyBy, Enclosures: []Enclosure{}, NotOnFile: []string{}, NotRecognized: []string{}, OnFileNotAsked: []string{}}
	if d.HoldReasons == nil {
		d.HoldReasons = []string{}
	}
	want := map[string]bool{}
	for _, a := range asked {
		if a.Type == "" {
			d.NotRecognized = append(d.NotRecognized, a.AsRead)
			continue
		}
		want[a.Type] = true
		n := 0
		for _, r := range t.Records {
			if r.Type == a.Type {
				d.Enclosures = append(d.Enclosures, Enclosure{r.Type, read.RecordNames[r.Type], r.File})
				n++
			}
		}
		if n == 0 {
			d.NotOnFile = append(d.NotOnFile, read.RecordNames[a.Type])
		}
	}
	for _, r := range t.Records {
		if !want[r.Type] {
			n := read.RecordNames[r.Type]
			if n == "" {
				n = r.Type
			}
			d.OnFileNotAsked = append(d.OnFileNotAsked, n)
		}
	}
	if len(holds) > 0 || len(d.NotRecognized) > 0 || len(d.Enclosures) == 0 {
		d.Status = "hold"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n%s\n\n", long(today), to)
	if ref != "" {
		fmt.Fprintf(&b, "Your reference: %s\n", ref)
	}
	fmt.Fprintf(&b, "Patient: %s\nDate of service: %s\n", natural(t.Patient.Name), long(t.ServiceDate))
	b.WriteString("\nThank you for your request. ")
	if len(d.Enclosures) > 0 {
		b.WriteString("These are the records you asked for:\n\n")
		for i, e := range d.Enclosures {
			fmt.Fprintf(&b, "%d. %s\n", i+1, e.Name)
		}
	} else {
		b.WriteString("We looked for the records you asked for.\n")
	}
	if len(d.NotOnFile) > 0 {
		fmt.Fprintf(&b, "\nWe do not have the following on file for this trip: %s.\n", strings.Join(d.NotOnFile, "; "))
	}
	fmt.Fprintf(&b, "\nIf you need anything else, please write to us and say which record you need.\n\n%s\nMedical records\n", agency)
	d.Letter = b.String()
	return d
}

func natural(n string) string {
	l, f, ok := strings.Cut(n, ", ")
	if !ok {
		return n
	}
	return f + " " + l
}
