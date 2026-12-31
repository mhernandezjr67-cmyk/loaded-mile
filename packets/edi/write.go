package edi

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Payer is how one payer, or the clearinghouse in front of it, wants its files. Every companion guide differs.
type Payer struct {
	PayerID    string `json:"payer_id"` // the payer in the file, NM109
	Name       string `json:"name"`
	OfficeAlly string `json:"office_ally_payer_id,omitempty"` // the same payer's number in the rest of the program
	Version    string `json:"version"`                        // 5010 (005010X210) or 6020 (006020X314)
	Form       string `json:"form"`                           // "pdf": the paper itself. "cda": the paper inside an HL7 document
	Together   bool   `json:"one_paper"`                      // bind all papers into one, for payers that take one attachment for a claim
	Sender     string `json:"sender_id"`                      // ISA06 and GS02
	Receiver   string `json:"receiver_id"`                    // ISA08 and GS03
	Qualifier  string `json:"id_qualifier"`                   // ISA05 and ISA07
	Submitter  string `json:"submitter_id"`                   // NM109 of the submitter
	ClaimRef   string `json:"claim_ref"`                      // the REF that carries our claim number
	PDFCode    string `json:"pdf_code"`                       // CAT02 for a PDF
	MaxMB      int    `json:"max_mb"`                         // for one paper as it stands in the file
}

// Check fills in what a payer usually wants, and refuses what cannot work.
func (p *Payer) Check() error {
	set := func(s *string, v string) {
		if *s == "" {
			*s = v
		}
	}
	set(&p.Version, "6020")
	set(&p.Form, "pdf")
	set(&p.Qualifier, "ZZ")
	set(&p.Submitter, p.Sender)
	set(&p.PDFCode, "MB")
	if p.Version == "5010" {
		set(&p.ClaimRef, "EJ")
	} else {
		set(&p.ClaimRef, "X1")
	}
	if p.MaxMB == 0 {
		p.MaxMB = 64
	}
	w := &writer{}
	for what, s := range map[string]string{"payer_id": p.PayerID, "sender_id": p.Sender, "receiver_id": p.Receiver, "submitter_id": p.Submitter, "claim_ref": p.ClaimRef, "pdf_code": p.PDFCode} {
		if w.id(what, s); s == "" {
			w.fail("%s is empty", what)
		}
	}
	w.text("name", p.Name, 60)
	switch {
	case w.err != nil:
		return w.err
	case !oneOf(p.Version, "5010", "6020"):
		return errors.New("version is 5010 or 6020")
	case !oneOf(p.Form, "pdf", "cda"):
		return errors.New("form is pdf or cda")
	case len(p.Sender) > 15 || len(p.Receiver) > 15 || len(p.Qualifier) != 2:
		return errors.New("sender_id and receiver_id have at most 15 characters, id_qualifier two")
	case p.MaxMB < 1 || p.MaxMB > 200:
		return errors.New("max_mb is 1 to 200")
	}
	return nil
}

// Provider is the ambulance agency that billed the claim.
type Provider struct {
	Name, NPI                string
	Street, City, State, ZIP string
	Phone                    string
}

// Person is the patient.
type Person struct {
	First, Middle, Last string
	Born                string // YYYY-MM-DD, or ""
	Sex                 string // M, F or ""
	MemberID            string
}

// Paper is one PDF in the file.
type Paper struct {
	Control string // the number that ties the paper to the claim
	Title   string
	Code    string // what kind of document it is, as a LOINC code
	Name    string // what LOINC calls that code
	Date    string // YYYY-MM-DD
	Asked   *Want  // what the payer asked for, when it asked
	PDF     []byte
}

// Attachment is everything about one claim's papers. A file carries one claim, so that a mistake in one cannot stop another.
type Attachment struct {
	ID          string // our name for it, at most 30 characters
	Number      int64  // counts up. The payer's answers name it
	At          time.Time
	Payer       Payer
	Provider    Provider
	Patient     Person
	ClaimNumber string // our number for the claim, as the claim gave it in CLM01
	From, To    string // days of service
	Ask         *Ask   // nil when nobody asked
	Papers      []Paper
}

func (a *Attachment) guide() string {
	if a.Payer.Version == "5010" {
		return "005010X210"
	}
	return "006020X314"
}

