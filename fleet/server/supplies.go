package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/fleet/plan"
)

// Item is something a vehicle carries.
type Item struct {
	ItemID      string   `json:"item_id" db:"item_id"`
	Name        string   `json:"name" db:"name"`
	Unit        string   `json:"unit" db:"unit"`
	Codes       []string `json:"codes" db:"codes"`               // RxNorm or SNOMED codes on a chart that mean one was used
	Dated       bool     `json:"dated" db:"dated"`               // has a lot number and an expiry date
	WantVehicle int64    `json:"want_vehicle" db:"want_vehicle"` // on each vehicle
	WantShelf   int64    `json:"want_shelf" db:"want_shelf"`
	LeastShelf  int64    `json:"least_shelf" db:"least_shelf"`
	Cents       int64    `json:"cents" db:"cents"` // for one
	Active      bool     `json:"active" db:"active"`
	GTINs       []string `json:"gtins" db:"gtins"` // the 14-digit numbers in the bar codes of its packages
}

func (s *Server) items(ctx context.Context, q db, agency string) ([]Item, error) {
	rows, err := q.Query(ctx, `SELECT item_id, name, unit, codes, dated, want_vehicle, want_shelf, least_shelf, cents, active, gtins FROM fleet.items WHERE agency_id=$1 ORDER BY active DESC, name, item_id`, agency)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[Item])
}

