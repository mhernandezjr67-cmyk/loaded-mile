package parts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"loadedmile/claims/engine"
)

// Charts is where finished patient care reports come from: the charting part.
type Charts interface {
	// After returns every finished chart that changed after one point, and the
	// point to ask from next time.
	After(ctx context.Context, agency string, seq int64) ([]ChartDoc, int64, error)
}

// ChartDoc is one finished chart exactly as charting gives it.
type ChartDoc struct {
	TripID  string          `json:"trip_id"`
	LastSeq int64           `json:"last_seq"`
	Doc     json.RawMessage `json:"doc"`
}

// Charting reads the charting part through its billing sign-in.
type Charting struct {
	Remote
	UserID, PIN string

	mu    sync.Mutex
	token string
}

func (c *Charting) call(ctx context.Context, path string, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for try := 0; ; try++ {
		if c.token == "" {
			var in struct {
				Token string `json:"token"`
			}
			if err := c.do(ctx, "POST", "/api/v1/sign-in", nil, map[string]string{"user_id": c.UserID, "pin": c.PIN, "device_id": "joined-billing"}, &in); err != nil {
				return fmt.Errorf("charting sign-in: %w", err)
			}
			c.token = in.Token
		}
		err := c.do(ctx, "GET", path, map[string]string{"Authorization": "Bearer " + c.token}, nil, out)
		if r, ok := IsRefused(err); ok && r.Status == 401 && try == 0 {
			c.token = "" // the session ended; sign in again
			continue
		}
		return err
	}
}

func (c *Charting) After(ctx context.Context, agency string, seq int64) ([]ChartDoc, int64, error) {
	var list struct {
		Trips []struct {
			TripID  string `json:"trip_id"`
			LastSeq int64  `json:"last_seq"`
			Status  string `json:"status"`
		} `json:"trips"`
	}
	if err := c.call(ctx, fmt.Sprintf("/api/v1/agencies/%s/trips?after_seq=%d&status=finished", agency, seq), &list); err != nil {
		return nil, seq, err
	}
	out := []ChartDoc{}
	next := seq
	for _, t := range list.Trips {
		d := ChartDoc{TripID: t.TripID, LastSeq: t.LastSeq}
		if err := c.call(ctx, "/api/v1/agencies/"+agency+"/trips/"+t.TripID, &d.Doc); err != nil {
			return nil, seq, err
		}
		next = max(next, t.LastSeq)
		out = append(out, d)
	}
	return out, next, nil
}

// ---- charting's words into the claims part's words ----

type coded struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

func (c *coded) is(codes ...string) bool {
	if c == nil {
		return false
	}
	for _, x := range codes {
		if c.Code == x {
			return true
		}
	}
	return false
}

func anyCode(list []coded, codes ...string) bool {
	for i := range list {
		if list[i].is(codes...) {
			return true
		}
	}
	return false
}

