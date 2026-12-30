package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

type Contact struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

// Who may write, and how long Medicare's own reviewers give.
var senderDays = map[string]int{
	"mac": 45, "rac": 45, "smrc": 45, "cert": 45, "upic": 30,
	"medicaid": 0, "plan": 0, "oig": 0, "justice_department": 0, "court": 0, "other": 0,
}

// Case is one audit letter and everything gathered to answer it.
type Case struct {
	CaseID     string      `json:"case_id"`
	AgencyID   string      `json:"agency_id"`
	AgencyName string      `json:"agency_name"`
	Sender     Contact     `json:"sender"`
	Reference  string      `json:"reference"`
	LetterDate Date        `json:"letter_date"`
	Received   Date        `json:"received_date"`
	Stage      string      `json:"stage"` // before_payment or after_payment
	Demand     bool        `json:"subpoena_or_demand"`
	PrintedDue Date        `json:"printed_due_date,omitempty"`
	Due        Date        `json:"due_date,omitempty"`
	DueWhy     string      `json:"due_date_from"`
	Claims     []CaseClaim `json:"claims"`
	AsksFor    []string    `json:"asks_for,omitempty"`
	OpenedOn   Date        `json:"opened_on"`
	Status     string      `json:"status"` // open, sent or closed
	Packet     *Packet     `json:"packet,omitempty"`
	Sent       *PacketSent `json:"sent,omitempty"`
	Outcome    string      `json:"outcome,omitempty"`

	records []*Record
}

// CaseClaim freezes the claim and chart as they stood when the letter came in.
type CaseClaim struct {
	ClaimID string `json:"claim_id"`
	TripID  string `json:"trip_id,omitempty"`
	File    string `json:"file,omitempty"`
}

// Record is one document in a case.
type Record struct {
	RecordID string   `json:"record_id"`
	CaseID   string   `json:"case_id"`
	ClaimID  string   `json:"claim_id,omitempty"`
	Kind     string   `json:"kind"`
	Title    string   `json:"title"`
	Format   string   `json:"format"`
	Pages    int      `json:"pages"`
	File     string   `json:"file"`
	MadeOn   Date     `json:"made_on"`
	AddedOn  Date     `json:"added_on"`
	Problems []string `json:"problems,omitempty"`
	Removed  string   `json:"removed,omitempty"`
}

type Packet struct {
	File       string       `json:"file"`
	Pages      int          `json:"pages"`
	MadeOn     Date         `json:"made_on"`
	ApprovalID string       `json:"approval_id"`
	Items      []PacketItem `json:"items"`
	Missing    []string     `json:"missing"`
	Holds      []string     `json:"holds"` // record IDs inside, to notice a later change
}

