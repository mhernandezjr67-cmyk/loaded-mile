package server

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"

	"loadedmile/training/need"
)

// Class is one class, planned or held.
type Class struct {
	ClassID  string         `json:"class_id" db:"class_id"`
	Title    string         `json:"title" db:"title"`
	On       need.Day       `json:"on_date" db:"on_date"`
	Starts   string         `json:"starts" db:"starts"`
	Place    string         `json:"place" db:"place"`
	Teacher  string         `json:"teacher" db:"teacher"`
	Approval string         `json:"approval" db:"approval"` // of the state, for continuing education
	Kinds    []string       `json:"kinds" db:"kinds"`       // papers that everyone who came gets
	Areas    map[string]int `json:"areas" db:"areas"`       // minutes of continuing education
	Status   string         `json:"status" db:"status"`
	Invited  []string       `json:"invited" db:"invited"`
	Came     []string       `json:"came" db:"came"`
	Note     string         `json:"note" db:"note"`
	Version  int            `json:"version" db:"version"`
	Files    []File         `json:"files" db:"-"`
}

func (s *Server) classes(ctx context.Context, q db, agency, more string, a ...any) ([]Class, error) {
	rows, err := q.Query(ctx, `SELECT class_id, title, `+text("on_date")+` AS on_date, starts, place, teacher, approval, kinds, areas, status, invited, came, note, version FROM training.classes WHERE agency_id=$1 `+more+` ORDER BY training.classes.on_date DESC, starts, class_id LIMIT 500`, append([]any{agency}, a...)...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByName[Class])
	if err != nil {
		return nil, err
	}
	for i := range list {
		rows, err := q.Query(ctx, `SELECT file_id, name, type FROM training.files WHERE agency_id=$1 AND of_id=$2 ORDER BY at`, agency, list[i].ClassID)
		if err != nil {
			return nil, err
		}
		if list[i].Files, err = pgx.CollectRows(rows, pgx.RowToStructByPos[File]); err != nil {
			return nil, err
		}
	}
	return list, nil
}

// SaveClass plans a class or changes one that has not been held.
func (s *Server) SaveClass(ctx context.Context, agency, who string, c Class) (string, error) {
	c.Title, c.Starts, c.Place, c.Teacher, c.Approval, c.Note = clip(c.Title, 200), clip(c.Starts, 20), clip(c.Place, 200), clip(c.Teacher, 100), clip(c.Approval, 60), clip(c.Note, 1000)
	if c.Title == "" || !c.On.Valid() {
		return "", no(400, "bad_class", "A class needs a title and a day.")
	}
	if c.Kinds == nil {
		c.Kinds = []string{}
	}
	if c.Invited == nil {
		c.Invited = []string{}
	}
	maps.DeleteFunc(c.Areas, func(_ string, m int) bool { return m == 0 })
	if c.Areas == nil {
		c.Areas = map[string]int{}
	}
	for a, m := range c.Areas {
		if a != need.Extra && !slices.ContainsFunc(need.Areas, func(x need.Area) bool { return x.ID == a }) || m < 0 || m > 200*60 {
			return "", no(400, "bad_area", "An area or its minutes are not right.")
		}
	}
	fresh := c.ClassID == ""
	if fresh {
		c.ClassID = newID("CLS")
	}
	return c.ClassID, s.do(ctx, agency, who, "class", "", c.Title+" "+string(c.On), func(tx pgx.Tx) error {
		for _, k := range c.Kinds {
			if _, err := s.kind(ctx, tx, agency, k); err != nil {
				return err
			}
		}
		if err := s.known(ctx, tx, agency, c.Invited); err != nil {
			return err
		}
		if fresh {
			_, err := tx.Exec(ctx, `INSERT INTO training.classes (class_id, agency_id, title, on_date, starts, place, teacher, approval, kinds, areas, invited, note) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`, c.ClassID, agency, c.Title, string(c.On), c.Starts, c.Place, c.Teacher, c.Approval, c.Kinds, c.Areas, c.Invited, c.Note)
			return err
		}
		got, err := tx.Exec(ctx, `UPDATE training.classes SET title=$3, on_date=$4, starts=$5, place=$6, teacher=$7, approval=$8, kinds=$9, areas=$10, invited=$11, note=$12, version=version+1 WHERE agency_id=$1 AND class_id=$2 AND status='planned' AND version=$13`, agency, c.ClassID, c.Title, string(c.On), c.Starts, c.Place, c.Teacher, c.Approval, c.Kinds, c.Areas, c.Invited, c.Note, c.Version)
		if err == nil && got.RowsAffected() == 0 {
			return no(409, "changed", "Somebody else changed this class, or it was held already. Load it again.")
		}
		return err
	})
}

