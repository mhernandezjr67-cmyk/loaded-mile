package soap

import "fmt"

// Outcome is what a status code means for the file that was sent.
type Outcome string

// The outcomes.
const (
	Accepted Outcome = "accepted"  // the state has it
	Partly   Outcome = "partly"    // it kept some of it
	Already  Outcome = "already"   // it had the same file before
	Pending  Outcome = "pending"   // ask again later
	Refused  Outcome = "refused"   // the file has to change first
	TooBig   Outcome = "too_big"   // over the service's limit
	Setup    Outcome = "setup"     // our sign-in or settings are wrong; nothing more should be sent
	Again    Outcome = "try_again" // the service had trouble; the same file may be sent again
	Lost     Outcome = "lost"      // it no longer knows what became of the file
)

var means = map[int]struct {
	what Outcome
	say  string
}{
	0:   {Pending, "The state has it and is still working on it."},
	1:   {Accepted, "Accepted."},
	2:   {Accepted, "Accepted, but the state found errors in it."},
	3:   {Accepted, "Accepted, with warnings."},
	4:   {Accepted, "Accepted, with warnings from the state's own checks."},
	5:   {Accepted, "Accepted, with warnings from the state's own rules."},
	6:   {Partly, "The state kept only part of it, because of errors."},
	10:  {Pending, "It passed the state's checks and is still being filed."},
	-1:  {Setup, "The state says the user name or password is wrong."},
	-2:  {Setup, "The state says this sign-in may not send files."},
	-3:  {Setup, "The state says this sign-in may not send for this agency."},
	-4:  {Setup, "The state says one of the settings has a value it does not take."},
	-5:  {Setup, "The state says the kind of file and the version do not go together."},
	-11: {Already, "The state already has this same file."},
	-12: {Refused, "Refused: the file's structure is wrong."},
	-13: {Refused, "Refused: it breaks a rule the state treats as fatal."},
	-14: {Refused, "Refused: it breaks a rule."},
	-15: {Refused, "Refused: it breaks one of the state's own checks."},
	-16: {Refused, "Refused: it breaks one of the state's own rules."},
	-20: {Again, "The state's service had a problem."},
	-21: {Again, "The state's service had a problem with its database."},
	-22: {Again, "The state's service had a problem with its disks or network."},
	-30: {TooBig, "Refused: it is larger than the state's service takes."},
	-40: {Lost, "The state cannot say what became of it."},
	-41: {Lost, "The state no longer keeps the result."},
	-42: {Lost, "The state does not recognize the receipt number it gave."},
	-43: {Lost, "The state says it never gave out this receipt number."},
	-50: {Again, "The state's service is too busy."},
	-51: {Again, "The state's service could not give its size limit."},
	51:  {Accepted, "The service answered."},
}

// Meaning gives what a status code means, and says it in words.
func Meaning(code int) (Outcome, string) {
	if m, ok := means[code]; ok {
		return m.what, m.say
	}
	switch {
	case code > 100:
		return Accepted, fmt.Sprintf("Accepted, with this state's own code %d.", code)
	case code < -100:
		return Refused, fmt.Sprintf("Refused, with this state's own code %d.", code)
	}
	return Lost, fmt.Sprintf("The state gave code %d, which the NEMSIS guide does not list.", code)
}
