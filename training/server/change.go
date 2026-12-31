package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"loadedmile/training/need"
)

func date(d need.Day, words string) error {
	if d != "" && !d.Valid() {
		return no(400, "bad_date", "%s has to look like 2026-12-31.", words)
	}
	return nil
}

func null(d need.Day) *string {
	if d == "" {
		return nil
	}
	s := string(d)
	return &s
}

// SavePerson keeps one, or adds one that dispatch does not have.
func (s *Server) SavePerson(ctx context.Context, agency, who string, p Person) (string, error) {
	p.Name, p.Email, p.Note, p.StaffID = clip(p.Name, 100), clip(p.Email, 200), clip(p.Note, 1000), clip(p.StaffID, 60)
	p.Way = cmp.Or(p.Way, "education")
	switch {
	case p.Name == "":
		return "", no(400, "no_name", "A person needs a name.")
	case !slices.Contains(need.Levels, p.Level):
		return "", no(400, "bad_level", "The level is one of %s.", strings.Join(need.Levels, ", "))
	case !slices.Contains(need.Ways, p.Way):
		return "", no(400, "bad_way", "The way to renew is one of %s.", strings.Join(need.Ways, ", "))
	}
	for _, x := range []struct {
		d need.Day
		w string
	}{{p.Hired, "The first day"}, {p.Birth, "The birth date"}, {p.WayDone, "The day it was passed"}} {
		if err := date(x.d, x.w); err != nil {
			return "", err
		}
	}
	if p.WayDone > s.now() {
		return "", no(400, "bad_date", "The day it was passed has not come yet.")
	}
	if p.StaffID == "" {
		p.StaffID = newID("STF")
	}
	return p.StaffID, s.do(ctx, agency, who, "person", p.StaffID, "", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO training.people (agency_id, staff_id, name, level, hired_on, birth_date, active, email, note, way, way_done) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT (agency_id, staff_id) DO UPDATE SET name=CASE WHEN training.people.in_dispatch THEN training.people.name ELSE EXCLUDED.name END,
			level=EXCLUDED.level, hired_on=EXCLUDED.hired_on, birth_date=EXCLUDED.birth_date, active=EXCLUDED.active, email=EXCLUDED.email, note=EXCLUDED.note, way=EXCLUDED.way, way_done=EXCLUDED.way_done`,
			agency, p.StaffID, p.Name, p.Level, null(p.Hired), null(p.Birth), p.Active, p.Email, p.Note, p.Way, null(p.WayDone))
		return err
	})
}

func (s *Server) person(ctx context.Context, tx pgx.Tx, agency, staff string) (level string, err error) {
	err = tx.QueryRow(ctx, `SELECT level FROM training.people WHERE agency_id=$1 AND staff_id=$2`, agency, staff).Scan(&level)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", no(404, "no_person", "There is no such person.")
	}
	return level, err
}

func (s *Server) kind(ctx context.Context, tx pgx.Tx, agency, id string) (k need.Kind, err error) {
	err = tx.QueryRow(ctx, `SELECT kind FROM training.kinds WHERE agency_id=$1 AND kind_id=$2`, agency, id).Scan(&k)
	if errors.Is(err, pgx.ErrNoRows) {
		return k, no(404, "no_kind", "There is no such kind of paper here.")
	}
	return k, err
}

// check fills in what a paper leaves out, and refuses what cannot be.
func (s *Server) check(k need.Kind, level string, p *Paper) error {
	p.Number, p.Note = clip(p.Number, 60), clip(p.Note, 500)
	for _, x := range []struct {
		d need.Day
		w string
	}{{p.From, "The first day"}, {p.To, "The last day"}, {p.Checked, "The day it was looked up"}} {
		if err := date(x.d, x.w); err != nil {
			return err
		}
	}
	if p.Declined {
		if !k.Decline {
			return no(400, "not_declined", "%s cannot be declined.", k.Name)
		}
		p.To = ""
	}
	if p.From == "" && p.To != "" && k.Months > 0 { // from the last day back
		p.From = back(p.To, k.Months)
	}
	if p.From == "" && p.To == "" {
		return no(400, "no_date", "Give the day it was issued.")
	} // with a last day alone, nobody knows the first, and nobody is told that it began today
	if p.To == "" && k.Months > 0 && !p.Declined {
		p.To = p.From.Months(k.Months)
	}
	if p.To == "" && k.Role == "" && k.Months == 0 && k.Warn > 0 {
		return no(400, "no_end", "Give the last day that is on it.")
	}
	if p.To != "" && p.To < p.From {
		return no(400, "bad_date", "The last day is before the first.")
	}
	if p.From > s.now().Add(400) {
		return no(400, "bad_date", "The first day is more than a year away.")
	}
	if p.Checked > s.now() {
		return no(400, "bad_date", "The day it was looked up has not come yet.")
	}
	p.Level = strings.ToLower(clip(p.Level, 20))
	if k.Role != "state" {
		p.Level = ""
	} else if p.Level = cmp.Or(p.Level, level); !slices.Contains(need.Levels[1:], p.Level) {
		return no(400, "bad_level", "Say which level the certificate is for.")
	}
	return nil
}

func back(to need.Day, months int) need.Day {
	for d := to.Add(-31*months - 5); d <= to; d = d.Add(1) {
		if d.Months(months) >= to {
			return d
		}
	}
	return to
}

func (s *Server) addPaper(ctx context.Context, tx pgx.Tx, agency, who, staff, class string, p Paper) (string, error) {
	level, err := s.person(ctx, tx, agency, staff)
	if err != nil {
		return "", err
	}
	k, err := s.kind(ctx, tx, agency, p.KindID)
	if err != nil {
		return "", err
	}
	if err := s.check(k, level, &p); err != nil {
		return "", err
	}
	var same bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM training.papers WHERE agency_id=$1 AND staff_id=$2 AND kind_id=$3 AND from_date IS NOT DISTINCT FROM $4::date AND to_date IS NOT DISTINCT FROM $5::date AND declined=$6 AND level=$7 AND NOT undone)`, agency, staff, p.KindID, null(p.From), null(p.To), p.Declined, p.Level).Scan(&same); err != nil {
		return "", err
	}
	if same {
		return "", no(409, "same", "This one is here already.")
	}
	id, by := newID("PAP"), ""
	if p.Checked != "" {
		by = who
	}
	_, err = tx.Exec(ctx, `INSERT INTO training.papers (paper_id, agency_id, staff_id, kind_id, number, from_date, to_date, level, declined, checked_on, checked_by, class_id, note, by_whom, at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,nullif($12,''),$13,$14,$15)`,
		id, agency, staff, p.KindID, p.Number, null(p.From), null(p.To), p.Level, p.Declined, null(p.Checked), by, class, p.Note, who, s.Now())
	return id, err
}

