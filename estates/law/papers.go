package law

import (
	"cmp"
	"fmt"
	"strings"
)

func lines(m *Matter, debts []Debt, of func(Debt) bool) (string, int64) {
	var b strings.Builder
	var sum int64
	for _, d := range debts {
		if of(d) && d.BalanceCents > 0 {
			fmt.Fprintf(&b, "  Trip %s, %s: %s\n", d.TripID, d.Day, Dollars(d.BalanceCents))
			sum += d.BalanceCents
		}
	}
	return b.String(), sum
}

// ClaimEstate is the sworn claim against a Texas estate. An officer of the agency signs it
// before a notary. It says nothing about the patient's health.
func ClaimEstate(m *Matter, s *Settings, debts []Debt, bills []Bill) string {
	e := m.Estate
	ill, illSum := lines(m, debts, func(d Debt) bool { return class(bills, d.TripID) == "last_illness" })
	other, otherSum := lines(m, debts, func(d Debt) bool { return class(bills, d.TripID) != "last_illness" })
	to := cmp.Or(e.Representative, "[NAME OF THE REPRESENTATIVE]") + "\nRepresentative, Estate of " + name(m) + "\n" + cmp.Or(e.RepAddress, "[ADDRESS]")
	if e.LawyerAddress != "" {
		to += "\nCare of " + cmp.Or(e.Lawyer, "the lawyer") + ", " + e.LawyerAddress
	}
	x := fmt.Sprintf("CLAIM AGAINST AN ESTATE\n\nEstate of %s, deceased %s\nCourt: %s\nCase number: %s\n\nTo:\n%s\n\nFrom:\n%s\n%s\n%s\n\n", name(m), e.DiedOn, cmp.Or(e.Court, "[COURT]"), cmp.Or(e.CaseNumber, "[NUMBER]"), to, s.Name, s.Address, s.Phone)
	x += fmt.Sprintf("We claim %s for ambulance service.\n", Dollars(illSum+otherSum))
	if ill != "" {
		x += "\nExpenses of the last illness (Texas Estates Code 355.102, class 1, up to $15,000):\n" + ill
	}
	if other != "" {
		x += "\nOther claims (class 8):\n" + other
	}
	x += `
The amounts are due since the bills were sent. They are what is left after insurance.

AFFIDAVIT (Texas Estates Code 355.004, 355.005)

I am an authorized representative of ` + s.Name + `. I have made diligent inquiry and
examination. I believe that this claim is just, and that all legal offsets, payments and
credits known to me have been allowed.

Signed: ______________________   Name and title: ______________________

Sworn to and subscribed before me on ____________ .

Notary Public, State of Texas: ______________________
`
	return x
}

func chapter(n int) string {
	if n == 0 {
		return "[CHAPTER]"
	}
	return fmt.Sprint(n)
}

func class(bills []Bill, trip string) string {
	for _, b := range bills {
		if b.TripID == trip {
			return b.Class
		}
	}
	return ""
}

// ClaimCourt gives what goes into Official Form 410, box by box. No birth date, no account
// or Social Security number and nothing about health (Bankruptcy Rule 9037 and the form's
// own instructions).
func ClaimCourt(m *Matter, s *Settings, debts []Debt) string {
	b := m.Bankruptcy
	l, sum := lines(m, debts, func(d Debt) bool { return b.before(d.Day) })
	return fmt.Sprintf(`FOR OFFICIAL FORM 410, PROOF OF CLAIM

Debtor: %s
Court: %s
Case number: %s
Chapter: %s

1  Current creditor: %s
2  Acquired from somebody else: No
3  Notices and payments to: %s, %s
4  Changes an earlier claim: [No, unless one was filed]
6  Number used for the debtor: %s
7  Amount: %s, as of %s. Interest or other charges: No
8  Basis of the claim: Services performed
9  Secured: No
10 Lease: No
11 Right of setoff: No
12 Priority: No

Attached, without anything about health:
%s
Take birth dates, account numbers and medical details out of every page before filing.
`, name(m), cmp.Or(b.Court, "[COURT]"), cmp.Or(b.CaseNumber, "[NUMBER]"), chapter(b.Chapter), s.Name, s.Address, cmp.Or(s.Phone, "[PHONE]"), m.PatientID, Dollars(sum), b.FiledOn, l)
}

// WhoSpeaks is a letter to the last address to learn who handles an estate. It asks nobody
// to pay, and says nothing about what is owed.
func WhoSpeaks(m *Matter, s *Settings) string {
	return fmt.Sprintf(`%s
%s
%s

To the person who handles the estate of %s

We are sorry for your loss.

We are looking for the person who is allowed to act for the estate, such as an executor or
an administrator. If that is you, or if you know who it is, please send us the name and the
address, and the number of the court case if there is one.

You are not asked to pay anything. Family members do not have to pay an estate's bills with
their own money.

%s
`, s.Name, s.Address, s.Phone, name(m), s.Name)
}
