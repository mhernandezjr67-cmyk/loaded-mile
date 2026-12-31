package book

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/collections/door"
)

//go:embed web
var web embed.FS

const (
	look = "bills.look"
	work = "bills.work"
	log  = "log.look" // who may read the log may also approve, as in the patients part
)

// Handler serves the JSON interface and one page. It answers only requests made to this computer by its own name.
func (b *Book) Handler() http.Handler {
	mux := http.NewServeMux()
	on := func(route string, f func(r *http.Request) (any, error)) {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			out, err := f(r)
			reply(w, r, out, err)
		})
	}
	refused := no(403, "not_allowed", "You are not allowed to do this here.")
	// reading is for one agency's people, and for programs.
	reading := func(route string, f func(r *http.Request, agency string) (any, error)) {
		on(route, func(r *http.Request) (any, error) {
			agency := r.URL.Query().Get("agency_id")
			if agency == "" || !door.Program(r.Context()) && !door.Person(r.Context(), agency, look) {
				return nil, refused
			}
			return f(r, agency)
		})
	}

	// What the billing side calls.
	on("POST /v1/placements", func(r *http.Request) (any, error) {
		if !door.Program(r.Context()) {
			return nil, refused
		}
		q, err := body[Request](r)
		if err != nil {
			return nil, err
		}
		return b.Place(r.Context(), q)
	})
	on("POST /v1/news", func(r *http.Request) (any, error) {
		if !door.Program(r.Context()) {
			return nil, refused
		}
		n, err := body[News](r)
		if err != nil {
			return nil, err
		}
		return b.Tell(r.Context(), n)
	})
	on("GET /v1/events", func(r *http.Request) (any, error) {
		if !door.Program(r.Context()) {
			return nil, refused
		}
		list, err := b.Events(r.Context(), r.URL.Query().Get("agency_id"))
		return map[string]any{"events": list}, err
	})
	on("POST /v1/events/{id}/ack", func(r *http.Request) (any, error) {
		if !door.Program(r.Context()) {
			return nil, refused
		}
		return map[string]bool{"acked": true}, b.Ack(r.Context(), r.PathValue("id"))
	})

	reading("GET /v1/accounts", func(r *http.Request, agency string) (any, error) {
		list, err := b.Accounts(r.Context(), agency, r.URL.Query().Get("status"), r.URL.Query().Get("trip_id"))
		return map[string]any{"accounts": list}, err
	})
	reading("GET /v1/accounts/{ref}", func(r *http.Request, agency string) (any, error) {
		return b.One(r.Context(), agency, r.PathValue("ref"))
	})
	on("POST /v1/accounts/{ref}/decide", func(r *http.Request) (any, error) {
		in, err := body[struct {
			AgencyID    string `json:"agency_id"`
			By          string `json:"by"`
			Action      string `json:"action"`
			Note        string `json:"note"`
			CollectorID string `json:"collector_id"`
		}](r)
		if err != nil {
			return nil, err
		}
		if !door.Person(r.Context(), in.AgencyID, work) || in.Action == "allow" && !door.Person(r.Context(), in.AgencyID, log) {
			return nil, refused
		}
		return b.Decide(r.Context(), in.AgencyID, r.PathValue("ref"), door.Name(r.Context(), in.By), in.Action, in.Note, in.CollectorID)
	})
	reading("GET /v1/summary", func(r *http.Request, agency string) (any, error) {
		list, err := b.Summary(r.Context(), agency)
		return map[string]any{"collectors": list}, err
	})
	reading("GET /v1/questions", func(r *http.Request, agency string) (any, error) {
		list, err := b.Questions(r.Context(), agency)
		return map[string]any{"questions": list}, err
	})
	on("POST /v1/questions/{id}/close", func(r *http.Request) (any, error) {
		in, err := body[struct {
			AgencyID string `json:"agency_id"`
			By       string `json:"by"`
			Note     string `json:"note"`
		}](r)
		if err != nil {
			return nil, err
		}
		if !door.Person(r.Context(), in.AgencyID, work) {
			return nil, refused
		}
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		return map[string]bool{"closed": true}, b.CloseQuestion(r.Context(), in.AgencyID, id, door.Name(r.Context(), in.By), in.Note)
	})

	// Files.
	reading("GET /v1/files", func(r *http.Request, agency string) (any, error) {
		in, out, err := b.Files(r.Context(), agency)
		return map[string]any{"from_them": in, "to_them": out}, err
	})
	mux.HandleFunc("GET /v1/files/{collector}/{no}", func(w http.ResponseWriter, r *http.Request) {
		agency := r.URL.Query().Get("agency_id")
		if !door.Program(r.Context()) && !door.Person(r.Context(), agency, look) {
			reply(w, r, nil, refused)
			return
		}
		n, _ := strconv.ParseInt(r.PathValue("no"), 10, 64)
		var raw []byte
		err := b.DB.QueryRow(r.Context(), `SELECT body FROM files_out WHERE agency_id=$1 AND collector_id=$2 AND file_no=$3`, agency, r.PathValue("collector"), n).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			err = no(404, "not_found", "There is no such file.")
		}
		if err != nil {
			reply(w, r, nil, err)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+OutName(agency, r.PathValue("collector"), n)+`"`)
		w.Write(raw)
	})
	mux.HandleFunc("POST /v1/files", func(w http.ResponseWriter, r *http.Request) {
		agency, name := r.URL.Query().Get("agency_id"), r.Header.Get("X-File-Name") // a browser on another site cannot send this header
		if !door.Program(r.Context()) && !door.Person(r.Context(), agency, work) {
			reply(w, r, nil, refused)
			return
		}
		if name == "" || len(name) > 200 {
			reply(w, r, nil, no(400, "missing", "Name the file in the header X-File-Name."))
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
		if err != nil {
			reply(w, r, nil, no(413, "too_big", "The file is larger than 32 MB."))
			return
		}
		out, err := b.Load(r.Context(), agency, r.URL.Query().Get("collector_id"), name, raw)
		reply(w, r, out, err)
	})

	on("GET /v1/agencies", func(r *http.Request) (any, error) {
		type collector struct {
			ID     string `json:"collector_id"`
			Name   string `json:"name"`
			Rate   int64  `json:"rate_basis_points"`
			Barred string `json:"may_get_nothing_new_because"`
		}
		type agency struct {
			ID         string      `json:"agency_id"`
			Name       string      `json:"name"`
			Collectors []collector `json:"collectors"`
		}
		out := []agency{}
		for _, a := range b.Set.Agencies {
			if !door.Program(r.Context()) && !door.Person(r.Context(), a.AgencyID, look) {
				continue
			}
			x := agency{a.AgencyID, a.Name, []collector{}}
			for _, c := range a.Collectors {
				x.Collectors = append(x.Collectors, collector{c.CollectorID, c.Name, c.RateBP, c.barred(b.Now().In(a.zone).Format(time.DateOnly))})
			}
			out = append(out, x)
		}
		you := ""
		if door.Signed(r.Context()) {
			you = door.Name(r.Context(), "")
		}
		return map[string]any{"agencies": out, "trial": b.Quiet, "you": you}, nil
	})
	on("GET /healthz", func(r *http.Request) (any, error) {
		var n int
		return map[string]bool{"ok": true}, b.DB.QueryRow(r.Context(), `SELECT count(*) FROM questions WHERE closed_at IS NULL`).Scan(&n)
	})
	files, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(files))
	inside := b.Door.Guard([]string{"/healthz"}, mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "This program answers only on this computer.", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if err := badText(r, 32<<20); errors.Is(err, errBadText) {
			reply(w, r, nil, no(400, "bad_text", "%s", err))
			return
		}
		inside.ServeHTTP(w, r)
	})
}