// NewPaper puts one on file.
func (s *Server) NewPaper(ctx context.Context, agency, who, staff string, p Paper) (id string, err error) {
	return id, s.do(ctx, agency, who, "paper", staff, p.KindID+" "+string(p.To), func(tx pgx.Tx) (err error) {
		id, err = s.addPaper(ctx, tx, agency, who, staff, "", p)
		return err
	})
}

// Undo takes a paper or an hour back that was put in by mistake.
func (s *Server) Undo(ctx context.Context, agency, who, table, id, why string) error {
	if why = clip(why, 300); why == "" {
		return no(400, "no_why", "Say in a few words what was wrong with it.")
	}
	q := map[string]string{"paper": `UPDATE training.papers SET undone=true WHERE agency_id=$1 AND paper_id=$2 AND NOT undone RETURNING staff_id`, "credit": `UPDATE training.credits SET undone=true WHERE agency_id=$1 AND credit_id=$2 AND NOT undone RETURNING staff_id`}[table]
	var staff string
	return s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, q, agency, id).Scan(&staff)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "not_there", "It is not there, or was taken back already.")
		}
		if err != nil {
			return err
		}
		return s.event(ctx, tx, agency, who, table+"_undone", staff, why)
	})
}

func (s *Server) event(ctx context.Context, tx pgx.Tx, agency, who, what, staff, detail string) error {
	_, err := tx.Exec(ctx, `INSERT INTO training.events (agency_id, at, who, what, staff_id, detail) VALUES ($1,$2,$3,$4,$5,$6)`, agency, s.Now(), who, what, staff, clip(detail, 1000))
	return err
}

