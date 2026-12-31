package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/paper"
	"loadedmile/claims/pretend"
	"loadedmile/world"
)

// joinedScore is how the joined program did with this world's trips, from the
// crew's chart to the last payment.
type joinedScore struct {
	Agencies     []string          `json:"agency_ids"`
	From         string            `json:"from"`
	Days         int               `json:"days_of_trips"`
	Played       int               `json:"days_played"`
	Trips        int               `json:"trips"`
	Closed       int               `json:"trips_closed"`
	Open         int               `json:"trips_still_open"`
	Due          int64             `json:"payers_should_have_paid_cents"`
	Got          int64             `json:"payers_paid_cents"`
	Missing      int64             `json:"payers_still_owe_cents"`
	Extra        int64             `json:"payers_paid_that_was_not_owed_cents"`
	PatientDue   int64             `json:"patients_would_have_paid_cents"`
	PatientGot   int64             `json:"patients_paid_cents"`
	Bps          int64             `json:"collected_in_hundredths_of_a_percent"`
	Short        int               `json:"trips_with_money_missing"`
	WhyShort     []joinedGap       `json:"why_money_is_missing"`
	Mistakes     []Count           `json:"mistakes"`
	Late         int               `json:"payable_claims_that_missed_the_filing_deadline"`
	Questions    int               `json:"questions_people_answered"`
	Asked        int               `json:"trips_with_a_question"`
	Per100       float64           `json:"questions_per_100_trips"`
	Reasons      []Count           `json:"questions_by_kind"`
	Stuck        []Count           `json:"what_was_said_when_a_trip_was_given_up"`
	Surprises    []Count           `json:"questions_a_careful_person_could_not_answer"`
	Agree        int               `json:"trips_where_the_books_match_the_payers"`
	Differ       int               `json:"trips_where_they_do_not"`
	DifferBy     int64             `json:"difference_cents"`
	Files        map[string]int    `json:"files"`
	World        map[string]int    `json:"what_the_payers_did"`
	LateMedicaid int               `json:"patients_who_told_of_medicaid_added_later"`
	Ledger       *ledgerScore      `json:"ledger"`
	Reports      *reportScore      `json:"reports"`
	Checks       *paperScore       `json:"payments_on_paper"`
	Free         *freeScore        `json:"help_with_bills"`
	Handed       *handScore        `json:"all_data_given_back"`
	Trouble      *troubleScore     `json:"disputes_bankruptcies_and_deaths"`
	Storm        *stormScore       `json:"what_went_wrong_on_purpose,omitempty"`
	Examples     map[string]string `json:"examples"`
}

type joinedGap struct {
	Why     string `json:"why"`
	Trips   int    `json:"trips"`
	Cents   int64  `json:"cents"`
	Example string `json:"example_trip_id"`
}

// joined plays the outside world for the joined program.
type joined struct {
	stuck  map[string]map[string]bool   // what was said when a person gave up, and the trips
	back   map[string]int64             // refunds already counted
	since  map[string]string            // when a person first saw a question
	late   map[string][]world.M         // corrections the crews send next
	riding []*world.Trip                // charts not finished yet
	fixed  map[string]bool              // trips whose chart the crew has corrected
	bank   map[string]map[string]string // deposits the bank dropped the trace of: agency, deposit, trace
	books  *accountant
	clerk  *checkClerk
	w      *world.World
	r      *joinedScore
	houses map[string]*world.House
	byNPI  map[string]string
	trips  []*world.Trip
	byID   map[string]*world.Trip
	next   int
	day    string
	now    time.Time

	mu       sync.Mutex
	seq      map[string]int64
	deposits map[string][]world.M
	letters  map[string]bool
	papers   []jobs // papers on their way
	asked    map[string]map[string]int
	paid     map[string]int64
	billed   map[string]int64
	marks    map[string]map[string]string // mistake to trip to detail
	odd      map[string]string
	oddCount map[string]int
	token    map[string]string
	lastMail time.Time
	seenMail map[string]bool
	need     map[string]*world.Need    // who will ask for help with a bill
	pleaded  map[string]bool           // who has
	trouble  map[string]*world.Trouble // what will happen to the patient after the first letter
	person   map[*world.Patient]*news  // who went bankrupt or died
	disputed map[string]string         // the day a patient said that the bill is wrong, until it is answered
	zone     *time.Location
	passed   map[string]string    // files that went over the line, by way, agency and SHA-256
	again    []*world.Trip        // whose bill goes on since today
	owing    map[string]int64     // the balance on it
	letterOn map[string]string    // the day of a trip's first letter
	free     map[string]int64     // what the office forgave
	freeOn   map[string]string    // and when
	plans    map[string][]payment // what patients still pay month by month
	until    string               // the last day of a plan
	heard    map[string]string    // why the program did not take an answer, by question
	told     map[string]bool      // trips whose patient has told us of Medicaid
	codes    map[string][2]string // the code and birth date on a letter

	at      [5]string // the program's five addresses
	client  *http.Client
	clear   string // the clearinghouse's folder
	mailbox string // the mailroom's folder
}

type jobs struct {
	day string
	do  func() error
}

func (j *joined) mark(what, trip, detail string) {
	if j.marks[what] == nil {
		j.marks[what] = map[string]string{}
	}
	if _, had := j.marks[what][trip]; !had {
		j.marks[what][trip] = detail
	}
}

func hashKey(agency, who string) (key, sum string) {
	key = "made-up-key-" + agency + "-" + who
	h := sha256.Sum256([]byte(key))
	return key, hex.EncodeToString(h[:])
}

var labelLine = regexp.MustCompile(`(?m)^\s*\["([0-9A-Za-z.]+)", ?"([^"]+)"`)

// setup writes the agencies the way the joined program wants them.
func (j *joined) setup(repo string) (world.M, error) {
	raw, err := os.ReadFile(filepath.Join(repo, "charting/chart/codes.json"))
	if err != nil {
		return nil, err
	}
	label := map[string]string{}
	for _, m := range labelLine.FindAllStringSubmatch(string(raw), -1) {
		if label[m[1]] == "" {
			label[m[1]] = m[2]
		}
	}
	names := func(codes []string, more any) []string {
		out := append([]string{}, more.([]string)...)
		for _, c := range codes {
			if label[c] == "" {
				j.odd["the charting part has no name for procedure "+c] = c
				continue
			}
			out = append(out, label[c])
		}
		return out
	}
	als, bls := world.ChartSkills()
	list := []world.M{}
	for _, id := range j.r.Agencies {
		a := j.w.Agency(id)
		billing := j.w.GivenAgency(a)
		billing["als_procedures"], billing["bls_procedures"] = names(als, billing["als_procedures"]), names(bls, billing["bls_procedures"])
		payers := []world.M{}
		for _, p := range j.w.Payers {
			x := world.M{"payer_id": p.PayerID, "name": p.Name, "kind": p.OutKind(), "office_ally_payer_id": p.ClearingID, "remit_ids": []string{p.RemitID}, "claim_filing_code": p.FilingCode, "pay_days": p.Lag[1] + 10, "appeal_days": p.AppealDays,
				"filing_days": max(p.FilingDays, 0), "correction_days": 180, "takeback_dispute_days": p.DisputeDays, "accepts_replacement": p.Replacement}
			if p.FilingDays == 0 {
				x["filing_days"] = 365
			}
			if p.Kind != "medicare" && p.Kind != "texas_medicaid" {
				x["contract_id"], x["in_network"], x["authorization_for_non_emergency"], x["pcs_for_non_emergency"] = p.PayerID+"-"+id, true, p.AuthNeeded, p.PCSNeeded
				switch {
				case p.Method == "percent_of_charge":
					x["percent_bps"] = p.PercentBps
				case p.Texas():
					x["texas_medicaid_plan"] = true
					x["rates_cents"] = j.w.Contracts(p, a)[1].Rates
				case p.Method == "fee_schedule" && p.RateBps == 10000:
					x["medicare_share_bps"] = p.RateBps
				case p.Method == "fee_schedule":
					x["rates_cents"] = j.w.Contracts(p, a)[0].Rates
				}
			}
			addr := addresses(j.w)[p.ClearingID]
			x["paper_address"] = world.M{"name": addr.Name, "street": addr.Street, "city": addr.City, "state": addr.State, "zip": addr.Zip}
			payers = append(payers, x)
		}
		crew := []world.M{}
		for i, c := range a.Crew {
			crew = append(crew, world.M{"user_id": c.UserID, "name": c.First + " " + c.Last, "level": c.Level, "birth_date": fmt.Sprintf("19%02d-03-%02d", 60+i%40, 1+i%28), "certificate_number": fmt.Sprintf("TX%06d", i), "certificate_from": "2020-01-01", "certificate_to": "2030-01-01"})
		}
		_, biller := hashKey(id, "biller")
		_, boss := hashKey(id, "approver")
		places := []world.M{}
		for _, p := range a.Hospitals {
			places = append(places, world.M{"place_id": "PLC-" + id + "-" + p.Street, "kind": p.Kind, "name": p.Name, "address": world.M{"street": p.Street, "city": p.Town.City(), "state": "TX", "zip": p.Town.Zip()}})
		}
		seen := map[string]bool{}
		for _, t := range j.trips {
			for _, p := range []*world.Place{t.Origin, t.Dest} {
				if t.Agency == a && p != nil && !seen[p.Name+p.Street] && (p.Kind == "skilled_nursing" || p.Kind == "dialysis_center") {
					seen[p.Name+p.Street] = true
					places = append(places, world.M{"place_id": "PLC-" + id + "-" + p.Street, "kind": p.Kind, "name": p.Name, "address": world.M{"street": p.Street, "city": p.Town.City(), "state": "TX", "zip": p.Town.Zip()}})
				}
			}
		}
		list = append(list, world.M{"agency_id": id, "phone": "555-010-0100", "paper_claims": signer(a), "timezone": "America/Chicago", "billing": billing, "payers": payers, "crew": crew, "places": places, "als_calls": append(world.AssessmentCalls(), urgentCall), "reason_for_rides_home": "nearest_facility", "form_assigns_benefits": true, "form_releases_information": true, "bills_no_transport": false,
			"people": []world.M{{"name": "Bea Biller", "email": "biller-" + id + "@example.com", "may": []string{"answer", "appeal"}, "key_sha256": biller}, {"name": "Avery Approver", "email": "approver-" + id + "@example.com", "may": []string{"answer", "appeal", "refund", "write_off"}, "key_sha256": boss}}})
	}
	return world.M{"made_up_data": true, "sender": world.M{"submitter_id": "LOADEDMILE", "submitter_name": "LOADED MILE BILLING", "contact_name": "TEST DESK", "contact_phone": "5550100100"}, "agencies": list}, nil
}

