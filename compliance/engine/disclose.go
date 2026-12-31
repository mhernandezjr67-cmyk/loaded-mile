package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Disclosure is anything told to someone outside the agency: a self-disclosure,
// a notice to a payer, a release of records, or an audit packet that was sent.
type Disclosure struct {
	DisclosureID string   `json:"disclosure_id"`
	AgencyID     string   `json:"agency_id"`
	ClaimID      string   `json:"claim_id,omitempty"`
	TripID       string   `json:"trip_id,omitempty"`
	Kind         string   `json:"kind"`
	To           Contact  `json:"to"`
	Purpose      string   `json:"purpose"`
	What         string   `json:"what"`
	Overpayments []string `json:"overpayment_ids,omitempty"`
	CaseID       string   `json:"case_id,omitempty"`
	File         string   `json:"file,omitempty"` // the text a person approves
	ApprovalID   string   `json:"approval_id,omitempty"`
	Status       string   `json:"status"` // draft or sent
	SentOn       Date     `json:"sent_on,omitempty"`
	Method       string   `json:"method,omitempty"`
	Proof        string   `json:"proof,omitempty"`
}

var disclosureKinds = []string{"self_disclosure", "payer_notice", "record_release", "other"}

func init() {
	readers["disclosure_saved"] = reads(func(b *Book, _ Entry, d *Disclosure) {
		if b.s.disclosures[d.DisclosureID] == nil {
			b.s.count["DI"]++
		}
		b.s.disclosures[d.DisclosureID] = d
	})
}

type DisclosureIn struct {
	AsOf         Date     `json:"as_of,omitempty"`
	AgencyID     string   `json:"agency_id"`
	ClaimID      string   `json:"claim_id,omitempty"`
	Kind         string   `json:"kind"`
	To           Contact  `json:"to"`
	Purpose      string   `json:"purpose"`
	What         string   `json:"what"`
	Overpayments []string `json:"overpayment_ids,omitempty"`
}

type DisclosureOut struct {
	Disclosure
	Text        string   `json:"text"`
	SHA256      string   `json:"sha256"`
	Acknowledge []string `json:"must_acknowledge"`
	Sources     []Source `json:"sources"`
	Unverified  []string `json:"unverified,omitempty"`
}