// Checked says that somebody looked a paper up with those who gave it.
func (s *Server) Checked(ctx context.Context, agency, who, id string) error {
	return s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		var staff, kind string
		err := tx.QueryRow(ctx, `UPDATE training.papers SET checked_on=$3, checked_by=$4 WHERE agency_id=$1 AND paper_id=$2 AND NOT undone RETURNING staff_id, kind_id`, agency, id, string(s.now()), who).Scan(&staff, &kind)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "not_there", "It is not there.")
		}
		if err != nil {
			return err
		}
		if err := own(who, staff); err != nil {
			return err
		}
		return s.event(ctx, tx, agency, who, "checked", staff, kind)
	})
}

// NewCredit puts hours of continuing education on file.
func (s *Server) NewCredit(ctx context.Context, agency, who, staff string, c Credit) (id string, err error) {
	return id, s.do(ctx, agency, who, "credit", staff, clip(c.Title, 100)+" "+string(c.On), func(tx pgx.Tx) (err error) {
		id, err = s.addCredit(ctx, tx, agency, who, staff, "", c)
		return err
	})
}

func (s *Server) addCredit(ctx context.Context, tx pgx.Tx, agency, who, staff, class string, c Credit) (string, error) {
	if _, err := s.person(ctx, tx, agency, staff); err != nil {
		return "", err
	}
	c.Title, c.Approval = clip(c.Title, 200), clip(c.Approval, 60)
	switch {
	case c.Title == "":
		return "", no(400, "no_title", "What was it about?")
	case !c.On.Valid() || c.On > s.now():
		return "", no(400, "bad_date", "Give the day it was, which cannot be to come.")
	case c.Minutes < 1 || c.Minutes > 200*60:
		return "", no(400, "bad_minutes", "How long was it?")
	case c.Area != need.Extra && !slices.ContainsFunc(need.Areas, func(a need.Area) bool { return a.ID == c.Area }):
		return "", no(400, "bad_area", "Choose the area it counts for.")
	}
	id := newID("CRD")
	_, err := tx.Exec(ctx, `INSERT INTO training.credits (credit_id, agency_id, staff_id, title, on_date, area, minutes, approval, class_id, by_whom, at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,nullif($9,''),$10,$11)`, id, agency, staff, c.Title, string(c.On), c.Area, c.Minutes, c.Approval, class, who, s.Now())
	return id, err
}

// SaveKind changes what people have to hold, or adds a kind.
func (s *Server) SaveKind(ctx context.Context, agency, who string, k need.Kind) (string, error) {
	k.Name, k.Why = clip(k.Name, 80), clip(k.Why, 500)
	fresh := k.ID == ""
	if fresh {
		k.ID, k.Role = strings.ToLower(newID("k")), ""
	}
	if k.Levels == nil {
		k.Levels = []string{}
	}
	for _, l := range k.Levels {
		if !slices.Contains(need.Levels, l) {
			return "", no(400, "bad_level", "The level is one of %s.", strings.Join(need.Levels, ", "))
		}
	}
	if k.Name == "" || k.Months < 0 || k.Months > 240 || k.Grace < 0 || k.Grace > 366 || k.Warn < 0 || k.Warn > 366 {
		return "", no(400, "bad_kind", "It needs a name, up to 240 months, and up to 366 days.")
	}
	return k.ID, s.do(ctx, agency, who, "kind", "", k.Name, func(tx pgx.Tx) error {
		if fresh {
			_, err := tx.Exec(ctx, `INSERT INTO training.kinds SELECT $1, $2, coalesce(max(place),0)+1, $3 FROM training.kinds WHERE agency_id=$1`, agency, k.ID, k)
			return err
		}
		old, err := s.kind(ctx, tx, agency, k.ID)
		if err != nil {
			return err
		}
		k.Role = old.Role
		if k.Role == "state" {
			k.Stops, k.Active = true, true // that one is the law
		}
		_, err = tx.Exec(ctx, `UPDATE training.kinds SET kind=$3 WHERE agency_id=$1 AND kind_id=$2`, agency, k.ID, k)
		return err
	})
}

// ---------- scans ----------

const biggest = 10 << 20