// SaveItem adds or changes one.
func (s *Server) SaveItem(ctx context.Context, agency, who string, v Item) (string, error) {
	v.Name, v.Unit = clip(v.Name, 100), clip(v.Unit, 30)
	if v.Name == "" || v.Unit == "" {
		return "", no(400, "no_name", "The item needs a name and a unit, such as each or vial.")
	}
	for _, n := range []int64{v.WantVehicle, v.WantShelf, v.LeastShelf} {
		if n < 0 || n > 100_000 {
			return "", no(400, "bad_number", "A number has to be from 0 to 100,000.")
		}
	}
	if v.Cents < 0 || v.Cents > 10_000_000 {
		return "", no(400, "bad_cost", "The price is not right.")
	}
	codes := []string{}
	for _, c := range v.Codes {
		if c = clip(c, 30); c != "" && !slices.Contains(codes, c) {
			codes = append(codes, c)
		}
	}
	gtins := []string{}
	for _, g := range v.GTINs {
		if g = strings.TrimSpace(g); g == "" {
			continue
		}
		g, ok := GTIN(g)
		if !ok {
			return "", no(400, "bad_gtin", "%s is not a bar code number. One of its digits checks the others.", clip(g, 40))
		}
		if !slices.Contains(gtins, g) {
			gtins = append(gtins, g)
		}
	}
	id := v.ItemID
	return id, s.do(ctx, agency, who, "item_saved", "", v.Name, func(tx pgx.Tx) error {
		if err := freeGTIN(ctx, tx, agency, id, gtins); err != nil {
			return err
		}
		var other string
		err := tx.QueryRow(ctx, `SELECT name FROM fleet.items WHERE agency_id=$1 AND active AND item_id<>$2 AND codes && $3 LIMIT 1`, agency, id, codes).Scan(&other)
		if err == nil && (id == "" || v.Active) {
			return no(409, "code_taken", "%s already counts one of these codes. One use on a chart may count for one item only.", other)
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if id == "" {
			id = newID("ITM")
			_, err := tx.Exec(ctx, `INSERT INTO fleet.items (item_id, agency_id, name, unit, codes, dated, want_vehicle, want_shelf, least_shelf, cents, gtins) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, id, agency, v.Name, v.Unit, codes, v.Dated, v.WantVehicle, v.WantShelf, v.LeastShelf, v.Cents, gtins)
			return err
		}
		got, err := tx.Exec(ctx, `UPDATE fleet.items SET name=$3, unit=$4, codes=$5, dated=$6, want_vehicle=$7, want_shelf=$8, least_shelf=$9, cents=$10, active=$11, gtins=$12 WHERE agency_id=$1 AND item_id=$2`, agency, id, v.Name, v.Unit, codes, v.Dated, v.WantVehicle, v.WantShelf, v.LeastShelf, v.Cents, v.Active, gtins)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_item", "There is no such item.")
		}
		return err
	})
}

// GTIN checks the number in a bar code and makes it 14 digits long.
func GTIN(g string) (string, bool) {
	if n := len(g); n != 8 && n != 12 && n != 13 && n != 14 {
		return g, false
	}
	long := strings.Repeat("0", 14-len(g)) + g
	sum := 0
	for i, c := range []byte(long) {
		if c < '0' || c > '9' {
			return g, false
		}
		if i%2 == 0 {
			sum += 3 * int(c-'0')
		} else {
			sum += int(c - '0')
		}
	}
	return long, sum%10 == 0
}

// freeGTIN makes sure that no other item has one of these numbers.
func freeGTIN(ctx context.Context, tx pgx.Tx, agency, item string, gtins []string) error {
	var other string
	err := tx.QueryRow(ctx, `SELECT name FROM fleet.items WHERE agency_id=$1 AND item_id<>$2 AND gtins && $3 LIMIT 1`, agency, item, gtins).Scan(&other)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err == nil {
		return no(409, "gtin_taken", "This bar code belongs to %s.", other)
	}
	return err
}

// Place is a vehicle or a shelf that holds supplies.
type Place struct {
	PlaceID   string     `json:"place_id" db:"place_id"`
	Name      string     `json:"name" db:"name"`
	VehicleID string     `json:"vehicle_id" db:"vehicle_id"` // blank for a shelf
	Active    bool       `json:"active" db:"active"`
	CountedAt *time.Time `json:"counted_at" db:"counted_at"`
}

func (s *Server) places(ctx context.Context, q db, agency string) ([]Place, error) {
	rows, err := q.Query(ctx, `SELECT p.place_id, p.name, coalesce(p.vehicle_id,'') AS vehicle_id, p.active AND coalesce(v.active,true) AS active, p.counted_at FROM fleet.places p LEFT JOIN fleet.vehicles v USING (vehicle_id) WHERE p.agency_id=$1 ORDER BY p.vehicle_id IS NOT NULL, p.name, p.place_id`, agency)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[Place])
}

func (s *Server) oneOf(ctx context.Context, q db, agency, place string) (Place, error) {
	list, err := s.places(ctx, q, agency)
	if err != nil {
		return Place{}, err
	}
	i := slices.IndexFunc(list, func(p Place) bool { return p.PlaceID == place })
	if i < 0 {
		return Place{}, no(404, "no_place", "There is no such place.")
	}
	return list[i], nil
}

// SaveShelf adds or renames a shelf.
func (s *Server) SaveShelf(ctx context.Context, agency, who string, p Place) (string, error) {
	p.Name = clip(p.Name, 60)
	if p.Name == "" {
		return "", no(400, "no_name", "The shelf needs a name.")
	}
	id := p.PlaceID
	return id, s.do(ctx, agency, who, "shelf_saved", "", p.Name, func(tx pgx.Tx) error {
		if id == "" {
			id = newID("PLC")
			_, err := tx.Exec(ctx, `INSERT INTO fleet.places (place_id, agency_id, name) VALUES ($1,$2,$3)`, id, agency, p.Name)
			return err
		}
		var n int64
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(n),0)::bigint FROM fleet.stock WHERE place_id=$1`, id).Scan(&n); err != nil {
			return err
		}
		if !p.Active && n > 0 {
			return no(409, "not_empty", "There are still supplies on this shelf. Move them first.")
		}
		got, err := tx.Exec(ctx, `UPDATE fleet.places SET name=$3, active=$4 WHERE agency_id=$1 AND place_id=$2 AND vehicle_id IS NULL`, agency, id, p.Name, p.Active)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_place", "There is no such shelf.")
		}
		return err
	})
}

// Held is a lot in a place.
type Held struct {
	PlaceID string `json:"place_id" db:"place_id"`
	ItemID  string `json:"item_id" db:"item_id"`
	LotID   string `json:"lot_id" db:"lot_id"`
	Lot     string `json:"lot" db:"lot"`
	Expires string `json:"expires" db:"expires"` // blank when it does not expire
	N       int64  `json:"n" db:"n"`
	Days    *int64 `json:"days_left" db:"-"`
}

func (s *Server) stock(ctx context.Context, q db, agency, place string) ([]Held, error) {
	rows, err := q.Query(ctx, `SELECT k.place_id, l.item_id, k.lot_id, l.lot, coalesce(to_char(l.expires,'YYYY-MM-DD'),'') AS expires, k.n FROM fleet.stock k JOIN fleet.lots l USING (lot_id) JOIN fleet.places p USING (place_id) WHERE p.agency_id=$1 AND ($2='' OR k.place_id=$2) ORDER BY l.expires NULLS LAST, l.lot, k.place_id`, agency, place)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByName[Held])
	for i := range list {
		if d, err := time.Parse(isoDay, list[i].Expires); err == nil {
			n := plan.DaysTo(s.today(), d)
			list[i].Days = &n
		}
	}
	return list, err
}

func lots(list []Held, place, item string) []plan.Lot {
	var out []plan.Lot
	for _, h := range list {
		if h.PlaceID == place && h.ItemID == item {
			l := plan.Lot{ID: h.LotID, N: h.N}
			if d, err := time.Parse(isoDay, h.Expires); err == nil {
				l.Expires = &d
			}
			out = append(out, l)
		}
	}
	return out
}