// DisclosureDraft writes up the facts and puts them in front of a person. It
// never sends anything.
func (b *Book) DisclosureDraft(in DisclosureIn) (DisclosureOut, error) {
	return do(b, func() (DisclosureOut, error) {
		if blank(in.AgencyID) || blank(in.To.Name) || blank(in.Purpose) || blank(in.What) || !has(disclosureKinds, in.Kind) {
			return DisclosureOut{}, fmt.Errorf("give agency_id, to, purpose, what and a kind: %s", strings.Join(disclosureKinds, ", "))
		}
		asOf := b.day(in.AsOf)
		d := Disclosure{DisclosureID: b.next("DI"), AgencyID: in.AgencyID, ClaimID: in.ClaimID, Kind: in.Kind, To: in.To, Purpose: in.Purpose, What: in.What, Overpayments: in.Overpayments, Status: "draft"}
		if in.ClaimID != "" {
			c := b.s.claims[claimKey{in.AgencyID, in.ClaimID}]
			if c == nil {
				return DisclosureOut{}, fmt.Errorf("claim %q is not on file", in.ClaimID)
			}
			d.TripID = c.TripID
		} else if in.Kind == "record_release" {
			return DisclosureOut{}, errors.New("a record release needs the claim_id it is about")
		}
		out := DisclosureOut{Acknowledge: []string{}}
		used := []string{"disclose-list"}
		t := fmt.Sprintf("To: %s\n    %s\nDate: %s\nPurpose: %s\n\n%s\n", d.To.Name, d.To.Address, asOf, d.Purpose, d.What)
		total := int64(0)
		for _, id := range d.Overpayments {
			o := b.s.overpayments[id]
			if o == nil || o.AgencyID != d.AgencyID {
				return DisclosureOut{}, fmt.Errorf("overpayment %q is not this agency's", id)
			}
			amount := "amount not known yet"
			if o.AmountCents != nil {
				amount, total = dollars(*o.AmountCents), total+*o.AmountCents
			} else {
				out.Acknowledge = append(out.Acknowledge, id+": the amount is not known yet.")
			}
			t += fmt.Sprintf("\n%s  claim %s  %s\n    Payer: %s\n    Cause: %s\n    Found on %s by %s. Identified on %s.\n", id, orElse(o.ClaimID, "not listed"), amount, o.PayerName, o.Cause, o.FoundOn, o.FoundBy, orElse(string(o.IdentifiedOn), "not decided"))
		}
		if len(d.Overpayments) > 0 {
			t += "\nTotal of the amounts known: " + dollars(total) + "\n"
		}
		switch in.Kind {
		case "self_disclosure":
			out.Acknowledge = append(out.Acknowledge, "A lawyer has read this and will finish the form.")
			out.Unverified = append(out.Unverified, "U-self-disclosure", "U-lawyer")
			used = append(used, "self-disclosure", "return-paused")
		case "record_release":
			out.Acknowledge = append(out.Acknowledge, "The person or office asking was identified and may have these records.", "Only the records needed for this purpose are included.")
			used = append(used, "disclose-minimum", "disclose-oversight")
		}
		var err error
		if d.File, err = putFile(b.dir, []byte(t)); err != nil {
			return DisclosureOut{}, err
		}
		a := b.ask("disclosure", d.AgencyID, d.DisclosureID, d.File, fmt.Sprintf("Tell %s: %s", d.To.Name, d.Purpose), out.Acknowledge, asOf)
		d.ApprovalID = a.ApprovalID
		b.write(software, "disclosure_saved", ids{agency: d.AgencyID, trip: d.TripID, claim: d.ClaimID, ref: d.DisclosureID}, d)
		out.Disclosure, out.Text, out.SHA256, out.Sources = d, t, d.File, cited(used)
		return out, nil
	})
}

type DisclosureSentIn struct {
	Signer
	AsOf         Date   `json:"as_of,omitempty"`
	DisclosureID string `json:"disclosure_id"`
	SentOn       Date   `json:"sent_on,omitempty"`
	Method       string `json:"method"`
	Proof        string `json:"proof"`
}

// DisclosureSent records that a person sent an approved disclosure.
func (b *Book) DisclosureSent(in DisclosureSentIn) (Disclosure, error) {
	return do(b, func() (Disclosure, error) {
		old := b.s.disclosures[in.DisclosureID]
		if old == nil {
			return Disclosure{}, fmt.Errorf("there is no disclosure %q", in.DisclosureID)
		}
		who, err := b.sign(in.Signer, mayDisclose)
		if err != nil {
			return Disclosure{}, err
		}
		asOf := b.day(in.AsOf)
		if in.SentOn == "" {
			in.SentOn = asOf
		}
		switch {
		case old.Status == "sent":
			return Disclosure{}, fmt.Errorf("%s was already sent", old.DisclosureID)
		case !b.isApproved(old.ApprovalID, old.File):
			return Disclosure{}, fmt.Errorf("a person must approve it first (%s)", old.ApprovalID)
		case blank(in.Method) || blank(in.Proof) || in.SentOn > asOf:
			return Disclosure{}, errors.New("give the method, the proof, and a sent_on date that is not in the future")
		}
		d := *old
		d.Status, d.SentOn, d.Method, d.Proof = "sent", in.SentOn, in.Method, in.Proof
		b.write(who, "disclosure_saved", ids{agency: d.AgencyID, trip: d.TripID, claim: d.ClaimID, ref: d.DisclosureID}, d)
		return d, nil
	})
}