type chartDoc struct {
	ServiceDate string   `json:"service_date"`
	LoadedMiles *float64 `json:"loaded_miles"`
	NeedsReview []string `json:"needs_review"`
	Trip        struct {
		RunNumber   string  `json:"run_number"`
		ServiceType *coded  `json:"service_type"`
		Reason      *coded  `json:"dispatch_reason"`
		Mode        *coded  `json:"response_mode"`
		Details     []coded `json:"response_details"`
	} `json:"trip"`
	Crew []struct {
		UserID string `json:"user_id"`
		Level  *coded `json:"level"`
	} `json:"crew"`
	Times struct {
		LeftScene     string `json:"left_scene"`
		AtDestination string `json:"at_destination"`
	} `json:"times"`
	Patient struct {
		Last    string   `json:"last_name"`
		First   string   `json:"first_name"`
		Middle  string   `json:"middle_name"`
		Birth   string   `json:"birth_date"`
		Sex     *coded   `json:"sex"`
		Weight  *float64 `json:"weight_kg"`
		Address string   `json:"address"`
		Zip     string   `json:"home_zip"`
		City    string   `json:"home_city"`
		State   string   `json:"home_state"`
		Phone   string   `json:"phone"`
	} `json:"patient"`
	Coverage struct {
		Method    *coded `json:"payment_method"`
		PayerName string `json:"payer_name"`
		MemberID  string `json:"member_id"`
	} `json:"coverage"`
	Situation struct {
		Complaint  string  `json:"complaint"`
		Impression *coded  `json:"impression"`
		Others     []coded `json:"other_impressions"`
		Symptom    *coded  `json:"symptom"`
	} `json:"situation"`
	Vitals []struct {
		AVPU *coded `json:"avpu"`
	} `json:"vitals"`
	Exams []struct {
		Sit   *coded `json:"could_sit"`
		Stand *coded `json:"could_stand"`
		Walk  *coded `json:"could_walk"`
		Notes string `json:"notes"`
	} `json:"exams"`
	Treatments []struct {
		Procedure *coded `json:"procedure"`
		By        string `json:"by"`
		Before    *coded `json:"before_arrival"`
	} `json:"treatments"`
	Medications []struct {
		Medication *coded `json:"medication"`
		Route      *coded `json:"route"`
		By         string `json:"by"`
		Before     *coded `json:"before_arrival"`
	} `json:"medications"`
	Transport struct {
		Contact     *coded   `json:"contact"`
		Evaluation  *coded   `json:"evaluation"`
		Outcome     *coded   `json:"outcome"`
		PickupType  *coded   `json:"pickup_type"`
		PickupName  string   `json:"pickup_name"`
		PickupAddr  string   `json:"pickup_address"`
		PickupZip   string   `json:"pickup_zip"`
		PickupCity  string   `json:"pickup_city"`
		PickupState string   `json:"pickup_state"`
		DestType    *coded   `json:"destination_type"`
		DestName    string   `json:"destination_name"`
		DestAddr    string   `json:"destination_address"`
		DestZip     string   `json:"destination_zip"`
		DestCity    string   `json:"destination_city"`
		DestState   string   `json:"destination_state"`
		DestReason  []coded  `json:"destination_reason"`
		Moved       *coded   `json:"moved_to_ambulance"`
		Patients    *float64 `json:"patients_in_unit"`
		PCS         *coded   `json:"pcs"`
		PCSDate     string   `json:"pcs_date"`
		PCSType     *coded   `json:"pcs_signer_type"`
		PCSLast     string   `json:"pcs_signer_last"`
		PCSFirst    string   `json:"pcs_signer_first"`
	} `json:"transport"`
	Mileage struct {
		Scene       *float64 `json:"odo_scene"`
		Destination *float64 `json:"odo_destination"`
		TripMeter   *float64 `json:"trip_meter"`
	} `json:"mileage"`
	Narrative struct {
		Text string `json:"text"`
	} `json:"narrative"`
	Signatures []struct {
		Signer  *coded  `json:"signer"`
		Reasons []coded `json:"reasons"`
		Status  *coded  `json:"status"`
		Rel     *coded  `json:"relationship"`
		Last    string  `json:"last_name"`
		First   string  `json:"first_name"`
		Time    string  `json:"time"`
		Notes   string  `json:"notes"`
		Strokes string  `json:"strokes"`
	} `json:"signatures"`
}

// Charted is a chart in the claims part's words, plus what only billing needs.
type Charted struct {
	Trip      engine.Trip
	Phone     string
	PayerName string
	MemberID  string
	Method    string // medicare, medicaid, insurance, self_pay or "" when nobody wrote it
	Review    []string
	Image     string // SHA-256 of the signature as it was drawn
	Words     string // the crew's own words, for appeals
	Emergency bool
	NoRide    string // why nobody was carried, when nobody was
}

func ptr[T any](v T) *T { return &v }

// quantity turns a number that JSON gave as a float into exact thousandths.
func quantity(f *float64) *engine.Quantity {
	if f == nil {
		return nil
	}
	return ptr(engine.Quantity(math.Round(*f * 1000)))
}

var pickupKinds = map[string]string{
	"Y92.23": "hospital", "Y92.12": nursingHome, "Y92.531": "physician_office", "Y92.1": "custodial_facility",
	"Y92.09": "residence", "Y92.03": "residence", "Y92.02": "residence", "Y92.0": "residence",
}

var destinationKinds = map[string]string{
	"4221001": "residence", "4221003": "hospital", "4221005": "hospital", "4221023": "hospital", "4221025": "dialysis_center", "4221027": "diagnostic_site",
	"4221029": "custodial_facility", "4221033": nursingHome, "4221041": "skilled_nursing",
}

// nursingHome is all the chart can say. Claims must know whether the building is
// a skilled nursing facility or a home that only looks after people, so the
// agency's own list of places settles it.
const nursingHome = "nursing home"