// lot finds or makes a lot.
func (s *Server) lot(ctx context.Context, tx pgx.Tx, item Item, number, expires string) (string, error) {
	number = strings.ToUpper(clip(number, 60))
	var d *time.Time
	if expires != "" {
		t, err := date(expires)
		if err != nil {
			return "", err
		}
		d = &t
	}
	if item.Dated && (number == "" || d == nil) {
		return "", no(400, "no_lot", "%s needs a lot number and an expiry date. Both are on the package.", item.Name)
	}
	if !item.Dated {
		number, d = "", nil
	}
	var id string
	err := tx.QueryRow(ctx, `SELECT lot_id FROM fleet.lots WHERE item_id=$1 AND lot=$2 AND expires IS NOT DISTINCT FROM $3`, item.ItemID, number, d).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		id = newID("LOT")
		_, err = tx.Exec(ctx, `INSERT INTO fleet.lots VALUES ($1,$2,$3,$4)`, id, item.ItemID, number, d)
	}
	return id, err
}

type move struct {
	item, lot, from, to, why, trip, note string
	n                                    int64
	at                                   time.Time
}

// put does one move: the books and the stock change together or not at all.
func (s *Server) put(ctx context.Context, tx pgx.Tx, agency, who string, m move) error {
	null := func(v string) *string {
		if v == "" {
			return nil
		}
		return &v
	}
	if m.at.IsZero() {
		m.at = s.Now()
	}
	if _, err := tx.Exec(ctx, `INSERT INTO fleet.moves (agency_id, at, item_id, lot_id, from_place, to_place, n, why, by_whom, trip_id, note) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, agency, m.at, m.item, null(m.lot), null(m.from), null(m.to), m.n, m.why, who, m.trip, clip(m.note, 300)); err != nil {
		return err
	}
	if m.lot == "" { // used, and not on the books: nothing to take from
		return nil
	}
	if m.from != "" {
		var left int64
		err := tx.QueryRow(ctx, `SELECT n FROM fleet.stock WHERE place_id=$1 AND lot_id=$2 FOR UPDATE`, m.from, m.lot).Scan(&left)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && left < m.n {
			return no(409, "not_there", "There are not that many there any more. Load the page again.")
		}
		if err != nil {
			return err
		}
		if left == m.n {
			_, err = tx.Exec(ctx, `DELETE FROM fleet.stock WHERE place_id=$1 AND lot_id=$2`, m.from, m.lot)
		} else {
			_, err = tx.Exec(ctx, `UPDATE fleet.stock SET n=n-$3 WHERE place_id=$1 AND lot_id=$2`, m.from, m.lot, m.n)
		}
		if err != nil {
			return err
		}
	}
	if m.to != "" {
		if _, err := tx.Exec(ctx, `INSERT INTO fleet.stock VALUES ($1,$2,$3) ON CONFLICT (place_id, lot_id) DO UPDATE SET n=fleet.stock.n+EXCLUDED.n`, m.to, m.lot, m.n); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) item(ctx context.Context, q db, agency, id string) (Item, error) {
	list, err := s.items(ctx, q, agency)
	if err != nil {
		return Item{}, err
	}
	i := slices.IndexFunc(list, func(x Item) bool { return x.ItemID == id })
	if i < 0 {
		return Item{}, no(404, "no_item", "There is no such item.")
	}
	return list[i], nil
}

// Receive puts new supplies in a place. gtin is the bar code's number, when there was
// one: the item keeps it, and the next scan finds the item by itself.
func (s *Server) Receive(ctx context.Context, agency, who, place, item, lot, expires string, n int64, note, gtin string) error {
	if gtin != "" {
		g, ok := GTIN(gtin)
		if !ok {
			return no(400, "bad_gtin", "The bar code was not read well. Scan it again.")
		}
		gtin = g
	}
	if n < 1 || n > 100_000 {
		return no(400, "bad_number", "How many? It has to be 1 or more.")
	}
	return s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		p, err := s.oneOf(ctx, tx, agency, place)
		if err != nil {
			return err
		}
		it, err := s.item(ctx, tx, agency, item)
		if err != nil {
			return err
		}
		id, err := s.lot(ctx, tx, it, lot, expires)
		if err != nil {
			return err
		}
		if expires != "" && it.Dated {
			if d, _ := date(expires); d.Before(s.today()) {
				return no(400, "expired", "This expired on %s. Send it back.", expires)
			}
		}
		if err := s.put(ctx, tx, agency, who, move{item: item, lot: id, to: p.PlaceID, n: n, why: "received", note: note}); err != nil {
			return err
		}
		if gtin != "" && !slices.Contains(it.GTINs, gtin) {
			if err := freeGTIN(ctx, tx, agency, item, []string{gtin}); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE fleet.items SET gtins=array_append(gtins,$2) WHERE item_id=$1`, item, gtin); err != nil {
				return err
			}
		}
		// It fills what was ordered, the oldest order first.
		_, err = tx.Exec(ctx, `UPDATE fleet.orders o SET left_n=o.left_n-x.take, closed=CASE WHEN o.left_n=x.take THEN 'came' ELSE '' END FROM (
			SELECT order_id, greatest(0, least(left_n, $3::bigint-(sum(left_n) OVER (ORDER BY at, order_id)-left_n)))::bigint AS take FROM fleet.orders WHERE agency_id=$1 AND item_id=$2 AND left_n>0) x WHERE o.order_id=x.order_id AND x.take>0`, agency, item, n)
		return err
	})
}

