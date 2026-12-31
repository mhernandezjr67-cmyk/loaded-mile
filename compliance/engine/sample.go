package engine

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

// Sample is one agency's random pick for one month. It is drawn once and never
// drawn again, so nobody can keep drawing until they like the result.
type Sample struct {
	SampleID string   `json:"sample_id"`
	AgencyID string   `json:"agency_id"`
	Month    string   `json:"month"`
	Seed     string   `json:"seed"`
	Pool     int      `json:"pool_count"`
	File     string   `json:"file"` // the full list the sample was drawn from
	Claims   []string `json:"claims"`
	DrawnOn  Date     `json:"drawn_on"`

	reviews map[string]*Review
}

// Review is one person's finding on one sampled claim.
type Review struct {
	SampleID       string        `json:"sample_id"`
	ClaimID        string        `json:"claim_id"`
	Errors         []ReviewError `json:"errors"`
	OverpaidCents  int64         `json:"overpaid_cents"`
	UnderpaidCents int64         `json:"underpaid_cents"`
	Notes          string        `json:"notes"`
	By             string        `json:"by"`
	On             Date          `json:"on"`
	OverpaymentID  string        `json:"overpayment_id,omitempty"`
}

type ReviewError struct {
	Kind string `json:"kind"`
	Note string `json:"note"`
}

var errorKinds = []string{"level", "necessity", "mileage", "signature", "certification", "duplicate", "patient", "route", "other"}

func init() {
	readers["sample_drawn"] = func(b *Book, e Entry) error {
		s := &Sample{reviews: map[string]*Review{}}
		if err := jsonInto(e.Data, s); err != nil {
			return err
		}
		var pool []string
		if err := b.fetch(s.File, &pool); err != nil {
			return fmt.Errorf("the list sample %s was drawn from: %w", s.SampleID, err)
		}
		for _, id := range pool {
			b.s.pooled[claimKey{s.AgencyID, id}] = true
		}
		b.s.count["SM"]++
		b.s.samples[s.SampleID] = s
		return nil
	}
	readers["sample_reviewed"] = reads(func(b *Book, _ Entry, r *Review) { b.s.samples[r.SampleID].reviews[r.ClaimID] = r })
}

type SampleIn struct {
	AsOf     Date   `json:"as_of,omitempty"`
	AgencyID string `json:"agency_id"`
	Month    string `json:"month"`
}

type SampleOut struct {
	Sample
	Reviewed      int      `json:"reviewed"`
	Left          []string `json:"left_to_review"`
	Errors        int      `json:"claims_with_errors"`
	ErrorPercent  float64  `json:"error_percent"`
	RangeLow      float64  `json:"likely_low_percent"`
	RangeHigh     float64  `json:"likely_high_percent"`
	PaidCents     int64    `json:"paid_cents"`
	OverpaidCents int64    `json:"overpaid_cents"`
	MoneyPercent  float64  `json:"money_error_percent"`
	LookWider     bool     `json:"look_wider"`
	Reviews       []Review `json:"reviews"`
	Words         string   `json:"words"`
	Sources       []Source `json:"sources"`
	Unverified    []string `json:"unverified"`
}

// draw orders the pool by the SHA-256 of "seed|claim_id" and takes the first
// size. Anyone with the seed and the pool gets the same claims.
func draw(seed string, pool []string, size int) []string {
	picked := slices.Clone(pool)
	slices.SortFunc(picked, func(x, y string) int {
		return strings.Compare(sum([]byte(seed+"|"+x)), sum([]byte(seed+"|"+y)))
	})
	return picked[:min(size, len(picked))]
}

