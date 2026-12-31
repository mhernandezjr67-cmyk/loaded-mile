package table

import (
	"math/rand/v2"
	"strings"
	"testing"
)

// stress/FINDINGS.md 1: a line about a claim that is not there stopped the program.
// Billing files with their segments in any order must be read or refused.
func TestSegmentsInAnyOrder(t *testing.T) {
	bill := strings.Fields(strings.NewReplacer(" ", "_").Replace("HL*1**20*1") + " HL*2*1*22*1 HL*3*2*23*0 HL*4*1*21 SBR*P*18*G1***CI****MB SBR*S*18*G2***CI****CI NM1*85*2*A*****XX*1234567893 NM1*IL*1*DOE*JO****MI*M1 NM1*QC*1*DOE*KID NM1*PR*2*PLAN*****PI*P1 NM1*PW*2 NM1*45*2*H NM1 N3*1_MAIN N4*TOWN*TX*75001 DMG*D8*19500101*F CLM*C1*100***41:B:1 REF*F8*X REF*G1*A HI*ABK:N186 CR1***A*DH*12 LX*1 SV1*HC:A0428*100*UN*1 DTP*472*D8*20260102 QTY*PT*2 NTE*ADD*X SE*9*1 ST*837*0001*005010X222A1 GS*HC*A*B*20260101 OI***Y AMT*D*5 CAS*PR*1*5 SVD*P1*5")
	pay := strings.Fields("BPR*I*100 TRN*1*77 N1*PR*PLAN N1*PE*US*XX*1 LX*1 CLP*C1*1*100*80*5*12*P1 CLP*C2 CAS*CO*45*15 CAS*PR NM1*QC*1*DOE*JO DTM*232*20260102 SVC*HC:A0428*100*80 SVC AMT*B6*90 PLB*1*20261231*WO*5 PLB REF*6R*1 SE*3*1 ST*835*2")
	r := rand.New(rand.NewPCG(5, 6))
	for i := range 60_000 {
		all, st := bill, "ST*837*1*005010X222A1"
		if i%2 == 1 {
			all, st = pay, "ST*835*1"
		}
		s := []string{"ISA*00*          *00*          *ZZ*A              *ZZ*B              *260101*1200*^*00501*000000001*0*T*:", "GS*HC*A*B*20260101", st}
		for range 1 + r.IntN(14) {
			s = append(s, strings.ReplaceAll(all[r.IntN(len(all))], "_", " "))
		}
		text := strings.Join(s, "~") + "~"
		func() {
			defer func() {
				if x := recover(); x != nil {
					t.Fatalf("%v\n%s", x, text)
				}
			}()
			readX12(text, "x") //nolint:errcheck // refusing is fine
		}()
	}
}
