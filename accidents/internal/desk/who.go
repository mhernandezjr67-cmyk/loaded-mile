package desk

import "slices"

// What a person may do at an agency.
const (
	Look    = "look"    // read accidents, liens and offers
	Work    = "work"    // answer questions, record what the clerk did, write down offers
	Approve = "approve" // sign lien papers, and approve an offer someone else wrote down
)

// Who is the person asking. The sign-in in front of this part names them.
type Who struct {
	ID   string
	Name string
	May  map[string][]string // agency_id to what they may do there; "*" is every agency
}

// Can says whether this person may do something at an agency.
func (w *Who) Can(agency, what string) bool { return w.can(agency, what) == nil }

func (w *Who) can(agency, what string) error {
	if w == nil || w.ID == "" || agency == "" || agency == "*" {
		return ErrNotFound
	}
	may := slices.Concat(w.May["*"], w.May[agency])
	switch {
	case !slices.Contains(may, Look):
		return ErrNotFound // so nobody learns that the agency exists
	case !slices.Contains(may, what):
		return ErrNotAllowed
	}
	return nil
}