func (s *Server) known(ctx context.Context, tx pgx.Tx, agency string, ids []string) error {
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM training.people WHERE agency_id=$1 AND staff_id=ANY($2)`, agency, ids).Scan(&n); err != nil {
		return err
	}
	if n != len(ids) {
		return no(404, "no_person", "One of these people is not here, or is there twice.")
	}
	return nil
}

func (s *Server) class(ctx context.Context, tx pgx.Tx, agency, id string) (Class, error) {
	l, err := s.classes(ctx, tx, agency, `AND class_id=$2`, id)
	if err == nil && len(l) == 0 {
		err = no(404, "no_class", "There is no such class.")
	}
	if err != nil {
		return Class{}, err
	}
	return l[0], nil
}

// Hold says who came. Everyone who did gets the papers and the hours. It can be said again
// when somebody was forgotten or ticked by mistake: only the difference changes.
func (s *Server) Hold(ctx context.Context, agency, who, id string, came []string) (map[string]any, error) {
	if came == nil {
		came = []string{}
	}
	var papers, credits int
	err := s.do(ctx, agency, who, "held", "", id, func(tx pgx.Tx) error {
		c, err := s.class(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		switch {
		case c.Status == "cancelled":
			return no(409, "cancelled", "This class was cancelled.")
		case c.On > s.now():
			return no(409, "not_yet", "This class has not been yet.")
		}
		if err := s.known(ctx, tx, agency, came); err != nil {
			return err
		}
		for _, p := range came {
			if slices.Contains(c.Came, p) {
				continue
			}
			if err := own(who, p); err != nil {
				return err
			}
			for _, k := range c.Kinds {
				_, err := s.addPaper(ctx, tx, agency, who, p, id, Paper{Paper: need.Paper{KindID: k, From: c.On, Number: c.Approval}, Note: c.Title})
				var no *Refusal
				if errors.As(err, &no) && no.Code == "same" {
					continue
				}
				if err != nil {
					return err
				}
				papers++
			}
			for _, a := range slices.Sorted(maps.Keys(c.Areas)) {
				if _, err := s.addCredit(ctx, tx, agency, who, p, id, Credit{Credit: need.Credit{Title: c.Title, On: c.On, Area: a, Minutes: c.Areas[a]}, Approval: c.Approval}); err != nil {
					return err
				}
				credits++
			}
		}
		for _, p := range c.Came {
			if slices.Contains(came, p) {
				continue
			}
			for _, t := range []string{"papers", "credits"} {
				if _, err := tx.Exec(ctx, `UPDATE training.`+t+` SET undone=true WHERE agency_id=$1 AND class_id=$2 AND staff_id=$3 AND NOT undone`, agency, id, p); err != nil {
					return err
				}
			}
		}
		_, err = tx.Exec(ctx, `UPDATE training.classes SET status='held', came=$3, version=version+1 WHERE agency_id=$1 AND class_id=$2`, agency, id, came)
		return err
	})
	return map[string]any{"papers": papers, "credits": credits}, err
}

// Cancel calls a planned class off.
func (s *Server) Cancel(ctx context.Context, agency, who, id string) error {
	return s.do(ctx, agency, who, "cancelled", "", id, func(tx pgx.Tx) error {
		got, err := tx.Exec(ctx, `UPDATE training.classes SET status='cancelled', version=version+1 WHERE agency_id=$1 AND class_id=$2 AND status='planned'`, agency, id)
		if err == nil && got.RowsAffected() == 0 {
			return no(409, "not_planned", "Only a planned class can be called off.")
		}
		return err
	})
}
