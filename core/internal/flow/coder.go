package flow

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// The rules here follow the claims folder, which names the official source for
// each one. When a fact that would change the answer is missing, a person is
// asked. Core never picks the higher or the lower code by guessing.

// skill writes a procedure's name one way, so "IV access" and "iv_access" match.
func skill(name string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), "_")
}

func hasSkill(list []string, name string) bool {
	return slices.ContainsFunc(list, func(s string) bool { return skill(s) == skill(name) })
}

// The procedures that make ALS level 2 by themselves (42 CFR 414.605).
var level2 = []string{"manual_defibrillation_cardioversion", "manual_defibrillation", "manual_cardioversion", "endotracheal_intubation", "central_venous_line",
	"cardiac_pacing", "chest_decompression", "surgical_airway", "intraosseous_line", "prehospital_blood_transfusion"}

// maybeLevel2 spots a name that could be one of them in other words.
func maybeLevel2(name string) bool {
	n := skill(name)
	if strings.Contains(n, "automat") || slices.Contains(strings.Split(n, "_"), "aed") {
		return false // not a manual shock
	}
	return slices.ContainsFunc([]string{"defibrillat", "cardiover", "intubat", "pacing", "decompress", "surgical_airway", "cricothyro", "intraosseous", "central_venous", "central_line", "transfusion"},
		func(w string) bool { return strings.Contains(n, w) })
}

func crystalloid(name string) bool {
	n := strings.ToLower(name)
	return slices.ContainsFunc([]string{"dextrose", "d5w", "d10", "d50", "saline", "ringer"}, func(w string) bool { return strings.Contains(n, w) })
}

func (c *Chart) crewLevel(name string) string {
	for _, m := range c.Crew {
		if strings.TrimSpace(name) != "" && strings.EqualFold(strings.TrimSpace(m.Name), strings.TrimSpace(name)) {
			return m.Level
		}
	}
	return ""
}

// byALS says whether the chart shows that a paramedic or advanced EMT on this
// crew did it. known is false when the chart does not say who did it.
func (c *Chart) byALS(name string) (yes, known bool) {
	if strings.TrimSpace(name) == "" || len(c.Crew) == 0 {
		return false, false
	}
	return oneOf(c.crewLevel(name), "aemt", "paramedic"), true
}

// levelOf picks the level of service, or says what a person must settle.
func (a *Agency) levelOf(c *Chart) (code, ask string) {
	emergency := isTrue(c.Call.ImmediateResponse)
	pick := func(yes, no string) string {
		if emergency {
			return yes
		}
		return no
	}
	if s := string(c.Care.SpecialtyCare); s != "" && s != "null" {
		return "", "The chart shows specialty care. Choose the level."
	}
	for _, p := range c.Care.Procedures {
		switch yes, _ := c.byALS(p.DoneBy); {
		case slices.Contains(level2, skill(p.Name)) && yes:
			return "A0433", ""
		case slices.Contains(level2, skill(p.Name)):
			return "", fmt.Sprintf("The chart shows %q, which makes level 2 (A0433), but not that a paramedic or advanced EMT on this crew did it. Choose the level.", p.Name)
		case maybeLevel2(p.Name):
			return "", fmt.Sprintf("%q may be a level 2 procedure (A0433). Choose the level.", p.Name)
		}
	}

	// Three separate full IV doses make level 2 as well.
	sure, maybe, iv := 0, 0, false
	for _, m := range c.Care.Medications {
		if !oneOf(m.Route, "iv_push", "iv_infusion", "") || crystalloid(m.Name) {
			continue
		}
		iv = iv || m.Route != ""
		n := max(m.Administrations, 1)
		if m.Route == "iv_infusion" {
			n = 1 // one continuous infusion is one dose
		}
		yes, _ := c.byALS(m.DoneBy)
		switch {
		case m.Route == "" || !yes || m.FullProtocolDose == nil:
			maybe += n
		case *m.FullProtocolDose:
			sure += n
		}
	}
	if sure >= 3 {
		return "A0433", ""
	}
	if sure+maybe >= 3 {
		return "", fmt.Sprintf("The chart shows %d medication doses, and three full IV doses given by ALS staff make level 2. It does not show that these were. Choose between %s and A0433.", sure+maybe, pick("A0427", "A0426"))
	}

	als, unlisted := false, ""
	for _, p := range c.Care.Procedures {
		adv, basic := hasSkill(a.ALS, p.Name), hasSkill(a.BLS, p.Name)
		switch {
		case adv && basic, !adv && !basic && len(a.BLS) > 0:
			unlisted = p.Name
		case adv:
			if yes, known := c.byALS(p.DoneBy); known && !yes {
				return "", fmt.Sprintf("%q is reserved for ALS staff, but %s is not charted as a paramedic or advanced EMT on this crew. Choose the level.", p.Name, p.DoneBy)
			}
			als = true
		}
	}
	switch {
	case als:
		return pick("A0427", "A0426"), ""
	case unlisted != "":
		return "", fmt.Sprintf("The agency's lists do not settle whether %q is reserved for ALS staff. Choose the level, and fix the lists.", unlisted)
	case iv:
		return "", "An IV drug is charted, but no procedure on the agency's ALS list goes with it. Choose the level."
	case c.Care.ALSAssessmentBy != "" && emergency:
		yes, known := c.byALS(c.Care.ALSAssessmentBy)
		switch need := c.Call.ALSNeeded; {
		case need != nil && !*need: // the call did not need an ALS crew, so the assessment does not raise the level
		case need == nil:
			return "", "A paramedic assessed the patient, but the call record does not say whether the reported problem needed one. Choose the level."
		case known && !yes:
			return "", c.Care.ALSAssessmentBy + " did the ALS assessment, but is not charted as a paramedic or advanced EMT on this crew. Choose the level."
		default:
			return "A0427", ""
		}
	}
	return pick("A0429", "A0428"), ""
}