// Ordered writes down what was ordered, so that nobody orders it again.
func (s *Server) Ordered(ctx context.Context, agency, who string, items map[string]int64) error {
	if len(items) == 0 || len(items) > 2000 {
		return no(400, "nothing", "Nothing was ordered.")
	}
	return s.do(ctx, agency, who, "ordered", "", plural(len(items), "item"), func(tx pgx.Tx) error {
		for id, n := range items {
			if n < 1 || n > 100_000 {
				return no(400, "bad_number", "How many? It has to be 1 or more.")
			}
			if _, err := s.item(ctx, tx, agency, id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO fleet.orders (order_id, agency_id, item_id, n, left_n, at, by_whom) VALUES ($1,$2,$3,$4,$4,$5,$6)`, newID("ORD"), agency, id, n, s.Now(), who); err != nil {
				return err
			}
		}
		return nil
	})
}

// NotComing closes an order, or what is left of it.
func (s *Server) NotComing(ctx context.Context, agency, who, id string) error {
	return s.do(ctx, agency, who, "order_closed", "", id, func(tx pgx.Tx) error {
		got, err := tx.Exec(ctx, `UPDATE fleet.orders SET left_n=0, closed='not coming' WHERE agency_id=$1 AND order_id=$2 AND left_n>0`, agency, id)
		if err == nil && got.RowsAffected() == 0 {
			return no(409, "closed", "This order is closed already.")
		}
		return err
	})
}

// Coming is an order that has not come, or not all of it.
type Coming struct {
	OrderID string    `json:"order_id"`
	ItemID  string    `json:"item_id"`
	N       int64     `json:"n"`
	Left    int64     `json:"left"`
	At      time.Time `json:"at"`
	Who     string    `json:"by"`
	Late    bool      `json:"late"` // more than twice the usual days
}

func (s *Server) coming(ctx context.Context, agency string, lead int64) ([]Coming, error) {
	rows, err := s.DB.Query(ctx, `SELECT order_id, item_id, n, left_n, at, by_whom, at<$2 FROM fleet.orders WHERE agency_id=$1 AND left_n>0 ORDER BY at, order_id`, agency, s.Now().AddDate(0, 0, -int(max(lead*2, 3))))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Coming])
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// Move takes supplies from one place to another, or out of the books.
func (s *Server) Move(ctx context.Context, agency, who, from, to, lotID string, n int64, why, note string) error {
	if n < 1 {
		return no(400, "bad_number", "How many? It has to be 1 or more.")
	}
	if to != "" {
		why = "moved"
	} else if !slices.Contains([]string{"used", "expired", "damaged", "recalled"}, why) {
		return no(400, "bad_why", "Say where it goes, or why it is gone: used, expired, damaged or recalled.")
	}
	if from == to {
		return no(400, "same_place", "It is there already.")
	}
	return s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		for _, p := range []string{from, to} {
			if p == "" {
				continue
			}
			if _, err := s.oneOf(ctx, tx, agency, p); err != nil {
				return err
			}
		}
		var item string
		err := tx.QueryRow(ctx, `SELECT l.item_id FROM fleet.lots l JOIN fleet.items i USING (item_id) WHERE l.lot_id=$1 AND i.agency_id=$2`, lotID, agency).Scan(&item)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "no_lot", "There is no such lot.")
		}
		if err != nil {
			return err
		}
		return s.put(ctx, tx, agency, who, move{item: item, lot: lotID, from: from, to: to, n: n, why: why, note: note})
	})
}

// wants gives how many of each item a place should have.
func (s *Server) wants(ctx context.Context, q db, agency string, items []Item, places []Place) (map[string]map[string]int64, error) {
	out := map[string]map[string]int64{}
	for _, p := range places {
		out[p.PlaceID] = map[string]int64{}
		for _, i := range items {
			if !i.Active || !p.Active {
				continue
			}
			if p.VehicleID != "" {
				out[p.PlaceID][i.ItemID] = i.WantVehicle
			} else {
				out[p.PlaceID][i.ItemID] = i.WantShelf
			}
		}
	}
	rows, err := q.Query(ctx, `SELECT w.place_id, w.item_id, w.want FROM fleet.wants w JOIN fleet.places p USING (place_id) WHERE p.agency_id=$1`, agency)
	if err != nil {
		return nil, err
	}
	var p, i string
	var n int64
	_, err = pgx.ForEachRow(rows, []any{&p, &i, &n}, func() error {
		if _, ok := out[p][i]; ok {
			out[p][i] = n
		}
		return nil
	})
	return out, err
}

// Want sets how many one place should have, or, with nil, goes back to the item's own number.
func (s *Server) Want(ctx context.Context, agency, who, place, item string, n *int64) error {
	if n != nil && (*n < 0 || *n > 100_000) {
		return no(400, "bad_number", "A number has to be from 0 to 100,000.")
	}
	return s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		if _, err := s.oneOf(ctx, tx, agency, place); err != nil {
			return err
		}
		if _, err := s.item(ctx, tx, agency, item); err != nil {
			return err
		}
		if n == nil {
			_, err := tx.Exec(ctx, `DELETE FROM fleet.wants WHERE place_id=$1 AND item_id=$2`, place, item)
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO fleet.wants VALUES ($1,$2,$3) ON CONFLICT (place_id, item_id) DO UPDATE SET want=EXCLUDED.want`, place, item, *n)
		return err
	})
}

// Line is one item in one place: what is there, what should be, and what to bring.
type Line struct {
	ItemID string `json:"item_id"`
	Want   int64  `json:"want"`
	Good   int64  `json:"good"`
	Old    int64  `json:"expired"`
	Bring  int64  `json:"bring"`
	Lots   []Held `json:"lots"`
}

// sheet lists the items of one place.
func (s *Server) sheet(items []Item, want map[string]int64, held []Held, place string) []Line {
	out := []Line{}
	for _, i := range items {
		l := Line{ItemID: i.ItemID, Want: want[i.ItemID], Lots: []Held{}}
		for _, h := range held {
			if h.PlaceID == place && h.ItemID == i.ItemID {
				l.Lots = append(l.Lots, h)
			}
		}
		l.Good, l.Old = plan.Count(lots(held, place, i.ItemID), s.today())
		if l.Want == 0 && l.Good+l.Old == 0 {
			continue
		}
		l.Bring = max(0, l.Want-l.Good)
		out = append(out, l)
	}
	return out
}

// Sheet gives one place with its items.
func (s *Server) Sheet(ctx context.Context, agency, place string) (map[string]any, error) {
	p, err := s.oneOf(ctx, s.DB, agency, place)
	if err != nil {
		return nil, err
	}
	items, err := s.items(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	held, err := s.stock(ctx, s.DB, agency, place)
	if err != nil {
		return nil, err
	}
	want, err := s.wants(ctx, s.DB, agency, items, []Place{p})
	if err != nil {
		return nil, err
	}
	short, err := s.unbooked(ctx, agency, place)
	return map[string]any{"place": p, "lines": s.sheet(items, want[place], held, place), "not_on_books": short}, err
}

// Unbooked is something a chart says was used and the books did not have.
type Unbooked struct {
	PlaceID string `json:"place_id"`
	ItemID  string `json:"item_id"`
	N       int64  `json:"n"`
}

func (s *Server) unbooked(ctx context.Context, agency, place string) ([]Unbooked, error) {
	rows, err := s.DB.Query(ctx, `SELECT p.place_id, m.item_id, sum(CASE WHEN m.to_place IS NOT NULL THEN -m.n ELSE m.n END)::bigint FROM fleet.moves m JOIN fleet.places p ON p.place_id=coalesce(m.from_place, m.to_place) WHERE m.agency_id=$1 AND m.lot_id IS NULL AND m.why<>'before_count' AND ($2='' OR p.place_id=$2) AND (p.counted_at IS NULL OR m.at>p.counted_at) GROUP BY 1,2 HAVING sum(CASE WHEN m.to_place IS NOT NULL THEN -m.n ELSE m.n END)>0 ORDER BY 3 DESC, 1, 2`, agency, place)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Unbooked])
}

