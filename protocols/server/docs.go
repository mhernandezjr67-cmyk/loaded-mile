package server

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/protocols/book"
)

// Doc is one document of the book, with all its versions.
type Doc struct {
	DocID   string   `json:"doc_id"`
	Kind    string   `json:"kind"`
	Section string   `json:"section"`
	Title   string   `json:"title"`
	Subject string   `json:"subject"` // one of book.Subjects, or empty
	Levels  []string `json:"levels"`  // who it is for; empty is everybody
	LastDay string   `json:"last_day"`
	Why     string   `json:"why_ended"`

	Versions []Version `json:"versions,omitempty"`
}

// Version is one state of it. Without SignedAt it is the draft.
type Version struct {
	VersionID string     `json:"version_id"`
	Number    int        `json:"number"`
	Text      string     `json:"text"`
	Questions []Question `json:"questions"`
	From      string     `json:"from_date"`
	Change    string     `json:"change"` // what is new, in the writer's words
	MustRead  bool       `json:"must_read"`
	Saves     int        `json:"saves"` // of the draft, so that two people do not overwrite each other
	By        string     `json:"by"`
	At        time.Time  `json:"at"`
	Print     string     `json:"print"` // the fingerprint of what is signed and read
	SignedAt  *time.Time `json:"signed_at"`
	SignedBy  string     `json:"signed_by"`
	Name      string     `json:"signed_name"`
	JobTitle  string     `json:"signed_title"`
	File      string     `json:"file"` // its name, or empty
	Review    string     `json:"review_by"`
	Reviewed  string     `json:"reviewed_on"`
}

// Question is asked after reading. All of them have to be right.
type Question struct {
	Ask     string   `json:"ask"`
	Options []string `json:"options"`
	Right   int      `json:"right"`
}

func rules(l []Version) []book.Version {
	out := make([]book.Version, len(l))
	for i, v := range l {
		out[i] = book.Version{Number: v.Number, Signed: v.SignedAt != nil, From: v.From}
	}
	return out
}

// on gives the version that counts on a day.
func (d *Doc) on(day string) *Version {
	if i := book.InForce(rules(d.Versions), d.LastDay, day); i >= 0 {
		return &d.Versions[i]
	}
	return nil
}

func (d *Doc) draft() *Version {
	for i := range d.Versions {
		if d.Versions[i].SignedAt == nil {
			return &d.Versions[i]
		}
	}
	return nil
}