func body[T any](r *http.Request) (T, error) {
	var in T
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return in, no(415, "not_json", "Send JSON.")
	}
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return in, no(400, "bad_json", "The message cannot be read: %s", err)
	}
	return in, nil
}

func reply(w http.ResponseWriter, r *http.Request, out any, err error) {
	status := 200
	var n *No
	if errors.As(err, &n) {
		status, out = n.Status, map[string]string{"code": n.Code, "message": n.Text}
	} else if err != nil {
		slog.Error("request", "path", r.URL.Path, "error", err)
		status, out = 500, map[string]string{"code": "internal", "message": "Something went wrong here. Nothing was changed."}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(out)
}

func list[T any](rows pgx.Rows, err error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if out == nil {
		out = []T{}
	}
	return out, err
}

// Event is news for the billing side. The answer holds the fields of its type beside the first four.
func (b *Book) Events(ctx context.Context, agency string) ([]map[string]any, error) {
	rows, err := b.DB.Query(ctx, `SELECT body || jsonb_build_object('event_id','col_'||event_id,'type',type,'agency_id',agency_id,'trip_id',trip_id) FROM events
		WHERE acked_at IS NULL AND ($1='' OR agency_id=$1) ORDER BY event_id LIMIT 200`, agency)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[map[string]any])
	if out == nil {
		out = []map[string]any{}
	}
	return out, err
}