// Restock brings a vehicle what it needs from a shelf, the lots that expire first
// before the others, and says what the shelf did not have. only may name items and how
// many; nil means everything on the list.
func (s *Server) Restock(ctx context.Context, agency, who, place, shelf string, only map[string]int64) (moved []Held, short []Unbooked, err error) {
	moved, short = []Held{}, []Unbooked{}
	return moved, short, s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		p, err := s.oneOf(ctx, tx, agency, place)
		if err != nil {
			return err
		}
		from, err := s.oneOf(ctx, tx, agency, shelf)
		if err != nil {
			return err
		}
		if p.PlaceID == from.PlaceID {
			return no(400, "same_place", "It is there already.")
		}
		items, err := s.items(ctx, tx, agency)
		if err != nil {
			return err
		}
		held, err := s.stock(ctx, tx, agency, "")
		if err != nil {
			return err
		}
		want, err := s.wants(ctx, tx, agency, items, []Place{p})
		if err != nil {
			return err
		}
		for _, l := range s.sheet(items, want[place], held, place) {
			n := l.Bring
			if only != nil {
				if n = only[l.ItemID]; n < 0 || n > 100_000 {
					return no(400, "bad_number", "A number has to be from 0 to 100,000.")
				}
			}
			if n == 0 {
				continue
			}
			got, missing := plan.Take(lots(held, shelf, l.ItemID), n, s.today(), false)
			for _, g := range got {
				if err := s.put(ctx, tx, agency, who, move{item: l.ItemID, lot: g.ID, from: shelf, to: place, n: g.N, why: "moved"}); err != nil {
					return err
				}
				i := slices.IndexFunc(held, func(h Held) bool { return h.LotID == g.ID && h.PlaceID == shelf })
				h := held[i]
				h.PlaceID, h.N = place, g.N
				moved = append(moved, h)
			}
			if missing > 0 {
				short = append(short, Unbooked{shelf, l.ItemID, missing})
			}
		}
		return nil
	})
}