type PacketItem struct {
	Number  int    `json:"number"`
	ClaimID string `json:"claim_id,omitempty"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	From    int    `json:"from_page"`
	To      int    `json:"to_page"`
	MadeOn  Date   `json:"made_on"`
	SHA256  string `json:"sha256"`
}

type PacketSent struct {
	On     Date   `json:"on"`
	Method string `json:"method"`
	Proof  string `json:"proof"`
	By     string `json:"by"`
}

var recordKinds = map[string]string{
	"run_report": "Run report", "signature_form": "Signature form", "facility_proof": "Proof from the receiving facility",
	"physician_certification": "Physician certification", "certification_attempts": "Proof that certification was asked for",
	"prior_authorization": "Prior authorization", "dispatch_record": "Dispatch record", "mileage_record": "Mileage record",
	"crew_certificates": "Crew certificates", "vehicle_license": "Vehicle license", "facility_records": "Records from the facility or physician",
	"patient_notice": "Notice to the patient", "remittance": "Payer's remittance", "claim_copy": "Claim as billed", "other": "Other record",
}

// kindOrder is the order of records inside each claim, and wholeCase the kinds
// that can stand for every claim in the case.
var (
	kindOrder = []string{"claim_copy", "run_report", "dispatch_record", "mileage_record", "signature_form", "facility_proof", "physician_certification", "certification_attempts", "prior_authorization", "facility_records", "patient_notice", "remittance", "crew_certificates", "vehicle_license", "other"}
	wholeCase = []string{"crew_certificates", "vehicle_license", "other"}
)

func init() {
	put := reads(func(b *Book, _ Entry, c *Case) {
		if old := b.s.cases[c.CaseID]; old != nil {
			c.records = old.records
		} else {
			b.s.count["AU"]++
		}
		b.s.cases[c.CaseID] = c
	})
	for _, a := range []string{"letter_added", "letter_extended", "letter_closed", "packet_made", "packet_sent"} {
		readers[a] = put
	}
	readers["record_added"] = reads(func(b *Book, _ Entry, r *Record) {
		b.s.count["RE"]++
		c := b.s.cases[r.CaseID]
		c.records = append(c.records, r)
	})
	readers["record_removed"] = reads(func(b *Book, _ Entry, r *Record) {
		for _, old := range b.s.cases[r.CaseID].records {
			if old.RecordID == r.RecordID {
				old.Removed = r.Removed
			}
		}
	})
}

// openCase names the audit a claim is under, if any.
func (b *Book) openCase(agency, claim string) string {
	for _, c := range b.allCases() {
		if c.AgencyID == agency && c.Status != "closed" && slices.ContainsFunc(c.Claims, func(x CaseClaim) bool { return x.ClaimID == claim }) {
			return "audit " + c.CaseID
		}
	}
	return ""
}

func (b *Book) allCases() []*Case {
	out := []*Case{}
	for i := 1; i <= b.s.count["AU"]; i++ {
		out = append(out, b.s.cases[fmt.Sprintf("AU-%d", i)])
	}
	return out
}

type LetterIn struct {
	AsOf       Date     `json:"as_of,omitempty"`
	AgencyID   string   `json:"agency_id"`
	AgencyName string   `json:"agency_name"`
	Sender     Contact  `json:"sender"`
	Reference  string   `json:"reference"`
	LetterDate Date     `json:"letter_date"`
	Received   Date     `json:"received_date"`
	Stage      string   `json:"stage"`
	Demand     bool     `json:"subpoena_or_demand,omitempty"`
	PrintedDue Date     `json:"printed_due_date,omitempty"`
	ClaimIDs   []string `json:"claim_ids"`
	AsksFor    []string `json:"asks_for,omitempty"`
}

// LetterAdd opens a case for an audit letter, works out the deadline, and
// freezes the charts it asks about.
func (b *Book) LetterAdd(in LetterIn) (CaseView, error) {
	return do(b, func() (CaseView, error) {
		asOf := b.day(in.AsOf)
		days, known := senderDays[in.Sender.Kind]
		switch {
		case blank(in.AgencyID) || blank(in.AgencyName) || blank(in.Sender.Name) || in.LetterDate == "" || in.Received == "":
			return CaseView{}, errors.New("give agency_id, agency_name, sender, letter_date and received_date")
		case !known:
			return CaseView{}, fmt.Errorf("sender kind %q is not known. Use one of: %s", in.Sender.Kind, strings.Join(sortedKeys(senderDays), ", "))
		case in.Received < in.LetterDate || in.Received > asOf:
			return CaseView{}, errors.New("received_date must be on or after the letter's date, and not in the future")
		case !has([]string{"before_payment", "after_payment"}, in.Stage):
			return CaseView{}, errors.New("stage must be before_payment or after_payment")
		case len(in.ClaimIDs) == 0:
			return CaseView{}, errors.New("list the claim_ids the letter asks about")
		case in.PrintedDue != "" && in.PrintedDue < in.LetterDate:
			return CaseView{}, errors.New("printed_due_date is before the letter's date")
		}
		for _, k := range in.AsksFor {
			if recordKinds[k] == "" {
				return CaseView{}, fmt.Errorf("asks_for has %q. Use any of: %s", k, strings.Join(kindOrder, ", "))
			}
		}
		c := Case{CaseID: b.next("AU"), AgencyID: in.AgencyID, AgencyName: in.AgencyName, Sender: in.Sender, Reference: in.Reference, LetterDate: in.LetterDate, Received: in.Received, Stage: in.Stage, Demand: in.Demand, PrintedDue: in.PrintedDue, AsksFor: in.AsksFor, OpenedOn: asOf, Status: "open"}
		switch {
		case in.PrintedDue != "":
			c.Due, c.DueWhy = in.PrintedDue, "the date printed on the letter"
			if days > 0 && in.LetterDate.Add(days) != in.PrintedDue {
				c.DueWhy += fmt.Sprintf(" (the rule gives %d days, which would be %s)", days, in.LetterDate.Add(days))
			}
		case days > 0:
			c.Due, c.DueWhy = in.LetterDate.Add(days), fmt.Sprintf("the rule: %d days from the letter's date", days)
		default:
			c.DueWhy = "nothing yet. No date is printed and no rule was confirmed for this sender. Ask the sender, then use letter_extend"
		}
		seen := map[string]bool{}
		for _, id := range in.ClaimIDs {
			if seen[id] {
				return CaseView{}, fmt.Errorf("claim %s is listed twice", id)
			}
			seen[id] = true
			x := CaseClaim{ClaimID: id}
			if s := b.s.claims[claimKey{in.AgencyID, id}]; s != nil {
				x.TripID, x.File = s.TripID, s.billed()
			}
			c.Claims = append(c.Claims, x)
		}
		b.write(software, "letter_added", ids{agency: c.AgencyID, ref: c.CaseID}, c)
		return b.seeCase(b.s.cases[c.CaseID], asOf)
	})
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Need is one record the case should hold for one claim.
type Need struct {
	ClaimID string   `json:"claim_id"`
	Kind    string   `json:"kind"`
	Why     string   `json:"why"`
	Sources []string `json:"sources"`
	Have    bool     `json:"have"`
}

// needs lists the records that prove a claim, from what the claim itself says.
func needs(k *kept, asked []string) []Need {
	var out []Need
	add := func(kind, why string, src ...string) {
		if !slices.ContainsFunc(out, func(n Need) bool { return n.Kind == kind }) {
			out = append(out, Need{Kind: kind, Why: why, Sources: src})
		}
	}
	add("run_report", "It shows what was wrong with the patient, the care given and the miles.", "keep-records")
	add("mileage_record", "It proves the loaded miles.", "loaded-miles")
	add("signature_form", "It lets the agency bill.", "signature")
	add("crew_certificates", "They prove the crew was qualified that day.", "crew-papers")
	if k != nil {
		t := k.Trip
		b, _ := baseLine(k.Claim)
		if levelCodes[b.HCPCS].emergency || !blank(t.Care.ALSAssessmentBy) {
			add("dispatch_record", "It shows the 911 call, the reported problem and the immediate response.", "emergency", "als-assessment")
		}
		if t.Signature != nil && t.Signature.Kind == "crew" {
			add("facility_proof", "The crew signed, so the facility's statement or record must back it.", "signature-facility")
		}
		if b.HCPCS == "A0426" || b.HCPCS == "A0428" {
			switch {
			case t.PCS != nil:
				add("physician_certification", "Non-emergency trips need it.", "pcs-other", "pcs-repetitive")
			case !no(t.Patient.UnderPhysicianCare):
				add("certification_attempts", "There is no certification, so the file must prove it was asked for.", "pcs-late")
			}
			if yes(t.Call.Repetitive) {
				add("facility_records", "A repeating trip needs records beyond the certification that explain why an ambulance was needed.", "pcs-not-proof")
			}
		}
		if k.Claim.Authorization != "" {
			add("prior_authorization", "The claim carries an authorization number.", "keep-records")
		}
	}
	for _, a := range asked {
		add(a, "The letter asks for it.", "no-answer")
	}
	return out
}

type RecordIn struct {
	AsOf    Date   `json:"as_of,omitempty"`
	CaseID  string `json:"case_id"`
	ClaimID string `json:"claim_id,omitempty"` // leave out for a record that covers the whole case
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Path    string `json:"path"`
	MadeOn  Date   `json:"made_on"` // the day the record itself was made
	Shows   *Shows `json:"shows,omitempty"`
}

// Shows is whose record it is, as read off the page by whoever added it.
type Shows struct {
	LastName      string `json:"last_name"`
	FirstName     string `json:"first_name"`
	BirthDate     Date   `json:"birth_date,omitempty"`
	DateOfService Date   `json:"date_of_service,omitempty"`
}

// RecordAdd puts a document in a case. A record that belongs to another patient
// or another day is refused.
func (b *Book) RecordAdd(in RecordIn) (CaseView, error) {
	return do(b, func() (CaseView, error) {
		c, err := b.openedCase(in.CaseID)
		if err != nil {
			return CaseView{}, err
		}
		asOf := b.day(in.AsOf)
		i := slices.IndexFunc(c.Claims, func(x CaseClaim) bool { return x.ClaimID == in.ClaimID })
		switch {
		case in.ClaimID != "" && i < 0:
			return CaseView{}, fmt.Errorf("claim %q is not in %s. Sending records nobody asked for breaks the patient's privacy", in.ClaimID, c.CaseID)
		case recordKinds[in.Kind] == "" || in.Kind == "claim_copy":
			return CaseView{}, fmt.Errorf("record kind %q cannot be added. Use one of: %s", in.Kind, strings.Join(kindOrder[1:], ", "))
		case in.ClaimID == "" && !has(wholeCase, in.Kind):
			return CaseView{}, fmt.Errorf("a %s belongs to one claim, so give its claim_id", words(in.Kind))
		case blank(in.Title) || in.MadeOn == "" || in.MadeOn > asOf:
			return CaseView{}, errors.New("give a title, and made_on, the day the record was made")
		}
		r := Record{RecordID: b.next("RE"), CaseID: c.CaseID, ClaimID: in.ClaimID, Kind: in.Kind, Title: strings.TrimSpace(in.Title), MadeOn: in.MadeOn, AddedOn: asOf}
		if in.ClaimID != "" {
			k, err := b.frozen(c.Claims[i])
			if err != nil {
				return CaseView{}, err
			}
			switch {
			case in.Shows == nil:
				r.Problems = append(r.Problems, r.RecordID+": nobody confirmed whose record this is.")
			case k == nil:
				r.Problems = append(r.Problems, r.RecordID+": the claim is not on file, so whose record this is could not be compared.")
			default:
				if why := in.Shows.wrong(k.Trip); why != "" {
					return CaseView{}, fmt.Errorf("this record is for another patient or day: %s. It was not added", why)
				}
			}
		}
		if in.MadeOn > c.LetterDate {
			r.Problems = append(r.Problems, r.RecordID+": it was made on "+string(in.MadeOn)+", after the letter. The index says so. Never pass it off as older.")
		}
		raw, err := os.ReadFile(in.Path) //nolint:gosec // the caller chooses the record
		if err != nil {
			return CaseView{}, fmt.Errorf("the record could not be opened: %w", err)
		}
		if r.Format, r.Pages, err = inspect(raw); err != nil {
			return CaseView{}, err
		}
		if r.File, err = putFile(b.dir, raw); err != nil {
			return CaseView{}, err
		}
		for _, o := range c.records {
			if o.File == r.File && o.Removed == "" && o.ClaimID != r.ClaimID {
				r.Problems = append(r.Problems, fmt.Sprintf("%s: it is the same file as %s, which is filed under claim %s.", r.RecordID, o.RecordID, o.ClaimID))
			}
		}
		b.write(software, "record_added", ids{agency: c.AgencyID, claim: r.ClaimID, ref: c.CaseID}, r)
		return b.seeCase(b.s.cases[c.CaseID], asOf)
	})
}

func (s Shows) wrong(t Trip) string {
	switch p := t.Patient; {
	case plain(s.LastName) != plain(p.LastName) || plain(s.FirstName) != plain(p.FirstName):
		return "the name is different"
	case s.BirthDate != "" && s.BirthDate != p.BirthDate:
		return "the birth date is different"
	case s.DateOfService != "" && s.DateOfService != t.DateOfService:
		return "the date of service is different"
	}
	return ""
}

type RecordRemoveIn struct {
	Signer
	AsOf     Date   `json:"as_of,omitempty"`
	CaseID   string `json:"case_id"`
	RecordID string `json:"record_id"`
	Reason   string `json:"reason"`
}

// RecordRemove takes a document out of a case. The document stays stored and the
// reason stays in the log.
func (b *Book) RecordRemove(in RecordRemoveIn) (CaseView, error) {
	return do(b, func() (CaseView, error) {
		c, err := b.openedCase(in.CaseID)
		if err != nil {
			return CaseView{}, err
		}
		i := slices.IndexFunc(c.records, func(r *Record) bool { return r.RecordID == in.RecordID && r.Removed == "" })
		if i < 0 {
			return CaseView{}, fmt.Errorf("record %q is not in %s", in.RecordID, c.CaseID)
		}
		who, err := b.sign(in.Signer, mayPackets)
		if err != nil {
			return CaseView{}, err
		}
		if blank(in.Reason) {
			return CaseView{}, errors.New("say why in \"reason\"")
		}
		r := *c.records[i]
		r.Removed = in.Reason
		b.write(who, "record_removed", ids{agency: c.AgencyID, claim: r.ClaimID, ref: c.CaseID}, r)
		return b.seeCase(b.s.cases[c.CaseID], b.day(in.AsOf))
	})
}

func (b *Book) openedCase(id string) (Case, error) {
	c := b.s.cases[id]
	if c == nil {
		return Case{}, fmt.Errorf("there is no case %q", id)
	}
	if c.Status == "closed" {
		return Case{}, fmt.Errorf("%s is closed", id)
	}
	return *c, nil
}

func (b *Book) frozen(x CaseClaim) (*kept, error) {
	if x.File == "" {
		return nil, nil //nolint:nilnil // nil means the claim was never on file
	}
	k := new(kept)
	if err := b.fetch(x.File, k); err != nil {
		return nil, fmt.Errorf("claim %s: %w", x.ClaimID, err)
	}
	return k, nil
}

// CaseView is a case as it stands today.
type CaseView struct {
	Case
	DaysLeft   *int     `json:"days_left,omitempty"`
	Words      string   `json:"words"`
	Needs      []Need   `json:"needs"`
	Missing    []string `json:"missing"`
	Problems   []string `json:"problems"`
	Next       []string `json:"next"`
	Records    []Record `json:"records"`
	Sources    []Source `json:"sources"`
	Unverified []string `json:"unverified,omitempty"`
}

func (b *Book) seeCase(c *Case, asOf Date) (CaseView, error) {
	v := CaseView{Case: *c, Needs: []Need{}, Missing: []string{}, Problems: []string{}, Next: []string{}, Records: []Record{}}
	used := []string{"no-answer", "do-not-alter", "late-entries", "keep-7-years"}
	if senderDays[c.Sender.Kind] == 45 {
		used = append(used, "answer-45", "answer-45-before-pay")
		v.Unverified = append(v.Unverified, "U-letter-late")
	} else if c.Sender.Kind == "upic" {
		used = append(used, "answer-30")
		v.Unverified = append(v.Unverified, "U-letter-late")
	} else {
		v.Unverified = append(v.Unverified, "U-letter-due")
	}
	for _, r := range c.records {
		if r.Removed == "" {
			v.Records = append(v.Records, *r)
			v.Problems = append(v.Problems, r.Problems...)
		}
	}
	for _, x := range c.Claims {
		k, err := b.frozen(x)
		if err != nil {
			return CaseView{}, err
		}
		if k == nil {
			v.Missing = append(v.Missing, x.ClaimID+": the claim and its chart are not on file here.")
		} else if now := b.s.claims[claimKey{c.AgencyID, x.ClaimID}]; now != nil && now.File != x.File {
			v.Problems = append(v.Problems, x.ClaimID+": the chart or claim on file changed after the letter was opened. The packet uses the older one. Call a lawyer.")
		}
		for _, n := range needs(k, c.AsksFor) {
			n.ClaimID = x.ClaimID
			n.Have = n.Kind == "claim_copy" && k != nil || slices.ContainsFunc(v.Records, func(r Record) bool { return r.Kind == n.Kind && (r.ClaimID == x.ClaimID || r.ClaimID == "") })
			if !n.Have {
				v.Missing = append(v.Missing, x.ClaimID+": "+recordKinds[n.Kind]+". "+n.Why)
			}
			used = append(used, n.Sources...)
			v.Needs = append(v.Needs, n)
		}
	}
	if c.lawyer() {
		v.Next = append(v.Next, "Call a health care lawyer before anything is sent or said.")
		v.Unverified = append(v.Unverified, "U-lawyer")
	}
	v.Next = append(v.Next, "Keep every record as it is. Do not correct, add to or delete a chart that is under review.")
	switch {
	case c.Status == "closed":
		v.Words, v.Next = "Closed: "+c.Outcome, []string{}
	case c.Status == "sent":
		v.Words, v.Next = "Sent on "+string(c.Sent.On)+". Waiting for the result.", []string{}
	case c.Due == "":
		v.Words = "No due date is known. Get one from the sender in writing today."
	default:
		n := Days(asOf, c.Due)
		v.DaysLeft = &n
		switch {
		case n < 0:
			v.Words = count(-n, "day") + " late. Send what you have, and tell the sender why. They may accept it late for good cause."
		case n == 0:
			v.Words = "Due today."
		default:
			v.Words = count(n, "day") + " left."
		}
	}
	v.Sources = cited(used)
	return v, nil
}

func (c *Case) lawyer() bool {
	return c.Demand || has([]string{"oig", "justice_department", "court"}, c.Sender.Kind)
}

type LettersIn struct {
	AsOf     Date   `json:"as_of,omitempty"`
	AgencyID string `json:"agency_id,omitempty"`
	CaseID   string `json:"case_id,omitempty"`
	All      bool   `json:"all,omitempty"` // include the closed ones
}

type LettersOut struct {
	AsOf    Date       `json:"as_of"`
	Letters []CaseView `json:"letters"`
}

// Letters lists audit letters with their countdown, soonest first.
func (b *Book) Letters(in LettersIn) (LettersOut, error) {
	out := LettersOut{b.day(in.AsOf), []CaseView{}}
	for _, c := range b.allCases() {
		if (in.AgencyID == "" || c.AgencyID == in.AgencyID) && (in.CaseID == "" || c.CaseID == in.CaseID) && (in.All || in.CaseID != "" || c.Status != "closed") {
			v, err := b.seeCase(c, out.AsOf)
			if err != nil {
				return out, err
			}
			out.Letters = append(out.Letters, v)
		}
	}
	slices.SortStableFunc(out.Letters, func(x, y CaseView) int { return strings.Compare(string(x.Due), string(y.Due)) })
	return out, nil
}

type LetterExtendIn struct {
	Signer
	AsOf   Date   `json:"as_of,omitempty"`
	CaseID string `json:"case_id"`
	Due    Date   `json:"due_date"`
	Proof  string `json:"proof"`
}

// LetterExtend records a new due date the sender gave.
func (b *Book) LetterExtend(in LetterExtendIn) (CaseView, error) {
	return do(b, func() (CaseView, error) {
		c, err := b.openedCase(in.CaseID)
		if err != nil {
			return CaseView{}, err
		}
		who, err := b.sign(in.Signer, mayPackets)
		if err != nil {
			return CaseView{}, err
		}
		if in.Due < c.LetterDate || blank(in.Proof) {
			return CaseView{}, errors.New("give the new due_date, and in \"proof\" who gave it and where that is written")
		}
		c.Due, c.DueWhy = in.Due, "the sender: "+in.Proof
		b.write(who, "letter_extended", ids{agency: c.AgencyID, ref: c.CaseID}, c)
		return b.seeCase(b.s.cases[c.CaseID], b.day(in.AsOf))
	})
}

type LetterCloseIn struct {
	Signer
	AsOf    Date   `json:"as_of,omitempty"`
	CaseID  string `json:"case_id"`
	Outcome string `json:"outcome"`
}

// LetterClose records how the audit ended.
func (b *Book) LetterClose(in LetterCloseIn) (CaseView, error) {
	return do(b, func() (CaseView, error) {
		c, err := b.openedCase(in.CaseID)
		if err != nil {
			return CaseView{}, err
		}
		who, err := b.sign(in.Signer, mayPackets)
		if err != nil {
			return CaseView{}, err
		}
		if blank(in.Outcome) {
			return CaseView{}, errors.New("say in \"outcome\" what the sender decided")
		}
		c.Status, c.Outcome = "closed", in.Outcome
		b.write(who, "letter_closed", ids{agency: c.AgencyID, ref: c.CaseID}, c)
		return b.seeCase(b.s.cases[c.CaseID], b.day(in.AsOf))
	})
}

func pdfRules() *model.Configuration {
	c := model.NewStatelessConfiguration() // reads and writes nothing in the user's own folders
	c.ValidationMode = model.ValidationRelaxed
	return c
}

// inspect says what a file is and how many pages it has, and refuses one that an
// auditor could not open.
func inspect(raw []byte) (format string, pages int, err error) {
	switch {
	case bytes.HasPrefix(raw, []byte("%PDF-")):
		n, err := api.PageCount(context.Background(), bytes.NewReader(raw), pdfRules())
		if err != nil || n == 0 {
			return "", 0, errors.New("the PDF could not be opened. It may be damaged or need a password. Save it again without one")
		}
		return "pdf", n, nil
	case bytes.HasPrefix(raw, []byte("\xff\xd8\xff")), bytes.HasPrefix(raw, []byte("\x89PNG")):
		if _, err := toPDF("picture", raw); err != nil {
			return "", 0, err
		}
		return "picture", 1, nil
	case len(bytes.TrimSpace(raw)) > 0 && !bytes.ContainsRune(raw, 0):
		return "text", pagesOf(string(raw)), nil
	}
	return "", 0, errors.New("the record must be a PDF, a JPEG, a PNG or plain text")
}

func toPDF(format string, raw []byte) ([]byte, error) {
	switch format {
	case "pdf":
		return raw, nil
	case "text":
		return textPDF(string(raw)), nil
	}
	var out bytes.Buffer
	imp, err := api.Import("form:Letter, pos:c, scale:0.9 rel", types.POINTS)
	if err == nil {
		err = api.ImportImages(context.Background(), nil, &out, []io.Reader{bytes.NewReader(raw)}, imp, pdfRules())
	}
	if err != nil {
		return nil, fmt.Errorf("the picture could not be put on a page: %w", err)
	}
	return out.Bytes(), nil
}

type PacketIn struct {
	AsOf   Date   `json:"as_of,omitempty"`
	CaseID string `json:"case_id"`
	SaveTo string `json:"save_to"` // where to write the PDF for a person to read
}

type PacketOut struct {
	Packet
	SHA256      string   `json:"sha256"`
	Acknowledge []string `json:"must_acknowledge"`
	DaysLeft    *int     `json:"days_left,omitempty"`
	Words       string   `json:"words"`
	SavedTo     string   `json:"saved_to"`
}

// MakePacket gathers a case into one PDF with an index, then puts it in front of
// a person. It never sends anything.
func (b *Book) MakePacket(in PacketIn) (PacketOut, error) {
	return do(b, func() (PacketOut, error) {
		c, err := b.openedCase(in.CaseID)
		if err != nil {
			return PacketOut{}, err
		}
		if c.Status == "sent" {
			return PacketOut{}, fmt.Errorf("%s was already sent", c.CaseID)
		}
		if blank(in.SaveTo) {
			return PacketOut{}, errors.New("give save_to, the file to write, so a person can read the packet before approving it")
		}
		asOf := b.day(in.AsOf)
		v, err := b.seeCase(&c, asOf)
		if err != nil {
			return PacketOut{}, err
		}
		p := Packet{MadeOn: asOf, Missing: v.Missing, Items: []PacketItem{}, Holds: []string{}}
		raw, err := b.assemble(&c, v, &p)
		if err != nil {
			return PacketOut{}, err
		}
		if p.File, err = putFile(b.dir, raw); err != nil {
			return PacketOut{}, err
		}
		if err := writeWhole(in.SaveTo, raw); err != nil {
			return PacketOut{}, fmt.Errorf("the packet could not be saved: %w", err)
		}
		ack := append(slices.Clone(v.Missing), v.Problems...)
		if c.lawyer() {
			ack = append(ack, "A lawyer has read the letter and this packet.")
		}
		a := b.ask("packet", c.AgencyID, c.CaseID, p.File, fmt.Sprintf("Send %s for %s to %s, reference %s", count(p.Pages, "page"), count(len(c.Claims), "claim"), c.Sender.Name, c.Reference), ack, asOf)
		p.ApprovalID = a.ApprovalID
		c.Packet = &p
		b.write(software, "packet_made", ids{agency: c.AgencyID, ref: c.CaseID}, c)
		return PacketOut{p, p.File, a.Acknowledge, v.DaysLeft, v.Words, in.SaveTo}, nil
	})
}

func (b *Book) assemble(c *Case, v CaseView, p *Packet) ([]byte, error) {
	type part struct {
		item PacketItem
		pdf  []byte
	}
	var parts []part
	test := false
	add := func(r Record, raw []byte) error {
		pdf, err := toPDF(r.Format, raw)
		if err != nil {
			return fmt.Errorf("%s: %w", r.RecordID, err)
		}
		parts = append(parts, part{PacketItem{Number: len(parts) + 1, ClaimID: r.ClaimID, Kind: r.Kind, Title: r.Title, To: r.Pages, MadeOn: r.MadeOn, SHA256: sum(raw)}, pdf})
		return nil
	}
	heads := map[string]string{}
	for _, x := range append(slices.Clone(c.Claims), CaseClaim{}) { // the empty one is for whole-case records
		if x.File != "" {
			k, err := b.frozen(x)
			if err != nil {
				return nil, err
			}
			test = test || k.Claim.TestData
			heads[x.ClaimID] = fmt.Sprintf("Patient %s, %s   Date of service %s", k.Trip.Patient.LastName, k.Trip.Patient.FirstName, k.Trip.DateOfService)
			text := claimText(k, p.MadeOn)
			if err := add(Record{ClaimID: x.ClaimID, Kind: "claim_copy", Title: recordKinds["claim_copy"], Format: "text", Pages: pagesOf(text), MadeOn: p.MadeOn}, []byte(text)); err != nil {
				return nil, err
			}
		}
		for _, kind := range kindOrder {
			for _, r := range v.Records {
				if r.Kind != kind || r.ClaimID != x.ClaimID {
					continue
				}
				raw, err := getFile(b.dir, r.File)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", r.RecordID, err)
				}
				if err := add(r, raw); err != nil {
					return nil, err
				}
				p.Holds = append(p.Holds, r.RecordID)
			}
		}
	}
	if len(parts) == 0 {
		return nil, errors.New("there is nothing to put in the packet yet")
	}
	index := func() string {
		var t strings.Builder
		fmt.Fprintf(&t, "# RECORDS SENT IN ANSWER TO A REQUEST\n\nCase          %s\nReference     %s\nTo            %s\n              %s\nFrom          %s\nLetter dated  %s\nDue           %s\nPut together  %s\nPages         %d\n", c.CaseID, c.Reference, c.Sender.Name, c.Sender.Address, c.AgencyName, c.LetterDate, orElse(string(c.Due), "not stated"), p.MadeOn, p.Pages)
		on := "\x00"
		for _, q := range parts {
			i := q.item
			if i.ClaimID != on {
				on = i.ClaimID
				if on == "" {
					t.WriteString("\n# For every claim\n")
				} else {
					fmt.Fprintf(&t, "\n# Claim %s\n%s\n", on, heads[on])
				}
				fmt.Fprintf(&t, "%3s  %-36s %-11s %-10s  %s\n", "No.", "Record", "Pages", "Made on", "Fingerprint")
			}
			title := []rune(latin(recordKinds[i.Kind] + ": " + i.Title))
			if strings.HasPrefix(strings.ToLower(i.Title), strings.ToLower(recordKinds[i.Kind])) {
				title = []rune(latin(i.Title))
			}
			fmt.Fprintf(&t, "%3d  %-36s %-11s %-10s  %s\n", i.Number, string(title[:min(36, len(title))]), pageRange(i.From, i.To), i.MadeOn, i.SHA256[:16])
			if i.Kind != "claim_copy" && i.MadeOn > c.LetterDate {
				t.WriteString("     This record was made after the request was received.\n")
			}
		}
		t.WriteString("\nFingerprint is the first 16 characters of each file's SHA-256.\n")
		fmt.Fprintf(&t, "Agency record log when this was put together: line %d,\n%s\n", b.last.Seq, b.last.Hash)
		return t.String()
	}
	front := pagesOf(index()) // page numbers have a fixed width, so this does not change
	at := front
	for i := range parts {
		n := parts[i].item.To
		parts[i].item.From, parts[i].item.To = at+1, at+n
		at += n
		p.Items = append(p.Items, parts[i].item)
	}
	p.Pages = at
	files := []io.ReadSeeker{bytes.NewReader(textPDF(index()))}
	for _, q := range parts {
		files = append(files, bytes.NewReader(q.pdf))
	}
	var whole, out bytes.Buffer
	ctx := context.Background()
	if err := api.MergeRaw(ctx, files, &whole, false, pdfRules()); err != nil {
		return nil, fmt.Errorf("the records could not be joined: %w", err)
	}
	stamp := c.CaseID + "   page %p of %P"
	if test {
		stamp = "TEST - MADE-UP DATA   " + stamp
	}
	wm, err := api.TextWatermark(ctx, stamp, "font:Courier, points:8, scale:1 abs, pos:bc, off:0 14, rot:0, fillcol:#000000, op:1", true, false, types.POINTS, pdfRules())
	if err == nil {
		err = api.AddWatermarks(ctx, bytes.NewReader(whole.Bytes()), &out, nil, wm, pdfRules())
	}
	if err != nil {
		return nil, fmt.Errorf("the pages could not be numbered: %w", err)
	}
	if n, err := api.PageCount(ctx, bytes.NewReader(out.Bytes()), pdfRules()); err != nil || n != p.Pages {
		return nil, fmt.Errorf("the packet has %d pages and its index says %d", n, p.Pages)
	}
	return out.Bytes(), nil
}

func pageRange(from, to int) string {
	if from == to {
		return strconv.Itoa(from)
	}
	return fmt.Sprintf("%d-%d", from, to)
}

func orElse(s, other string) string {
	if blank(s) {
		return other
	}
	return s
}

// claimText prints a claim as it was billed.
func claimText(k *kept, on Date) string {
	c := k.Claim
	var t strings.Builder
	fmt.Fprintf(&t, "# CLAIM AS BILLED\nPrinted from the billing records on %s.\n\nClaim              %s\nTrip               %s\nDate of service    %s\nAgency             %s\nNPI                %s\n\nPatient            %s, %s\nBirth date         %s\nMember number      %s\nPayer              %s\n\nPicked up at       %s\n                   %s, %s, %s %s\nTaken to           %s\n                   %s, %s, %s %s\nMiles              %s\n",
		on, c.ClaimID, c.TripID, c.DateOfService, c.Agency.Name, c.Agency.NPI, c.Patient.LastName, c.Patient.FirstName, c.Patient.BirthDate, c.Payer.MemberID, c.Payer.Name,
		c.Ambulance.Origin.Name, c.Ambulance.Origin.Address.Street, c.Ambulance.Origin.Address.City, c.Ambulance.Origin.Address.State, c.Ambulance.Origin.Address.Zip,
		c.Ambulance.Destination.Name, c.Ambulance.Destination.Address.Street, c.Ambulance.Destination.Address.City, c.Ambulance.Destination.Address.State, c.Ambulance.Destination.Address.Zip, c.Ambulance.Miles)
	fmt.Fprintf(&t, "\n# %-8s %-10s %8s %14s\n", "Code", "Modifiers", "Units", "Charge")
	for _, l := range c.Lines {
		fmt.Fprintf(&t, "%-8s %-10s %8s %14s\n", l.HCPCS, strings.Join(l.Modifiers, " "), l.Units, dollars(l.ChargeCents))
	}
	fmt.Fprintf(&t, "%-8s %-10s %8s %14s\n\nDiagnoses          %s\n", "Total", "", "", dollars(c.TotalCents), strings.Join(c.Diagnoses, ", "))
	if c.Authorization != "" {
		fmt.Fprintf(&t, "Authorization      %s\n", c.Authorization)
	}
	return t.String()
}

type PacketSentIn struct {
	Signer
	AsOf   Date   `json:"as_of,omitempty"`
	CaseID string `json:"case_id"`
	SentOn Date   `json:"sent_on,omitempty"`
	Method string `json:"method"`
	Proof  string `json:"proof"`
}

// PacketSent records that a person sent the approved packet, and lists it as a
// disclosure for each patient in it.
func (b *Book) PacketSent(in PacketSentIn) (CaseView, error) {
	return do(b, func() (CaseView, error) {
		c, err := b.openedCase(in.CaseID)
		if err != nil {
			return CaseView{}, err
		}
		asOf := b.day(in.AsOf)
		if in.SentOn == "" {
			in.SentOn = asOf
		}
		inside := []string{}
		for _, r := range c.records {
			if r.Removed == "" {
				inside = append(inside, r.RecordID)
			}
		}
		switch {
		case c.Status == "sent":
			return CaseView{}, fmt.Errorf("%s was already sent on %s", c.CaseID, c.Sent.On)
		case c.Packet == nil:
			return CaseView{}, errors.New("make the packet first")
		case !b.isApproved(c.Packet.ApprovalID, c.Packet.File):
			return CaseView{}, fmt.Errorf("a person must approve the packet first (%s)", c.Packet.ApprovalID)
		case !sameSet(inside, c.Packet.Holds):
			return CaseView{}, errors.New("records were added or removed after this packet was made. Make it again and have it approved")
		case blank(in.Method) || blank(in.Proof) || in.SentOn > asOf || in.SentOn < c.Packet.MadeOn:
			return CaseView{}, errors.New("give the method, the proof (such as a tracking number), and a sent_on date from the day it was made to today")
		}
		who, err := b.sign(in.Signer, mayPackets)
		if err != nil {
			return CaseView{}, err
		}
		c.Status, c.Sent = "sent", &PacketSent{in.SentOn, in.Method, in.Proof, in.By}
		b.write(who, "packet_sent", ids{agency: c.AgencyID, ref: c.CaseID}, c)
		for _, x := range c.Claims {
			if x.File == "" {
				continue
			}
			kinds := []string{}
			for _, i := range c.Packet.Items {
				if i.ClaimID == x.ClaimID {
					kinds = append(kinds, strings.ToLower(recordKinds[i.Kind]))
				}
			}
			d := Disclosure{DisclosureID: b.next("DI"), AgencyID: c.AgencyID, ClaimID: x.ClaimID, TripID: x.TripID, Kind: "audit_packet", To: c.Sender, Purpose: "Answer to the request with reference " + c.Reference, What: strings.Join(kinds, ", "), Status: "sent", SentOn: in.SentOn, Method: in.Method, Proof: in.Proof, CaseID: c.CaseID}
			b.write(who, "disclosure_saved", ids{agency: c.AgencyID, trip: x.TripID, claim: x.ClaimID, ref: d.DisclosureID}, d)
		}
		return b.seeCase(b.s.cases[c.CaseID], asOf)
	})
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}