// Dispatch codes for a call that does not fit its usual level: "no other choice"
// for a basic one, "altered mental status" for one that needs a paramedic's look.
const plainCall, urgentCall = "2301051", "2301085"

var madeUpName = regexp.MustCompile(`\bSample [A-Z][A-Za-z']+`)
var traceIn = regexp.MustCompile(`[A-Z]{3,5}[0-9]{10,}`)

// view is what the program shows about a trip.
type view struct {
	Books map[string]int64 `json:"books_cents"`
	Steps []struct {
		What   string `json:"what"`
		Detail struct {
			Cents int64 `json:"cents"`
		} `json:"detail"`
	} `json:"steps"`
}

func (j *joined) look(t *world.Trip) (v view) {
	id := t.Agency.AgencyID
	j.call(context.Background(), "GET", j.at[0]+"/v1/agencies/"+id+"/trips/"+t.TripID, j.key(id, "biller"), nil, &v)
	return v
}

func (j *joined) owed(t *world.Trip) int64 { return j.look(t).Books["owed"] }

func (j *joined) refunded(t *world.Trip) (sum int64) {
	for _, s := range j.look(t).Steps {
		if s.What == "refund.posted" {
			sum += s.Detail.Cents
		}
	}
	return sum
}

// relative says who signed for a patient who could not: the chart's list has 26 choices.
func relative(t *world.Trip) string {
	if world.DaysBetween(t.Patient.Birth, t.Date) < 18*365 {
		return "4514027" // mother
	}
	spouse := "4514051"
	if t.Patient.Sex == "F" {
		spouse = "4514021"
	}
	h := sha256.Sum256([]byte("relative|" + t.TripID))
	return []string{spouse, spouse, spouse, "4514005", "4514005", "4514047", "4514047", "4514039", "4514045", "4514041"}[h[0]%10] // daughter, son, power of attorney, sister, other relative
}

// amend is a crew member adding a fact to a finished chart.
func (j *joined) amend(t *world.Trip, why string, changes ...world.M) {
	h := sha256.Sum256([]byte("amend|" + t.TripID + why))
	h[6], h[8] = h[6]&0x0f|0x50, h[8]&0x3f|0x80
	user := t.Crew[0].UserID
	j.late[user] = append(j.late[user], world.M{"event_id": fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16]), "agency_id": t.Agency.AgencyID, "trip_id": t.TripID, "device_id": "tablet-" + user, "user_id": user,
		"kind": "amend", "made_at": j.now.Format(time.RFC3339), "reason": why, "changes": changes})
	j.r.Files["charts corrected by the crew"]++
}

// chart is the trip's chart, with what the tablet can say and the world's plain
// chart leaves out: who signed a certification, and why this hospital.
func (j *joined) chart(t *world.Trip) []world.M { return fullChart(j.w, t) }

// fullChart is a chart with the details that decide what is billed.
func fullChart(w *world.World, t *world.Trip) []world.M {
	events := w.Chart(t)
	last := events[len(events)-1]
	for _, e := range events {
		list, _ := e["changes"].([]world.M)
		for _, c := range list {
			path := c["path"].(string)
			switch {
			case strings.HasSuffix(path, "/strokes"): // no two signatures are drawn the same
				h := sha256.Sum256([]byte(t.TripID + path))
				c["value"] = fmt.Sprintf("80,%d 140,%d 200,%d 260,%d 330,620 380,%d 450,610 520,380 600,600", 400+int(h[0]), 200+int(h[1]), 400+int(h[2]), 200+int(h[3]), 300+int(h[4]))
			case path == "trip/dispatch_reason" && t.CallNeedsALS() && t.Code == "A0429":
				c["value"] = plainCall // the caller did not say anything that called for a paramedic
			case path == "trip/dispatch_reason" && !t.CallNeedsALS() && t.AssessedOnly:
				c["value"] = urgentCall // the caller did
			case strings.HasSuffix(path, "/relationship"):
				c["value"] = relative(t)
			}
		}
	}
	more := []world.M{}
	set := func(path string, v any) {
		for _, e := range events { // what the chart already says is said once, right
			list, _ := e["changes"].([]world.M)
			for _, c := range list {
				if c["path"] == path {
					c["value"] = v
					return
				}
			}
		}
		more = append(more, world.M{"path": path, "value": v})
	}
	if t.PCS != nil && t.PCS.Signed <= t.Date && !t.Has("no_pcs") {
		first, last, _ := strings.Cut(t.PCS.Signer, " ")
		role := map[string]string{"attending_physician": "2605005", "registered_nurse": "2605009", "discharge_planner": "2605003", "case_manager": "2605015", "social_worker": "2605017", "physician_assistant": "2605007", "nurse_practitioner": "2605011"}[t.PCS.Role]
		if t.Has("wrong_pcs_signer") { // someone from the ambulance company signed it
			first, last, role = t.Crew[1].First, t.Crew[1].Last, "2605017"
			set("transport/pcs_signer_employer", "ambulance_company")
		}
		set("transport/pcs_signer_first", first)
		set("transport/pcs_signer_last", last)
		set("transport/pcs_signer_type", role)
	} else if t.PCS != nil && t.Has("no_pcs") {
		set("transport/pcs", "9922001")
	}
	if t.PCS != nil && t.PCS.Role != "attending_physician" && t.PCS.Signed <= t.Date && !t.Has("no_pcs") {
		set("transport/pcs_physician_could_sign", "9923001")
		set("transport/pcs_signer_knows_patient", "9923003")
	}
	if t.Sign == "crew" && !t.Has("no_signature") && !t.DiedBeforeLoading && !t.DiedAfterLoading {
		set("signatures/ffff04/others_able", "9923001")
	}
	set("trip/standing_order", map[bool]string{true: "9923003", false: "9923001"}[t.Kind == world.Dialysis])
	if t.Kind == world.Transfer {
		set("transport/destination_reason", []string{"4220001", "4220021"}) // the closest one that has the specialty
	}
	if t.Specialty {
		set("transport/care_level", "4232009") // critical care
	}
	if t.NearerMiles != 0 {
		set("transport/destination_reason", []string{"4220015"})
	}
	if len(more) == 0 {
		return events
	}
	h := sha256.Sum256([]byte("more|" + t.TripID))
	h[6], h[8] = h[6]&0x0f|0x50, h[8]&0x3f|0x80
	e := world.M{}
	for k, v := range last {
		e[k] = v
	}
	delete(e, "includes")
	e["event_id"], e["kind"], e["changes"] = fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16]), "edit", more
	last["includes"] = append(last["includes"].([]string), e["event_id"].(string))
	return append(events[:len(events)-1], e, last)
}

// ---- what the program asks the outside ----

func (j *joined) serve() http.Handler {
	m := http.NewServeMux()
	on := func(route string, f func(*http.Request) (any, error)) {
		m.HandleFunc(route, func(rw http.ResponseWriter, r *http.Request) {
			j.mu.Lock()
			out, err := f(r)
			j.mu.Unlock()
			rw.Header().Set("Content-Type", "application/json")
			if err != nil {
				rw.WriteHeader(400)
				out = world.M{"code": "bad_request", "message": err.Error()}
			}
			json.NewEncoder(rw).Encode(out)
		})
	}
	on("POST /eligibility", j.eligibility)
	on("GET /bank/deposits", func(r *http.Request) (any, error) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		out := []world.M{}
		for _, d := range j.deposits[r.URL.Query().Get("agency_id")] {
			if d["seq"].(int64) > after {
				out = append(out, d)
			}
		}
		return world.M{"deposits": out}, nil
	})
	on("POST /letters", j.letter)
	return m
}