func (b *Book) Ack(ctx context.Context, id string) error {
	n, err := strconv.ParseInt(strings.TrimPrefix(id, "col_"), 10, 64)
	if err != nil {
		return no(404, "not_found", "There is no such event.")
	}
	tag, err := b.DB.Exec(ctx, `UPDATE events SET acked_at=coalesce(acked_at,$2) WHERE event_id=$1`, n, b.Now())
	if err == nil && tag.RowsAffected() == 0 {
		return no(404, "not_found", "There is no such event.")
	}
	return err
}

func (b *Book) Accounts(ctx context.Context, agency, status, trip string) ([]*Account, error) {
	rows, err := b.DB.Query(ctx, accountSQL+`WHERE a.account_ref IN (SELECT account_ref FROM accounts WHERE agency_id=$1 AND ($2='' OR status=$2) AND ($3='' OR trip_id=$3) ORDER BY received_at DESC, account_ref LIMIT 500)
		ORDER BY a.received_at DESC, a.account_ref`, agency, status, trip)
	if err != nil {
		return nil, err
	}
	out, err := collect(rows)
	if out == nil {
		out = []*Account{}
	}
	return out, err
}

type Step struct {
	At    time.Time `json:"at"`
	By    string    `json:"by"`
	What  string    `json:"what"`
	Words string    `json:"words"`
}

type Entry struct {
	Date  string `json:"date"`
	Kind  string `json:"kind"`
	Cents int64  `json:"amount_cents"`
}

type Whole struct {
	*Account
	Request Request `json:"request"`
	Steps   []Step  `json:"steps"`
	Entries []Entry `json:"entries"`
}

func (b *Book) One(ctx context.Context, agency, ref string) (*Whole, error) {
	rows, err := b.DB.Query(ctx, accountSQL+`WHERE a.agency_id=$1 AND a.account_ref=$2`, agency, ref)
	if err != nil {
		return nil, err
	}
	a, err := pgx.CollectOneRow(rows, scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "not_found", "There is no such account.")
	}
	if err != nil {
		return nil, err
	}
	w := &Whole{Account: a, Request: a.req}
	if w.Steps, err = list[Step](b.DB.Query(ctx, `SELECT at, by, what, words FROM steps WHERE account_ref=$1 ORDER BY step_id`, ref)); err != nil {
		return nil, err
	}
	w.Entries, err = list[Entry](b.DB.Query(ctx, `SELECT date::text, kind, cents FROM entries WHERE account_ref=$1 ORDER BY entry_id`, ref))
	return w, err
}

// Line is how one collection agency does.
type Line struct {
	CollectorID string `json:"collector_id"`
	Out         int    `json:"debts_with_them"`
	With        int64  `json:"with_them_cents"`
	Debts       int    `json:"debts_ever"`
	Placed      int64  `json:"placed_cents"`
	Collected   int64  `json:"collected_cents"`
	Fee         int64  `json:"fee_cents"`
	RightFee    int64  `json:"fee_by_contract_cents"`
	Sent        int64  `json:"sent_to_bank_cents"`
	Banked      int64  `json:"at_the_bank_cents"`
	Disputes    int    `json:"open_disputes"`
}

