// Package pays works out who has to pay for an ambulance trip after an accident, in
// which order, and what may not be billed yet. It reads facts and gives an answer with
// the law behind it. It asks when a fact is missing, and never guesses one.
package pays

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Law is where a rule can be read.
type Law struct {
	Cite string `json:"cite"`
	Link string `json:"link"`
}

// The laws this package uses.
var (
	LienWho     = Law{"Texas Property Code 55.002", "https://texas.public.law/statutes/tex._prop._code_section_55.002"}
	LienOn      = Law{"Texas Property Code 55.003", "https://texas.public.law/statutes/tex._prop._code_section_55.003"}
	LienAmount  = Law{"Texas Property Code 55.004", "https://texas.public.law/statutes/tex._prop._code_section_55.004"}
	LienSecure  = Law{"Texas Property Code 55.005", "https://texas.public.law/statutes/tex._prop._code_section_55.005"}
	LienEnd     = Law{"Texas Property Code 55.006", "https://texas.public.law/statutes/tex._prop._code_section_55.006"}
	LienRelease = Law{"Texas Property Code 55.007", "https://texas.public.law/statutes/tex._prop._code_section_55.007"}
	Population  = Law{"Texas Government Code 311.005(3)", "https://texas.public.law/statutes/tex._gov't_code_section_311.005"}
	PIPRequired = Law{"Texas Insurance Code 1952.152", "https://law.justia.com/codes/texas/insurance-code/title-10/subtitle-c/chapter-1952/subchapter-d/section-1952-152"}
	PIPNoFault  = Law{"Texas Insurance Code 1952.155", "https://texas.public.law/statutes/tex._ins._code_section_1952.155"}
	PIPIn30     = Law{"Texas Insurance Code 1952.156 and 1952.157", "https://texas.public.law/statutes/tex._ins._code_section_1952.157"}
	Comp95      = Law{"Texas Labor Code 408.027", "https://texas.public.law/statutes/tex._labor_code_section_408.027"}
	CompNoBill  = Law{"Texas Labor Code 413.042", "https://texas.public.law/statutes/tex._labor_code_section_413.042"}
	MedicareLia = Law{"42 CFR 411.50", "https://www.law.cornell.edu/cfr/text/42/411.50"}
	MedicareNF  = Law{"42 CFR 411.53", "https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-B/part-411/subpart-D/section-411.53"}
	MedicareWC  = Law{"42 CFR 411.45", "https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-B/part-411/subpart-C"}
	MedicareOr  = Law{"Medicare Secondary Payer Manual, chapter 2, 40.2", "https://www.cms.gov/files/document/r12436msp.pdf"}
	MedicareOne = Law{"42 CFR 424.44", "https://www.law.cornell.edu/cfr/text/42/424.44"}
	MedicareQMB = Law{"Social Security Act 1902(n)(3)(B)", "https://www.cms.gov/files/document/mln7936176-prohibition-billing-qualified-medicare-beneficiaries.pdf"}
	MedicaidTPL = Law{"1 Texas Administrative Code 354.2322", "https://regulations.justia.com/states/texas/title-1/part-15/chapter-354/subchapter-j/division-3/section-354-2322"}
	Medicaid95  = Law{"1 Texas Administrative Code 354.1003", "https://www.law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-354-1003"}
	PatientBill = Law{"Texas Civil Practice and Remedies Code 146.002", "https://texas.public.law/statutes/tex._civ._practice_and_remedies_code_section_146.002"}
	TwoYears    = Law{"Texas Civil Practice and Remedies Code 16.003", "https://texas.public.law/statutes/tex._civ._practice_and_remedies_code_section_16.003"}
	CrashReport = Law{"Texas Transportation Code 550.065", "https://texas.public.law/statutes/tex._transp._code_section_550.065"}
	CrimeFund   = Law{"Texas Code of Criminal Procedure, chapter 56B", "https://statutes.capitol.texas.gov/Docs/CR/htm/CR.56B.htm"}
)

// Counties with more than 800,000 people in the 2020 census. An ambulance lien does not exist there.
var bigCounties = []string{"harris", "dallas", "tarrant", "bexar", "travis", "collin", "denton", "hidalgo", "el paso", "fort bend"}

// LienCap is the most a lien for an ambulance can be, for one person and one accident.
const LienCap = 100_000

// Clues is what the chart and the call say about how the patient was hurt.
type Clues struct {
	Codes []string `json:"codes"` // ICD-10 codes of the chart
	Call  string   `json:"call"`  // what the caller said: one of Calls
}