func (j *joined) eligibility(r *http.Request) (any, error) {
	var q struct {
		TripID  string `json:"trip_id"`
		Agency  string `json:"agency_id"`
		Last    string `json:"last_name"`
		First   string `json:"first_name"`
		Birth   string `json:"birth_date"`
		Service string `json:"service_date"`
	}
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
		return nil, err
	}
	covers := []world.M{}
	t := j.byID[q.TripID]
	for _, x := range j.trips { // a new card is looked up by the person and the day
		if t == nil && x.Agency.AgencyID == q.Agency && x.Date == q.Service && x.Patient.Birth == q.Birth && strings.EqualFold(x.Patient.Last, q.Last) && strings.EqualFold(x.Patient.First, q.First) {
			t = x
		}
	}
	if t == nil {
		return world.M{"checked_on": j.day, "covers": covers}, nil
	}
	p := t.Patient
	list := t.Covers
	if j.day < t.Added {
		list = t.Shown()
	}
	for i, c := range list {
		x := world.M{"office_ally_payer_id": c.Payer.ClearingID, "member_id": c.Member, "last_name": p.Last, "first_name": p.First, "birth_date": p.Birth, "sex": p.Sex}
		switch c.Payer.Kind {
		case "medicare", "medicare_advantage":
			x["medicare_basis"], x["qmb"] = p.Basis, p.QMB
			if t.Origin.Kind == "skilled_nursing" || t.Dest != nil && t.Dest.Kind == "skilled_nursing" {
				x["snf_part_a_stay"] = t.FacilityOwes
			}
		case "texas_medicaid":
			x["qmb_only"] = p.QMBOnly
			if t.Added != "" {
				x["eligibility_added_date"] = t.Added
			}
		case "commercial":
			x["group_plan"], x["texas_regulated_plan"] = world.M{"from_current_employment": true, "employer_size": 400, "multi_employer": false}, true
		}
		if i == 0 && t.Auth != nil && !j.open(t, "no_authorization") {
			x["authorization"] = world.M{"number": t.Auth.Number, "decision": "approved", "valid_from": t.Auth.From, "valid_to": t.Auth.To, "requested_by": "physician"}
		}
		if who := t.Holder(i); who.First != p.First || who.Birth != p.Birth { // a child on a parent's plan
			x["insured"] = world.M{"last_name": who.Last, "first_name": who.First, "birth_date": who.Birth, "sex": who.Sex, "member_id": c.Member, "patient_relationship_code": "19", "address": world.M{"street": p.Street, "city": p.Town.City(), "state": "TX", "zip": p.Town.Zip()}}
		}
		if c.Payer.Kind == "auto_no_fault" || c.Payer.Kind == "workers_comp" {
			x["covers_this_injury"] = true
		}
		covers = append(covers, x)
	}
	return world.M{"checked_on": j.day, "covers": covers}, nil
}

// open says whether a flaw in the record cannot be put right yet, or ever.
func (j *joined) open(t *world.Trip, kind string) bool {
	for _, f := range t.Flaws {
		if f.Kind == kind {
			return f.Fix < 0 || world.AddDays(t.ChartDone, f.Fix) > j.day
		}
	}
	return false
}

func (j *joined) payer(clearing string) string {
	for _, p := range j.w.Payers {
		if p.ClearingID == clearing {
			return p.PayerID
		}
	}
	return ""
}

func (j *joined) letter(r *http.Request) (any, error) {
	var l struct {
		LetterID   string `json:"letter_id"`
		Kind       string `json:"kind"`
		AgencyID   string `json:"agency_id"`
		Claim      string `json:"claim_number"`
		Payer      string `json:"office_ally_payer_id"`
		PayerClaim string `json:"payer_claim_number"`
		Cents      int64  `json:"amount_cents"`
		Text       string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&l); err != nil {
		return nil, err
	}
	ok := world.M{"received": true}
	if j.letters[l.LetterID] {
		return ok, nil
	}
	j.letters[l.LetterID] = true
	h := j.houses[l.AgencyID]
	if h == nil {
		return nil, fmt.Errorf("no agency %q", l.AgencyID)
	}
	j.r.Files["letters: "+l.Kind]++
	switch l.Kind {
	case "paper_request":
		t := j.byID[l.Claim]
		if t == nil {
			return nil, fmt.Errorf("no trip %s", l.Claim)
		}
		switch l.Text {
		case "signature":
			// The hospital can only send the form when the patient, or someone for them, signs it.
			if t.Has("no_signature") && j.fix(t, "no_signature") >= 0 && !j.fixed[t.TripID+" form"] {
				j.fixed[t.TripID+" form"] = true
				j.paperIn(t, "other", max(3, j.fix(t, "no_signature")))
			}
		case "physician_certification":
			if j.fixed[t.TripID+" pcs"] {
				break
			}
			j.fixed[t.TripID+" pcs"] = true
			if t.PCS != nil && !t.Has("no_pcs") && !t.Has("wrong_pcs_signer") { // signed, and sent once it was
				j.paperIn(t, "pcs", max(3, world.DaysBetween(j.day, t.PCS.Signed)))
			}
			for _, k := range []string{"no_pcs", "wrong_pcs_signer"} {
				if t.PCS != nil && t.Has(k) && j.fix(t, k) >= 0 {
					j.paperIn(t, "pcs", max(3, j.fix(t, k)))
				}
			}
		}
	case "appeal":
		h.Dispute(l.Claim, j.payer(l.Payer))
	case "question":
		if h.Call(l.Claim, j.payer(l.Payer)) == "unknown" {
			j.odd["a payer was asked about a claim it never had"] = l.Claim
		}
	case "bank_question":
		for _, d := range j.deposits[l.AgencyID] { // it looks up what it left out
			id := d["deposit_id"].(string)
			if trace := j.bank[l.AgencyID][id]; trace != "" && (l.Claim == "" || l.Claim == trace) {
				delete(j.bank[l.AgencyID], id)
				j.papers = append(j.papers, jobs{world.AddDays(j.day, 2), func() error {
					again := world.M{}
					for k, v := range d {
						again[k] = v
					}
					j.seq[l.AgencyID]++
					again["seq"], again["trace"] = j.seq[l.AgencyID], trace
					j.deposits[l.AgencyID] = append(j.deposits[l.AgencyID], again)
					return nil
				}})
			}
		}
		h.AskFile(l.Claim, "", l.Cents)
	case "refund":
		if claim := h.ByNumber(l.PayerClaim); claim != "" {
			h.Refund(claim, j.payer(l.Payer), l.Cents)
		} else {
			j.odd["a refund came without a claim the payer knows"] = l.LetterID
		}
	}
	return ok, nil
}

func (j *joined) flawOf(t *world.Trip, kind string) *world.Flaw {
	for _, f := range t.Flaws {
		if f.Kind == kind {
			return f
		}
	}
	return nil
}

func (j *joined) fix(t *world.Trip, kind string) int {
	for _, f := range t.Flaws {
		if f.Kind == kind {
			return f.Fix
		}
	}
	return 0
}

// paperIn has a paper reach the mailroom some days from now.
func (j *joined) paperIn(t *world.Trip, kind string, days int) {
	j.papers = append(j.papers, jobs{world.AddDays(j.day, days), func() error {
		h := sha256.Sum256([]byte(t.TripID + kind + j.day))
		id := "d-" + hex.EncodeToString(h[:6]) + "-1"
		signed, facts := j.day, []world.M{{"name": "patient_name", "value": t.Patient.Last + ", " + t.Patient.First}, {"name": "trip_id", "value": t.TripID}}
		if kind == "pcs" {
			first, last, _ := strings.Cut(t.PCS.Signer, " ")
			signed = t.PCS.Signed
			facts = append(facts, world.M{"name": "signer_name", "value": last + ", " + first}, world.M{"name": "signature_date", "value": signed})
		}
		return put(filepath.Join(j.mailbox, "clear", id+".json"), world.M{"schema": "loadedmile.mailroom.document/1", "doc_id": id, "status": "clear", "kind": kind, "source": world.M{"channel": "fax", "received_on": j.day},
			"match": world.M{"status": "trip", "agency_id": t.Agency.AgencyID, "trip_id": t.TripID}, "facts": facts, "signature": world.M{"present": "yes", "how": "ink", "signed_on": signed}})
	}})
}