type DisclosuresIn struct {
	AsOf     Date   `json:"as_of,omitempty"`
	AgencyID string `json:"agency_id"`
	ClaimID  string `json:"claim_id,omitempty"` // every disclosure about the same patient
}

type DisclosuresOut struct {
	Disclosures []Disclosure `json:"disclosures"`
	Sources     []Source     `json:"sources"`
	Unverified  []string     `json:"unverified"`
}

// Disclosures lists what was sent out. With a claim_id it is the list a patient
// may ask for: everything sent about them in the last six years.
func (b *Book) Disclosures(in DisclosuresIn) (DisclosuresOut, error) {
	out := DisclosuresOut{Disclosures: []Disclosure{}, Sources: cited([]string{"disclose-list"}), Unverified: []string{"U-accounting"}}
	person := ""
	if in.ClaimID != "" {
		c := b.s.claims[claimKey{in.AgencyID, in.ClaimID}]
		if c == nil {
			return out, fmt.Errorf("claim %q is not on file", in.ClaimID)
		}
		person = c.Facts.Person
	}
	since := Date(b.day(in.AsOf).time().AddDate(-6, 0, 0).Format(dayFormat))
	for i := 1; i <= b.s.count["DI"]; i++ {
		d := b.s.disclosures[fmt.Sprintf("DI-%d", i)]
		if d.AgencyID != in.AgencyID {
			continue
		}
		if person != "" {
			c := b.s.claims[claimKey{d.AgencyID, d.ClaimID}]
			if d.Status != "sent" || d.SentOn < since || c == nil || c.Facts.Person != person {
				continue
			}
		}
		out.Disclosures = append(out.Disclosures, *d)
	}
	return out, nil
}

// Due is one thing that needs someone.
type Due struct {
	Kind     string `json:"kind"`
	AgencyID string `json:"agency_id,omitempty"`
	Ref      string `json:"ref"`
	What     string `json:"what"`
	DueDate  Date   `json:"due_date,omitempty"`
	DaysLeft *int   `json:"days_left,omitempty"`
	Urgent   bool   `json:"urgent"`
}

type TodayIn struct {
	AsOf     Date   `json:"as_of,omitempty"`
	AgencyID string `json:"agency_id,omitempty"`
}

type TodayOut struct {
	AsOf Date  `json:"as_of"`
	Due  []Due `json:"due"`
}