// Bill is what happened to one trip's bill at one payer.
type Bill struct {
	Kind      string `json:"kind"`   // one of BillKinds
	Status    string `json:"status"` // sent, paid, denied or withdrawn
	On        string `json:"on"`     // the day it was sent
	Answered  string `json:"answered_on"`
	PaidCents int64  `json:"paid_cents"`
	Reason    string `json:"reason"` // of a denial: not_work, no_coverage, used_up or other
}

// Health is the patient's own medical coverage.
type Health struct {
	Kind       string `json:"kind"` // one of HealthKinds
	Name       string `json:"name"`
	Assigned   bool   `json:"assigned"`           // the patient signed the benefits over to the ambulance
	FilingDays int    `json:"filing_days"`        // the plan's own limit; 0 is the usual one
	Medicaid   bool   `json:"medicaid,omitempty"` // the patient has Medicaid as well
}

// Trip is one ride.
type Trip struct {
	ServiceDate string `json:"service_date"`
	ServiceTime string `json:"service_time"` // HH:MM, when care began
	State       string `json:"state"`        // where care was given
	County      string `json:"county"`
	ChargeCents int64  `json:"charge_cents"` // 0 until it is priced
	OpenCents   int64  `json:"open_cents"`   // what the books say is still owed
	Health      Health `json:"health"`
	Bills       []Bill `json:"bills"`
}

// Cover is an insurance that may exist: "yes", "no", "unknown" after someone tried to find out, or "" when nobody asked.
type Cover struct {
	Has     string `json:"has"`
	Name    string `json:"name"`
	Claim   string `json:"claim_number"`
	Address string `json:"address"`
	Phone   string `json:"phone"`
	PIP     string `json:"pip"`    // yes, no (rejected in writing) or ""
	MedPay  string `json:"medpay"` // yes, no or ""
	// Accepted is for the other side's insurance: it said in writing that it will pay.
	Accepted bool `json:"accepted"`
}

// Accident is what is known about how it happened.
type Accident struct {
	Happened  string `json:"happened"` // yes, no or ""
	Private   bool   `json:"private"`  // never write to the patient about this
	Date      string `json:"date"`
	Time      string `json:"time"`
	Kind      string `json:"kind"`  // one of Kinds
	Place     string `json:"place"` // one of Places
	Role      string `json:"role"`  // one of Roles, for a crash
	AtWork    string `json:"at_work"`
	Employer  string `json:"employer"`
	Comp      Cover  `json:"comp"`
	Auto      Cover  `json:"auto"`  // the policy of the car the patient was in, or of the patient's own household
	Fault     string `json:"fault"` // other, self, nobody or unknown
	OtherName string `json:"other_name"`
	Liable    Cover  `json:"liable"`     // the insurance of whoever is at fault
	Attorney  Cover  `json:"attorney"`   // the patient's lawyer
	Suit      string `json:"suit"`       // yes or no: was a lawsuit filed in time
	SettledOn string `json:"settled_on"` // the day the patient was paid
}

// Case is what this program did and what people chose.
type Case struct {
	AskedOn     string `json:"asked_on"`    // the day the first questions went to the patient
	Choice      string `json:"choice"`      // after Medicare's 120 days: medicare or keep_claim
	LienFiledOn string `json:"lien_filed"`  // the day the county clerk recorded our lien, if it stands
	Turns18On   string `json:"turns_18_on"` // only for a child
	Unanswered  bool   `json:"unanswered"`  // nobody answers: stop waiting
	CalledOff   bool   `json:"called_off"`  // a person ended the search for another payer
}

// The words the facts are written in.
var (
	Kinds       = []string{"vehicle", "fall", "assault", "animal", "product", "other"}
	Places      = []string{"own_home", "other_home", "business", "street", "health_facility", "work", "school", "other"}
	Roles       = []string{"driver", "passenger", "on_foot_or_bike"}
	Faults      = []string{"other", "self", "nobody", "unknown"}
	HealthKinds = []string{"medicare", "medicare_and_medicaid", "medicare_advantage", "medicaid", "commercial", "federal", "none"}
	BillKinds   = []string{"workers_comp", "auto_no_fault", "liability", "health", "patient"}
	Statuses    = []string{"sent", "paid", "denied", "withdrawn"}
	Reasons     = []string{"not_work", "no_coverage", "used_up", "other"}
	Calls       = []string{"traffic_accident", "fall", "assault", "animal_bite", "industrial_accident", "struck_by_object", "burn", "injury", "sick_person", "transfer", "other"}
	States      = []string{"ask", "comp", "no_fault", "liability", "choice", "health", "patient", "person", "done", "none"}
)

// Next is a bill that should go out now.
type Next struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Claim string `json:"claim_number"`
	By    string `json:"by"` // the last day, when the law or the plan sets one
	Why   string `json:"why"`
}

