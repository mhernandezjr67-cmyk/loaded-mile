package flow

import (
	"fmt"
	"slices"
	"strings"
)

// GroupPlan says whether a health plan comes from somebody's job.
type GroupPlan struct {
	CurrentJob    *bool `json:"from_current_employment,omitempty"`
	EmployerSize  *int  `json:"employer_size,omitempty"`
	MultiEmployer *bool `json:"multi_employer,omitempty"`
}

// isTexasPlan: a health plan runs this patient's Texas Medicaid or CHIP, on terms
// that the State sets.
func (p *Payer) isTexasPlan() bool { return p.Kind == OtherMedicaid && isTrue(p.TexasPlan) }

// moveOnTexasPlan is a move between two hospitals that such a plan pays for.
func (c *Chart) moveOnTexasPlan(p *Payer) bool {
	return p != nil && p.isTexasPlan() && c.Origin.Kind == "hospital" && c.Destination.Kind == "hospital"
}

// Who pays first. Two payers with the same rank need a rule or proof.
var payRank = map[string]int{WorkersComp: 0, VA: 0, Auto: 1, Liability: 1, Medicare: 2, Advantage: 2, Commercial: 2, Supplement: 3, OtherMedicaid: 4, TexasMedicaid: 4}

// cover names insurance that a patient has only once, whatever the chart lists: an
// Advantage plan pays instead of Medicare (Social Security Act 1851(i)), and a Texas
// plan instead of the state. first is the one to try first.
func (p *Payer) cover() (name string, first bool) {
	switch {
	case p.Kind == Medicare || p.Kind == Advantage:
		return "Medicare", p.Kind == Advantage
	case p.Kind == TexasMedicaid || p.isTexasPlan():
		return "Texas Medicaid", p.isTexasPlan()
	}
	return "", false
}

func (p *Payer) sameCover(o *Payer) bool {
	name, _ := p.cover()
	other, _ := o.cover()
	return name != "" && name == other || p.MemberID != "" && p.key() == o.key()
}

// paidAlready finds an earlier payer that was active and is the same cover as the
// one whose turn it is. Billing both would bill Medicare or Medicaid twice.
func (c *Chart) paidAlready(turn int) *Payer {
	for i := range min(turn, len(c.Payers)) {
		if turn < len(c.Payers) && isTrue(c.Payers[i].Active) && c.Payers[i].sameCover(&c.Payers[turn]) {
			return &c.Payers[i]
		}
	}
	return nil
}

// inOrder puts payers in the order they pay. ask is a question for a person when
// no rule settles it.
func (c *Chart) inOrder() (list []Payer, ask string) {
	if c.PayerOrderProof != "" {
		return slices.Clone(c.Payers), ""
	}
	all := slices.Clone(c.Payers)
	slices.SortStableFunc(all, func(a, b Payer) int {
		if n := payRank[a.Kind] - payRank[b.Kind]; n != 0 {
			return n
		}
		_, x := a.cover()
		_, y := b.cover()
		if x == y {
			return 0
		} else if x {
			return -1
		}
		return 1
	})
	// Two entries for the same cover take one place. Which of them was active that
	// day is asked later; nobody has to know it now.
	var twins []Payer
	for _, p := range all {
		if slices.ContainsFunc(list, func(o Payer) bool { return o.sameCover(&p) }) {
			twins = append(twins, p)
		} else {
			list = append(list, p)
		}
	}
	for i := 1; i < len(list); i++ {
		a, b := &list[i-1], &list[i]
		if payRank[a.Kind] != payRank[b.Kind] {
			continue
		}
		why := ""
		three := i+1 < len(list) && payRank[list[i+1].Kind] == payRank[b.Kind]
		care := func(p *Payer) bool { return p.Kind == Medicare || p.Kind == Advantage }
		if !three && (care(a) && b.Kind == Commercial || a.Kind == Commercial && care(b)) {
			job := a
			if care(a) {
				job = b
			}
			first, unknown := c.jobPlanFirst(job)
			if unknown == "" {
				if first != (a == job) {
					*a, *b = *b, *a
				}
				continue
			}
			why = " " + unknown
		}
		return nil, fmt.Sprintf("Which pays first: %s or %s?%s", a.Name, b.Name, why)
	}
	for _, p := range twins {
		at := 0
		for i := range list {
			if list[i].sameCover(&p) {
				at = i + 1
			}
		}
		list = slices.Insert(list, at, p)
	}
	return list, ""
}