func (b *Book) Summary(ctx context.Context, agency string) ([]Line, error) {
	return list[Line](b.DB.Query(ctx, `WITH acc AS (SELECT a.collector_id c, count(*) FILTER (WHERE status='placed') n, count(*) FILTER (WHERE disputed_on IS NOT NULL) d, count(*) ever FROM accounts a WHERE agency_id=$1 AND placed_on IS NOT NULL GROUP BY 1),
		ent AS (SELECT a.collector_id c, sum(cents)::bigint w, sum(cents) FILTER (WHERE kind='placed')::bigint p FROM entries JOIN accounts a USING (account_ref) WHERE a.agency_id=$1 GROUP BY 1),
		pay AS (SELECT collector_id c, sum(cents)::bigint g, sum(fee_cents)::bigint f, sum(right_fee)::bigint r FROM payments WHERE agency_id=$1 GROUP BY 1),
		fil AS (SELECT collector_id c, sum(net_cents)::bigint s, sum(net_cents) FILTER (WHERE deposit_id IS NOT NULL)::bigint k FROM files_in WHERE agency_id=$1 AND status='read' GROUP BY 1)
		SELECT acc.c, n, coalesce(w,0), ever, coalesce(p,0), coalesce(g,0), coalesce(f,0), coalesce(r,0), coalesce(s,0), coalesce(k,0), d FROM acc LEFT JOIN ent USING (c) LEFT JOIN pay USING (c) LEFT JOIN fil USING (c) ORDER BY 1`, agency))
}

type Question struct {
	QuestionID int64     `json:"question_id"`
	Kind       string    `json:"kind"`
	Subject    string    `json:"subject"`
	Text       string    `json:"text"`
	DueOn      string    `json:"due_on"`
	OpenedAt   time.Time `json:"opened_at"`
}

func (b *Book) Questions(ctx context.Context, agency string) ([]Question, error) {
	return list[Question](b.DB.Query(ctx, `SELECT question_id, kind, subject, text, coalesce(due_on::text,''), opened_at FROM questions WHERE closed_at IS NULL AND agency_id=$1 ORDER BY due_on NULLS LAST, opened_at, question_id`, agency))
}

// CloseQuestion is for what a person settles outside this program. A held debt and a dispute need a decision instead.
func (b *Book) CloseQuestion(ctx context.Context, agency string, id int64, by, note string) error {
	if strings.TrimSpace(by) == "" || strings.TrimSpace(note) == "" {
		return no(400, "missing", "Say who settles this, and how.")
	}
	tag, err := b.DB.Exec(ctx, `UPDATE questions SET closed_at=$3, closed_by=$4, note=$5 WHERE question_id=$1 AND agency_id=$2 AND closed_at IS NULL AND kind NOT IN ('held','dispute')`, id, agency, b.Now(), by, note)
	if err == nil && tag.RowsAffected() == 0 {
		return no(404, "not_found", "There is no such open question that can be settled here.")
	}
	return err
}

type FileOut struct {
	CollectorID string `json:"collector_id"`
	No          int64  `json:"file_no"`
	Date        string `json:"date"`
	Lines       int    `json:"lines"`
	Name        string `json:"name"`
}

func (b *Book) Files(ctx context.Context, agency string) (in []FileIn, out []FileOut, err error) {
	if in, err = list[FileIn](b.DB.Query(ctx, fileInSQL+`WHERE agency_id=$1 ORDER BY read_at DESC, file_no DESC LIMIT 200`, agency)); err != nil {
		return nil, nil, err
	}
	out, err = list[FileOut](b.DB.Query(ctx, `SELECT collector_id, file_no, date::text, lines, '' FROM files_out WHERE agency_id=$1 ORDER BY date DESC, collector_id, file_no DESC LIMIT 200`, agency))
	for i := range out {
		out[i].Name = cmp.Or(out[i].Name, OutName(agency, out[i].CollectorID, out[i].No))
	}
	return in, out, err
}
