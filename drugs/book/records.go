package book

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/drugs/vial"
	"loadedmile/packets/paper"
)

// Table is one kind of record that the DEA's rule asks for, with a column for each fact it names.
type Table struct {
	Key     string     `json:"key"`
	Title   string     `json:"title"`
	Rule    string     `json:"rule"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
}

// Records are all records of a span of days, for all places that one registration answers for.
type Records struct {
	Agency     string  `json:"agency"`
	Registered string  `json:"registered_place"`
	Address    string  `json:"address"`
	DEA        string  `json:"dea_number"`
	From       string  `json:"from"`
	To         string  `json:"to"`
	Tables     []Table `json:"tables"`
}

type kept struct {
	Seq  int64
	At   time.Time
	Void string
	R    Record
}

// Records reads the log for an inspector. place is a registered place.
func (b *Book) Records(ctx context.Context, agency, place, from, to string) (*Records, error) {
	a := b.Set.agency(agency)
	if a == nil {
		return nil, no(404, "no_agency", "There is no agency %q in the setup.", agency)
	}
	reg := a.place(place)
	if reg == nil || reg.Kind != "registered" {
		return nil, no(400, "bad_place", "Name a registered place. Its records hold those of its stations and vehicles too.")
	}
	for _, d := range []string{from, to} {
		if _, err := time.Parse(time.DateOnly, d); err != nil {
			return nil, no(400, "bad_date", "from and to are dates like 2026-12-31.")
		}
	}
	if from > to {
		return nil, no(400, "bad_date", "from is after to.")
	}
	begin, _ := time.ParseInLocation(time.DateOnly, from, a.zone)
	end, _ := time.ParseInLocation(time.DateOnly, to, a.zone)
	out := &Records{Agency: a.Name, Registered: reg.Name, Address: reg.Address, DEA: reg.DEA, From: from, To: to}
	err := pgx.BeginTxFunc(ctx, b.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(p pgx.Tx) error {
		rows, err := p.Query(ctx, `SELECT e.seq, e.at, coalesce((SELECT b.body->>'reason' FROM voided x JOIN events b ON b.seq=x.by_seq WHERE x.seq=e.seq),''), e.body FROM events e WHERE e.agency_id=$1 AND e.at >= $2 AND e.at < $3 AND e.type IN ('receive','move','give','waste','send','finding') ORDER BY e.at, e.seq`, agency, begin, end.AddDate(0, 0, 1))
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[kept])
		if err != nil {
			return err
		}
		rows, err = p.Query(ctx, `SELECT vial_id, item_id, place_id FROM vials WHERE agency_id=$1`, agency)
		if err != nil {
			return err
		}
		type what struct{ ID, Item, Place string }
		vials, err := pgx.CollectRows(rows, pgx.RowToStructByPos[what])
		if err != nil {
			return err
		}
		is, lies := map[string]*Item{}, map[string]string{}
		for _, v := range vials {
			is[v.ID], lies[v.ID] = a.item(v.Item), v.Place
		}
		mine := func(id string) bool { return a.registered(a.place(id)) == reg }
		title := func(id string) string {
			if p := a.person(id); p != nil {
				return p.Name + ", " + p.Title
			}
			return id
		}
		day := func(t time.Time) string { return t.In(a.zone).Format(time.DateOnly) }
		doses := Table{Key: "doses", Title: "Doses given and wasted", Rule: "21 CFR 1304.27(a)", Columns: []string{"Date", "Substance", "Form", "Container", "Trip", "Given", "Wasted", "Given or wasted by", "Order", "Manner", "Witness"}}
		in := Table{Key: "received", Title: "Received", Rule: "21 CFR 1304.27(b)(1)", Columns: []string{"Date", "Substance", "Form", "In each", "Containers", "From", "Address", "DEA number", "Received by", "At"}}
		moved := Table{Key: "moved", Title: "Moved between our places", Rule: "21 CFR 1304.27(b)(3)", Columns: []string{"Date", "Substance", "Form", "In each", "Containers", "From", "To", "Address", "Taken by"}}
		sent := Table{Key: "sent", Title: "Sent away", Rule: "21 CFR 1304.27(b)(2), (4)", Columns: []string{"Date", "Substance", "Form", "In each", "Containers", "To", "Address", "DEA number", "Taken by", "Sent by", "Manner"}}
		found := Table{Key: "missing", Title: "Thefts and losses looked into", Rule: "21 CFR 1301.76(b)", Columns: []string{"Date", "Substance", "Form", "Container", "Finding", "What was found out", "DEA told", "Form 106", "By"}}
		for _, e := range list {
			r := e.R
			if e.Void != "" {
				continue // listed at the end
			}
			type kind struct {
				name, form, each string
			}
			groups, order := map[kind]int{}, []kind{}
			for _, v := range r.Vials {
				k := kind{"not known", "", ""}
				if x := is[v.VialID]; x != nil {
					k = kind{x.Name, x.Form, x.Holds + " " + x.Unit}
				}
				if groups[k] == 0 {
					order = append(order, k)
				}
				groups[k]++
				unit := ""
				if x := is[v.VialID]; x != nil {
					unit = " " + x.Unit
				}
				switch r.Type {
				case "give", "waste":
					if !mine(r.Place) {
						continue
					}
					n, _ := vial.ReadAmount(v.Amount)
					given, wasted, ordered := vial.Amount(n)+unit, "", ""
					if r.Type == "waste" {
						given, wasted = "", given
					} else if r.Verbal != "" {
						ordered = "verbal, " + r.Verbal
					} else if x := is[v.VialID]; x != nil {
						if by := a.ordered(x.RxNorm, x.ItemID, day(e.At)); by != "" {
							ordered = "standing, " + by
						} else {
							ordered = "none on file"
						}
					}
					manner := r.Manner
					if r.Type == "waste" && r.Reason != "" {
						manner += " (" + r.Reason + ")"
					}
					doses.Rows = append(doses.Rows, []string{day(e.At), k.name, k.form, v.VialID, r.Trip, given, wasted, a.name(r.By), ordered, manner, a.name(r.Witness)})
				case "finding":
					if mine(lies[v.VialID]) {
						found.Rows = append(found.Rows, []string{day(e.At), k.name, k.form, v.VialID, r.Finding, r.Reason, r.DEATold, r.Form106, title(r.By)})
					}
				}
			}
			for _, k := range order {
				n := fmt.Sprint(groups[k])
				switch {
				case r.Type == "receive" && mine(r.Place):
					o := r.Outside
					in.Rows = append(in.Rows, []string{day(e.At), k.name, k.form, k.each, n, o.Name + " (" + o.Kind + ")", o.Address, strings.ToUpper(o.DEA), title(r.By), a.placeName(r.Place)})
				case r.Type == "move" && (mine(r.Place) || mine(r.To)):
					to := a.place(r.To)
					address := ""
					if to != nil {
						if address = to.Address; address == "" {
							if base := a.place(to.Base); base != nil {
								address = base.Address
							}
						}
					}
					moved.Rows = append(moved.Rows, []string{day(e.At), k.name, k.form, k.each, n, a.placeName(r.Place), a.placeName(r.To), address, title(cmp.Or(r.HandedTo, r.By))})
				case r.Type == "send" && mine(r.Place):
					o := r.Outside
					sent.Rows = append(sent.Rows, []string{day(e.At), k.name, k.form, k.each, n, o.Name + " (" + o.Kind + ")", o.Address, strings.ToUpper(o.DEA), o.Person, title(r.By), r.Manner})
				}
			}
		}
		void := Table{Key: "taken_out", Title: "Records taken out as mistakes", Rule: "Kept for whoever checks", Columns: []string{"Date", "Record", "What it said", "Containers", "Why it was wrong"}}
		for _, e := range list {
			if e.Void != "" && (mine(e.R.Place) || e.R.Place == "") {
				var ids []string
				for _, v := range e.R.Vials {
					ids = append(ids, v.VialID)
				}
				void.Rows = append(void.Rows, []string{day(e.At), e.R.MessageID, e.R.Type, strings.Join(ids, ", "), e.Void})
			}
		}
		out.Tables = []Table{doses, in, moved, sent, found, void}
		for i := range out.Tables {
			if out.Tables[i].Rows == nil {
				out.Tables[i].Rows = [][]string{}
			}
		}
		return nil
	})
	return out, err
}

// CSV writes one table for a spreadsheet.
func (t Table) CSV() []byte {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	w.Write(t.Columns)
	for _, r := range t.Rows {
		row := slices.Clone(r)
		for i, s := range row {
			if s != "" && strings.ContainsRune("=+-@", rune(s[0])) { // a spreadsheet would run it
				row[i] = "'" + s
			}
		}
		w.Write(row)
	}
	w.Flush()
	return b.Bytes()
}

// PDF prints records for an inspector.
func (r *Records) PDF(made time.Time) ([]byte, error) {
	p := paper.New("Controlled drug records", [2]string{r.Agency + ", " + r.Registered, r.From + " to " + r.To}, "Made-up data", made)
	p.Facts([]paper.Fact{{Name: "Registered place", Value: r.Registered}, {Name: "DEA number", Value: r.DEA}, {Name: "Address", Value: r.Address}, {Name: "Printed", Value: made.Format("January 2, 2006 at 3:04 PM")}})
	for _, t := range r.Tables {
		p.Heading(fmt.Sprintf("%s (%s)", t.Title, t.Rule))
		if len(t.Rows) == 0 {
			p.Text("None.")
			continue
		}
		p.Table(t.Columns, t.Rows)
	}
	raw, _, err := p.Done()
	return raw, err
}

// Inventory is what lay where on one day, counted by hand.
type Inventory struct {
	InventoryID string `json:"inventory_id"`
	Date        string `json:"date"`
	Hour        string `json:"hour"` // opening or closing
	MadeBy      string `json:"made_by"`
	Lines       []Lies `json:"lines"`
}

// Lies is one kind of drug in one place.
type Lies struct {
	Registered string `json:"registered_place"`
	PlaceID    string `json:"place_id"`
	Place      string `json:"place"`
	ItemID     string `json:"item_id"`
	Name       string `json:"name"`
	Form       string `json:"form"`
	Schedule   string `json:"schedule"`
	Each       string `json:"in_each"`
	Closed     int    `json:"containers"`
	Open       int    `json:"open_containers"`
	OpenLeft   string `json:"left_in_open_ones"`
	CountedAt  string `json:"counted_at"`
	CountedBy  string `json:"counted_by"`
}

// TakeInventory makes the inventory of a day from that day's counts. Every place that holds something must have been
// counted that day, because the DEA wants what lay there, not what the books say.
func (b *Book) TakeInventory(ctx context.Context, agency, day, hour, by string) (*Inventory, error) {
	if hour != "opening" && hour != "closing" {
		return nil, no(400, "missing", "hour is opening or closing: the DEA wants to know which.")
	}
	if _, err := time.Parse(time.DateOnly, day); err != nil || strings.TrimSpace(by) == "" {
		return nil, no(400, "missing", "Name the day, and who takes the inventory.")
	}
	out := &Inventory{InventoryID: agency + "-" + day, Date: day, Hour: hour, MadeBy: by, Lines: []Lies{}}
	err := b.do(ctx, agency, func(t *tx) error {
		if day > t.day(t.now) {
			return no(400, "bad_date", "That day is still to come.")
		}
		begin, _ := time.ParseInLocation(time.DateOnly, day, t.a.zone)
		// The last count of the day in each place, or the first one for an inventory at opening.
		rows, err := t.Query(ctx, `SELECT DISTINCT ON (place_id) e.seq, e.place_id, e.at, e.person_id, e.body FROM events e WHERE agency_id=$1 AND type='count' AND at >= $2 AND at < $3 AND NOT EXISTS (SELECT 1 FROM voided x WHERE x.seq=e.seq)
			ORDER BY place_id, CASE WHEN $4 THEN at END ASC, at DESC, seq DESC`, agency, begin, begin.AddDate(0, 0, 1), hour == "opening")
		if err != nil {
			return err
		}
		type count struct {
			Seq   int64
			Place string
			At    time.Time
			By    string
			R     Record
		}
		counts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[count])
		if err != nil {
			return err
		}
		done := map[string]bool{}
		for _, c := range counts {
			done[c.Place] = true
			var ids []string
			for _, v := range c.R.Vials {
				ids = append(ids, v.VialID)
			}
			rows, err := t.Query(ctx, `SELECT v.vial_id, v.item_id, coalesce((SELECT sum(ev.amount) FROM event_vials ev JOIN events e USING (seq) WHERE ev.agency_id=$1 AND ev.vial_id=v.vial_id AND e.type IN ('give','waste') AND e.at <= $3 AND NOT EXISTS (SELECT 1 FROM voided x WHERE x.seq=e.seq)),0)::bigint FROM vials v WHERE v.agency_id=$1 AND v.vial_id=ANY($2) ORDER BY v.item_id, v.vial_id`, agency, ids, c.At)
			if err != nil {
				return err
			}
			type one struct {
				ID, Item string
				Taken    int64
			}
			list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
			if err != nil {
				return err
			}
			lines, left := map[string]*Lies{}, map[string]int64{}
			var order []string
			for _, v := range list {
				item := t.a.item(v.Item)
				if item == nil {
					return no(409, "unknown_drug", "%s was counted in %s and nobody wrote down what it is. Write down where it came from first.", v.ID, t.a.placeName(c.Place))
				}
				l := lines[v.Item]
				if l == nil {
					l = &Lies{PlaceID: c.Place, Place: t.a.placeName(c.Place), ItemID: v.Item, Name: item.Name, Form: item.Form, Schedule: item.Schedule, Each: item.Holds + " " + item.Unit, CountedAt: c.At.In(t.a.zone).Format(time.RFC3339), CountedBy: t.a.name(c.By)}
					if reg := t.a.registered(t.a.place(c.Place)); reg != nil {
						l.Registered = reg.PlaceID
					}
					lines[v.Item], order = l, append(order, v.Item)
				}
				if v.Taken > 0 {
					l.Open++
					left[v.Item] += max(0, item.holds-v.Taken)
					l.OpenLeft = vial.Amount(left[v.Item]) + " " + item.Unit
				} else {
					l.Closed++
				}
			}
			for _, id := range order {
				out.Lines = append(out.Lines, *lines[id])
			}
		}
		rows, err = t.Query(ctx, `SELECT DISTINCT place_id FROM vials WHERE agency_id=$1 AND status IN ('stock','open') AND place_id<>''`, agency)
		if err != nil {
			return err
		}
		holding, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		var not []string
		for _, p := range holding {
			if !done[p] {
				not = append(not, t.a.placeName(p))
			}
		}
		if len(not) > 0 {
			slices.Sort(not)
			return no(409, "not_counted", "These places were not counted on %s: %s. Count them first.", day, strings.Join(not, ", "))
		}
		slices.SortStableFunc(out.Lines, func(x, y Lies) int {
			return cmp.Or(cmp.Compare(x.Registered, y.Registered), cmp.Compare(x.Place, y.Place), cmp.Compare(x.Name, y.Name), cmp.Compare(x.ItemID, y.ItemID))
		})
		tag, err := t.Exec(ctx, `INSERT INTO inventories (inventory_id, agency_id, date, made_at, made_by, body) VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (agency_id, date) DO NOTHING`, out.InventoryID, agency, day, t.now, by, out)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return no(409, "already_there", "There is an inventory of %s already. It is never changed.", day)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (b *Book) Inventories(ctx context.Context, agency string) ([]Inventory, error) {
	rows, err := b.DB.Query(ctx, `SELECT body FROM inventories WHERE agency_id=$1 ORDER BY date DESC`, agency)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[Inventory])
	if out == nil {
		out = []Inventory{}
	}
	return out, err
}

// PDF prints an inventory with a sum for each registration.
func (v *Inventory) PDF(a *Agency) ([]byte, error) {
	made, _ := time.Parse(time.DateOnly, v.Date)
	p := paper.New("Inventory of controlled drugs", [2]string{a.Name, v.Date + ", at " + v.Hour + " of business"}, "Made-up data", made)
	for _, reg := range a.Places {
		if reg.Kind != "registered" {
			continue
		}
		p.Heading(reg.Name)
		p.Facts([]paper.Fact{{Name: "DEA number", Value: reg.DEA}, {Name: "Address", Value: reg.Address}, {Name: "Taken by", Value: v.MadeBy}})
		sums, order := map[string]*Lies{}, []string{}
		var rows [][]string
		for _, l := range v.Lines {
			if l.Registered != reg.PlaceID {
				continue
			}
			rows = append(rows, []string{l.Place, l.Name, l.Form, l.Schedule, l.Each, fmt.Sprint(l.Closed), fmt.Sprint(l.Open), l.OpenLeft, l.CountedBy})
			if sums[l.ItemID] == nil {
				c := l
				c.Closed, c.Open = 0, 0
				sums[l.ItemID], order = &c, append(order, l.ItemID)
			}
			sums[l.ItemID].Closed += l.Closed
			sums[l.ItemID].Open += l.Open
		}
		if len(rows) == 0 {
			p.Text("Nothing on hand.")
			continue
		}
		p.Table([]string{"Place", "Substance", "Form", "Schedule", "In each", "Containers", "Open", "Left in open", "Counted by"}, rows)
		slices.Sort(order)
		rows = nil
		for _, id := range order {
			s := sums[id]
			rows = append(rows, []string{s.Name, s.Form, s.Schedule, s.Each, fmt.Sprint(s.Closed), fmt.Sprint(s.Open)})
		}
		p.Heading("All places together")
		p.Table([]string{"Substance", "Form", "Schedule", "In each", "Containers", "Open"}, rows)
	}
	raw, _, err := p.Done()
	return raw, err
}

// Stock is what the log says lies in each place now.
type Stock struct {
	PlaceID   string     `json:"place_id"`
	ItemID    string     `json:"item_id"`
	Closed    int        `json:"containers"`
	Open      int        `json:"open_containers"`
	Expires   string     `json:"next_expires_on"`
	CountedAt *time.Time `json:"counted_at"`
	Vials     []string   `json:"vials"`
}

func (b *Book) Stock(ctx context.Context, agency string) ([]Stock, error) {
	rows, err := b.DB.Query(ctx, `SELECT place_id, item_id, count(*) FILTER (WHERE status='stock'), count(*) FILTER (WHERE status='open'), coalesce(min(expires_on)::text,''),
		(SELECT max(at) FROM events e WHERE e.agency_id=$1 AND e.type='count' AND e.place_id=v.place_id AND NOT EXISTS (SELECT 1 FROM voided x WHERE x.seq=e.seq)), array_agg(vial_id ORDER BY vial_id)
		FROM vials v WHERE agency_id=$1 AND status IN ('stock','open') GROUP BY place_id, item_id ORDER BY place_id, item_id`, agency)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Stock])
	if out == nil {
		out = []Stock{}
	}
	return out, err
}

// Life is one container and all that was written down about it.
type Life struct {
	VialID  string       `json:"vial_id"`
	ItemID  string       `json:"item_id"`
	Lot     string       `json:"lot"`
	Expires string       `json:"expires_on"`
	Status  string       `json:"status"`
	Place   string       `json:"place_id"`
	Left    string       `json:"left"`
	Given   string       `json:"given"`
	Wasted  string       `json:"wasted"`
	Trip    string       `json:"trip_id"`
	Missed  *time.Time   `json:"not_found_at"`
	Records []LifeRecord `json:"records"`
}

type LifeRecord struct {
	MessageID  string    `json:"message_id"`
	Type       string    `json:"type"`
	At         time.Time `json:"at"`
	ReceivedAt time.Time `json:"received_at"`
	By         string    `json:"by"`
	Witness    string    `json:"witness"`
	Place      string    `json:"place_id"`
	To         string    `json:"to_place_id"`
	Trip       string    `json:"trip_id"`
	Amount     string    `json:"amount"`
	Words      string    `json:"words"`
	TakenOut   string    `json:"taken_out_because"`
}

func (b *Book) Life(ctx context.Context, agency, id string) (*Life, error) {
	a := b.Set.agency(agency)
	if a == nil {
		return nil, no(404, "no_agency", "There is no agency %q in the setup.", agency)
	}
	l := &Life{Records: []LifeRecord{}}
	var left, given, wasted int64
	id = strings.ToUpper(strings.TrimSpace(id))
	err := b.DB.QueryRow(ctx, `SELECT vial_id, item_id, lot, coalesce(expires_on::text,''), status, place_id, remaining, given, wasted, trip_id, missed_at FROM vials WHERE agency_id=$1 AND vial_id=$2`, agency, id).Scan(&l.VialID, &l.ItemID, &l.Lot, &l.Expires, &l.Status, &l.Place, &left, &given, &wasted, &l.Trip, &l.Missed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "not_found", "Nobody has written down anything about %s.", id)
	}
	if err != nil {
		return nil, err
	}
	l.Left, l.Given, l.Wasted = vial.Amount(left), vial.Amount(given), vial.Amount(wasted)
	rows, err := b.DB.Query(ctx, `SELECT e.message_id, e.at, e.received_at, v.amount, e.body, coalesce((SELECT b.body->>'reason' FROM voided x JOIN events b ON b.seq=x.by_seq WHERE x.seq=e.seq),'') FROM event_vials v JOIN events e USING (seq) WHERE v.agency_id=$1 AND v.vial_id=$2 ORDER BY e.at, e.seq`, agency, id)
	if err != nil {
		return nil, err
	}
	type raw struct {
		ID           string
		At, Received time.Time
		Amount       int64
		R            Record
		Void         string
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[raw])
	for _, e := range list {
		r := LifeRecord{MessageID: e.ID, Type: e.R.Type, At: e.At, ReceivedAt: e.Received, By: a.name(e.R.By), Witness: a.name(e.R.Witness), Place: e.R.Place, To: e.R.To, Trip: e.R.Trip, TakenOut: e.Void, Words: strings.Trim(e.R.Manner+", "+e.R.Reason, ", ")}
		if e.Amount > 0 {
			r.Amount = vial.Amount(e.Amount)
		}
		if o := e.R.Outside; o != nil {
			r.Words = strings.Trim(o.Name+", "+r.Words, ", ")
		}
		l.Records = append(l.Records, r)
	}
	return l, err
}

// Hands is what one person did in a span of days. These are numbers and nothing more: who works most nights gives most doses.
type Hands struct {
	PersonID  string `json:"person_id"`
	Name      string `json:"name"`
	Opened    int    `json:"containers_used"`
	GivenPart int    `json:"part_given_percent"` // of what those containers held
	Alone     int    `json:"wasted_without_a_witness"`
	Missing   int    `json:"missing_after_they_had_it_last"`
}

func (b *Book) Hands(ctx context.Context, agency, from, to string) ([]Hands, error) {
	a := b.Set.agency(agency)
	if a == nil {
		return nil, no(404, "no_agency", "There is no agency %q in the setup.", agency)
	}
	begin, err1 := time.ParseInLocation(time.DateOnly, from, a.zone)
	end, err2 := time.ParseInLocation(time.DateOnly, to, a.zone)
	if err1 != nil || err2 != nil {
		return nil, no(400, "bad_date", "from and to are dates like 2026-12-31.")
	}
	rows, err := b.DB.Query(ctx, `WITH ev AS (SELECT e.* FROM events e WHERE agency_id=$1 AND at>=$2 AND at<$3 AND NOT EXISTS (SELECT 1 FROM voided x WHERE x.seq=e.seq)),
			g AS (SELECT DISTINCT e.person_id, v.vial_id FROM ev e JOIN event_vials v USING (seq) WHERE e.type='give'),
			u AS (SELECT g.person_id, count(*) n, sum(x.given)::float8 / nullif(sum(x.given+x.wasted+x.remaining),0) part FROM g JOIN vials x ON x.agency_id=$1 AND x.vial_id=g.vial_id GROUP BY 1),
			w AS (SELECT person_id, count(*) n FROM ev WHERE type='waste' AND (witness='' OR witness=person_id) GROUP BY 1),
			m AS (SELECT seen_by, count(*) n FROM vials WHERE agency_id=$1 AND status IN ('missing','lost') AND missed_at>=$2 AND missed_at<$3 GROUP BY 1)
		SELECT p.id, coalesce(u.n,0), coalesce(round(100*u.part),0)::int, coalesce(w.n,0), coalesce(m.n,0) FROM unnest($4::text[], $5::text[]) p(id,name) LEFT JOIN u ON u.person_id=p.id LEFT JOIN w ON w.person_id=p.id LEFT JOIN m ON m.seen_by=p.name
		WHERE u.n>0 OR w.n>0 OR m.n>0 ORDER BY 2 DESC, 1`, agency, begin, end.AddDate(0, 0, 1), ids(a), names(a))
	if err != nil {
		return nil, err
	}
	type line struct {
		ID                      string
		Used, Part, Alone, Miss int
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[line])
	out := []Hands{}
	for _, l := range list {
		out = append(out, Hands{l.ID, a.name(l.ID), l.Used, l.Part, l.Alone, l.Miss})
	}
	return out, err
}

func ids(a *Agency) (out []string) {
	for _, p := range a.People {
		out = append(out, p.PersonID)
	}
	return
}

func names(a *Agency) (out []string) {
	for _, p := range a.People {
		out = append(out, p.Name)
	}
	return
}