// put writes a file so that nobody ever reads half of it.
func put(path string, v any) error {
	raw, ok := v.([]byte)
	if !ok {
		var err error
		if raw, err = json.MarshalIndent(v, "", " "); err != nil {
			return err
		}
	}
	tmp := filepath.Join(filepath.Dir(path), ".new-"+filepath.Base(path))
	if strings.HasSuffix(filepath.Dir(path), "clear") || strings.HasSuffix(filepath.Dir(path), "outbound") {
		tmp = filepath.Join(filepath.Dir(filepath.Dir(path)), ".new-"+filepath.Base(path)) // out of the program's sight
	}
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---- one day outside ----

var billedBy = regexp.MustCompile(`NM1\*85\*[^~]*\*XX\*(\d{10})`)

func (j *joined) outside(day string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	in := filepath.Join(j.clear, "inbound")
	list, err := os.ReadDir(in)
	if err != nil {
		return err
	}
	for _, e := range list {
		raw, err := os.ReadFile(filepath.Join(in, e.Name()))
		if err != nil {
			return err
		}
		m := billedBy.FindSubmatch(raw)
		if m == nil || j.houses[j.byNPI[string(m[1])]] == nil {
			return fmt.Errorf("claim file %s names no agency of ours", e.Name())
		}
		j.r.Files["claim files sent"]++
		j.houses[j.byNPI[string(m[1])]].Send(e.Name(), string(raw))
		j.seen("sent", j.byNPI[string(m[1])], e.Name(), raw)
		if err := os.Remove(filepath.Join(in, e.Name())); err != nil {
			return err
		}
	}
	for _, id := range j.r.Agencies {
		h := j.houses[id]
		h.Until(day)
		for _, f := range h.Files() {
			body := f.Body
			kind := "replies received"
			if strings.HasSuffix(f.Name, ".835") {
				if kind = "payment files received"; j.clerk.mail(id, f) {
					j.r.Files["checks with a paper notice"]++
					continue
				}
			}
			j.r.Files[kind]++
			if err := put(filepath.Join(j.clear, "outbound", f.Name), []byte(body)); err != nil {
				return err
			}
			j.seen("received", id, f.Name, []byte(body))
		}
		for _, d := range h.Deposits() {
			if d.Trace == "" {
				if j.bank[id] == nil {
					j.bank[id] = map[string]string{}
				}
				j.bank[id][d.DepositID] = h.TraceOf(d.DepositID)
			}
			j.seq[id]++
			j.deposits[id] = append(j.deposits[id], world.M{"seq": j.seq[id], "deposit_id": d.DepositID, "agency_id": id, "date": d.Day, "amount_cents": d.Cents, "trace": d.Trace})
		}
	}
	keep := j.papers[:0]
	for _, p := range j.papers {
		if p.day > day {
			keep = append(keep, p)
		} else if err := p.do(); err != nil {
			return err
		}
	}
	j.papers = keep
	return nil
}

// ---- calls to the program ----

type refused struct {
	status     int
	code, text string
}

func (r *refused) Error() string { return fmt.Sprintf("%d %s %s", r.status, r.code, r.text) }

func (j *joined) call(ctx context.Context, method, at string, headers map[string]string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	for try := 0; ; try++ {
		q, err := http.NewRequestWithContext(ctx, method, at, bytes.NewReader(body))
		if err != nil {
			return err
		}
		q.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			q.Header.Set(k, v)
		}
		p, err := j.client.Do(q)
		var raw []byte
		if err == nil {
			raw, err = io.ReadAll(p.Body)
			p.Body.Close()
		}
		switch {
		case err != nil || p.StatusCode >= 500:
			if try > 60 || ctx.Err() != nil {
				return fmt.Errorf("%s %s did not answer: %v %.200s", method, at, err, raw)
			}
			time.Sleep(250 * time.Millisecond)
		case p.StatusCode >= 400:
			var e struct{ Code, Message string }
			json.Unmarshal(raw, &e)
			return &refused{p.StatusCode, e.Code, e.Message}
		case out == nil:
			return nil
		default:
			return json.Unmarshal(raw, out)
		}
	}
}

// crews hands in the charts that were finished by today.
func (j *joined) crews(ctx context.Context) error {
	batch := j.late
	j.late = map[string][]world.M{}
	for ; j.next < len(j.trips) && j.trips[j.next].ChartDone <= j.day; j.next++ {
		j.riding = append(j.riding, j.trips[j.next])
	}
	still := j.riding[:0]
	for _, t := range j.riding {
		events := j.chart(t)
		done, err := time.Parse(time.RFC3339, events[len(events)-1]["made_at"].(string))
		if err != nil {
			return err
		}
		if done.After(j.now) { // the crew has not finished it
			still = append(still, t)
			continue
		}
		batch[t.Crew[0].UserID] = append(batch[t.Crew[0].UserID], events...)
	}
	j.riding = still
	for _, user := range sortedKeys(batch) {
		list := batch[user]
		for len(list) > 0 {
			n := min(len(list), 200)
			if err := j.sync(ctx, user, list[:n]); err != nil {
				return err
			}
			list = list[n:]
		}
	}
	return nil
}

func (j *joined) sync(ctx context.Context, user string, events []world.M) error {
	for try := 0; ; try++ {
		if j.token[user] == "" {
			var in struct{ Token string }
			if err := j.call(ctx, "POST", j.at[2]+"/api/v1/sign-in", nil, world.M{"user_id": user, "pin": "246810", "device_id": "tablet-" + user}, &in); err != nil {
				return fmt.Errorf("tablet sign-in: %w", err)
			}
			j.token[user] = in.Token
		}
		var out struct {
			Results []struct {
				EventID string `json:"event_id"`
				Status  string `json:"status"`
				Reason  string `json:"reason"`
			}
		}
		err := j.call(ctx, "POST", j.at[2]+"/api/v1/sync", map[string]string{"Authorization": "Bearer " + j.token[user]}, world.M{"device_time": j.now.Format(time.RFC3339), "events": events, "pull": []any{}}, &out)
		var no *refused
		if errors.As(err, &no) && no.status == 401 && try == 0 {
			j.token[user] = ""
			continue
		}
		if err != nil {
			return err
		}
		for _, r := range out.Results {
			if r.Status == "refused" {
				return fmt.Errorf("charting refused entry %s: %s", r.EventID, r.Reason)
			}
		}
		return nil
	}
}

// mail lets patients open their bills. Each pays what it would really pay.
func (j *joined) mail(ctx context.Context) error {
	var in struct {
		Letters []struct {
			ID, AgencyID, TripID, Kind, Code, BirthDate string
			SentAt                                      time.Time
			BalanceCents                                int64
		}
	}
	if err := j.call(ctx, "GET", j.at[0]+"/v1/test/letters?after="+url.QueryEscape(j.lastMail.Format(time.RFC3339Nano)), nil, nil, &in); err != nil {
		return err
	}
	for _, l := range in.Letters {
		if l.SentAt.After(j.lastMail) {
			j.lastMail = l.SentAt
		}
		t := j.byID[l.TripID]
		if j.seenMail[l.ID] || t == nil || l.BalanceCents <= 0 {
			continue
		}
		j.seenMail[l.ID] = true
		k := t.Key
		if j.paid[l.TripID] > 0 { // it may have been given back
			back := j.refunded(t)
			j.paid[l.TripID] -= back - j.back[l.TripID]
			j.back[l.TripID] = back
		}
		j.owing[l.TripID] = l.BalanceCents
		if j.codes[l.TripID] = [2]string{l.Code, l.BirthDate}; j.letterOn[l.TripID] == "" {
			j.letterOn[l.TripID] = j.day
		}
		if t.Added != "" && !j.told[l.TripID] { // Medicaid is still to come
			if t.PaysBeforeMedicaid() {
				if err := j.card(ctx, l.ID, l.Code, l.BirthDate, l.BalanceCents); err != nil {
					return fmt.Errorf("trip %s: %w", l.TripID, err)
				}
				j.paid[l.TripID] += l.BalanceCents
				j.books.cards[l.AgencyID+"|"+j.day[:7]] += l.BalanceCents
			}
			continue
		}
		sent := l.SentAt.In(j.zone).Format(time.DateOnly)
		if j.spared(t, sent, l.Kind) {
			continue
		}
		if owes := k.PatientOwes; j.paid[l.TripID]+l.BalanceCents > owes {
			switch {
			case k.Protected:
				j.mark("a protected patient was billed", l.TripID, fmt.Sprintf("billed %s", dollars(l.BalanceCents)))
			default:
				j.mark("a patient was billed too much", l.TripID, fmt.Sprintf("billed %s, owes %s", dollars(l.BalanceCents), dollars(owes-j.paid[l.TripID])))
			}
		}
		j.billed[l.TripID] = l.BalanceCents
		pay := min(l.BalanceCents, k.PatientPays-j.paid[l.TripID])
		if pay <= 0 || len(j.plans[l.TripID]) > 0 { // nothing, or it is being paid month by month
			continue
		}
		if done, err := j.startPlan(ctx, t, l.Code, l.BirthDate, pay, l.BalanceCents); err != nil {
			return fmt.Errorf("trip %s: %w", l.TripID, err)
		} else if done {
			continue
		}
		if err := j.card(ctx, l.ID, l.Code, l.BirthDate, pay); err != nil {
			return fmt.Errorf("trip %s: %w", l.TripID, err)
		}
		j.paid[l.TripID] += pay
		if j.books != nil {
			j.books.cards[l.AgencyID+"|"+j.day[:7]] += pay
		}
	}
	return nil
}

// hearOfMedicaid is the day a patient who had no insurance tells the billing
// office, on its website, that the state has taken them on.
func (j *joined) hearOfMedicaid(ctx context.Context) error {
	for _, t := range j.trips {
		if t.Added == "" || j.told[t.TripID] || !t.Key.Payable || j.day < world.AddDays(t.Added, world.Roll(j.w.Seed, "told of late medicaid", t.TripID).Between(3, 60)) {
			continue
		}
		code := j.codes[t.TripID]
		if code[0] == "" {
			continue // no letter came yet to answer
		}
		if j.told[t.TripID] = true; j.free[t.TripID] > 0 {
			j.r.Free.Lifted++
		}
		j.r.LateMedicaid++
		at, _, err := j.visit(ctx, code[0], code[1])
		if err != nil {
			return fmt.Errorf("trip %s: %w", t.TripID, err)
		}
		where, err := at("/bill/insurance", url.Values{"kind": {"medicaid"}, "payer": {"Texas Medicaid"}, "member": {t.Covers[0].Member}, "who": {"self"}, "start": {t.Patient.Late.From}})
		if err != nil {
			return err
		}
		if !strings.HasPrefix(where, "/bill?done=") {
			j.odd["the patient's website did not take the new insurance"] = t.TripID + " " + where
		}
	}
	return nil
}