// Write makes the file. It is always marked as a test (ISA15 = T): this program has no live mode.
func Write(in *Attachment) ([]byte, error) {
	w, copied := &writer{}, *in
	a := &copied
	if err := a.Payer.Check(); err != nil {
		return nil, err
	}
	p := a.Payer
	if len(a.Papers) == 0 {
		return nil, errors.New("there is no paper to send")
	}
	if a.Number < 1 || a.Number > 999999999 {
		return nil, errors.New("the file number does not fit")
	}
	isa, group := "00501", a.guide()
	if p.Version == "6020" {
		isa = "00602"
	}
	number := strconv.FormatInt(a.Number, 10)
	pad := func(s string) string { return fmt.Sprintf("%-15s", s) }
	w.seg("ISA", "00", strings.Repeat(" ", 10), "00", strings.Repeat(" ", 10), p.Qualifier, pad(p.Sender), p.Qualifier, pad(p.Receiver),
		a.At.Format("060102"), a.At.Format("1504"), "^", isa, fmt.Sprintf("%09d", a.Number), "1", "T", ":")
	w.seg("GS", "PI", p.Sender, p.Receiver, a.At.Format("20060102"), a.At.Format("1504"), number, "X", group)

	w.count = 0
	w.seg("ST", "275", "0001", group)
	purpose, trace := "02", "1"
	if a.Ask != nil {
		purpose, trace = "11", "2"
	}
	w.seg("BGN", purpose, w.text("number of the file", a.ID, 30), a.At.Format("20060102"))
	w.seg("NM1", "PR", "2", w.text("payer's name", p.Name, 60), "", "", "", "", "PI", p.PayerID)
	if a.Ask != nil && a.Ask.Contact != "" { // the payer wants its own contact back
		w.seg("PER", "IC", w.text("payer's contact", a.Ask.Contact, 60))
	}
	w.seg("NM1", "41", "2", w.text("agency's name", a.Provider.Name, 60), "", "", "", "", "46", p.Submitter)
	if len(a.Provider.NPI) != 10 {
		w.fail("the agency's NPI must have ten digits")
	}
	w.seg("NM1", "1P", "2", w.text("agency's name", a.Provider.Name, 60), "", "", "", "", "XX", w.id("NPI", a.Provider.NPI))
	w.seg("NX1", "1P")
	w.seg("N3", w.text("agency's street", a.Provider.Street, 55))
	w.seg("N4", w.text("agency's city", a.Provider.City, 30), w.text("agency's state", a.Provider.State, 2), w.text("agency's ZIP code", compact(a.Provider.ZIP), 15))
	middle := ""
	if a.Patient.Middle != "" {
		middle = w.text("patient's middle name", a.Patient.Middle, 25)
	}
	w.seg("NM1", "QC", "1", w.text("patient's last name", a.Patient.Last, 60), w.text("patient's first name", a.Patient.First, 35), middle, "", "", "MI", w.text("patient's member number", a.Patient.MemberID, 80))
	if a.ClaimNumber == "" {
		w.fail("our claim number is empty")
	}
	w.seg("REF", p.ClaimRef, w.id("claim number", a.ClaimNumber))
	if len(a.From) != 10 || len(a.To) != 10 {
		w.fail("the day of service is missing")
	} else if a.From == a.To {
		w.seg("DTP", "472", "D8", compact(a.From))
	} else {
		w.seg("DTP", "472", "RD8", compact(a.From)+"-"+compact(a.To))
	}
	used := map[string]bool{}
	for i, x := range a.Papers {
		control := x.Control
		if a.Ask != nil {
			control = a.Ask.PayerClaim // an answer goes back under the payer's own number
		} else if used[control] {
			w.fail("two papers have the control number %s", control)
		}
		used[control] = true
		if control == "" || len(control) > 50 {
			w.fail("the control number of a paper is empty or too long")
		}
		w.seg("LX", strconv.Itoa(i+1))
		w.seg("TRN", trace, w.id("control number", control))
		if x.Asked != nil {
			w.seg("STC", strings.Join([]string{w.id("payer's code", x.Asked.Category), w.id("payer's code", x.Asked.Code), "", w.id("payer's code", x.Asked.List)}, ":"), compact(a.Ask.AskedOn))
		}
		w.seg("DTP", "368", "D8", a.At.Format("20060102"))
		if err := w.paper(a, x); err != nil {
			return nil, err
		}
	}
	w.seg("SE", strconv.Itoa(w.count+1), "0001")
	w.seg("GE", "1", number)
	w.seg("IEA", "1", fmt.Sprintf("%09d", a.Number))
	if w.err != nil {
		return nil, w.err
	}
	return w.b.Bytes(), nil
}

const hl7 = "application/x-hl7-cda-level-one+xml"

func (w *writer) paper(a *Attachment, x Paper) error {
	data, code, kind, ending := x.PDF, a.Payer.PDFCode, "application/pdf", "pdf"
	if a.Payer.Form == "cda" {
		doc, err := Wrap(a, x)
		if err != nil {
			return err
		}
		data, code, kind, ending = doc, "HL", hl7, "xml"
	}
	w.seg("CAT", "AE", code)
	var body string // never holds a separator: base64 has none, and some programs look for them inside papers too
	if a.Payer.Version == "5010" {
		w.seg("EFI", "05")
		body = "MIME-Version: 1.0\r\nContent-Type: " + kind + "\r\nContent-Transfer-Encoding: base64\r\nContent-Disposition: attachment; filename=" + a.ID + "." + ending + "\r\n\r\n" + lines(data)
	} else {
		w.seg("OOI", "1", "47", "ATTACHMENT")
		body = base64.StdEncoding.EncodeToString(data)
	}
	if len(body) > a.Payer.MaxMB<<20 {
		return fmt.Errorf("%q takes %.1f MB in the file, and this payer takes %d MB", x.Title, float64(len(body))/(1<<20), a.Payer.MaxMB)
	}
	size := strconv.Itoa(len(body)) // the headers count too: they stand in the same element
	if a.Payer.Version == "5010" {
		w.seg("BIN", size, body)
	} else {
		w.seg("BDS", "B64", size, body)
	}
	return nil
}

// lines is base64 with 76 characters a line, as mail has it.
func lines(data []byte) string {
	s := base64.StdEncoding.EncodeToString(data)
	var b strings.Builder
	b.Grow(len(s) + len(s)/38 + 2)
	for len(s) > 76 {
		b.WriteString(s[:76] + "\r\n")
		s = s[76:]
	}
	b.WriteString(s + "\r\n")
	return b.String()
}