// jobPlanFirst says whether a plan pays before Medicare (42 CFR 411.162, 411.172
// and 411.206), or before an Advantage plan, by the same rules (42 CFR 422.108).
// unknown says which fact is missing.
//
//   - Medicare for kidney failure: the plan pays first for 30 months, whether or
//     not somebody still has the job.
//   - Medicare for age: the plan pays first when it comes from a current job, the
//     patient's or a spouse's, at an employer with 20 or more people.
//   - Medicare for a disability: the same, with 100 or more.
//   - Otherwise Medicare pays first.
func (c *Chart) jobPlanFirst(p *Payer) (first bool, unknown string) {
	need := 20
	switch c.Patient.MedicareBasis {
	case "esrd":
		start, ok := day(c.Patient.ESRDStart)
		on, ok2 := day(c.DateOfService)
		if !ok || !ok2 {
			return false, "The patient has Medicare for kidney failure, and the chart does not say since when. The other plan pays first for 30 months."
		}
		month := (on.Year()-start.Year())*12 + int(on.Month()) - int(start.Month()) + 1
		if month < 1 {
			return false, "The trip came before the first month of Medicare on the chart."
		}
		return month <= 30, ""
	case "disability":
		need = 100
	case "age":
	default:
		return false, "The chart does not say why the patient has Medicare: age, a disability or kidney failure."
	}
	g := p.GroupPlan
	switch {
	case g == nil || g.CurrentJob == nil:
		return false, "The chart does not say whether " + p.Name + " comes from a job that the patient or a spouse still has."
	case !*g.CurrentJob:
		return false, ""
	case g.EmployerSize == nil:
		return false, fmt.Sprintf("The chart does not say how big the employer is. With %d people or more, %s pays first.", need, p.Name)
	case *g.EmployerSize >= need:
		return true, ""
	case g.MultiEmployer == nil || *g.MultiEmployer:
		// One large employer in a shared plan is enough.
		return false, fmt.Sprintf("Ask %s whether any employer in the plan has %d people or more. If so, it pays first.", p.Name, need)
	}
	return false, ""
}

const (
	diedBeforeCall    = "died_before_dispatch"
	diedBeforeLoading = "died_before_loading"
	diedAfterLoading  = "died_after_loading"
)

// neverLoaded: the ambulance came, and the patient was pronounced dead before
// being put on board.
func (c *Chart) neverLoaded() bool { return c.Outcome == diedBeforeLoading }

// died settles a trip where the patient died, when the payers' rules are clear.
// Medicare's are in the Benefit Policy Manual, chapter 10, section 10.2.6: dead
// before the call, nothing; dead before loading, the basic level with no miles;
// dead after loading, like any other trip. Texas Medicaid does not pay for a call
// without a transport either, but has its own terms for a death before loading.
func (c *Chart) died() (finish bool, ask string) {
	only := func(kinds ...string) bool {
		return len(c.Payers) > 0 && !slices.ContainsFunc(c.Payers, func(p Payer) bool { return !oneOf(p.Kind, kinds...) })
	}
	switch {
	case c.Outcome == diedAfterLoading, c.OutcomeOK:
		return false, ""
	case c.Outcome == diedBeforeCall && only(Medicare, Supplement, TexasMedicaid):
		return true, ""
	case c.Outcome == diedBeforeLoading && only(Medicare, Supplement):
		return false, ""
	}
	return false, "The chart says: " + strings.ReplaceAll(c.Outcome, "_", " ") + ". Decide whether this trip can be billed."
}