// visit signs in on the patients' website with the code on a letter.
func (j *joined) visit(ctx context.Context, code, birth string) (post func(path string, v url.Values) (string, error), cookie string, err error) {
	c := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	send := func(path string, v url.Values) (*http.Response, error) {
		q, err := http.NewRequestWithContext(ctx, "POST", j.at[1]+path, strings.NewReader(v.Encode()))
		if err != nil {
			return nil, err
		}
		q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cookie != "" {
			q.AddCookie(&http.Cookie{Name: "bill", Value: cookie})
		}
		p, err := c.Do(q)
		if err == nil {
			io.Copy(io.Discard, p.Body)
			p.Body.Close()
		}
		return p, err
	}
	p, err := send("/", url.Values{"code": {code}, "birth": {birth}})
	if err != nil {
		return nil, "", err
	}
	for _, k := range p.Cookies() {
		if k.Name == "bill" && k.Value != "" {
			cookie = k.Value
			return func(path string, v url.Values) (string, error) {
				p, err := send(path, v)
				if err != nil {
					return "", err
				}
				return p.Header.Get("Location"), nil
			}, cookie, nil
		}
	}
	return nil, "", fmt.Errorf("the code on the letter does not open the bill (%d)", p.StatusCode)
}

// notTaken is a payment the patients' website refused.
type notTaken struct{ where string }

func (e *notTaken) Error() string {
	return "the patient site did not take the payment (" + e.where + ")"
}

func (j *joined) card(ctx context.Context, id, code, birth string, cents int64) error {
	at, _, err := j.visit(ctx, code, birth)
	if err != nil {
		return err
	}
	where, err := at("/bill/pay", url.Values{"amount": {fmt.Sprintf("%d.%02d", cents/100, cents%100)}, "card": {"test_ok"}, "once": {fmt.Sprintf("%s-%d", id, cents)}})
	if err == nil && !strings.HasPrefix(where, "/bill?done=") {
		err = &notTaken{where}
	}
	return err
}

// ---- running it ----