// tooFar says why a payer may not pay all the miles. Medicare pays only as far as
// the nearest place able to give the care, and so does Texas Medicaid.
func (c *Chart) tooFar(p *Payer) string {
	if p != nil && p.Kind == TexasMedicaid && c.Nearest != nil && !*c.Nearest && !c.NearestOK {
		return "A nearer place could have given this care, and Texas Medicaid pays the miles only that far. Enter the miles to the nearer one."
	}
	switch {
	case p == nil || p.Kind != Medicare || c.NearestOK || isTrue(c.Nearest):
		return ""
	case c.Nearest == nil:
		return "The chart does not say whether this was the nearest place able to give the care, and Medicare pays the miles only that far. Enter the miles that count."
	}
	return "A nearer place could have given this care, and Medicare pays the miles only that far. Enter the miles to the nearer one."
}

func day(s string) (time.Time, bool) {
	d, err := time.Parse(time.DateOnly, s)
	return d, err == nil
}

// unsigned says what is wrong with the signature that lets the agency bill, or
// "" when it is good.
func (c *Chart) unsigned(today time.Time) string {
	if c.SignatureOnFile {
		return ""
	}
	if d, ok := day(c.Patient.DeathDate); ok && !d.After(today) || c.neverLoaded() {
		return "" // nobody has to sign for a patient who has died
	}
	s := c.Signature
	switch {
	case s == nil:
		return "nobody signed"
	case isTrue(s.Authorizes):
		return ""
	case s.Kind != "crew":
		return "the form does not say that the agency may bill"
	}
	// The crew may sign for a patient who cannot, if the file proves the rest
	// (42 CFR 424.36(b)(6)).
	var missing []string
	need := func(ok bool, what string) {
		if !ok {
			missing = append(missing, what)
		}
	}
	service, _ := day(c.DateOfService)
	wrote, ok := day(s.CrewStatementDate)
	need(ok && c.crewLevel(s.CrewMember) != "" && (wrote.Equal(service) || wrote.Equal(service.AddDate(0, 0, 1))), "a statement a crew member wrote at the time of the trip")
	need(strings.TrimSpace(s.WhyNot) != "", "why the patient could not sign")
	need(isTrue(s.NobodyElse), "that nobody else could sign")
	got, ok := day(s.ReceivedDate)
	_, err := time.Parse("15:04", s.ReceivedTime)
	need(ok && err == nil && strings.TrimSpace(s.ReceivingFacility) != "", "where and when the patient was received")
	proof, ok := day(s.FacilityProofDate)
	switch {
	case s.FacilityProof == "facility_statement":
		need(ok && proof.Equal(got), "the facility's statement, signed when the patient arrived")
	default:
		need(ok && !proof.After(today) && oneOf(s.FacilityProof, "signed_trip_report", "admission_sheet", "medical_record", "facility_log", "other_internal_record"), "the facility's statement or one of its records")
	}
	if len(missing) == 0 {
		return ""
	}
	return "the crew signed, but the file does not show " + strings.Join(missing, "; ")
}