// Hold is a payer that must not be billed now.
type Hold struct {
	Kind  string `json:"kind"`
	Until string `json:"until"` // empty when never, or not before something else happens
	Why   string `json:"why"`
	Law   Law    `json:"law"`
}

// Question is a fact that is missing.
type Question struct {
	Field string `json:"field"`
	Text  string `json:"text"`
}

// Due is a day to watch.
type Due struct {
	What string `json:"what"`
	By   string `json:"by"`
	Law  Law    `json:"law"`
}

// Plan is the answer for one trip.
type Plan struct {
	State     string     `json:"state"`
	Say       string     `json:"say"`
	Next      []Next     `json:"next"`
	Hold      []Hold     `json:"hold"`
	Questions []Question `json:"questions"`
	Clock     []Due      `json:"clock"`
	Laws      []Law      `json:"laws"`
	Notes     []string   `json:"notes"`
	Tell      bool       `json:"tell_medicaid"` // report the other insurance to Texas Medicaid
	EndLien   bool       `json:"end_lien"`      // our lien is in the way of the next bill
}

// Texts of the questions a patient can answer, by field.
var Texts = map[string]string{
	"happened": "Was this an accident or an injury caused by someone else?", "date": "What day did the accident happen?", "time": "What time did the accident happen?",
	"at_work": "Did it happen while working?", "comp": "Who is the employer, and which workers' compensation insurance does it have?",
	"kind": "How did it happen?", "place": "Where did it happen?", "auto": "Which insurance covers the car the patient was in, or a car of the patient's household?",
	"fault": "Did somebody else cause it?", "liable": "Which insurance does the person or business at fault have, and is there a lawyer?",
	"choice": "Bill Medicare now, or keep our claim against the other side?", "suit": "Two years have passed. Did the patient file a lawsuit in time?", "county": "In which Texas county was the patient cared for?",
}

func day(s string) time.Time { d, _ := time.Parse(time.DateOnly, s); return d }

// AddDays counts days from a date.
func AddDays(s string, n int) string { return day(s).AddDate(0, 0, n).Format(time.DateOnly) }

// AddMonths counts whole months, and stays inside the month it lands in.
func AddMonths(s string, n int) string {
	d := day(s)
	first := time.Date(d.Year(), d.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(d.Day(), last)-1).Format(time.DateOnly)
}