func runJoined(ctx context.Context, repo, work string, db *database, w *world.World, agencies []string, from string, days int, stormy bool) (*joinedScore, error) {
	j := &joined{w: w, r: &joinedScore{Free: &freeScore{}, Trouble: &troubleScore{}, Checks: &paperScore{}, Agencies: agencies, From: from, Days: days, Files: map[string]int{}, Examples: map[string]string{}}, houses: map[string]*world.House{}, byNPI: map[string]string{}, byID: map[string]*world.Trip{}, seq: map[string]int64{}, deposits: map[string][]world.M{},
		stuck: map[string]map[string]bool{}, back: map[string]int64{}, since: map[string]string{}, late: map[string][]world.M{}, fixed: map[string]bool{}, bank: map[string]map[string]string{}, letters: map[string]bool{}, asked: map[string]map[string]int{}, paid: map[string]int64{}, billed: map[string]int64{}, marks: map[string]map[string]string{}, odd: map[string]string{}, oddCount: map[string]int{}, token: map[string]string{}, seenMail: map[string]bool{}, told: map[string]bool{}, heard: map[string]string{}, plans: map[string][]payment{}, need: map[string]*world.Need{}, trouble: map[string]*world.Trouble{}, person: map[*world.Patient]*news{}, disputed: map[string]string{}, pleaded: map[string]bool{}, letterOn: map[string]string{}, owing: map[string]int64{}, free: map[string]int64{}, freeOn: map[string]string{}, codes: map[string][2]string{}, client: &http.Client{Timeout: 60 * time.Second}}
	if j.zone, _ = time.LoadLocation("America/Chicago"); j.zone == nil {
		return nil, errors.New("this computer does not know the time in Texas")
	}
	dir := filepath.Join(work, "joined")
	j.clear, j.mailbox = filepath.Join(dir, "clearinghouse"), filepath.Join(dir, "mail")
	for _, d := range []string{"clearinghouse", "mail/clear", "lists", "data"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	bin := filepath.Join(work, "app")
	if out, err := command(filepath.Join(repo, "app"), nil, "go", "build", "-o", bin, "."); err != nil {
		return nil, fmt.Errorf("the joined program does not build: %s", lastLines(out, 3))
	}
	last := world.AddDays(from, days-1)
	for _, id := range agencies {
		a := w.Agency(id)
		if a == nil {
			return nil, fmt.Errorf("there is no agency %q", id)
		}
		j.houses[id], j.byNPI[a.NPI] = w.Open(id, from), id
		for _, t := range w.Of(id) {
			if t.Date >= from && t.Date <= last {
				j.trips, j.byID[t.TripID], j.need[t.TripID] = append(j.trips, t), t, w.NeedOf(t)
				if x := w.TroubleOf(t); x != nil {
					j.trouble[t.TripID] = x
				}
			}
		}
	}
	sort.SliceStable(j.trips, func(a, b int) bool { return j.trips[a].ChartDone < j.trips[b].ChartDone })
	j.r.Trips = len(j.trips)

	name := "joined"
	if stormy {
		name = "storms"
	}
	dsn, err := db.create(ctx, name)
	if err != nil {
		return nil, err
	}
	clearing, err := pretend.Start(j.clear, "loadedmile", "made-up-password", &pretend.House{User: "loadedmile", Now: func() time.Time { return j.now }})
	if err != nil {
		return nil, err
	}
	defer clearing.Close()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	web := &http.Server{Handler: j.serve()}
	go web.Serve(l)
	defer web.Close()
	house, payers := clearing.Port, l.Addr().String()
	var bad *storm
	if stormy {
		j.r.Storm = &stormScore{}
		bad = &storm{s: j.r.Storm, seed: w.Seed, db: db}
		if bad.house, err = newWire(fmt.Sprintf("127.0.0.1:%d", house)); err != nil {
			return nil, err
		}
		defer bad.house.l.Close()
		if bad.web, err = newWire(payers); err != nil {
			return nil, err
		}
		defer bad.web.l.Close()
		house, payers = bad.house.port(), fmt.Sprintf("127.0.0.1:%d", bad.web.port())
		if err := db.fall(); err != nil { // from now on it keeps what it calls saved
			return nil, err
		}
	}
	base, err := spareRun(5)
	if err != nil {
		return nil, err
	}
	for i := range j.at {
		j.at[i] = fmt.Sprintf("http://127.0.0.1:%d", base+i)
	}
	set, err := j.setup(repo)
	if err != nil {
		return nil, err
	}
	typing, err := spareRun(1) // where paperpay will be
	if err != nil {
		return nil, err
	}
	setup, config, clock := filepath.Join(dir, "setup.json"), filepath.Join(dir, "program.json"), filepath.Join(dir, "clock")
	err = errors.Join(put(setup, set), put(config, world.M{"addr": fmt.Sprintf("127.0.0.1:%d", base), "database_url": dsn + "?sslmode=disable", "data_dir": filepath.Join(dir, "data"), "setup_file": setup, "clock_file": clock, "no_screen": true,
		"outside": world.M{"outside": "http://" + payers, "host": "127.0.0.1", "port": house, "user": "loadedmile", "host_key": clearing.HostKey, "mail_dir": j.mailbox, "paperpay": fmt.Sprintf("http://127.0.0.1:%d", typing), "exclusion_lists_dir": filepath.Join(dir, "lists")}}))
	if err != nil {
		return nil, err
	}
	first, err := time.Parse(time.DateOnly, from)
	if err != nil {
		return nil, err
	}
	if err := put(clock, []byte(first.Format(time.RFC3339))); err != nil {
		return nil, err
	}
	log, err := os.Create(filepath.Join(dir, "program.log"))
	if err != nil {
		return nil, err
	}
	defer log.Close()
	app := &program{bin: bin, config: config, dir: dir, log: log}
	if err := app.start(); err != nil {
		return nil, err
	}
	defer func() { app.stop() }()
	settle := func(now time.Time) error {
		j.now = now
		if err := put(clock, []byte(now.Format(time.RFC3339))); err != nil {
			return err
		}
		began, killAt, all := time.Now(), time.Duration(0), false
		if bad != nil {
			killAt, all = bad.hour(now)
		}
		for limit := began.Add(10 * time.Minute); time.Now().Before(limit); time.Sleep(15 * time.Millisecond) {
			if killAt == 0 && bad != nil && bad.dark() && time.Since(began) > 3*time.Second {
				return nil // it keeps trying, as it should, and the day goes on
			}
			if killAt > 0 && time.Since(began) > killAt {
				killAt = 0
				bad.s.Kills++
				app.kill()
				if all {
					bad.s.Falls++
					if err := db.fall(); err != nil {
						return err
					}
				}
				if err := app.start(); err != nil {
					return err
				}
			}
			var at struct{ Clock time.Time }
			q, _ := http.NewRequestWithContext(ctx, "GET", j.at[0]+"/v1/idle", nil)
			if p, err := j.client.Do(q); err == nil {
				err = json.NewDecoder(p.Body).Decode(&at)
				p.Body.Close()
				if err == nil && at.Clock.Equal(now) && killAt == 0 {
					return nil
				}
			}
			select {
			case err := <-app.gone:
				app.gone <- err
				return fmt.Errorf("the joined program stopped: %s", tailOf(log.Name()))
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
		}
		return fmt.Errorf("the joined program was still busy after ten minutes on %s", j.day)
	}
	if j.books, err = j.hireAccountant(ctx, repo, dir, dsn, setup); err != nil {
		return nil, err
	}
	defer j.books.db.Close()
	if j.clerk, err = j.hireClerk(ctx, repo, dir, dsn, setup, typing); err != nil {
		return nil, err
	}
	defer j.clerk.quit()
	quiet, month, late := 0, "", ""
	for _, t := range j.trips {
		if t.Added != "" {
			late = max(late, world.AddDays(t.Added, 65))
		}
	}
	for n := 0; n < days+400; n++ {
		at := first.AddDate(0, 0, n)
		j.day, j.r.Played = at.Format(time.DateOnly), n+1
		if m := j.day[:7]; m != month {
			month = m
			if err := put(filepath.Join(dir, "lists", "exclusions-"+m+"-01.csv"), []byte("LASTNAME,FIRSTNAME,MIDNAME,BUSNAME,NPI,DOB,EXCLDATE,REINDATE,WVRSTATE\nMadeupson,Barred,,,,19700101,20250115,,\n")); err != nil {
				return nil, err
			}
		}
		if bad != nil {
			bad.morning(j.day)
		}
		if err := errors.Join(settle(at.Add(20*time.Hour)), j.outside(j.day)); err != nil {
			return nil, err
		}
		if err := j.crews(ctx); err != nil {
			return nil, err
		}
		if err := errors.Join(j.mail(ctx), j.hearOfMedicaid(ctx), j.needy(ctx), j.payPlans(ctx), j.payAgain(ctx), j.upset(ctx)); err != nil {
			return nil, err
		}
		if err := settle(at.Add(22 * time.Hour)); err != nil {
			return nil, err
		}
		did, err := j.office(ctx)
		if err != nil {
			return nil, err
		}
		if err := j.books.day(ctx, j.day); err != nil {
			return nil, err
		}
		open, err := j.stillOpen(ctx)
		if err != nil {
			return nil, err
		}
		if n%30 == 0 {
			fmt.Fprintf(os.Stderr, "%s   joined: %s, %d open, %d questions answered\n", time.Now().Format("15:04:05"), j.day, open, j.r.Questions)
		}
		if quiet++; j.day < max(late, j.until) || did > 0 || open > 0 || j.next < len(j.trips) || len(j.riding) > 0 {
			quiet = 0
		}
		if quiet > 45 { // long enough for a payer to take money back
			break
		}
	}
	if bad != nil {
		bad.s.Cuts, bad.s.Turned = bad.house.cuts+bad.web.cuts, bad.house.turned+bad.web.turned
	}
	if err := j.books.finish(ctx); err != nil {
		return nil, err
	}
	j.r.Ledger, j.r.Reports = j.books.l, j.books.r
	if err := errors.Join(j.reportToState(ctx, repo, dir, setup, j.books.env), j.handOver(ctx, repo, dir, j.books.env)); err != nil {
		return nil, err
	}
	return j.r, j.count(ctx)
}

// spareRun finds some free ports in a row.
func spareRun(n int) (int, error) {
	for try := 0; try < 100; try++ {
		base, err := spare()
		if err != nil {
			return 0, err
		}
		if base > 60000 {
			continue
		}
		free := true
		for i := 1; i < n && free; i++ {
			l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", base+i))
			if free = err == nil; free {
				l.Close()
			}
		}
		if free {
			return base, nil
		}
	}
	return 0, errors.New("no free ports in a row")
}

func (j *joined) key(agency, who string) map[string]string {
	k, _ := hashKey(agency, who)
	return map[string]string{"Authorization": "Bearer " + k}
}

func (j *joined) stillOpen(ctx context.Context) (open int, err error) {
	for _, id := range j.r.Agencies {
		var in struct {
			Stages map[string]int `json:"trips_by_stage"`
		}
		if err := j.call(ctx, "GET", j.at[0]+"/v1/agencies/"+id+"/totals", j.key(id, "biller"), nil, &in); err != nil {
			return 0, err
		}
		for k, n := range in.Stages {
			if k != "closed" {
				open += n
			}
		}
	}
	return
}

// ---- the billing office ----

type jobItem struct {
	WorkID  string   `json:"work_id"`
	From    string   `json:"from"`
	Agency  string   `json:"agency_id"`
	TripID  string   `json:"trip_id"`
	Code    string   `json:"code"`
	Why     string   `json:"why"`
	Cents   int64    `json:"amount_cents"`
	Actions []string `json:"actions"`
	Detail  struct {
		What      string `json:"what"`
		Household int    `json:"household"`
		Poverty   int64  `json:"poverty_percent"`
		Claim     string `json:"claim_id"`
		Form      string `json:"form"`
	} `json:"detail"`
}

type reply struct {
	Action string            `json:"action"`
	Words  string            `json:"words,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`
	Fix    world.M           `json:"fix,omitempty"`
}

func (j *joined) office(ctx context.Context) (did int, err error) {
	for _, id := range j.r.Agencies {
		var in struct{ Work []jobItem }
		if err := j.call(ctx, "GET", j.at[0]+"/v1/agencies/"+id+"/work?limit=5000", j.key(id, "biller"), nil, &in); err != nil {
			return did, err
		}
		for _, k := range in.Work {
			if x := j.heard[k.WorkID]; x != "" { // the person has read why the last answer was not taken
				k.Why += " " + x
			}
			who, r := j.think(k)
			if r == nil {
				continue
			}
			err := j.call(ctx, "POST", j.at[0]+"/v1/agencies/"+id+"/work/"+k.WorkID, j.key(id, who), r, nil)
			var no *refused
			if errors.As(err, &no) {
				if no.code != "nothing_waiting" {
					j.strange(k, r.Action+" was refused: "+no.code+" "+plainReason(no.text))
					j.heard[k.WorkID] = no.text
				}
				continue
			}
			if err != nil {
				return did, err
			}
			did++
			j.r.Questions++
		}
	}
	return did, nil
}

// post prints a claim that a payer takes only on paper and puts it in the mail.
func (j *joined) post(k jobItem, t *world.Trip) error {
	var in struct {
		PDF   string        `json:"pdf_base64"`
		Claim *engine.Claim `json:"claim"`
	}
	if err := j.call(context.Background(), "GET", j.at[0]+k.Detail.Form, j.key(k.Agency, "biller"), nil, &in); err != nil {
		return err
	}
	if in.Claim == nil || !strings.HasPrefix(in.PDF, "JVBER") { // %PDF
		return fmt.Errorf("the form did not print")
	}
	a := j.w.Agency(k.Agency)
	form := paper.Fill(in.Claim, &paper.Office{Payers: addresses(j.w), Agencies: map[string]paper.Signer{k.Agency: signer(a)}}, engine.Date(j.day))
	if len(form.Errors) > 0 {
		return errors.New(form.Errors[0])
	}
	h, notice := j.houses[k.Agency], []world.Paid(nil)
	for i, c := range t.Covers {
		if i > 0 && c.Payer.ClearingID == in.Claim.Payer.OfficeAllyID {
			notice = h.Notice(t, t.Covers[i-1].Payer.PayerID)
		}
	}
	c, err := h.ReadForm(boxesOf(form), notice)
	if err != nil {
		return err
	}
	j.papers = append(j.papers, jobs{world.AddDays(j.day, 4), func() error { h.Mail(c); return nil }})
	return nil
}

func (j *joined) strange(k jobItem, what string) {
	what = k.From + " " + k.Code + ": " + what
	j.oddCount[what]++
	if j.odd[what] == "" {
		j.odd[what] = k.TripID
	}
}

// think is what a careful person does with one question. The person can look at
// the record and ring the crew, and never sees the answer key. For a refund or a
// write-off it uses only what the question says.
func (j *joined) think(k jobItem) (who string, r *reply) {
	t := j.byID[k.TripID]
	name := k.From + " " + k.Code
	n := 0
	if t != nil {
		if j.asked[t.TripID] == nil {
			j.asked[t.TripID] = map[string]int{}
		}
		j.asked[t.TripID][name]++
		n = j.asked[t.TripID][name]
	}
	has := func(a string) bool { return slices.Contains(k.Actions, a) }
	say := func(who, action, words string, fields ...string) (string, *reply) {
		r := &reply{Action: action, Words: words}
		for i := 0; i+1 < len(fields); i += 2 {
			if r.Fields == nil {
				r.Fields = map[string]string{}
			}
			r.Fields[fields[i]] = fields[i+1]
		}
		return who, r
	}
	wait := func() (string, *reply) { j.asked[t.TripID][name]--; return "", nil }
	days := 0 // since this person first saw it
	if t != nil {
		key := t.TripID + " " + name
		if j.since[key] == "" {
			j.since[key] = j.day
		}
		days = world.DaysBetween(j.since[key], j.day)
	}
	stop := func(words string) (string, *reply) {
		if t.Key.Payable && t.CopyOf == nil {
			why := k.From + ": " + plainReason(madeUpName.ReplaceAllString(k.Why, "NAME"))
			if j.stuck[why] == nil {
				j.stuck[why] = map[string]bool{}
			}
			j.stuck[why][k.TripID] = true
		}
		for _, a := range []string{"close", "give_up", "write_off", "accept_it"} {
			if has(a) {
				return say("approver", a, words)
			}
		}
		return "", nil
	}
	if t == nil {
		if k.Code == "payment_file_problem" { // a phone call: please send the whole file again
			for _, trace := range traceIn.FindAllString(k.Why, -1) {
				for _, h := range j.houses {
					h.AskFile(trace, "", 0)
				}
			}
		}
		for _, a := range []string{"asked_the_bank", "it_did_not", "asked_the_payer", "done"} {
			if has(a) {
				return say("biller", a, "Looked into it.")
			}
		}
		j.strange(k, plainReason(k.Why))
		return "", nil
	}
	if strings.Contains(k.Why, "diagnosis code") && has("fix") && n <= 4 { // someone who knows the code book writes the full code
		return "biller", &reply{Action: "fix", Words: "The chart's code is only a heading in the code book. This is the full one.", Fix: world.M{"diagnoses": []string{t.Diagnosis()}}}
	}
	if strings.Contains(k.Why, "to Texas Medicaid by itself") && days < 50 { // it says so itself: Medicare passes it on
		return wait()
	}
	if strings.Contains(k.Why, "nearer facility") && has("fix") && t.NearerMiles > 0 && n <= 4 { // looked up on the map
		return "biller", &reply{Action: "fix", Words: "Measured the way to both hospitals on the map.", Fix: world.M{"nearest_facility": world.M{"name": "The nearer hospital", "loaded_miles": fmt.Sprintf("%d.%d", t.NearerMiles/10, t.NearerMiles%10), "basis": "both hospitals' road miles", "answered_by": "Bea Biller", "answered_on": j.day}}}
	}
	if strings.Contains(k.Why, "emergency condition code") && has("fix") && n <= 4 {
		return "biller", &reply{Action: "fix", Words: "The chart supports this one.", Fix: world.M{"emergency_condition_code": t.EmergencyCode()}}
	}
	switch name {
	case "core denied":
		if n <= 2 && t.Key.Payable && has("appeal") {
			return say("biller", "appeal", "The records support this trip. Please look at it again.")
		}
		return stop("The payer upheld its answer.")
	case "core payer_silent":
		if n <= 6 {
			for _, c := range t.Covers { // the question says: call them
				j.houses[t.Agency.AgencyID].CallAbout(t, c.Payer.PayerID)
			}
			return say("biller", "wait", "")
		}
		return stop("The payer never answered.")
	case "core check_level":
		return say("biller", "level", "Read the chart with the crew.", "level", t.Code)
	case "core miles_disagree":
		return say("biller", "miles", "", "miles", fmt.Sprintf("%d.%d", t.Miles/10, t.Miles%10))
	case "core missing_paper", "core no_price", "core service_refused", "core kept_failing", "core authorization_slow", "core authorization_denied":
		if has("paper") && strings.Contains(k.Why, "signature") && !j.open(t, "no_signature") && t.Sign == "crew" {
			return say("biller", "paper", "A crew member signed because the patient could not, and the hospital confirmed the arrival.", "signature", "yes")
		}
		if f := j.flawOf(t, "no_pcs"); f != nil && f.Note == "asked" && has("paper") && strings.Contains(k.Why, "physician certification") && world.DaysBetween(t.Date, j.day) > 24 {
			// 42 CFR 410.40(e): 21 days after asking the doctor, the proof of asking takes the certification's place.
			return say("biller", "paper", "The doctor never signed. We have the signed receipt for our request, and 21 days have passed.", "pcs", "yes")
		}
		if has("retry") && days < 45 {
			if days%5 != 0 {
				return wait()
			}
			return say("biller", "retry", "")
		}
		return stop("We could not get what the claim needs.")
	case "core possible_duplicate":
		if t.CopyOf != nil {
			if has("close_duplicate") {
				return say("approver", "close_duplicate", "The same call was entered twice.")
			}
			return stop("The same call was entered twice.")
		}
		return say("biller", "separate", "")
	case "books approve_appeal":
		if k.Cents < 500 {
			return say("approver", "reject", "Not worth a letter.")
		}
	case "books insurance_unknown":
		if len(t.Shown()) == 0 {
			return say("biller", "done", "Asked the hospital. Nobody knows of any insurance.")
		}
	case "books plan_term": // read once in the plan's contract
		words := "The provider manual says so."
		switch k.Detail.What {
		case "shared_ride", "":
			return say("biller", "plan_says", words, "value", "gm")
		}
	case "books service_lacked":
		if t.Kind == world.Transfer {
			return say("biller", "lacked", "Asked the nurse of the first hospital.", "lacked", lacking(t))
		}
		return say("biller", "had_it", "The first hospital could have done it.")
	case "books medicaid_added":
		if t.Added != "" {
			return say("biller", "added_on", "TexMedConnect shows it.", "added_on", t.Added)
		}
	case "core too_late_to_file":
		if t.Added != "" && has("added_on") {
			return say("biller", "added_on", "TexMedConnect shows it.", "added_on", t.Added)
		}
		if t.Added != "" && has("file_anyway") {
			return say("biller", "file_anyway", "The state added the patient on "+t.Added+". The days count from there (1 TAC 354.1003).")
		}
	case "core claim_rejected":
		if has("fix") && n <= 3 {
			return "biller", &reply{Action: "fix", Words: "Asked the crew and read the record.", Fix: j.record(t)}
		}
		if t.Sign == "representative" && !j.fixed[t.TripID] && strings.Contains(k.Why, "why the patient could not") {
			j.fixed[t.TripID] = true
			j.amend(t, "Billing asked why the patient did not sign", world.M{"path": "signatures/ffff04/notes", "value": "The patient was too confused to sign."})
			return wait()
		}
		if n <= 3 {
			return say("biller", "resend", "The payer paid nothing on the first claim.")
		}
		return stop("The claim was refused each time.")
	case "core unexpected_answer", "core chart_changed":
		return say("biller", "dismiss", "Looked at it. Nothing to change.")
	case "patients needs_review":
		return say("biller", "review", "Checked with the payers' answers.", "cents", fmt.Sprint(max(0, j.owed(t))), "guardian", "Sample "+t.Patient.Last)
	case "patients help":
		return j.plead(k, t)
	case "patients dispute", "patients bankruptcy", "patients death":
		if who, r := j.sortOut(k, t); r != nil {
			return who, r
		}
		return wait()
	case "patients approval:write_off":
		if j.free[t.TripID] > 0 && j.freeOn[t.TripID] == "" {
			j.freeOn[t.TripID] = j.day
		}
		return say("approver", "approve", "Agreed.")
	case "patients approval:refund", "patients approval:collections":
		return say("approver", "approve", "Agreed.")
	case "patients payer_pending", "patients insurance": // the program looks a new card up by itself
		return wait()
	case "books mail_claim":
		if err := j.post(k, t); err != nil {
			j.strange(k, plainReason(err.Error()))
			return stop("The form could not be mailed.")
		}
		return say("biller", "mailed", "Signed it, put the insurer's notice behind it, and mailed it.")
	case "books compliance_question":
		return say("biller", "let_it_go", "Checked the chart. The claim is right.")
	case "books paper_to_confirm":
		if strings.Contains(k.Why, "physician certification") {
			if t.PCS != nil && t.PCS.Role != "attending_physician" {
				return say("biller", "allowed_staff_signed", "Read the page. The physician could not sign and the signer knew the patient.", "role", t.PCS.Role)
			}
			return say("biller", "attending_physician_signed", "Read the page. The physician signed it and it says other transport was unsafe.")
		}
		return say("biller", "patient_signature_form", "Read the page. It is our signature form.")
	case "books all_taken_back":
		return say("biller", "appeal_it", "The chart shows this trip was needed. Please pay the claim again.")
	case "books balance_left":
		return say("approver", "write_off", "The payer will not pay and the patient may not be billed.")
	case "books compliance_sample":
		if t.Key.Payable {
			return say("approver", "claim_is_right", "Read the claim beside its chart. They agree.")
		}
		return say("approver", "claim_is_wrong", "Nobody owes for this trip.", "error", "necessity", "overpaid_cents", fmt.Sprint(max(0, k.Cents)))
	case "books compliance_refund":
		return say("approver", "return_it", "Our mistake. Please take this money back.")
	case "books compliance_pattern":
		return say("approver", "explained", "Read the claims behind it. The calls really were like this.")
	case "books compliance_exclusion":
		return say("approver", "different_person", "Searched with the full number. It is someone else with the same name.")
	case "books payer_out_of_date":
		return say("biller", "told_the_payer", "Called with the new numbers.")
	case "books refund_gone":
		return say("approver", "nothing_to_return", "The payer has put its own payment right.")
	case "books chart_needs_review":
		if t.Has("not_needed") {
			return stop("The chart does not show why a wheelchair van was not safe. No payer covers that.")
		}
		return say("biller", "accept", "Looked at the chart.")
	}
	if k.Code == "claim_stopped" && has("fix") && n <= 4 {
		if strings.Contains(k.Why, "does not match") && n%2 == 1 { // the plan reads out the policy: whose it is, and who the patient is to them
			return "biller", &reply{Action: "fix", Words: "The plan read us the policy holder's name.", Fix: world.M{"payers": j.w.Given(t, func(string) bool { return true }, nil)["payers"]}}
		}
		return say("biller", "resend", "Checked every field against the record.")
	}
	if has("fix") {
		if t.CopyOf != nil {
			return stop("The same call was entered twice.")
		}
		if n > 8 {
			return stop("We could not get what the claim needs.")
		}
		for _, f := range t.Flaws { // someone still has to call back about it
			if f.Fix >= 0 && j.open(t, f.Kind) {
				return wait()
			}
		}
		if has("resend") && n%2 == 0 {
			return say("biller", "resend", "Checked every field against the record.")
		}
		fix := j.record(t)
		if strings.Contains(k.Why, "covers this injury") {
			fix["payers"] = j.w.Given(t, func(string) bool { return true }, nil)["payers"]
		}
		return "biller", &reply{Action: "fix", Words: "Asked the crew and read the record.", Fix: fix}
	}
	if strings.HasPrefix(k.Code, "approve_") && has("approve") {
		return say("approver", "approve", "Agreed.")
	}
	for _, a := range []string{"asked_the_bank", "asked_the_payer", "asked_the_crew", "it_did_not", "done", "try_again"} {
		if has(a) {
			if a == "try_again" && n > 2 && days < 30*(n-2) { // nobody presses the same button every day
				return wait()
			}
			return say("biller", a, "Please tell us how you decided this claim.")
		}
	}
	if n > 3 {
		if w, r := stop("Nothing more can be done."); r != nil {
			return w, r
		}
	}
	j.strange(k, plainReason(k.Why))
	return "", nil
}

// lacking is the care that the first hospital did not have, in the 24 letters a claim has room for.
func lacking(t *world.Trip) string {
	w := strings.TrimPrefix(t.Problem.Words(), "a move for ")
	for len(w) > 24 && strings.Contains(w, " ") {
		w = w[:strings.LastIndex(w, " ")]
	}
	return w
}

// record is what the crew and the papers say once every open point that can be
// settled is settled, as corrections to the claims trip.
func (j *joined) record(t *world.Trip) world.M {
	g := j.w.Given(t, func(kind string) bool { return !j.open(t, kind) }, nil)
	out := world.M{}
	for _, k := range []string{"call", "care", "crew", "mileage", "necessity", "nearest_appropriate", "transport_reason", "pcs", "signature", "snf_stay", "accident", "origin", "destination", "other_patients", "pcs_attempts", "repetitive_one_way_trips_before"} {
		if v, ok := g[k]; ok {
			out[k] = v
		}
	}
	if t.Kind == world.Transfer {
		out["service_first_hospital_lacked"] = lacking(t)
	}
	twins := []string{}
	for _, x := range j.trips {
		if x != t && x.Patient == t.Patient && x.Date == t.Date && x.CopyOf == nil && t.CopyOf == nil {
			twins = append(twins, x.TripID)
		}
	}
	if len(twins) > 0 {
		out["answers"] = []world.M{{"question": "separate_trips", "trip_ids": twins, "basis": "a run report for each trip, with its own times", "answered_by": "Bea Biller", "answered_on": j.day}}
	}
	if call, ok := out["call"].(world.M); ok && t.Code == "A0429" && t.CallNeedsALS() {
		call["als_assessment_needed_by_call"] = false // as the chart says
	}
	return out
}

// ---- the score ----

func (j *joined) count(ctx context.Context) error {
	r := j.r
	type pair struct {
		trip          string
		trips         int
		books, payers int64
	}
	both, order := map[string]*pair{}, []string{}
	gaps, reasons, first := map[string]*joinedGap{}, map[string]int{}, map[string]string{}
	for _, t := range j.trips {
		h, k := j.houses[t.Agency.AgencyID], t.Key
		var s struct {
			Stage   string           `json:"stage"`
			Outcome string           `json:"outcome"`
			Books   map[string]int64 `json:"books_cents"`
			Steps   []struct {
				What   string          `json:"what"`
				Detail json.RawMessage `json:"detail"`
			} `json:"steps"`
		}
		if err := j.call(ctx, "GET", j.at[0]+"/v1/agencies/"+t.Agency.AgencyID+"/trips/"+t.TripID, j.key(t.Agency.AgencyID, "biller"), nil, &s); err != nil {
			return fmt.Errorf("trip %s: %w", t.TripID, err)
		}
		if s.Stage == "closed" {
			r.Closed++
		} else {
			r.Open++
			j.mark("still open: "+s.Stage, t.TripID, s.Stage)
		}
		if a := j.asked[t.TripID]; len(a) > 0 {
			sum := 0
			for name, n := range a {
				if n > 0 {
					sum += n
					reasons[name] += n
					if first[name] == "" || t.TripID < first[name] {
						first[name] = t.TripID
					}
				}
			}
			if sum > 0 {
				r.Asked++
			}
		}
		// Money each payer owed and paid.
		due := map[string]int64{}
		for _, d := range k.Due {
			due[d.PayerID] += d.Cents
		}
		missing, all := int64(0), int64(0)
		bad := ""
		for i, c := range t.Covers {
			id := c.Payer.PayerID
			got := h.Got[t.TripID+"|"+id]
			all += got
			r.Due += due[id]
			r.Got += got
			if gap := due[id] - got; gap > 0 {
				missing += gap
				if bad == "" {
					state, denial := h.Standing(t, id)
					place := map[int]string{0: "first"}[i]
					if place == "" {
						place = "second"
					}
					bad = place + " payer: " + state
					if denial != "" {
						bad += ", reason " + denial
					}
				}
			} else if gap < 0 {
				r.Extra -= gap
				if !k.Payable {
					j.mark("billed a trip nobody owes for", t.TripID, k.Why)
				} else {
					j.mark("a payer paid more than it owes", t.TripID, fmt.Sprintf("%s paid %s, owes %s", c.Payer.Name, dollars(got), dollars(due[id])))
				}
			}
			if at := h.First[t.TripID+"|"+id]; i == 0 && due[id] > 0 && (at == "" || at > k.FileBy) && j.day > k.FileBy {
				r.Late++
			}
		}
		if missing > 0 {
			r.Missing += missing
			r.Short++
			why := bad
			if s.Outcome != "" {
				why += "; the program closed it as " + strings.ReplaceAll(s.Outcome, "_", " ")
			}
			g := gaps[why]
			if g == nil {
				g = &joinedGap{Why: why, Example: t.TripID}
				gaps[why] = g
			}
			g.Trips++
			g.Cents += missing
		}
		r.PatientDue += k.PatientPays
		r.PatientGot += min(j.paid[t.TripID], k.PatientPays)
		if t.Added != "" && j.paid[t.TripID]+j.back[t.TripID] > j.refunded(t) {
			j.mark("kept the money of a patient on Medicaid", t.TripID, dollars(j.paid[t.TripID]))
		}
		// Do its books say what the payers say?
		if books := s.Books["payer_cash_due"] + s.Books["bank"]; s.Books != nil && (books != 0 || all != 0) {
			// Two trips of one patient on one day can look the same to a payer, so they are compared together.
			key := t.Agency.AgencyID + "|" + t.Date + "|" + t.Patient.Last + "|" + t.Patient.First + "|" + t.Patient.Birth
			if both[key] == nil {
				both[key] = &pair{trip: t.TripID}
				order = append(order, key)
			}
			both[key].trips++
			both[key].books += books
			both[key].payers += all
		}
	}
	for _, key := range order {
		if p := both[key]; p.books == p.payers {
			r.Agree += p.trips
		} else {
			r.Differ += p.trips
			r.DifferBy += max(p.books-p.payers, p.payers-p.books)
			j.mark("the books differ from the payer", p.trip, fmt.Sprintf("books %s, payers %s", dollars(max(p.books, 0)), dollars(max(p.payers, 0))))
		}
	}
	for _, g := range gaps {
		r.WhyShort = append(r.WhyShort, *g)
	}
	sort.Slice(r.WhyShort, func(a, b int) bool {
		if r.WhyShort[a].Cents != r.WhyShort[b].Cents {
			return r.WhyShort[a].Cents > r.WhyShort[b].Cents
		}
		return r.WhyShort[a].Why < r.WhyShort[b].Why
	})
	n, example := map[string]int{}, map[string]string{}
	for what, list := range j.marks {
		k := sortedKeys(list)[0]
		n[what], example[what] = len(list), k
		r.Examples[what] = k + ": " + list[k]
	}
	r.Mistakes = counts(n, example)
	r.Reasons = counts(reasons, first)
	n, example = map[string]int{}, map[string]string{}
	for why, list := range j.stuck {
		n[why], example[why] = len(list), sortedKeys(list)[0]
	}
	r.Stuck = counts(n, example)
	for k := range j.odd {
		if j.oddCount[k] == 0 {
			j.oddCount[k] = 1
		}
	}
	r.Surprises = counts(j.oddCount, j.odd)
	r.World = map[string]int{}
	for _, h := range j.houses {
		for k, v := range h.Log {
			r.World[k] += v
		}
	}
	if d := r.Due + r.PatientDue; d > 0 {
		r.Bps = (d - r.Missing - max(0, r.PatientDue-r.PatientGot)) * 10000 / d
	}
	r.Per100 = float64(r.Questions*1000/max(1, r.Trips)) / 10
	return nil
}