// NewFile keeps a scan or a photo with a paper, an hour of class or a class.
func (s *Server) NewFile(ctx context.Context, agency, who, of, name string, b []byte) (string, error) {
	kind := http.DetectContentType(b)
	ends := map[string]string{"application/pdf": ".pdf", "image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}[kind]
	if ends == "" {
		return "", no(400, "bad_file", "Only a PDF or a picture (JPEG, PNG or WebP) can be kept.")
	}
	name = clip(regexp.MustCompile(`[^\pL\pN ._-]+`).ReplaceAllString(name, "_"), 100)
	if i := strings.LastIndex(name, "."); i > 0 {
		name = name[:i]
	}
	id := newID("FIL")
	return id, s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		var staff string
		err := tx.QueryRow(ctx, `SELECT staff_id FROM (SELECT staff_id FROM training.papers WHERE agency_id=$1 AND paper_id=$2 UNION ALL SELECT staff_id FROM training.credits WHERE agency_id=$1 AND credit_id=$2 UNION ALL SELECT '' FROM training.classes WHERE agency_id=$1 AND class_id=$2) x`, agency, of).Scan(&staff)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "not_there", "There is nothing to keep it with.")
		}
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM training.files WHERE agency_id=$1 AND of_id=$2`, agency, of).Scan(&n); err != nil {
			return err
		}
		if n >= 20 {
			return no(400, "too_many", "Twenty files are enough for one.")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO training.files VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, id, agency, of, cmp.Or(name, "scan")+ends, kind, b, who, s.Now()); err != nil {
			return err
		}
		return s.event(ctx, tx, agency, who, "file", staff, name)
	})
}

type scan struct {
	name, kind string
	b          []byte
}

func (s *Server) file(ctx context.Context, agency, id string, private bool) (*scan, error) {
	var f scan
	var hidden bool
	err := s.DB.QueryRow(ctx, `SELECT f.name, f.type, f.bytes, coalesce((SELECT (k.kind->>'private')::boolean FROM training.papers p JOIN training.kinds k USING (agency_id, kind_id) WHERE p.agency_id=$1 AND p.paper_id=f.of_id),false) FROM training.files f WHERE f.agency_id=$1 AND f.file_id=$2`, agency, id).Scan(&f.name, &f.kind, &f.b, &hidden)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && hidden && !private {
		return nil, no(404, "no_file", "There is no such file.")
	}
	return &f, err
}

// ---------- a list from a spreadsheet ----------

// Line is one row of a pasted list, and what became of it.
type Line struct {
	Row     int      `json:"row"`
	StaffID string   `json:"staff_id"`
	Name    string   `json:"name"`
	KindID  string   `json:"kind_id"`
	Number  string   `json:"number"`
	From    need.Day `json:"from_date"`
	To      need.Day `json:"to_date"`
	Problem string   `json:"problem"` // why it is left out
	Same    bool     `json:"same"`    // it is here already
}

var errOnly = errors.New("only looking")

// Import reads rows of person, kind, number, first day, last day. With apply false it only
// says what would happen.
func (s *Server) Import(ctx context.Context, agency, who, words string, apply bool) (map[string]any, error) {
	if len(words) > 2<<20 {
		return nil, no(400, "too_big", "This is too large. Send it in pieces.")
	}
	first, _, _ := strings.Cut(words, "\n")
	comma := ','
	if strings.Contains(first, "\t") {
		comma = '\t'
	} else if strings.Count(first, ";") > strings.Count(first, ",") {
		comma = ';'
	}
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix([]byte(words), []byte("\ufeff"))))
	r.Comma, r.FieldsPerRecord, r.LazyQuotes, r.TrimLeadingSpace = comma, -1, true, comma != '\t'
	rows, err := r.ReadAll()
	if err != nil {
		return nil, no(400, "bad_list", "The list could not be read: %v.", err)
	}
	plain := func(t string) string { return strings.Join(strings.Fields(strings.ToLower(t)), " ") }
	list, good := []Line{}, 0
	err = s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		b, err := s.read(ctx, tx, agency, "")
		if err != nil {
			return err
		}
		people, kinds := map[string][]Person{}, map[string]need.Kind{}
		for _, p := range b.people {
			f, l := split(p.Name)
			for _, n := range []string{p.StaffID, p.Name, l + ", " + f} {
				if k := plain(n); !slices.ContainsFunc(people[k], func(x Person) bool { return x.StaffID == p.StaffID }) {
					people[k] = append(people[k], p)
				}
			}
		}
		for _, k := range b.kinds {
			kinds[plain(k.Name)], kinds[plain(k.ID)] = k, k
		}
		for i, c := range rows {
			for len(c) < 5 {
				c = append(c, "")
			}
			if strings.TrimSpace(strings.Join(c, "")) == "" {
				continue
			}
			x := Line{Row: i + 1, Name: clip(c[0], 100), Number: clip(c[2], 60)}
			k, okKind := kinds[plain(c[1])]
			who_ := people[plain(c[0])]
			if i == 0 && len(who_) == 0 && !okKind {
				continue // the names of the columns
			}
			var bad [2]bool
			x.From, bad[0] = usDate(c[3])
			x.To, bad[1] = usDate(c[4])
			switch {
			case len(who_) == 0:
				x.Problem = "Nobody here has this name or staff ID."
			case len(who_) > 1:
				x.Problem = "Two people have this name. Write the staff ID."
			case !okKind:
				x.Problem = fmt.Sprintf("There is no kind of paper called %q in the setup.", clip(c[1], 60))
			case bad[0] || bad[1]:
				x.Problem = "A date has to look like 12/31/2026 or 2026-12-31."
			}
			if x.Problem == "" {
				x.StaffID, x.Name, x.KindID = who_[0].StaffID, who_[0].Name, k.ID
				err := pgx.BeginFunc(ctx, tx, func(in pgx.Tx) error {
					_, err := s.addPaper(ctx, in, agency, who, x.StaffID, "", Paper{Paper: need.Paper{KindID: k.ID, Number: x.Number, From: x.From, To: x.To}, Note: "From a list"})
					return err
				})
				var no *Refusal
				switch {
				case errors.As(err, &no) && no.Code == "same":
					x.Same = true
				case errors.As(err, &no):
					x.Problem = no.Words
				case err != nil:
					return err
				default:
					good++
				}
			}
			list = append(list, x)
			if len(list) > 5000 {
				return no(400, "too_big", "Send at most 5,000 rows at a time.")
			}
		}
		if !apply {
			return errOnly
		}
		return s.event(ctx, tx, agency, who, "import", "", strconv.Itoa(good)+" papers")
	})
	if errors.Is(err, errOnly) {
		err = nil
	}
	return map[string]any{"rows": list, "good": good, "applied": apply}, err
}

var slash = regexp.MustCompile(`^(\d{1,2})[/-](\d{1,2})[/-](\d{2}|\d{4})$`)

// usDate reads a date as people here write it. Two digits of a year are of this century.
func usDate(t string) (d need.Day, bad bool) {
	t = strings.TrimSpace(t)
	if t == "" {
		return "", false
	}
	if m := slash.FindStringSubmatch(t); m != nil {
		y := m[3]
		if len(y) == 2 {
			y = "20" + y
		}
		a, _ := strconv.Atoi(m[1])
		b, _ := strconv.Atoi(m[2])
		t = fmt.Sprintf("%s-%02d-%02d", y, a, b)
	}
	d = need.Day(t)
	return d, !d.Valid()
}

// FromDispatch takes the last days that dispatch plans with as the state's certificates of
// those who have none here. Each still has to be looked up.
func (s *Server) FromDispatch(ctx context.Context, agency, who string) (n int, err error) {
	return n, s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		b, err := s.read(ctx, tx, agency, "")
		if err != nil {
			return err
		}
		for _, k := range b.kinds {
			if k.Role != "state" {
				continue
			}
			for _, p := range b.people {
				if !p.Active || p.DUntil == "" || !slices.Contains(k.Levels, p.Level) || slices.ContainsFunc(b.held(p.StaffID), func(h need.Paper) bool { return h.KindID == k.ID }) {
					continue
				}
				if _, err := s.addPaper(ctx, tx, agency, who, p.StaffID, "", Paper{Paper: need.Paper{KindID: k.ID, To: p.DUntil}, Note: "The last day that dispatch had"}); err != nil {
					return err
				}
				n++
			}
		}
		return s.event(ctx, tx, agency, who, "from_dispatch", "", strconv.Itoa(n)+" certificates")
	})
}