// PatientBillBy is the last day to send the patient a first bill: the first day of the 11th month after the trip.
func PatientBillBy(service string) string {
	d := day(service)
	return time.Date(d.Year(), d.Month()+11, 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

// BusinessDays counts days from Monday to Friday. Holidays count as business days, so we are never late.
func BusinessDays(s string, n int) string {
	d := day(s)
	for n > 0 {
		d = d.AddDate(0, 0, 1)
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			n--
		}
	}
	return d.Format(time.DateOnly)
}

func (t *Trip) bill(kind string) *Bill {
	for i := len(t.Bills) - 1; i >= 0; i-- {
		if t.Bills[i].Kind == kind && t.Bills[i].Status != "withdrawn" {
			return &t.Bills[i]
		}
	}
	return nil
}

func (h Health) medicare() bool {
	return h.Kind == "medicare" || h.Kind == "medicare_and_medicaid"
}

// Protected says that the patient has Medicaid, alone or beside something else, and never gets a bill.
// Most people with Medicare and Medicaid may not be billed for Medicare's deductible and coinsurance
// either. A few may, and nothing here says which, so nobody is.
func (h Health) Protected() bool {
	return h.Kind == "medicaid" || h.Kind == "medicare_and_medicaid" || h.Medicaid
}

// plan says that a private or federal health plan pays the ambulance itself.
func (h Health) plan() bool {
	return h.Kind == "medicare_advantage" || h.Kind == "federal" || h.Kind == "commercial" && h.Assigned
}

// HealthBy is the last day to send the claim to the patient's own coverage.
func HealthBy(t *Trip) string {
	switch {
	case t.Health.Kind == "none":
		return ""
	case t.Health.medicare():
		return AddMonths(t.ServiceDate, 12)
	case t.Health.FilingDays > 0:
		return AddDays(t.ServiceDate, t.Health.FilingDays)
	case t.Health.Kind == "federal" || t.Health.Kind == "medicare_advantage":
		return AddDays(t.ServiceDate, 365)
	}
	return AddDays(t.ServiceDate, 95)
}

// Patience is how many days a question may keep a bill waiting.
const Patience = 45

// WaitUntil is the last day to wait for the patient's answers about a trip. It leaves 20
// days to send the claim to the patient's own coverage, and 60 to bill the patient.
func WaitUntil(t *Trip, asked, today string) string {
	if asked == "" {
		asked = today
	}
	until := AddDays(asked, Patience)
	if by := HealthBy(t); by != "" {
		until = min(until, AddDays(by, -20))
	}
	return min(until, AddDays(PatientBillBy(t.ServiceDate), -60))
}

func (p *Plan) need(field string) {
	if !slices.ContainsFunc(p.Questions, func(q Question) bool { return q.Field == field }) {
		p.Questions = append(p.Questions, Question{field, Texts[field]})
	}
}

func (p *Plan) law(l ...Law) {
	for _, x := range l {
		if !slices.Contains(p.Laws, x) {
			p.Laws = append(p.Laws, x)
		}
	}
}

func (p *Plan) hold(kind, until, why string, l Law) {
	if !slices.ContainsFunc(p.Hold, func(h Hold) bool { return h.Kind == kind }) {
		p.Hold = append(p.Hold, Hold{kind, until, why, l})
	}
}

func (p *Plan) is(state, say string, a ...any) *Plan {
	p.State, p.Say = state, fmt.Sprintf(say, a...)
	return p
}

func written(d string) string { return day(d).Format("January 2, 2006") }

func named(c Cover, or string) string {
	if c.Name != "" {
		return c.Name
	}
	return or
}

// Decide says who pays for one trip. today is the day at the agency.
func Decide(a *Accident, t *Trip, c *Case, today string) *Plan {
	p := &Plan{Next: []Next{}, Hold: []Hold{}, Questions: []Question{}, Clock: []Due{}, Laws: []Law{}, Notes: []string{}}
	h, own := t.Health, t.bill("health")
	if t.ChargeCents > 0 && t.OpenCents <= 0 {
		return p.is("done", "Nothing is owed for this trip any more.")
	}
	if a.Happened == "no" || c.CalledOff {
		return p.is("none", "Nobody else has to pay. Bill it like any other trip.")
	}
	until := WaitUntil(t, c.AskedOn, today)
	wait := today <= until && !c.Unanswered
	ask := func(what string) *Plan {
		p.hold("health", until, "Another insurance may have to pay first.", Law{})
		return p.is("ask", "%s We wait for an answer until %s, then go on without it.", what, written(until))
	}
	if a.Happened == "" {
		p.need("happened")
		if wait {
			return ask("The chart does not say whether somebody caused this injury.")
		}
		return p.is("none", "Nobody could say how the patient was hurt, so it is billed like any other trip.")
	}
	if a.Kind == "" {
		p.need("kind")
	}
	if a.Date == "" {
		p.need("date")
		if wait && own == nil && !h.plan() {
			return ask("This ride is for an older injury, and we do not know the day of the accident.")
		}
	}

	// 1. An injury at work belongs to the employer's insurance.
	if a.AtWork == "" {
		p.need("at_work")
		if wait && own == nil {
			for _, f := range []struct {
				is    bool
				field string
			}{{a.Kind == "vehicle" && a.Auto.Has == "", "auto"}, {a.Fault == "", "fault"}, {a.Kind != "vehicle" && a.Place == "", "place"}} {
				if f.is {
					p.need(f.field)
				}
			}
			return ask("We do not know whether the patient was working.")
		}
	}
	if a.AtWork == "yes" {
		wc := t.bill("workers_comp")
		p.law(Comp95, CompNoBill)
		covered := !(wc != nil && wc.Status == "denied" && (wc.Reason == "not_work" || wc.Reason == "no_coverage")) && a.Comp.Has != "no"
		if covered {
			p.hold("patient", "", "An injured worker may not be billed.", CompNoBill)
			switch {
			case wc != nil && wc.Status == "paid":
				p.hold("health", "", "Workers' compensation paid.", CompNoBill)
				return p.is("done", "Workers' compensation paid. The rest may not be billed to the patient.")
			case wc != nil && wc.Status == "denied":
				p.hold("health", "", "Workers' compensation has to answer for good first.", MedicareWC)
				return p.is("person", "Workers' compensation refused to pay, and not because the patient was off work. Read the letter: ask again, or ask the state to decide.")
			case wc != nil: // sent
				p.Clock = append(p.Clock, Due{"Workers' compensation has to pay or refuse", AddDays(wc.On, 45), Comp95})
				if h.medicare() && today > AddDays(wc.On, 120) && own == nil {
					p.law(MedicareWC)
					p.Next = append(p.Next, Next{"health", h.Name, "", HealthBy(t), "120 days passed without an answer, so Medicare may pay for now and is paid back later."})
					return p.is("health", "Workers' compensation has not paid in 120 days. Medicare may pay for now.")
				}
				p.hold("health", "", "Workers' compensation pays first.", MedicareWC)
				if today > AddDays(wc.On, 45) {
					return p.is("comp", "Workers' compensation is late. It had to answer by %s. Call them.", written(AddDays(wc.On, 45)))
				}
				return p.is("comp", "Workers' compensation has the bill. It has to answer by %s.", written(AddDays(wc.On, 45)))
			case a.Comp.Has == "yes":
				by := AddDays(t.ServiceDate, 95)
				p.Clock = append(p.Clock, Due{"Bill workers' compensation", by, Comp95})
				p.hold("health", "", "Workers' compensation pays first.", MedicareWC)
				p.Next = append(p.Next, Next{"workers_comp", a.Comp.Name, a.Comp.Claim, by, "The patient was hurt at work."})
				if today > by {
					return p.is("comp", "Bill %s now, and say why it is late. The 95 days ended on %s. The law lets a late bill through when another insurer was billed in time by mistake.", named(a.Comp, "workers' compensation"), written(by))
				}
				return p.is("comp", "The patient was hurt at work. Bill %s by %s.", named(a.Comp, "workers' compensation"), written(by))
			}
			p.Clock = append(p.Clock, Due{"Bill workers' compensation", AddDays(t.ServiceDate, 95), Comp95})
			p.need("comp")
			if wait && a.Comp.Has == "" {
				return ask("The patient was hurt at work, and we do not know the employer's insurance.")
			}
			p.hold("health", "", "Workers' compensation pays first.", MedicareWC)
			return p.is("person", "Find the employer's insurance: call the employer, or look it up with the state. It has to be billed by %s.", written(AddDays(t.ServiceDate, 95)))
		}
	}

	// 2. A car crash: the car's own insurance pays without asking who caused it.
	if a.Kind == "vehicle" {
		p.law(PIPRequired, PIPNoFault)
		nf := t.bill("auto_no_fault")
		has := a.Auto.Has == "yes" && !(a.Auto.PIP == "no" && a.Auto.MedPay != "yes")
		switch {
		case nf != nil && nf.Status == "sent":
			limit, l := 60, PIPIn30
			switch {
			case h.medicare():
				limit, l = 120, MedicareNF
			case h.Kind == "medicaid":
				limit, l = 110, Medicaid95
			case h.plan():
				limit = 45
			}
			end := AddDays(nf.On, limit)
			p.Clock = append(p.Clock, Due{"The auto insurance has to pay", AddDays(nf.On, 30), PIPIn30})
			if today <= end && own == nil {
				p.law(PIPIn30)
				p.hold("health", end, "The auto insurance pays first.", l)
				p.hold("patient", end, "The auto insurance has the bill.", PIPIn30)
				if today > AddDays(nf.On, 30) {
					return p.is("no_fault", "The auto insurance is late. After 30 days it owes a 12 percent penalty, interest and lawyer's fees. Call them. On %s we go on to the next payer.", written(AddDays(end, 1)))
				}
				return p.is("no_fault", "The auto insurance has the bill. It has to pay by %s, 30 days after it has what it needs.", written(AddDays(nf.On, 30)))
			}
		case nf == nil && has && own == nil:
			p.hold("health", "", "The auto insurance pays first.", PIPNoFault)
			p.hold("patient", "", "The auto insurance pays first.", PIPNoFault)
			why := "It pays for people hurt in the car, whoever caused the crash."
			if a.Auto.PIP == "" {
				why = "Every Texas auto policy has this coverage unless the owner refused it in writing."
			}
			p.Next = append(p.Next, Next{"auto_no_fault", a.Auto.Name, a.Auto.Claim, "", why})
			return p.is("no_fault", "Bill %s first. %s", named(a.Auto, "the car's own insurance"), why)
		case nf == nil && has && h.medicare() && own.Status == "paid":
			p.hold("patient", "", "Settle with Medicare first.", MedicareNF)
			p.law(MedicareNF)
			return p.is("person", "Medicare paid, and now we know of an auto insurance that should have paid first. Bill it, and pay Medicare back.")
		case nf == nil && a.Auto.Has == "" && own == nil:
			p.need("auto")
			if wait && !h.plan() {
				if a.Fault == "" {
					p.need("fault")
				}
				p.law(CrashReport)
				return ask("We do not know the car's insurance.")
			}
		}
	}

	// 3. Somebody else is at fault, or may be.
	if a.Kind != "vehicle" && a.Place == "" {
		p.need("place")
	}
	if a.Fault == "" {
		p.need("fault")
		if wait && own == nil && !h.plan() {
			return ask("We do not know whether somebody else caused it.")
		}
	}
	liable := a.Fault == "other" && a.Kind != "assault" // nobody is insured for hurting someone on purpose
	lb := t.bill("liability")
	known := a.Liable.Has == "yes" || a.Attorney.Has == "yes"
	refused := lb != nil && lb.Status == "denied" && a.Attorney.Has != "yes"
	chase := liable && known && !refused
	if liable && !known && a.Liable.Has == "" && !h.plan() && a.SettledOn == "" {
		p.need("liable")
		if wait && own == nil && h.Kind != "medicaid" { // Medicaid waits only for an insurer who agreed to pay
			if a.Kind == "vehicle" {
				p.law(CrashReport)
			}
			return ask("Somebody else caused it, and we do not know their insurance.")
		}
	}
	if a.Kind == "assault" {
		p.law(CrimeFund)
		p.Notes = append(p.Notes, "Texas has a fund for victims of crime. The patient has to apply for it, and it pays after every other insurance.")
	}
	claimLia := func() {
		if lb == nil && a.SettledOn == "" {
			x := a.Liable
			if a.Attorney.Has == "yes" {
				x = Cover{Name: a.Attorney.Name, Claim: a.Liable.Claim}
			}
			p.Next = append(p.Next, Next{"liability", x.Name, x.Claim, "", "Somebody else caused the accident, so their insurance owes the damages."})
		}
	}
	who := func() string {
		if a.Attorney.Has == "yes" {
			return named(a.Attorney, "the patient's lawyer")
		}
		return named(a.Liable, "the other side's insurance")
	}

	// 4. The patient's own coverage, and how it goes together with a claim against someone else.
	switch {
	case h.medicare():
		p.law(MedicareLia, MedicareOr)
		end, by := AddDays(t.ServiceDate, 120), HealthBy(t)
		switch {
		case own != nil && own.Status == "sent":
			p.hold("liability", "", "Medicare has the bill, so our claim against the other side has to be dropped.", MedicareOr)
			p.hold("patient", "", "Medicare has the bill.", MedicareOr)
			return p.is("health", "Medicare has the bill.")
		case own != nil && own.Status == "paid":
			p.hold("liability", "", "Medicare paid, and collects from the other side itself.", MedicareOr)
			return p.patient(a, t, today, "Medicare paid. Only its deductible and coinsurance may go to the patient.")
		case own != nil && own.Status == "denied" && !chase:
			return p.patient(a, t, today, "Medicare refused, and nobody else is known to pay.")
		case own != nil && own.Status == "denied":
			claimLia()
			return p.liability(a, t, c, today, "Medicare refused. "+who()+" is next.")
		}
		p.Clock = append(p.Clock, Due{"Last day to bill Medicare", by, MedicareOne})
		if chase && a.SettledOn == "" {
			if today <= end {
				p.Clock = append(p.Clock, Due{"The 120 days for the other side end", end, MedicareLia})
				p.hold("health", end, "The other side's insurance gets 120 days first.", MedicareLia)
				claimLia()
				return p.liability(a, t, c, today, "Our claim is with "+who()+". Medicare may be billed after "+written(end)+", and then this claim has to be dropped.")
			}
			if c.Choice == "keep_claim" {
				p.hold("health", "", "You chose to keep the claim against the other side.", MedicareOr)
				claimLia()
				return p.liability(a, t, c, today, "You chose to keep the claim with "+who()+". Medicare will not be billed.")
			}
			if c.Choice == "" && today <= by {
				p.need("choice")
				p.Clock = append(p.Clock, Due{"Choose: Medicare, or the other side", AddDays(by, -30), MedicareOr})
				p.hold("patient", "", "Choose first.", MedicareOr)
				return p.is("choice", "The 120 days are over. Bill Medicare and drop the claim against the other side, or keep the claim and never bill Medicare. After %s Medicare no longer pays.", written(by))
			}
		}
		if chase && a.SettledOn != "" && today <= by {
			return p.is("person", "The patient got money from the other side on %s, and we were not paid. Ask %s for our part before Medicare is billed.", written(a.SettledOn), who())
		}
		if today > by {
			if chase {
				claimLia()
				return p.liability(a, t, c, today, "It is too late for Medicare. Our claim stays with "+who()+".")
			}
			p.hold("patient", "", "A patient does not owe for a claim we sent too late.", MedicareOne)
			return p.is("person", "The last day to bill Medicare was %s. The patient does not owe this. Write it off, or show Medicare why it is late.", written(by))
		}
		p.hold("patient", "", "Medicare comes first.", MedicareOr)
		if lb != nil {
			p.hold("liability", "", "Drop the claim against the other side before Medicare is billed.", MedicareOr)
		}
		if c.LienFiledOn != "" {
			p.hold("health", "", "Our lien has to end first.", MedicareOr)
			p.EndLien = true
			return p.is("health", "End our lien at the county clerk, then bill Medicare by %s.", written(by))
		}
		p.Next = append(p.Next, Next{"health", h.Name, "", by, "No other insurance is known that would pay within 120 days."})
		return p.is("health", "Bill Medicare by %s.", written(by))

	case h.Kind == "medicaid":
		p.law(MedicaidTPL, Medicaid95)
		p.hold("patient", "", "A Medicaid patient may not be billed.", MedicaidTPL)
		by := HealthBy(t)
		sure := chase && a.Liable.Accepted && a.SettledOn == ""
		p.Tell = liable && known
		if own != nil {
			switch own.Status {
			case "paid":
				p.hold("liability", "", "Medicaid paid in full. It collects from the other side itself.", MedicaidTPL)
				if p.Tell {
					return p.is("done", "Medicaid paid. Tell the state about the other insurance, and ask nobody for more.")
				}
				return p.is("done", "Medicaid paid. Nobody owes more.")
			case "sent":
				return p.is("health", "Texas Medicaid has the bill.")
			}
			if chase {
				claimLia()
				return p.liability(a, t, c, today, "Medicaid refused. "+who()+" is next.")
			}
			return p.is("person", "Medicaid refused, and the patient may not be billed. Read the refusal.")
		}
		if sure && lb == nil {
			claimLia()
			p.hold("health", "", "The other side agreed to pay, so it is billed first.", MedicaidTPL)
			p.Clock = append(p.Clock, Due{"Tell Medicaid with an informational claim", by, MedicaidTPL}, Due{"Take the other side's money, or bill Medicaid", AddMonths(t.ServiceDate, 18), MedicaidTPL})
			return p.liability(a, t, c, today, who()+" agreed to pay, so it is billed before Medicaid.")
		}
		if sure && lb.Status == "sent" && today <= AddDays(lb.On, 110) {
			p.hold("health", AddDays(lb.On, 110), "The other side has 110 days to answer.", Medicaid95)
			p.Clock = append(p.Clock, Due{"Tell Medicaid with an informational claim", by, MedicaidTPL}, Due{"Take the other side's money, or bill Medicaid", AddMonths(t.ServiceDate, 18), MedicaidTPL})
			return p.liability(a, t, c, today, "Our claim is with "+who()+". If it does not answer, Medicaid is billed after "+written(AddDays(lb.On, 110))+".")
		}
		if lb == nil && t.bill("auto_no_fault") == nil && t.bill("workers_comp") == nil {
			if today > by {
				return p.is("person", "The last day to bill Texas Medicaid was %s, and the patient may not be billed. Show Medicaid why it is late, or write it off.", written(by))
			}
			p.Clock = append(p.Clock, Due{"Last day to bill Texas Medicaid", by, Medicaid95})
			p.Next = append(p.Next, Next{"health", h.Name, "", by, "Nobody else agreed to pay."})
			return p.is("health", "Bill Texas Medicaid by %s.%s", written(by), map[bool]string{true: " Tell the state about the other insurance."}[p.Tell])
		}
		p.Next = append(p.Next, Next{"health", h.Name, "", "", "The other insurance did not pay. Medicaid counts its days from that answer."})
		return p.is("health", "Bill Texas Medicaid now, with the other insurance's answer.")

	case h.plan():
		by := HealthBy(t)
		if own == nil {
			p.Clock = append(p.Clock, Due{"Last day to bill the health plan", by, Law{}})
			p.hold("patient", "", "The health plan comes first.", Law{})
			p.hold("liability", "", "The health plan pays us, and collects from the other side itself.", LienAmount)
			if today > by {
				p.Next = p.Next[:0]
				return p.is("person", "The health plan's last day was %s. Ask the plan to take it late, with proof of the accident.", written(by))
			}
			p.Next = append(p.Next, Next{"health", h.Name, "", by, "The health plan pays us, whoever caused the accident."})
			return p.is("health", "Bill the health plan by %s. It may ask how the accident happened.", written(by))
		}
		switch own.Status {
		case "sent":
			p.hold("patient", "", "The health plan has the bill.", Law{})
			return p.is("health", "The health plan has the bill.")
		case "paid":
			p.hold("liability", "", "The health plan paid, so our claim against the other side is gone.", LienAmount)
			return p.patient(a, t, today, "The health plan paid. The patient owes only the share the plan says.")
		}
		if !chase {
			return p.patient(a, t, today, "The health plan refused, and nobody else is known to pay.")
		}
		claimLia()
		return p.liability(a, t, c, today, "The health plan refused. "+who()+" is next.")
	}

	// 5. No coverage of the patient's own.
	if own != nil && own.Status == "sent" {
		return p.is("health", "The health plan has the bill.")
	}
	if !chase {
		switch {
		case refused:
			return p.patient(a, t, today, "The other side's insurance refused, so the patient owes.")
		case h.Kind == "commercial":
			return p.patient(a, t, today, "The patient has a health plan, but did not sign its benefits over to us, so the patient owes.")
		}
		return p.patient(a, t, today, "No insurance is known, so the patient owes.")
	}
	if a.SettledOn != "" {
		if c.LienFiledOn != "" && c.LienFiledOn <= a.SettledOn {
			p.law(LienRelease)
			return p.is("person", "The patient was paid on %s while our lien stood, and we were not. A settlement like that does not hold against us. Write to %s, or talk to a lawyer.", written(a.SettledOn), who())
		}
		return p.patient(a, t, today, "The patient was paid by the other side on "+written(a.SettledOn)+" and owes us.")
	}
	claimLia()
	return p.liability(a, t, c, today, "Our claim is with "+who()+".")
}

// liability is the long wait for a settlement: it still needs the patient's bill in time, and it ends.
func (p *Plan) liability(a *Accident, t *Trip, c *Case, today, say string) *Plan {
	p.law(TwoYears)
	if own := t.bill("health"); t.Health.medicare() && (own == nil || own.Status != "denied") {
		p.hold("patient", "", "A Medicare patient may not get this bill while we have a claim against the other side.", MedicareOr)
	}
	if t.Health.Protected() {
		p.hold("patient", "", "A patient with Medicaid may not be billed.", protects(t.Health))
	} else {
		by := PatientBillBy(t.ServiceDate)
		if t.bill("patient") == nil && !slices.ContainsFunc(p.Hold, func(h Hold) bool { return h.Kind == "patient" }) {
			p.Clock = append(p.Clock, Due{"Last day to send the patient a bill", by, PatientBill})
			if today >= AddDays(by, -45) && today <= by {
				p.Next = append(p.Next, Next{"patient", patientsLawyer(a, t), "", by, "The law wants a bill by this day, or the patient owes nothing. Say that we also wait for the other side."})
				p.law(PatientBill)
			}
		}
	}
	if a.Date != "" {
		end := AddMonths(a.Date, 24)
		if c.Turns18On > a.Date {
			end = AddMonths(c.Turns18On, 24)
		}
		p.Clock = append(p.Clock, Due{"Last day for the patient to sue", end, TwoYears})
		if today > end && a.Suit == "" {
			p.need("suit")
		}
		if today > end && a.Suit == "no" {
			return p.patient(a, t, today, "Nobody sued in time, so the other side no longer has to pay.")
		}
	}
	return p.is("liability", "%s", strings.ToUpper(say[:1])+say[1:])
}

// protects is the law that keeps this patient from getting a bill.
func protects(h Health) Law {
	if h.medicare() || h.Kind == "medicare_advantage" {
		return MedicareQMB
	}
	return MedicaidTPL
}

// patientsLawyer names who gets the patient's bill: since September 2025 a patient's lawyer may get it instead.
func patientsLawyer(a *Accident, t *Trip) string {
	if a.Attorney.Has == "yes" && t.ServiceDate >= "2025-09-01" {
		return a.Attorney.Name
	}
	return ""
}

// patient is the end of the line.
func (p *Plan) patient(a *Accident, t *Trip, today, say string) *Plan {
	if t.Health.Protected() {
		p.hold("patient", "", "A patient with Medicaid may not be billed.", protects(t.Health))
		p.law(protects(t.Health))
		if t.bill("patient") != nil {
			return p.is("person", "The patient has Medicaid and got a bill. Take that bill back, and give back what the patient paid on it.")
		}
		if own := t.bill("health"); own != nil && own.Status == "paid" {
			by := "The health plan"
			if t.Health.medicare() {
				by = "Medicare"
			}
			return p.is("done", "%s paid. What it left over goes to Texas Medicaid. The patient never owes it, even when Medicaid pays nothing.", by)
		}
		say, _ = strings.CutSuffix(say, ", so the patient owes.")
		say, _ = strings.CutSuffix(say, " and owes us.")
		return p.is("person", "%s. A patient with Medicaid may not be billed. Bill Texas Medicaid if it is not too late, or write it off.", strings.TrimSuffix(say, "."))
	}
	p.law(PatientBill)
	if b := t.bill("patient"); b != nil {
		return p.is("patient", "%s The patient has the bill.", say)
	}
	by := PatientBillBy(t.ServiceDate)
	if today > by {
		return p.is("person", "%s But the last day to send a first bill was %s, so the patient no longer owes it.", say, written(by))
	}
	p.Clock = append(p.Clock, Due{"Last day to send the patient a bill", by, PatientBill})
	p.Next = append(p.Next, Next{"patient", patientsLawyer(a, t), "", by, "Nobody else pays."})
	return p.is("patient", "%s", say)
}
