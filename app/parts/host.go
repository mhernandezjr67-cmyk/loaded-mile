package parts

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	charting "loadedmile/charting/server"
	chartsetup "loadedmile/charting/setup"
	"loadedmile/claims/engine"
	dispatchapi "loadedmile/dispatch/api"
	dispatch "loadedmile/dispatch/core"
)

// HostDispatch runs the dispatch part inside this program, in a schema of its
// own, because its tables carry no schema name and share names with other parts.
func HostDispatch(ctx context.Context, dsn string, c Clock) (*dispatch.Service, http.Handler, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, nil, err
	}
	_, err = conn.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS dispatch")
	conn.Close(ctx) //nolint:errcheck // the statement has its own answer
	if err != nil {
		return nil, nil, err
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, nil, err
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = "dispatch,public"
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	s := dispatch.New(db)
	s.Now = c.Now
	if err := s.Migrate(ctx); err != nil {
		return nil, nil, fmt.Errorf("dispatch: %w", err)
	}
	return s, dispatchapi.Handler(s), nil
}

var dispatchKinds = map[string]string{engine.Medicare: "medicare", engine.TexasMedicaid: "medicaid", engine.OtherMedicaid: "medicaid"}

// SeedDispatch gives dispatch the agencies in the setup, with made-up vehicles
// and shifts, the first time.
func SeedDispatch(ctx context.Context, s *dispatch.Service, set *Setup, from time.Time) error {
	for _, a := range set.Agencies {
		var n int
		if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM agencies WHERE agency_id=$1", a.AgencyID).Scan(&n); err != nil || n > 0 {
			if err != nil {
				return err
			}
			continue
		}
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			var err error
			do := func(sql string, args ...any) {
				if err == nil {
					_, err = tx.Exec(ctx, sql, args...)
				}
			}
			id := a.AgencyID
			// The planner is off: here a made-up crew takes each ride as it is booked.
			do("INSERT INTO agencies (agency_id, name, timezone, autopilot) VALUES ($1,$2,$3,false)", id, a.Billing.Name, a.Timezone)
			for level, r := range map[string][2]int64{"WC": {4500, 275}, "BLS": {42500, 1185}, "ALS": {68500, 1395}, "CCT": {142000, 1875}} {
				do("INSERT INTO rates VALUES ($1,$2,$3,$4)", id, level, r[0], r[1])
			}
			do("INSERT INTO staff (staff_id, agency_id, name, role) VALUES ($1,$2,'Dana Desk (made up)','dispatcher')", "DSP-"+id, id)
			do("INSERT INTO places VALUES ($1,$2,'Station (made up)','base','1 Example Road',$3,$4)", "PLC-"+id+"-BASE", id, 29.76, -95.36)
			for i, p := range a.Places {
				kind := map[string]string{"hospital": "hospital", "dialysis_center": "dialysis", "skilled_nursing": "nursing_home", "custodial_facility": "nursing_home", "residence": "residence"}[p.Kind]
				if kind == "" {
					kind = "clinic"
				}
				// Agencies of one city share hospitals, and may well give one the same
				// number. In dispatch a number belongs to one agency, so the next one
				// gets its own name in front.
				number, taken := p.PlaceID, false
				if err == nil {
					err = tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM places WHERE place_id=$1)", number).Scan(&taken)
				}
				if taken {
					number = id + ":" + number
				}
				do("INSERT INTO places VALUES ($1,$2,$3,$4,$5,$6,$7)", number, id, p.Name, kind, p.Address.Street, 29.70+float64(i%9)*0.02, -95.50+float64(i%7)*0.03)
			}
			for i := 1; i <= 2; i++ {
				v := fmt.Sprintf("VEH-%s-%d", id, i)
				do("INSERT INTO vehicles (vehicle_id, agency_id, name, level, max_weight_lb, base_id) VALUES ($1,$2,$3,'ALS',700,$4)", v, id, fmt.Sprintf("Medic %d", i), "PLC-"+id+"-BASE")
				crew := []string{}
				for j, cert := range []string{"PARAMEDIC", "EMT"} {
					c := fmt.Sprintf("CRW-%s-%d%d", id, i, j)
					do("INSERT INTO staff VALUES ($1,$2,$3,'crew',$4,$5,true)", c, id, fmt.Sprintf("Crew %d%d (made up)", i, j), cert, from.AddDate(3, 0, 0).Format(time.DateOnly))
					crew = append(crew, c)
				}
				do("INSERT INTO shift_patterns VALUES ($1,$2,$3,$4,$5,'06:00',14,$6,NULL)", fmt.Sprintf("PTN-%s-%d", id, i), id, v, crew, []int{0, 1, 2, 3, 4, 5, 6}, from.AddDate(0, 0, -1).Format(time.DateOnly))
			}
			for _, p := range a.Payers {
				kind := dispatchKinds[p.Kind]
				if kind == "" {
					kind = "commercial"
				}
				rule := "never" // dispatch then warns when a planned ride has no approval on file
				if p.AuthNonEmergency != nil && *p.AuthNonEmergency {
					rule = "non_emergency"
				}
				do("INSERT INTO payers VALUES ($1,$2,$3,$4,$5)", "PAY-"+id+"-"+p.PayerID, id, p.Name, kind, rule)
			}
			do("INSERT INTO payers VALUES ($1,$2,'Self pay','self_pay','never')", "PAY-"+id+"-SELF", id)
			return err
		})
		if err != nil {
			return fmt.Errorf("dispatch setup for %s: %w", a.AgencyID, err)
		}
	}
	return nil
}

