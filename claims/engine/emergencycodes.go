package engine

import (
	"fmt"
	"strings"
)

// Texas Medicaid denies an emergency claim that has none of these diagnosis codes.
// From its handbook of December 2026, 2.4.6. The codes are public ICD-10-CM codes.
var emergencyCodes = strings.Fields(`
B9689 B999 D75A D8130 D8131 D8132 D8139 E869 F068 F10929 F19939 F29 G4489 G8929
H579 H814 I2693 I2694 I469 I4811 I4819 I4820 I4821 I499 I80241 I80242 I80243 I80249
I80251 I80252 I80253 I80259 I82451 I82452 I82453 I82459 I82461 I82462 I82463 I82469 J9600 J984
M549 O2690 Q7960 Q7961 Q7962 Q7963 Q7969 R002 R0602 R0603 R0689 R079 R092 R0989
R100 R109 R238 R4182 R4189 R4589 R509 R52 R55 R569 R58 R6889 R7309 S02121A
S02121B S02121S S02122A S02122B S02122S S02129A S02129B S02129S S02831A S02831B S02831S S02832A S02832B S02832S
S02839A S02839B S02839S S02841A S02841B S02841S S02842A S02842B S02842S S02849A S02849B S02849S S0285XA S0285XB
S0285XS S0590XA T07XXXA T148XXA T1490XA T1491XA T17300A T25739S T300 T50904A T50911A T50911S T50912A T50912S
T50913A T50913S T50914A T50914S T50915A T50915S T50916A T50916S T59891A T5994XA T6701XA T6701XS T6702XA T6702XS
T6709XA T6709XS T672XXA T675XXA T68XXXA T699XXA T7500XA T751XXA T754XXA T782XXA T7840XA T8189XA T82519A T887XXA
Y35009A Y35009S Y35019A Y35019S Y35029A Y35029S Y35039A Y35039S Y35049A Y35049S Y35099A Y35099S Y35109A Y35109S
Y35119A Y35119S Y35129A Y35129S Y35199A Y35199S Y35209A Y35209S Y35219A Y35219S Y35299A Y35299S Y35309A Y35309S
Y35319A Y35319S Y35399A Y35399S Y35409A Y35409S Y35419A Y35419S Y35499A Y35499S Y35819A Y35819S Y35831A Y35831S
Y35832A Y35832S Y35833A Y35833S Y35839A Y35839S Y3599XA Y3599XS Y710 Y828 Z209 Z7401 Z779 Z9181
Z9981 Z9989
`)

// emergencyCode looks for a diagnosis that Texas Medicaid takes as an emergency.
func (x *run) emergencyCode(c *Claim) {
	const rule = "claim_data"
	if !x.emerg || !(x.texas() || x.texasPlan()) || x.neverLoaded() || len(c.Diagnoses) == 0 || x.medicarePaid() != "" {
		return
	}
	if e := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(x.t.EmergencyCode), ".", "")); e != "" {
		if !has(emergencyCodes, e) {
			x.askTrip(AskEmergencyCode, rule, e+" is not one of Texas Medicaid's emergency condition codes.", "tx-emergency-codes")
			return
		}
		if !has(c.Diagnoses, e) {
			c.Diagnoses = append(c.Diagnoses, e)
		}
	}
	near := []string{}
	for _, d := range c.Diagnoses {
		if has(emergencyCodes, d) {
			return
		}
	}
	for _, s := range x.t.Symptoms { // the crew's own finding needs nobody to pick a code
		if s = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), ".", "")); has(emergencyCodes, s) && len(c.Diagnoses) < 12 {
			c.Diagnoses = append(c.Diagnoses, s)
			x.note(rule, "The crew charted the symptom "+s+". It goes on the claim as a further diagnosis, because Texas Medicaid wants one of its emergency condition codes.", "tx-emergency-codes")
			return
		}
	}
	for _, d := range c.Diagnoses {
		for _, e := range emergencyCodes {
			if len(d) >= 3 && e[:3] == d[:3] && !has(near, e) && len(near) < 6 {
				near = append(near, e)
			}
		}
	}
	named := strings.Join(c.Diagnoses, ", ") + " is"
	if len(c.Diagnoses) > 1 {
		named = "none of " + strings.Join(c.Diagnoses, ", ") + " is"
	} else {
		named += " not"
	}
	why := fmt.Sprintf("Texas Medicaid denies an emergency claim without one of its %d emergency condition codes, and %s among them. Add the one that the chart supports (emergency_condition_code).", len(emergencyCodes), named)
	if len(near) > 0 {
		why += " The list has these near ones: " + strings.Join(near, ", ") + "."
	}
	if x.b.WantEmergencyCodes {
		x.askTrip(AskEmergencyCode, rule, why, "tx-emergency-codes")
		return
	}
	x.note(rule, "Expect a denial. "+why, "tx-emergency-codes")
}

// EmergencyCode says whether a code without its point is on Texas Medicaid's list.
func EmergencyCode(code string) bool { return has(emergencyCodes, code) }