// Sample draws the month's claims to review, or shows the ones already drawn and
// how the review is going.
func (b *Book) Sample(in SampleIn) (SampleOut, error) {
	return do(b, func() (SampleOut, error) {
		if !Date(in.Month+"-01").Valid() || blank(in.AgencyID) {
			return SampleOut{}, errors.New("give agency_id, and month as YYYY-MM")
		}
		asOf := b.day(in.AsOf)
		for _, s := range b.s.samples {
			if s.AgencyID == in.AgencyID && s.Month == in.Month {
				return b.seeSample(s), nil
			}
		}
		if in.Month >= asOf.month() {
			return SampleOut{}, fmt.Errorf("%s is not over yet", in.Month)
		}
		drawn := map[string]bool{}
		for _, s := range b.s.samples {
			if s.AgencyID == in.AgencyID {
				drawn[s.Month] = true
			}
		}
		pool := []string{}
		for _, c := range b.s.order {
			if c.AgencyID != in.AgencyID || c.Finished == nil || b.s.pooled[claimKey{c.AgencyID, c.ClaimID}] {
				continue
			}
			// A claim recorded late for a month already drawn joins this one, so none is missed.
			if m := c.Finished.On.month(); m == in.Month || m < in.Month && drawn[m] {
				pool = append(pool, c.ClaimID)
			}
		}
		if len(pool) == 0 {
			return SampleOut{}, fmt.Errorf("no claims were finished in %s", in.Month)
		}
		slices.Sort(pool)
		file, err := b.store(pool)
		if err != nil {
			return SampleOut{}, err
		}
		seed := make([]byte, 16)
		_, _ = rand.Read(seed) // documented never to fail
		s := Sample{SampleID: b.next("SM"), AgencyID: in.AgencyID, Month: in.Month, Seed: hex.EncodeToString(seed), Pool: len(pool), File: file, DrawnOn: asOf}
		s.Claims = draw(s.Seed, pool, b.s.settings.SampleSize)
		b.write(software, "sample_drawn", ids{agency: s.AgencyID, ref: s.SampleID}, s)
		return b.seeSample(b.s.samples[s.SampleID]), nil
	})
}

type SamplesIn struct {
	AsOf     Date   `json:"as_of,omitempty"`
	AgencyID string `json:"agency_id,omitempty"`
	All      bool   `json:"all,omitempty"` // include the finished ones
}

type SamplesOut struct {
	Samples []SampleOut `json:"samples"`
}

// Samples lists the samples with claims still to review, oldest first. It draws none.
func (b *Book) Samples(in SamplesIn) (SamplesOut, error) {
	out := SamplesOut{[]SampleOut{}}
	for i := 1; i <= b.s.count["SM"]; i++ {
		s := b.s.samples[fmt.Sprintf("SM-%d", i)]
		if (in.AgencyID == "" || in.AgencyID == s.AgencyID) && (in.All || len(s.reviews) < len(s.Claims)) {
			out.Samples = append(out.Samples, b.seeSample(s))
		}
	}
	return out, nil
}

func (b *Book) seeSample(s *Sample) SampleOut {
	out := SampleOut{Sample: *s, Left: []string{}, Reviews: []Review{}, Sources: cited([]string{"sample-random", "sample-size", "sample-reviewer", "return-180"}), Unverified: []string{"U-sample-size", "U-sample-errors"}}
	for _, id := range s.Claims {
		r := s.reviews[id]
		if r == nil {
			out.Left = append(out.Left, id)
			continue
		}
		out.Reviewed++
		out.Reviews = append(out.Reviews, *r)
		out.OverpaidCents += r.OverpaidCents
		if len(r.Errors) > 0 {
			out.Errors++
		}
		if c := b.s.claims[claimKey{s.AgencyID, id}]; c != nil && c.Finished != nil {
			out.PaidCents += c.Finished.PaidCents
		}
	}
	if out.Reviewed == 0 {
		out.Words = "Nothing is reviewed yet."
		return out
	}
	share := float64(out.Errors) / float64(out.Reviewed)
	low, high := wilson(out.Errors, out.Reviewed)
	if out.Reviewed == s.Pool {
		low, high = share, share // every claim was read, so there is nothing to estimate
	}
	out.ErrorPercent, out.RangeLow, out.RangeHigh = round1(share*100), round1(low*100), round1(high*100)
	if out.PaidCents > 0 {
		out.MoneyPercent = round1(float64(out.OverpaidCents) / float64(out.PaidCents) * 100)
	}
	out.LookWider = out.OverpaidCents > 0 && out.OverpaidCents*100 >= out.PaidCents*int64(b.s.settings.SampleErrorPct)
	out.Words = fmt.Sprintf("%d of %d reviewed. %d had an error.", out.Reviewed, len(s.Claims), out.Errors)
	if low == high {
		out.Words += fmt.Sprintf(" Every claim that month was read, so the share is %.1f%%.", out.ErrorPercent)
	} else {
		out.Words += fmt.Sprintf(" Across all %d claims the true share is probably between %.1f%% and %.1f%%.", s.Pool, out.RangeLow, out.RangeHigh)
	}
	if out.LookWider {
		out.Words += " The money in error is past the limit. Look for the same cause in other claims, and start an investigation on each overpayment."
	}
	return out
}

// wilson is the usual 95% range for a share seen in a small sample.
func wilson(hits, n int) (low, high float64) {
	const z = 1.96
	p, m := float64(hits)/float64(n), float64(n)
	mid := (p + z*z/(2*m)) / (1 + z*z/m)
	half := z * math.Sqrt(p*(1-p)/m+z*z/(4*m*m)) / (1 + z*z/m)
	return max(0, mid-half), min(1, mid+half)
}