// docs reads documents with all their versions, in the order of the book.
func (s *Server) docs(ctx context.Context, q db, agency, id string) ([]Doc, error) {
	set, _, err := s.settings(ctx, q, agency)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT doc_id, kind, section, title, subject, levels, coalesce(to_char(last_day,'YYYY-MM-DD'),''), why_ended FROM protocols.docs WHERE agency_id=$1 AND ($2='' OR doc_id=$2)`, agency, id)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (d Doc, err error) {
		err = r.Scan(&d.DocID, &d.Kind, &d.Section, &d.Title, &d.Subject, &d.Levels, &d.LastDay, &d.Why)
		return d, err
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(list, func(a, b Doc) int { return book.Before(a.Section, b.Section, a.Title, b.Title) })
	at := map[string]*Doc{}
	for i := range list {
		at[list[i].DocID] = &list[i]
	}
	rows, err = q.Query(ctx, `SELECT v.doc_id, v.version_id, v.number, v.text, v.questions, to_char(v.from_date,'YYYY-MM-DD'), v.change, v.must_read, v.saves, v.by_whom, v.at, v.print, v.signed_at, v.signed_by, v.signed_name, v.signed_title,
			coalesce(f.name,''), coalesce((SELECT to_char(max(on_date),'YYYY-MM-DD') FROM protocols.reviews r WHERE r.version_id=v.version_id),'')
		FROM protocols.versions v JOIN protocols.docs d USING (doc_id) LEFT JOIN protocols.files f USING (version_id) WHERE d.agency_id=$1 AND ($2='' OR d.doc_id=$2) ORDER BY v.number DESC`, agency, id)
	if err != nil {
		return nil, err
	}
	var doc string
	var v Version
	_, err = pgx.ForEachRow(rows, []any{&doc, &v.VersionID, &v.Number, &v.Text, &v.Questions, &v.From, &v.Change, &v.MustRead, &v.Saves, &v.By, &v.At, &v.Print, &v.SignedAt, &v.SignedBy, &v.Name, &v.JobTitle, &v.File, &v.Reviewed}, func() error {
		x := v
		x.Questions = slices.Clone(v.Questions)
		if v.SignedAt != nil {
			t := *v.SignedAt
			x.SignedAt = &t
			x.Review = book.Review(max(v.From, v.Reviewed), set.Months)
		}
		at[doc].Versions = append(at[doc].Versions, x)
		return nil
	})
	return list, err
}

func (s *Server) doc(ctx context.Context, q db, agency, id string) (*Doc, error) {
	l, err := s.docs(ctx, q, agency, id)
	if err == nil && (len(l) == 0 || id == "") {
		err = no(404, "no_document", "There is no such document.")
	}
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

// ofVersion finds the document that a version belongs to.
func (s *Server) ofVersion(ctx context.Context, q db, agency, version string) (*Doc, *Version, error) {
	var id string
	err := q.QueryRow(ctx, `SELECT doc_id FROM protocols.versions JOIN protocols.docs USING (doc_id) WHERE agency_id=$1 AND version_id=$2`, agency, version).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, no(404, "no_version", "There is no such version.")
	}
	if err != nil {
		return nil, nil, err
	}
	d, err := s.doc(ctx, q, agency, id)
	if err != nil {
		return nil, nil, err
	}
	i := slices.IndexFunc(d.Versions, func(v Version) bool { return v.VersionID == version })
	return d, &d.Versions[i], nil
}

// SaveDoc makes a document, or changes what stands on its cover.
func (s *Server) SaveDoc(ctx context.Context, agency, who, id string, d Doc) (string, error) {
	d.Section, d.Title = clip(d.Section, 20), clip(d.Title, 200)
	if d.Title == "" {
		return "", no(400, "no_title", "A document needs a title.")
	}
	if !slices.ContainsFunc(book.Kinds, func(k [2]string) bool { return k[0] == d.Kind }) {
		return "", no(400, "bad_kind", "Choose what kind of document it is.")
	}
	if d.Subject != "" && !slices.ContainsFunc(book.Subjects, func(x book.Subject) bool { return x.Key == d.Subject }) {
		return "", no(400, "bad_subject", "This subject is not in the list.")
	}
	if d.Levels == nil {
		d.Levels = []string{}
	}
	for _, l := range d.Levels {
		if !slices.Contains(book.Levels, l) {
			return "", no(400, "bad_level", "This level is not in the list.")
		}
	}
	what := "document_changed"
	if id == "" {
		id, what = newID("DOC"), "document"
	}
	return id, s.do(ctx, agency, who, what, "", id+" "+d.Title, func(tx pgx.Tx) error {
		if what == "document" {
			_, err := tx.Exec(ctx, `INSERT INTO protocols.docs (doc_id, agency_id, kind, section, title, subject, levels) VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, agency, d.Kind, d.Section, d.Title, d.Subject, d.Levels)
			return err
		}
		old, err := s.doc(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if book.Medical(old.Kind) != book.Medical(d.Kind) && slices.ContainsFunc(old.Versions, func(v Version) bool { return v.SignedAt != nil }) {
			return no(409, "signed_kind", "It is signed already, and another person has to sign the other kind. Make a new document.")
		}
		_, err = tx.Exec(ctx, `UPDATE protocols.docs SET kind=$2, section=$3, title=$4, subject=$5, levels=$6 WHERE doc_id=$1`, id, d.Kind, d.Section, d.Title, d.Subject, d.Levels)
		return err
	})
}

func (s *Server) check(v *Version) error {
	v.Text, v.Change = strings.ReplaceAll(strings.Trim(v.Text, "\n"), "\r\n", "\n"), clip(v.Change, 1000)
	if len(v.Text) > 300_000 {
		return no(400, "too_long", "This is too long for one document. Cut it into several.")
	}
	if _, err := s.day(v.From); err != nil {
		return err
	}
	if len(v.Questions) > 10 {
		return no(400, "bad_question", "Ten questions are enough for one document.")
	}
	if v.Questions == nil {
		v.Questions = []Question{}
	}
	for i := range v.Questions {
		q := &v.Questions[i]
		q.Ask = clip(q.Ask, 300)
		for k := range q.Options {
			q.Options[k] = clip(q.Options[k], 200)
		}
		if q.Ask == "" || len(q.Options) < 2 || len(q.Options) > 6 || q.Right < 0 || q.Right >= len(q.Options) || slices.Contains(q.Options, "") {
			return no(400, "bad_question", "A question needs words, two to six answers, and one of them right.")
		}
	}
	return nil
}

