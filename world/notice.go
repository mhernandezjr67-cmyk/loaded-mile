package world

import (
	"fmt"
	"strings"
)

// PaperNotice is what stands on the paper that comes with a check: the same
// facts as in a payment file, for someone to read and type.
type PaperNotice struct {
	RemitID, Trace, Day string
	Cents               int64
	Trips               []NoticeTrip
	Others              []NoticeOther
}

// NoticeTrip is one claim on a notice.
type NoticeTrip struct {
	ClaimID, PayerNo string
	Back             bool // an earlier answer is taken back
	Lines            []NoticeLine
}

// NoticeLine is one line of a claim. Amounts stand above zero, also when they
// are taken back.
type NoticeLine struct {
	ID   string
	Paid int64
	Adjs []Adj
}

// NoticeOther is money that belongs to no line: held back for an older claim.
type NoticeOther struct {
	Code, Ref string
	Cents     int64
}

// OnPaper is a payment file as the paper notice of the same payment.
func (f File) OnPaper() (*PaperNotice, error) {
	segs, sub, err := segments(f.Body)
	if err != nil {
		return nil, err
	}
	n, sign := &PaperNotice{}, int64(1)
	var trip *NoticeTrip
	var line *NoticeLine
	var bad error
	amount := func(s string) int64 {
		c, err := cents(s)
		if err != nil {
			bad = err
		}
		return c
	}
	for _, s := range segs {
		switch s[0] {
		case "BPR":
			n.Cents, n.Day = amount(at(s, 2)), dash(at(s, 16))
		case "TRN":
			n.Trace, n.RemitID = at(s, 2), at(s, 3)
		case "CLP":
			n.Trips = append(n.Trips, NoticeTrip{ClaimID: at(s, 1), PayerNo: at(s, 7), Back: at(s, 2) == "22"})
			trip, sign = &n.Trips[len(n.Trips)-1], 1
			if trip.Back {
				sign = -1
			}
		case "SVC":
			if trip == nil {
				return nil, fmt.Errorf("a line without a claim")
			}
			trip.Lines = append(trip.Lines, NoticeLine{Paid: sign * amount(at(s, 3))})
			line = &trip.Lines[len(trip.Lines)-1]
		case "CAS":
			for i := 2; i+1 < len(s); i += 3 {
				line.Adjs = append(line.Adjs, Adj{at(s, 1), at(s, i), sign * amount(at(s, i+1))})
			}
		case "REF":
			if at(s, 1) == "6R" && line != nil {
				line.ID = at(s, 2)
			}
		case "PLB":
			for i := 3; i+1 < len(s); i += 2 {
				code, ref, _ := strings.Cut(s[i], sub)
				n.Others = append(n.Others, NoticeOther{code, ref, amount(at(s, i+1))})
			}
		}
	}
	return n, bad
}