func (a *Agency) placeKind(kind, name string, at engine.Address) string {
	for _, p := range a.Places {
		if strings.EqualFold(p.Name, name) && zip5(p.Address.Zip) == zip5(at.Zip) && p.Kind != "" {
			return p.Kind
		}
	}
	return kind
}

func zip5(z string) string { return z[:min(5, len(z))] }

// destinationReasons are the chart's reasons that claims has a word for.
var destinationReasons = map[string]string{"4220005": "near_family", "4220017": "preferred_physician", "4220021": "specialized_care"}

// relations maps the chart's list of relatives to the claims part's four kinds of
// people who may sign for a patient.
var relations = map[string]string{"4514019": "legal_guardian", "4514039": "arranges_care", "4514005": "arranges_care", "4514047": "arranges_care", "4514021": "arranges_care",
	"4514049": "arranges_care", "4514027": "arranges_care", "4514011": "arranges_care", "4514009": "arranges_care"}

var crewLevels = map[string]string{"9925001": "aemt", "9925005": "emt", "9925007": "paramedic", "9925033": "paramedic", "9925035": "paramedic"}

var pcsRoles = map[string]string{"2605001": "clinical_nurse_specialist", "2605003": "discharge_planner", "2605005": "attending_physician", "2605007": "physician_assistant",
	"2605009": "registered_nurse", "2605011": "nurse_practitioner", "2605013": "licensed_practical_nurse", "2605015": "case_manager", "2605017": "social_worker"}

// als2 names the chart's codes that the claims part knows by a fixed name.
var als2 = map[string]string{"450601000124103": "endotracheal_intubation", "232674004": "endotracheal_intubation", "241689008": "endotracheal_intubation",
	"250980009": "manual_defibrillation_cardioversion", "426220008": "manual_defibrillation_cardioversion", "18590009": "cardiac_pacing", "182705007": "chest_decompression",
	"430824005": "intraosseous_line", "116859006": "prehospital_blood_transfusion"}

var ivRoutes = map[string]string{"9927023": "iv_push", "9927021": "intraosseous", "9927015": "intramuscular", "9927035": "oral", "9927047": "sublingual", "9927009": "inhaled", "9927017": "intranasal"}

func ability(c *coded) (unable *bool) {
	switch {
	case c == nil || c.Code == "not_observed":
		return nil
	case c.Code == "no":
		return ptr(true)
	}
	return ptr(false)
}

func clockTime(s string) string {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Format("15:04")
	}
	return ""
}

func dayOf(s string) engine.Date {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return engine.Date(t.Format(time.DateOnly))
	}
	return ""
}