var certifiers = []string{"physician_assistant", "nurse_practitioner", "clinical_nurse_specialist", "registered_nurse", "licensed_practical_nurse", "social_worker", "case_manager", "discharge_planner"}

// uncertified says what is wrong with the physician certification, or "" when
// it is good or not needed (42 CFR 410.40).
func (c *Chart) uncertified(today time.Time) string {
	wants := slices.ContainsFunc(c.Payers, func(p Payer) bool {
		if by := p.terms().PCSNonEmerg; by != nil {
			return *by
		}
		return p.Kind == Medicare || p.Kind == Advantage
	})
	repeating := isTrue(c.Call.Repetitive)
	if !wants || c.neverLoaded() || isTrue(c.Call.ImmediateResponse) || c.PCSOnFile || !repeating && c.Patient.DoctorCare != nil && !*c.Patient.DoctorCare {
		return ""
	}
	p := c.PCS
	if p == nil {
		return "there is none"
	}
	signed, ok := day(p.SignedDate)
	service, _ := day(c.DateOfService)
	role := words(p.SignerRole)
	after := int(signed.Sub(service).Hours() / 24)
	attending := p.SignerRole == "attending_physician"
	switch {
	case strings.TrimSpace(p.SignerName) == "" || !ok:
		return "it is not signed and dated"
	case !isTrue(p.Certifies):
		return "it does not say that other transport was unsafe"
	case signed.After(today):
		return "it is dated in the future"
	case p.SignerRole == "":
		return "it does not say who " + p.SignerName + " is"
	case repeating && !attending:
		return "a repeating trip needs the attending physician's own signature, and this is from a " + role
	case repeating && after > 0:
		return "a repeating trip needs it before the trip, and this was signed after"
	case repeating && after < -60:
		return fmt.Sprintf("it was signed %d days before the trip, and the limit is 60", -after)
	case repeating:
		return ""
	case after > 21:
		return fmt.Sprintf("it was signed %d days after the trip, and the limit is 21", after)
	case attending && after >= 2:
		left, err1 := time.Parse("2006-01-02 15:04", c.DateOfService+" "+c.DropoffTime)
		wrote, err2 := time.Parse("2006-01-02 15:04", p.SignedDate+" "+p.SignedTime)
		if after == 2 && (err1 != nil || err2 != nil) {
			return "the physician signed two days after the trip, and the times that would show it was within 48 hours are missing"
		}
		if after > 2 || wrote.Sub(left) > 48*time.Hour {
			return "the physician signed more than 48 hours after the trip"
		}
		return ""
	case attending:
		return ""
	case p.SignerEmployer == "ambulance_company" || c.crewLevel(p.SignerName) != "":
		return p.SignerName + " works for the ambulance company and may not sign it"
	case !slices.Contains(certifiers, p.SignerRole):
		return "a " + role + " may not sign it"
	case !oneOf(p.SignerEmployer, "attending_physician", "treating_facility"):
		return "it does not show that the signer works for the physician or the facility"
	case !isTrue(p.KnowsPatient):
		return "it does not show that the signer knew the patient's condition"
	case !isTrue(p.NoPhysician):
		return "a " + role + " may sign only when the physician could not, and it does not say so"
	}
	return ""
}

// authKinds are the names the claims folder gives an authorization, next to ours.
func authFor(kind string, p *Payer) bool {
	switch kind {
	case p.Kind:
		return true
	case "medicare_rsnat":
		return p.Kind == Medicare
	case "plan":
		return oneOf(p.Kind, Advantage, Commercial, OtherMedicaid)
	}
	return false
}