type ReviewIn struct {
	Signer
	AsOf           Date          `json:"as_of,omitempty"`
	SampleID       string        `json:"sample_id"`
	ClaimID        string        `json:"claim_id"`
	Errors         []ReviewError `json:"errors"`
	OverpaidCents  int64         `json:"overpaid_cents"`
	UnderpaidCents int64         `json:"underpaid_cents"`
	Notes          string        `json:"notes"`
}

// ReviewClaim records a person's review of one sampled claim. Money paid by
// mistake opens an overpayment that same day, because now someone knows.
func (b *Book) ReviewClaim(in ReviewIn) (SampleOut, error) {
	return do(b, func() (SampleOut, error) {
		s := b.s.samples[in.SampleID]
		if s == nil || !has(s.Claims, in.ClaimID) {
			return SampleOut{}, fmt.Errorf("claim %q is not in sample %q", in.ClaimID, in.SampleID)
		}
		who, err := b.sign(in.Signer, maySamples)
		if err != nil {
			return SampleOut{}, err
		}
		c := b.s.claims[claimKey{s.AgencyID, in.ClaimID}]
		switch {
		case s.reviews[in.ClaimID] != nil:
			return SampleOut{}, fmt.Errorf("claim %s was already reviewed by %s", in.ClaimID, s.reviews[in.ClaimID].By)
		case in.By == c.CodedBy || c.Release != nil && in.By == c.Release.By:
			return SampleOut{}, fmt.Errorf("%s coded or released this claim, so someone else must review it", in.By)
		case in.OverpaidCents < 0 || in.UnderpaidCents < 0 || in.OverpaidCents > c.Finished.PaidCents:
			return SampleOut{}, fmt.Errorf("overpaid_cents must be between 0 and the %s that was paid", dollars(c.Finished.PaidCents))
		case (in.OverpaidCents > 0 || in.UnderpaidCents > 0) && len(in.Errors) == 0:
			return SampleOut{}, errors.New("money was paid wrong, so list the error that caused it")
		}
		causes := []string{}
		for _, e := range in.Errors {
			if !has(errorKinds, e.Kind) || blank(e.Note) {
				return SampleOut{}, fmt.Errorf("each error needs a note and a kind: %s", strings.Join(errorKinds, ", "))
			}
			causes = append(causes, e.Kind+": "+e.Note)
		}
		on := b.day(in.AsOf)
		r := Review{in.SampleID, in.ClaimID, append([]ReviewError{}, in.Errors...), in.OverpaidCents, in.UnderpaidCents, in.Notes, in.By, on, ""}
		if in.OverpaidCents > 0 {
			o, err := b.openOverpayment(OverpaymentOpenIn{AsOf: on, AgencyID: s.AgencyID, ClaimID: in.ClaimID, FoundBy: "sample " + s.SampleID, Cause: strings.Join(causes, "; "), AmountCents: &in.OverpaidCents})
			if err != nil {
				return SampleOut{}, err
			}
			o.Status, o.IdentifiedOn, o.HowCounted = owed, on, "Review of the claim against its chart."
			b.saveOverpayment(who, o)
			r.OverpaymentID = o.OverpaymentID
		}
		b.write(who, "sample_reviewed", ids{agency: s.AgencyID, trip: c.TripID, claim: c.ClaimID, ref: s.SampleID}, r)
		return b.seeSample(b.s.samples[in.SampleID]), nil
	})
}

type ClaimShowOut struct {
	State    ClaimState `json:"state"`
	Release  *Release   `json:"release,omitempty"`
	SentOn   Date       `json:"sent_on,omitempty"`
	Finished *Finished  `json:"finished,omitempty"`
	Trip     Trip       `json:"trip"`
	Claim    Claim      `json:"claim"`
	Note     ChartNote  `json:"chart_note"`
}

// ClaimShow returns the exact claim and chart that were sent, or that were last
// checked when the claim has not gone out.
func (b *Book) ClaimShow(in ClaimRef) (ClaimShowOut, error) {
	c := b.s.claims[claimKey{in.AgencyID, in.ClaimID}]
	if c == nil {
		return ClaimShowOut{}, fmt.Errorf("claim %q is not on file", in.ClaimID)
	}
	var k kept
	if err := b.fetch(c.billed(), &k); err != nil {
		return ClaimShowOut{}, err
	}
	return ClaimShowOut{*c, c.Release, c.SentOn, c.Finished, k.Trip, k.Claim, k.Note}, nil
}