// Draft keeps the draft of the next version. saves is how often it was saved when this
// person read it; a new draft begins at 0.
func (s *Server) Draft(ctx context.Context, agency, who, id string, v Version) (string, error) {
	if err := s.check(&v); err != nil {
		return "", err
	}
	version := newID("VER")
	err := s.do(ctx, agency, who, "draft", "", id, func(tx pgx.Tx) error {
		d, err := s.doc(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if old := d.draft(); old != nil {
			version = old.VersionID
			if old.Saves != v.Saves {
				return no(409, "changed", "Somebody else saved this draft while you were writing. Copy your words, and load it again.")
			}
			_, err := tx.Exec(ctx, `UPDATE protocols.versions SET text=$2, questions=$3, from_date=$4, change=$5, must_read=$6, saves=saves+1, by_whom=$7, at=$8 WHERE version_id=$1`, version, v.Text, v.Questions, v.From, v.Change, v.MustRead, who, s.Now())
			return err
		}
		if v.Saves != 0 {
			return no(409, "changed", "This draft was signed or thrown away while you were writing. Copy your words, and load it again.")
		}
		_, err = tx.Exec(ctx, `INSERT INTO protocols.versions (version_id, doc_id, number, text, questions, from_date, change, must_read, saves, by_whom, at) SELECT $1, $2, coalesce(max(number),0)+1, $3, $4, $5, $6, $7, 1, $8, $9 FROM protocols.versions WHERE doc_id=$2`, version, id, v.Text, v.Questions, v.From, v.Change, v.MustRead, who, s.Now())
		return err
	})
	return version, err
}

// theDraft is what the next steps work on.
func (s *Server) theDraft(ctx context.Context, tx pgx.Tx, agency, id string) (*Doc, *Version, error) {
	d, err := s.doc(ctx, tx, agency, id)
	if err != nil {
		return nil, nil, err
	}
	v := d.draft()
	if v == nil {
		return nil, nil, no(409, "no_draft", "There is no draft. Somebody signed it or threw it away.")
	}
	return d, v, nil
}

const biggest = 20 << 20

// DraftFile puts a PDF to the draft, or takes it away when there are no bytes.
func (s *Server) DraftFile(ctx context.Context, agency, who, id, name string, b []byte) error {
	if len(b) > 0 && http.DetectContentType(b) != "application/pdf" {
		return no(400, "bad_file", "Only a PDF can be kept.")
	}
	name = strings.TrimSuffix(clip(regexp.MustCompile(`[^\pL\pN ._-]+`).ReplaceAllString(name, "_"), 100), ".pdf")
	return s.do(ctx, agency, who, "file", "", id, func(tx pgx.Tx) error {
		_, v, err := s.theDraft(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if len(b) == 0 {
			_, err = tx.Exec(ctx, `DELETE FROM protocols.files WHERE version_id=$1`, v.VersionID)
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO protocols.files VALUES ($1,$2,$3) ON CONFLICT (version_id) DO UPDATE SET name=EXCLUDED.name, bytes=EXCLUDED.bytes`, v.VersionID, cmp.Or(name, "document")+".pdf", b)
		}
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE protocols.versions SET saves=saves+1 WHERE version_id=$1`, v.VersionID)
		}
		return err
	})
}

// Drop throws the draft away.
func (s *Server) Drop(ctx context.Context, agency, who, id string) error {
	return s.do(ctx, agency, who, "draft_dropped", "", id, func(tx pgx.Tx) error {
		_, v, err := s.theDraft(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM protocols.files WHERE version_id=$1`, v.VersionID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM protocols.versions WHERE version_id=$1`, v.VersionID)
		return err
	})
}

// maySign says who signs what: protocols and the list of equipment only a medical director.
func (s *Server) maySign(ctx context.Context, q db, agency, who, kind string, manager bool) (name, title string, err error) {
	set, _, err := s.settings(ctx, q, agency)
	if err != nil {
		return "", "", err
	}
	if d := set.director(who); d != nil {
		return d.Name, d.Title, nil
	}
	if book.Medical(kind) {
		return "", "", no(403, "not_director", "Only a medical director signs this (25 TAC 157.11(i)). The setup says who they are.")
	}
	if !manager {
		return "", "", no(403, "not_allowed", "Your sign-in does not allow this.")
	}
	return "", "", nil
}

// Sign makes the draft a version that counts. saves is the state that the signer read: when
// the draft has changed since, they have to read it again.
func (s *Server) Sign(ctx context.Context, agency, who, id string, saves int, name, title string, manager bool) error {
	return s.do(ctx, agency, who, "signed", "", id, func(tx pgx.Tx) error {
		d, v, err := s.theDraft(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		n, t, err := s.maySign(ctx, tx, agency, who, d.Kind, manager)
		if err != nil {
			return err
		}
		if n == "" {
			n, t = clip(name, 100), clip(title, 100)
		}
		switch {
		case v.Saves != saves:
			return no(409, "changed", "The draft changed since you read it. Read it again before you sign.")
		case n == "":
			return no(400, "no_name", "Type your name to sign.")
		case v.Text == "" && v.File == "":
			return no(400, "empty", "There is nothing in it yet.")
		case v.Number > 1 && v.Change == "":
			return no(400, "no_change", "Say in a few words what is new, so that the crews know what to look for.")
		case v.Number > 1 && v.From < s.today().Format(isoDay):
			return no(400, "in_the_past", "A new version cannot count for days that are over. Choose today or later.")
		}
		var file []byte
		if err := tx.QueryRow(ctx, `SELECT bytes FROM protocols.files WHERE version_id=$1`, v.VersionID).Scan(&file); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE protocols.versions SET signed_at=$2, signed_by=$3, signed_name=$4, signed_title=$5, print=$6 WHERE version_id=$1`, v.VersionID, s.Now(), who, n, t, book.Print(v.Text, file))
		if err == nil && d.LastDay != "" { // a new version brings it back
			_, err = tx.Exec(ctx, `UPDATE protocols.docs SET last_day=NULL, why_ended='' WHERE doc_id=$1`, id)
		}
		return err
	})
}

// End takes a document out of the book after a last day.
func (s *Server) End(ctx context.Context, agency, who, id, last, why string, manager bool) error {
	if _, err := s.day(last); err != nil {
		return err
	}
	if why = clip(why, 500); why == "" {
		return no(400, "no_why", "Say why.")
	}
	if last < s.today().Format(isoDay) {
		return no(400, "in_the_past", "It counted until now, so the last day is today or later.")
	}
	return s.do(ctx, agency, who, "ended", "", id, func(tx pgx.Tx) error {
		d, err := s.doc(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if _, _, err := s.maySign(ctx, tx, agency, who, d.Kind, manager); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE protocols.docs SET last_day=$2, why_ended=$3 WHERE doc_id=$1`, id, last, why)
		return err
	})
}

// Reviewed says that somebody looked at a version again and leaves it as it is.
func (s *Server) Reviewed(ctx context.Context, agency, who, version, note string, manager bool) error {
	return s.do(ctx, agency, who, "reviewed", "", version, func(tx pgx.Tx) error {
		d, v, err := s.ofVersion(ctx, tx, agency, version)
		if err != nil {
			return err
		}
		if _, _, err := s.maySign(ctx, tx, agency, who, d.Kind, manager); err != nil {
			return err
		}
		if v.SignedAt == nil {
			return no(409, "not_signed", "This version is not signed yet.")
		}
		_, err = tx.Exec(ctx, `INSERT INTO protocols.reviews VALUES ($1,$2,$3,$4,$5)`, version, s.Now(), s.today().Format(isoDay), who, clip(note, 500))
		return err
	})
}

// file gives a version's PDF.
func (s *Server) file(ctx context.Context, agency, version string) (*scan, error) {
	f := scan{kind: "application/pdf"}
	err := s.DB.QueryRow(ctx, `SELECT f.name, f.bytes FROM protocols.files f JOIN protocols.versions USING (version_id) JOIN protocols.docs d USING (doc_id) WHERE d.agency_id=$1 AND version_id=$2`, agency, version).Scan(&f.name, &f.b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "no_file", "There is no such file.")
	}
	return &f, err
}

