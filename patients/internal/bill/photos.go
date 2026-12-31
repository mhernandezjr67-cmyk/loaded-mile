package bill

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Photos from a patient's phone: the insurance card, so nobody has to type numbers
// from it, or proof of income with a request for help.

const (
	photosAtOnce = 4
	photosInAll  = 12 // for one bill, so nobody fills the disk
)

// AddPhotos keeps pictures that package photo has made safe. what is card or income.
// A card holds the bill, like insurance that was typed in, until a person has read it.
func (s *Service) AddPhotos(ctx context.Context, agencyID, trip, what string, jpegs [][]byte) error {
	if len(jpegs) == 0 {
		return bad("need_photo", "Choose a photo.")
	}
	if len(jpegs) > photosAtOnce {
		return bad("many_photos", "Send no more than four photos at once.")
	}
	kind := map[string]string{"card": "card", "income": "help"}[what]
	if kind == "" {
		return bad("bad_value", "Say what the photo shows.")
	}
	return s.do(ctx, agencyID, trip, func(t *Tx, a *Account) error {
		var n int
		if err := t.QueryRow(ctx, "SELECT count(*) FROM photos WHERE agency_id=$1 AND trip_id=$2", agencyID, trip).Scan(&n); err != nil {
			return err
		}
		if n+len(jpegs) > photosInAll {
			return conflict("enough_photos", "We have many photos for this bill already. Call us, please.")
		}
		var request string
		err := t.QueryRow(ctx, "SELECT request_id FROM requests WHERE agency_id=$1 AND trip_id=$2 AND kind=$3 AND status <> 'done'", agencyID, trip, kind).Scan(&request)
		switch {
		case err == nil:
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		case kind == "help":
			return conflict("ask_first", "Ask for help paying first. Then send the proof.")
		default:
			if request, err = t.request(a, kind, struct{}{}); err != nil {
				return err
			}
		}
		for _, j := range jpegs {
			if err := t.exec("INSERT INTO photos (photo_id, agency_id, trip_id, request_id, jpeg, added_at, added_by) VALUES ($1,$2,$3,$4,$5,$6,$7)",
				NewID("pho"), agencyID, trip, request, j, t.Now, t.by()); err != nil {
				return err
			}
		}
		if err := t.audit(trip, t.by(), "photo.added", map[string]any{"what": what, "count": len(jpegs), "request_id": request}); err != nil {
			return err
		}
		if kind == "card" {
			return t.openPause(a, PauseCard, t.by(), "")
		}
		return nil
	})
}

// cardRead ends the wait for somebody to read a card, because the insurance on it is
// known now.
func (t *Tx) cardRead(a *Account) error {
	if a.pause(PauseCard) == nil {
		return nil
	}
	if err := t.exec(`UPDATE requests SET status='done', closed_at=$3, closed_by=$4, answer='the insurance was entered'
		WHERE agency_id=$1 AND trip_id=$2 AND kind='card' AND status <> 'done'`, t.Agency.ID, a.TripID, t.Now, t.by()); err != nil {
		return err
	}
	return t.closePause(a, PauseCard, t.by(), "insurance entered")
}

// Photo gives one picture to a staff member, and writes down once a day that they
// looked. It shows a person's insurance or income.
func (s *Service) Photo(ctx context.Context, agencyID, trip, id string, who Staff) (jpeg []byte, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		err := t.QueryRow(ctx, "SELECT jpeg FROM photos WHERE agency_id=$1 AND trip_id=$2 AND photo_id=$3", agencyID, trip, id).Scan(&jpeg)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("photo")
		}
		if err != nil {
			return err
		}
		var seen bool
		if err := t.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM audit_log WHERE agency_id=$1 AND trip_id=$2 AND who=$3 AND action='photo.opened' AND detail->>'photo_id'=$4 AND at > $5)",
			agencyID, trip, who.ID, id, t.Now.Add(-24*time.Hour)).Scan(&seen); err != nil || seen {
			return err
		}
		return t.audit(trip, who.ID, "photo.opened", map[string]any{"photo_id": id})
	})
	return
}