// CountLine is what a person found.
type CountLine struct {
	ItemID  string `json:"item_id"`
	Lot     string `json:"lot"`
	Expires string `json:"expires"`
	N       int64  `json:"n"`
}

// CountPlace sets a place to what a person counted. items lists every item that was
// counted, so that one with no line is known to be gone and one not counted stays.
func (s *Server) CountPlace(ctx context.Context, agency, who, place string, items []string, lines []CountLine) (changes int, err error) {
	if len(items) == 0 || len(items) > 2000 || len(lines) > 5000 {
		return 0, no(400, "bad_count", "Nothing was counted.")
	}
	return changes, s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		p, err := s.oneOf(ctx, tx, agency, place)
		if err != nil {
			return err
		}
		held, err := s.stock(ctx, tx, agency, place)
		if err != nil {
			return err
		}
		all, err := s.items(ctx, tx, agency)
		if err != nil {
			return err
		}
		have := map[string]int64{}
		itemOf := map[string]string{}
		for _, h := range held {
			if slices.Contains(items, h.ItemID) {
				have[h.LotID] = h.N
				itemOf[h.LotID] = h.ItemID
			}
		}
		found := map[string]int64{}
		for _, l := range lines {
			if l.N < 0 || l.N > 100_000 {
				return no(400, "bad_number", "A number has to be from 0 to 100,000.")
			}
			if !slices.Contains(items, l.ItemID) {
				return no(400, "bad_count", "A line is for an item that was not counted.")
			}
			i := slices.IndexFunc(all, func(x Item) bool { return x.ItemID == l.ItemID })
			if i < 0 {
				return no(404, "no_item", "There is no such item.")
			}
			if l.N == 0 {
				continue
			}
			id, err := s.lot(ctx, tx, all[i], l.Lot, l.Expires)
			if err != nil {
				return err
			}
			found[id] += l.N
			itemOf[id] = l.ItemID
		}
		var ids []string
		for id := range itemOf {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			switch d := found[id] - have[id]; {
			case d > 0:
				err = s.put(ctx, tx, agency, who, move{item: itemOf[id], lot: id, to: place, n: d, why: "counted"})
			case d < 0:
				err = s.put(ctx, tx, agency, who, move{item: itemOf[id], lot: id, from: place, n: -d, why: "counted"})
			default:
				continue
			}
			if err != nil {
				return err
			}
			changes++
		}
		if _, err := tx.Exec(ctx, `UPDATE fleet.places SET counted_at=$2 WHERE place_id=$1`, place, s.Now()); err != nil {
			return err
		}
		return s.event(ctx, tx, agency, who, "counted", p.VehicleID, p.Name)
	})
}