type scan struct {
	name, kind string
	b          []byte
}

// Import takes a whole pasted book apart into drafts. Without apply it only says what would happen.
func (s *Server) Import(ctx context.Context, agency, who, kind, text string, apply bool) (map[string]any, error) {
	parts := book.Cut(text)
	if len(parts) == 0 {
		return nil, no(400, "no_parts", "No line begins with # and a space, so there is no first document.")
	}
	if len(parts) > 1000 {
		return nil, no(400, "too_many", "These are more than 1,000 documents.")
	}
	there, err := s.docs(ctx, s.DB, agency, "")
	if err != nil {
		return nil, err
	}
	type row struct {
		Section string `json:"section"`
		Title   string `json:"title"`
		Letters int    `json:"letters"`
		Known   bool   `json:"known"` // a document with this title is there already, and is left alone
	}
	rows, fresh := []row{}, 0
	for _, p := range parts {
		known := slices.ContainsFunc(there, func(d Doc) bool { return strings.EqualFold(d.Title, clip(p.Title, 200)) })
		rows = append(rows, row{p.Section, p.Title, len([]rune(p.Text)), known})
		if known {
			continue
		}
		fresh++
		if !apply {
			continue
		}
		id, err := s.SaveDoc(ctx, agency, who, "", Doc{Kind: kind, Section: p.Section, Title: p.Title})
		if err != nil {
			return nil, err
		}
		if _, err := s.Draft(ctx, agency, who, id, Version{Text: p.Text, From: s.today().Format(isoDay), MustRead: true}); err != nil {
			return nil, err
		}
	}
	return map[string]any{"rows": rows, "fresh": fresh, "applied": apply}, nil
}

// Docs gives the whole book with every version.
func (s *Server) Docs(ctx context.Context, agency string) ([]Doc, error) {
	return s.docs(ctx, s.DB, agency, "")
}