// HostCharting runs the charting part inside this program with its own file
// database under dir. web holds the built tablet app; without it the tablets
// have no screen, and everything else works.
func HostCharting(dir, web string, set *chartsetup.File, c Clock) (*charting.Store, http.Handler, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	store, err := charting.Open(dir, set)
	if err != nil {
		return nil, nil, fmt.Errorf("charting: %w", err)
	}
	store.Now = c.Now
	var files fs.FS = fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>Charting</title><p>The tablet app is not built here. Run ./build.sh in the charting folder.</p>")},
		"sw.js": {Data: []byte("// __VERSION__ __FILES__")}, "chart.wasm": {Data: []byte{}}, "wasm_exec.js": {Data: []byte{}}}
	if _, err := os.Stat(filepath.Join(web, "chart.wasm")); web != "" && err == nil {
		files = os.DirFS(web)
	}
	s, err := charting.New(store, set, files)
	if err != nil {
		return nil, nil, fmt.Errorf("charting: %w", err)
	}
	return store, s.Handler(), nil
}

const chartPIN = "246810" // for made-up people only; the charting part wants one

// ChartSetup writes the charting part's setup file from ours.
func ChartSetup(set *Setup) (*chartsetup.File, error) {
	type m = map[string]any
	agencies, ids := []m{}, []string{}
	for i, a := range set.Agencies {
		crew := []m{}
		for j, c := range a.Crew {
			first, last, _ := strings.Cut(c.Name, " ")
			level := map[string]string{"paramedic": "9925007", "aemt": "9925001"}[c.Level]
			if level == "" {
				level = "9925005"
			}
			crew = append(crew, m{"user_id": c.UserID, "first_name": first, "last_name": last, "level": level, "state_id": fmt.Sprintf("9%02d%03d", i, j), "pin": chartPIN})
		}
		agencies = append(agencies, m{"agency_id": a.AgencyID, "name": a.Billing.Name, "state": a.Billing.Address.State, "nemsis_state_id": fmt.Sprintf("TX-%06d", i+1), "nemsis_agency_number": fmt.Sprintf("%06d", i+1),
			"units": []m{{"unit_id": a.AgencyID + "-U1", "call_sign": "Medic 1", "vehicle_number": fmt.Sprintf("%d01", i+1), "capability": "2207015"}}, "crew": crew})
		ids = append(ids, a.AgencyID)
	}
	raw, err := json.Marshal(m{"sample": true, "agencies": agencies, "billing_users": []m{{"user_id": "BILLING", "first_name": "Joined", "last_name": "Billing", "agency_ids": ids, "pin": chartPIN}}, "areas": []m{}})
	if err != nil {
		return nil, err
	}
	return chartsetup.Read(raw)
}

// NewCharting connects to a charting part: this program's own, or one that runs elsewhere.
func NewCharting(h http.Handler, at, user, pin string) *Charting {
	if h != nil {
		user, pin = "BILLING", chartPIN
	}
	return &Charting{Remote: Remote{URL: at, Handler: h}, UserID: user, PIN: pin}
}

// OnThisMachine refuses any address that is not this computer. Everything runs in test mode.
func OnThisMachine(addr string) error {
	if addr == "" {
		return nil
	}
	u, err := url.Parse(addr)
	if err != nil {
		return err
	}
	if h := u.Hostname(); h != "localhost" && h != "127.0.0.1" && h != "::1" {
		return fmt.Errorf("%s is not on this machine. This build has only a test mode", addr)
	}
	return nil
}