// Today lists everything waiting, with the most urgent first.
func (b *Book) Today(in TodayIn) (TodayOut, error) {
	asOf := b.day(in.AsOf)
	out := TodayOut{asOf, []Due{}}
	add := func(d Due) {
		if in.AgencyID == "" || d.AgencyID == "" || d.AgencyID == in.AgencyID {
			d.Urgent = d.Urgent || d.DaysLeft != nil && *d.DaysLeft <= b.s.settings.RemindDays
			out.Due = append(out.Due, d)
		}
	}
	for _, c := range b.allCases() {
		if c.Status != "open" {
			continue
		}
		v, err := b.seeCase(c, asOf)
		if err != nil {
			return out, err
		}
		add(Due{"audit_letter", c.AgencyID, c.CaseID, fmt.Sprintf("Answer %s, reference %s. %s %s missing.", c.Sender.Name, c.Reference, v.Words, count(len(v.Missing), "record")), c.Due, v.DaysLeft, c.Due == "" || c.lawyer()})
	}
	for _, o := range b.allOverpayments() {
		if o.Status == looking || o.Status == owed {
			k := o.clock(asOf, b.s.settings.InvestigationDays)
			add(Due{"overpayment", o.AgencyID, o.OverpaymentID, k.Words, k.DueDate, k.DaysLeft, o.Status == looking})
		}
	}
	for i := 1; i <= b.s.count["AP"]; i++ {
		if a := b.s.approvals[fmt.Sprintf("AP-%d", i)]; a.Status == waiting {
			add(Due{Kind: "approval", AgencyID: a.AgencyID, Ref: a.ApprovalID, What: a.Summary})
		}
	}
	held := map[string]int{}
	finished := map[string]map[string]bool{}
	for _, c := range b.s.order {
		if c.Decision == review && c.Release == nil && c.SentOn == "" && c.Dropped == "" {
			held[c.AgencyID]++
		}
		if c.Finished != nil && c.Finished.On.month() < asOf.month() && !b.s.pooled[claimKey{c.AgencyID, c.ClaimID}] {
			if finished[c.AgencyID] == nil {
				finished[c.AgencyID] = map[string]bool{}
			}
			finished[c.AgencyID][c.Finished.On.month()] = true
		}
	}
	for _, a := range sortedKeys(held) {
		add(Due{Kind: "claims", AgencyID: a, Ref: a, What: count(held[a], "claim") + " waiting for a person to look."})
	}
	// Every month nobody has drawn yet, the oldest first. A claim recorded late for
	// a month already drawn waits for the next draw.
	drawn := map[claimKey]bool{}
	for _, s := range b.s.samples {
		drawn[claimKey{s.AgencyID, s.Month}] = true
	}
	for _, a := range sortedKeys(finished) {
		for _, m := range sortedKeys(finished[a]) {
			if !drawn[claimKey{a, m}] {
				add(Due{Kind: "sample", AgencyID: a, Ref: m, What: "Draw the sample of claims finished in " + m + "."})
			}
		}
	}
	for i := 1; i <= b.s.count["SM"]; i++ {
		s := b.s.samples[fmt.Sprintf("SM-%d", i)]
		if left := len(s.Claims) - len(s.reviews); left > 0 {
			add(Due{Kind: "sample", AgencyID: s.AgencyID, Ref: s.SampleID, What: count(left, "sampled claim") + " still to review."})
		}
	}
	b.screeningDue(asOf, add)
	for _, id := range sortedKeys(b.s.flags) {
		if f := b.s.flags[id]; f.Answer == nil {
			add(Due{Kind: "pattern", AgencyID: f.AgencyID, Ref: f.FlagID, What: fmt.Sprintf("%s: %g this month, usually %g. Look into it and record what you find.", f.Words, f.ThisMonth, f.Usual)})
		}
	}
	slices.SortStableFunc(out.Due, func(x, y Due) int {
		if x.Urgent != y.Urgent {
			if x.Urgent {
				return -1
			}
			return 1
		}
		return strings.Compare(string(x.DueDate)+"9", string(y.DueDate)+"9")
	})
	return out, nil
}

func (b *Book) screeningDue(asOf Date, add func(Due)) {
	oldest, unsettled := map[string]Date{}, map[string]int{}
	for k, s := range b.s.staff {
		r := b.s.screens[k]
		if r == nil || r.ListDate == "" {
			oldest[k.agency] = "0000"
		}
		if r == nil {
			continue
		}
		if d, ok := oldest[k.agency]; !ok || r.ListDate < d {
			oldest[k.agency] = r.ListDate
		}
		if r.Result == possible {
			unsettled[k.agency]++
		}
		if r.Result == excludedNow {
			add(Due{Kind: "exclusion", AgencyID: k.agency, Ref: s.StaffID, What: "This person is excluded from Federal programs. Keep them off that work.", Urgent: true})
		}
	}
	for _, a := range sortedKeys(oldest) {
		if d := oldest[a]; d == "0000" {
			add(Due{Kind: "screening", AgencyID: a, Ref: a, What: "Some staff were never checked against OIG's exclusion list.", Urgent: true})
		} else if Days(d, asOf) > 31 {
			add(Due{Kind: "screening", AgencyID: a, Ref: a, What: "The exclusion list last used is from " + string(d) + ". Check staff against this month's list."})
		}
	}
	for _, a := range sortedKeys(unsettled) {
		add(Due{Kind: "exclusion", AgencyID: a, Ref: a, What: count(unsettled[a], "possible match") + " on the exclusion list to settle.", Urgent: true})
	}
}