// Use sets what one trip used from a place, by item. Called again for a corrected chart,
// it books only the difference. A chart does not say which lot, so the one that expires
// first is taken; what the books do not have is written down as such. When the place was
// counted after at, the count has seen it already and the stock stays as it is.
func (s *Server) Use(ctx context.Context, agency, trip, place string, at time.Time, uses map[string]int64) error {
	on := at.In(s.Zone).Format(isoDay)
	return s.do(ctx, agency, "chart", "", "", "", func(tx pgx.Tx) error {
		var counted *time.Time
		if err := tx.QueryRow(ctx, `SELECT counted_at FROM fleet.places WHERE place_id=$1 AND agency_id=$2`, place, agency).Scan(&counted); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT item_id, place_id, n FROM fleet.uses WHERE agency_id=$1 AND trip_id=$2`, agency, trip)
		if err != nil {
			return err
		}
		type was struct {
			Item, Place string
			N           int64
		}
		before, err := pgx.CollectRows(rows, pgx.RowToStructByPos[was])
		if err != nil {
			return err
		}
		old := map[string]was{}
		var ids []string
		for _, b := range before {
			old[b.Item] = b
			ids = append(ids, b.Item)
		}
		for id := range uses {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		for _, id := range ids {
			n, b := uses[id], old[id]
			if b.N > 0 && (b.Place != place || n < b.N) { // the chart was corrected: less, or another vehicle
				back := b.N - n
				if b.Place != place {
					back = b.N
				}
				if err := s.giveBack(ctx, tx, agency, trip, id, b.Place, back, at); err != nil {
					return err
				}
				if b.Place != place {
					b.N = 0
				} else {
					b.N = n
				}
			}
			if n > b.N && counted != nil && at.Before(*counted) {
				if err := s.put(ctx, tx, agency, "chart", move{item: id, from: place, n: n - b.N, why: "before_count", trip: trip}); err != nil {
					return err
				}
			} else if n > b.N {
				held, err := s.stock(ctx, tx, agency, place)
				if err != nil {
					return err
				}
				from, short := plan.Take(lots(held, place, id), n-b.N, s.today(), true)
				for _, l := range from {
					if err := s.put(ctx, tx, agency, "chart", move{item: id, lot: l.ID, from: place, n: l.N, why: "used", trip: trip}); err != nil {
						return err
					}
				}
				if short > 0 {
					if err := s.put(ctx, tx, agency, "chart", move{item: id, from: place, n: short, why: "not_on_books", trip: trip}); err != nil {
						return err
					}
				}
			}
			if n > 0 {
				_, err = tx.Exec(ctx, `INSERT INTO fleet.uses VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (agency_id, trip_id, item_id) DO UPDATE SET place_id=EXCLUDED.place_id, n=EXCLUDED.n, on_date=EXCLUDED.on_date`, agency, trip, id, place, n, on)
			} else {
				_, err = tx.Exec(ctx, `DELETE FROM fleet.uses WHERE agency_id=$1 AND trip_id=$2 AND item_id=$3`, agency, trip, id)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// giveBack undoes part of what a trip used, newest first, from the lots it was booked on.
func (s *Server) giveBack(ctx context.Context, tx pgx.Tx, agency, trip, item, place string, n int64, at time.Time) error {
	var counted *time.Time
	if err := tx.QueryRow(ctx, `SELECT counted_at FROM fleet.places WHERE place_id=$1`, place).Scan(&counted); err != nil {
		return err
	}
	if counted != nil && at.Before(*counted) { // the count has seen how many there really are
		return s.put(ctx, tx, agency, "chart", move{item: item, to: place, n: n, why: "before_count", trip: trip})
	}
	rows, err := tx.Query(ctx, `SELECT coalesce(lot_id,''), sum(CASE WHEN to_place IS NOT NULL THEN -n ELSE n END)::bigint, max(move_id) FROM fleet.moves WHERE agency_id=$1 AND trip_id=$2 AND item_id=$3 AND coalesce(from_place,to_place)=$4 AND why IN ('used','given_back','not_on_books','before_count') GROUP BY 1 ORDER BY 3 DESC`, agency, trip, item, place)
	if err != nil {
		return err
	}
	type part struct {
		Lot  string
		N    int64
		Last int64
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[part])
	if err != nil {
		return err
	}
	// What was never on the books goes first: there is nothing to put back.
	slices.SortStableFunc(list, func(a, b part) int { return cmp.Compare(btoi(a.Lot != ""), btoi(b.Lot != "")) })
	for _, p := range list {
		t := min(n, p.N)
		if t <= 0 {
			continue
		}
		n -= t
		if p.Lot == "" {
			if err := s.put(ctx, tx, agency, "chart", move{item: item, to: place, n: t, why: "given_back", trip: trip}); err != nil {
				return err
			}
			continue
		}
		if err := s.put(ctx, tx, agency, "chart", move{item: item, lot: p.Lot, to: place, n: t, why: "given_back", trip: trip}); err != nil {
			return err
		}
	}
	return nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// OrderLine is one item to order.
type OrderLine struct {
	ItemID string `json:"item_id"`
	Shelf  int64  `json:"on_shelves"`   // good ones on all shelves
	Bring  int64  `json:"for_vehicles"` // that vehicles are waiting for
	Coming int64  `json:"coming"`       // ordered before and not here yet
	Used   int64  `json:"used_90_days"`
	N      int64  `json:"order"`
	Cents  int64  `json:"cents"`
}

// Supplies is the whole picture: what each vehicle needs, what expires, what to order.
func (s *Server) Supplies(ctx context.Context, agency string) (map[string]any, error) {
	set, _, err := s.settings(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	items, err := s.items(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	places, err := s.places(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	held, err := s.stock(ctx, s.DB, agency, "")
	if err != nil {
		return nil, err
	}
	want, err := s.wants(ctx, s.DB, agency, items, places)
	if err != nil {
		return nil, err
	}
	type sum struct {
		PlaceID string `json:"place_id"`
		Items   int    `json:"items"`   // kinds of things to bring
		Expired int64  `json:"expired"` // single ones past their date
		Lines   []Line `json:"lines"`   // only what is needed
	}
	need := []sum{}
	bring := map[string]int64{}
	shelf := map[string]int64{}
	for _, p := range places {
		if !p.Active {
			continue
		}
		x := sum{PlaceID: p.PlaceID, Lines: []Line{}}
		for _, l := range s.sheet(items, want[p.PlaceID], held, p.PlaceID) {
			if p.VehicleID == "" {
				shelf[l.ItemID] += l.Good
			} else {
				bring[l.ItemID] += l.Bring
			}
			x.Expired += l.Old
			if p.VehicleID != "" && l.Bring > 0 {
				x.Items++
				x.Lines = append(x.Lines, l)
			}
		}
		if x.Items > 0 || x.Expired > 0 {
			need = append(need, x)
		}
	}
	soon := []Held{}
	for _, h := range held {
		if h.Days != nil && *h.Days <= set.ExpireWarn {
			soon = append(soon, h)
		}
	}
	slices.SortStableFunc(soon, func(a, b Held) int { return cmp.Compare(*a.Days, *b.Days) })
	rows, err := s.DB.Query(ctx, `SELECT item_id, sum(CASE WHEN to_place IS NOT NULL THEN -n ELSE n END)::bigint, greatest(1, least(90, extract(day FROM $2::timestamptz-min(at))::int+1))::bigint FROM fleet.moves WHERE agency_id=$1 AND why IN ('used','not_on_books','before_count','given_back') AND at>$2::timestamptz-interval '90 days' GROUP BY 1`, agency, s.Now())
	if err != nil {
		return nil, err
	}
	used, days := map[string]int64{}, map[string]int64{}
	var id string
	var n, d int64
	if _, err := pgx.ForEachRow(rows, []any{&id, &n, &d}, func() error { used[id], days[id] = n, max(d, 14); return nil }); err != nil {
		return nil, err
	}
	coming, err := s.coming(ctx, agency, set.LeadDays)
	if err != nil {
		return nil, err
	}
	onWay := map[string]int64{}
	for _, c := range coming {
		onWay[c.ItemID] += c.Left
	}
	order := []OrderLine{}
	for _, i := range items {
		if !i.Active {
			continue
		}
		have := shelf[i.ItemID] - bring[i.ItemID] + onWay[i.ItemID] // what the vehicles take next is as good as gone
		if n := plan.Order(have, i.LeastShelf, i.WantShelf, used[i.ItemID], days[i.ItemID], set.LeadDays); n > 0 {
			order = append(order, OrderLine{i.ItemID, shelf[i.ItemID], bring[i.ItemID], onWay[i.ItemID], used[i.ItemID], n, n * i.Cents})
		}
	}
	short, err := s.unbooked(ctx, agency, "")
	return map[string]any{"items": items, "places": places, "need": need, "soon": soon, "order": order, "coming": coming, "not_on_books": short, "settings": set}, err
}

// FindLot says where a lot is and which trips may have used it, for a recall.
func (s *Server) FindLot(ctx context.Context, agency, words string) (map[string]any, error) {
	words = strings.ToUpper(clip(words, 60))
	if len(words) < 2 {
		return nil, no(400, "too_short", "Type at least two characters of the lot number.")
	}
	rows, err := s.DB.Query(ctx, `SELECT l.lot_id, l.item_id, l.lot, coalesce(to_char(l.expires,'YYYY-MM-DD'),'') FROM fleet.lots l JOIN fleet.items i USING (item_id) WHERE i.agency_id=$1 AND position($2 in l.lot)>0 ORDER BY l.lot, i.name LIMIT 50`, agency, words)
	if err != nil {
		return nil, err
	}
	type found struct {
		LotID   string `json:"lot_id"`
		ItemID  string `json:"item_id"`
		Lot     string `json:"lot"`
		Expires string `json:"expires"`
		Here    []Held `json:"here"`
		Trips   []any  `json:"trips"`
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (found, error) {
		f := found{Here: []Held{}, Trips: []any{}}
		return f, r.Scan(&f.LotID, &f.ItemID, &f.Lot, &f.Expires)
	})
	if err != nil {
		return nil, err
	}
	held, err := s.stock(ctx, s.DB, agency, "")
	if err != nil {
		return nil, err
	}
	for i := range list {
		f := &list[i]
		for _, h := range held {
			if h.LotID == f.LotID {
				f.Here = append(f.Here, h)
			}
		}
		rows, err := s.DB.Query(ctx, `SELECT trip_id, to_char(min(at) AT TIME ZONE 'UTC','YYYY-MM-DD'), sum(CASE WHEN to_place IS NOT NULL THEN -n ELSE n END)::bigint FROM fleet.moves WHERE agency_id=$1 AND lot_id=$2 AND trip_id<>'' GROUP BY 1 HAVING sum(CASE WHEN to_place IS NOT NULL THEN -n ELSE n END)>0 ORDER BY 2 DESC LIMIT 500`, agency, f.LotID)
		if err != nil {
			return nil, err
		}
		var trip, on string
		var n int64
		if _, err := pgx.ForEachRow(rows, []any{&trip, &on, &n}, func() error {
			f.Trips = append(f.Trips, map[string]any{"trip_id": trip, "date": on, "n": n})
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return map[string]any{"lots": list}, nil
}