// TranslateChart turns a finished chart into a claims trip. A fact the chart
// does not hold stays missing, so the claims part can ask for it.
func TranslateChart(a *Agency, tripID string, raw []byte) (*Charted, error) {
	var d chartDoc
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("chart %s: %w", tripID, err)
	}
	names := map[string]string{}
	for _, c := range a.Crew {
		names[c.UserID] = c.Name
	}
	who := func(id string) string {
		if n := names[id]; n != "" {
			return n
		}
		return id
	}
	out := &Charted{Phone: d.Patient.Phone, PayerName: d.Coverage.PayerName, MemberID: d.Coverage.MemberID, Review: d.NeedsReview, Words: strings.TrimSpace(d.Narrative.Text)}
	switch {
	case d.Coverage.Method.is("2601005"):
		out.Method = "medicare"
	case d.Coverage.Method.is("2601003"):
		out.Method = "medicaid"
	case d.Coverage.Method.is("2601001"):
		out.Method = "insurance"
	case d.Coverage.Method.is("2601011", "2601021"):
		out.Method = "self_pay"
	}
	t := &out.Trip
	t.AgencyID, t.TripID, t.DateOfService = a.AgencyID, tripID, engine.Date(d.ServiceDate)
	t.PickupTime, t.DropoffTime = clockTime(d.Times.LeftScene), clockTime(d.Times.AtDestination)
	t.Vehicle = "ground"
	tr := &d.Transport
	switch {
	case tr.Outcome.is("4230001", "4230003"):
		t.Outcome = engine.Transported
	case tr.Outcome.is("4230009"):
		t.Outcome, out.NoRide = engine.NoTransport, "the patient refused transport"
	case tr.Contact.is("4227003", "4227005", "4227007", "4227009"):
		t.Outcome, out.NoRide = engine.NoTransport, "the call ended with no patient: "+tr.Contact.Label
	case tr.Outcome != nil:
		t.Outcome, out.NoRide = engine.NoTransport, "nobody was carried: "+tr.Outcome.Label
	}
	p := &d.Patient
	home := engine.Address{Street: p.Address, City: p.City, State: p.State, Zip: p.Zip}
	t.Patient = engine.Patient{LastName: p.Last, FirstName: p.First, MiddleName: p.Middle, BirthDate: engine.Date(p.Birth), Address: home}
	switch {
	case p.Sex.is("9919001"):
		t.Patient.Sex = "F"
	case p.Sex.is("9919003"):
		t.Patient.Sex = "M"
	case p.Sex != nil:
		t.Patient.Sex = "U"
	}
	if p.Weight != nil {
		t.Patient.WeightLb = int(math.Round(*p.Weight * 2.2046226218))
	}
	if tr.Patients != nil {
		t.PatientsOnBoard = int(*tr.Patients)
	}
	if s := d.Trip.ServiceType; s != nil {
		out.Emergency = s.is("2205001", "2205003", "2205009")
		t.Call.EmergencyLine = ptr(out.Emergency)
		t.Call.Scheduled = ptr(!out.Emergency)
		if out.Emergency && d.Trip.Mode != nil {
			t.Call.ImmediateResponse = ptr(true)
		} else {
			t.Call.ImmediateResponse = ptr(false)
		}
	}
	if d.Trip.Reason != nil {
		needs := false
		for _, c := range a.ALSCalls {
			needs = needs || c == d.Trip.Reason.Code
		}
		t.Call.ALSAssessmentNeededByCall = ptr(needs)
	}
	medic := ""
	for _, c := range d.Crew {
		level := "other"
		if c.Level != nil && crewLevels[c.Level.Code] != "" {
			level = crewLevels[c.Level.Code]
		}
		if level == "paramedic" && medic == "" {
			medic = who(c.UserID)
		}
		t.Crew = append(t.Crew, engine.CrewMember{Name: who(c.UserID), Level: level})
	}
	if medic != "" && len(d.Exams) > 0 && out.Emergency {
		t.Care.ALSAssessmentBy = medic
	}
	t.Care.Procedures, t.Care.Medications = []engine.Procedure{}, []engine.Medication{}
	for _, x := range d.Treatments {
		if x.Procedure == nil || x.Before.is("9923003") {
			continue // done before this crew came, so it is not this crew's care
		}
		name := x.Procedure.Label
		if n := als2[x.Procedure.Code]; n != "" {
			name = n
		}
		t.Care.Procedures = append(t.Care.Procedures, engine.Procedure{Name: name, DoneBy: who(x.By)})
	}
	for _, x := range d.Medications {
		if x.Medication == nil || x.Before.is("9923003") {
			continue
		}
		route := ""
		if x.Route != nil {
			if route = ivRoutes[x.Route.Code]; route == "" {
				route = strings.ToLower(x.Route.Label)
			}
		}
		// The chart does not say whether a dose was the full protocol dose, so that stays unknown.
		t.Care.Medications = append(t.Care.Medications, engine.Medication{Name: x.Medication.Label, Route: route, Administrations: 1, DoneBy: who(x.By)})
	}
	from := engine.Address{Street: tr.PickupAddr, City: tr.PickupCity, State: tr.PickupState, Zip: tr.PickupZip}
	t.Origin = engine.Place{Name: tr.PickupName, Address: from, Kind: "scene"}
	if tr.PickupType != nil {
		if k := pickupKinds[tr.PickupType.Code]; k != "" {
			t.Origin.Kind = k
		}
	}
	t.Origin.Kind = a.placeKind(t.Origin.Kind, t.Origin.Name, from)
	if t.Origin.Kind == "residence" {
		same := strings.EqualFold(from.Street, home.Street) && from.Zip == home.Zip
		t.Origin.IsPatientsHome = ptr(same)
		if t.Origin.Name == "" {
			t.Origin.Name = "Residence"
		}
	}
	t.Destination = engine.Place{Name: tr.DestName, Address: engine.Address{Street: tr.DestAddr, City: tr.DestCity, State: tr.DestState, Zip: tr.DestZip}}
	if tr.DestType != nil {
		if t.Destination.Kind = destinationKinds[tr.DestType.Code]; t.Destination.Kind == "" {
			t.Destination.Kind = strings.ToLower(tr.DestType.Label)
		}
	}
	t.Destination.Kind = a.placeKind(t.Destination.Kind, t.Destination.Name, t.Destination.Address)
	if t.Destination.Kind == "residence" {
		t.Destination.IsPatientsHome = ptr(strings.EqualFold(t.Destination.Address.Street, home.Street))
	}
	if anyCode(tr.DestReason, "4220001") {
		t.NearestAppropriate = ptr(true)
	}
	for _, r := range tr.DestReason {
		if w := destinationReasons[r.Code]; w != "" {
			t.TransportReason = w
		}
	}
	if dx := d.Situation.Impression; dx.is("N18.6") {
		t.Patient.ESRD = ptr(true)
	}
	if !out.Emergency {
		// The chart has no word for a standing order. A ride to or from dialysis is one.
		dialysis := strings.Contains(t.Origin.Kind+t.Destination.Kind, "dialysis")
		t.Call.Repetitive = ptr(dialysis)
		t.Patient.FacilityResident = ptr(t.Origin.Kind == "skilled_nursing" || t.Destination.Kind == "skilled_nursing" || t.Origin.Kind == "custodial_facility" || t.Destination.Kind == "custodial_facility")
		t.Patient.UnderPhysicianCare = ptr(true)
	}
	t.Mileage = engine.Mileage{OdometerAtPickup: quantity(d.Mileage.Scene), OdometerAtDestination: quantity(d.Mileage.Destination), Charted: quantity(d.LoadedMiles)}
	n := &t.Necessity
	why := []string{}
	for _, x := range d.Exams {
		n.CannotSit, n.CannotGetUpAlone, n.CannotWalk = ability(x.Sit), ability(x.Stand), ability(x.Walk)
		if s := strings.TrimSpace(x.Notes); s != "" {
			why = append(why, s)
		}
	}
	n.Reason = strings.Join(why, " ")
	if tr.Moved != nil {
		n.Stretcher = ptr(tr.Moved.is("9909013"))
	}
	for _, v := range d.Vitals {
		if v.AVPU.is("3326007") {
			n.Unconscious = ptr(true)
		}
	}
	seen := map[string]bool{}
	icd := func(c *coded) {
		if c != nil && c.Code != "" && !seen[c.Code] {
			seen[c.Code] = true
			t.Diagnoses = append(t.Diagnoses, c.Code)
		}
	}
	icd(d.Situation.Impression)
	for i := range d.Situation.Others {
		icd(&d.Situation.Others[i])
	}
	icd(d.Situation.Symptom)
	if len(t.Diagnoses) > 12 {
		t.Diagnoses = t.Diagnoses[:12]
	}
	if tr.PCS.is("9922005") && tr.PCSType != nil {
		// The chart says a signed statement is on hand, which says other transport was unsafe.
		t.PCS = &engine.PCS{SignerName: strings.TrimSpace(tr.PCSFirst + " " + tr.PCSLast), SignerRole: pcsRoles[tr.PCSType.Code], SignerEmployer: "treating_facility",
			SignedDate: engine.Date(tr.PCSDate), ObtainedDate: engine.Date(tr.PCSDate), CertifiesNecessity: ptr(true)}
		// When someone else signed, the chart does not say why the physician could
		// not, or whether the signer knew the patient. A person must.
	}
	for _, s := range d.Signatures {
		if !anyCode(s.Reasons, "4513005") || !s.Status.is("4515031", "4515033", "4515027") {
			continue
		}
		g := &engine.Signature{SignerName: strings.TrimSpace(s.First + " " + s.Last), SignedDate: dayOf(s.Time), AuthorizesBilling: ptr(true), AssignsBenefits: ptr(a.FormAssigns), ReleasesInformation: ptr(a.FormReleases)}
		switch {
		case s.Signer.is("4512015"):
			g.Kind = "patient"
		case s.Signer.is("4512017"):
			g.Kind, g.WhyPatientCouldNot = "representative", s.Notes
			if s.Rel != nil {
				g.Relationship = relations[s.Rel.Code]
			}
		default:
			continue
		}
		t.Signature = g
		if s.Strokes != "" {
			h := sha256.Sum256([]byte(s.Strokes))
			out.Image = hex.EncodeToString(h[:])
		}
		break
	}
	return out, nil
}
