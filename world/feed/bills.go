package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"loadedmile/world"
)

// billScore is how the patients part decided who may be billed.
type billScore struct {
	Asked     int               `json:"balances_sent"`
	Refused   int               `json:"balances_refused"`
	Right     int               `json:"right_amount"`
	TooMuch   int               `json:"billed_too_much"`
	TooLittle int               `json:"billed_too_little"`
	Protected int               `json:"protected_patients"`
	Harmed    int               `json:"protected_patients_billed"`
	Review    int               `json:"left_to_a_person"`
	Needless  int               `json:"left_to_a_person_without_need"`
	Examples  map[string]string `json:"examples"`
}

// balance is what the billing side would tell the patients part once every
// payer has answered as it should. want is what may be billed; -1 means a
// person should look.
func (o *office) balance(t *world.Trip) (m world.M, want int64) {
	k, p := t.Key, t.Patient
	if len(t.Covers) > 0 && !k.Payable && k.Why != "The patient could have gone by wheelchair van, so no payer covers it." || !t.Transported() || t.CopyOf != nil {
		return nil, 0
	}
	kind := "none"
	if len(t.Covers) > 0 {
		kind = map[string]string{"medicare": "medicare", "medicare_advantage": "medicare_advantage", "texas_medicaid": "medicaid", "medicaid_plan": "medicaid", "commercial": "commercial", "workers_comp": "workers_comp", "auto_no_fault": "other"}[t.Covers[0].Payer.Kind]
	}
	final := o.w.Final(t)
	cover := world.M{"type": kind, "payer_name": "", "claim_status": "paid", "denial_reason": "", "in_network": true, "state_regulated": true, "qmb": p.QMB, "also_medicaid": p.Medicaid && kind != "medicaid", "notice_signed": false, "comp_final_denial": false}
	want = k.PatientOwes
	if kind == "none" {
		cover["claim_status"] = "none"
		delete(cover, "in_network")
		delete(cover, "state_regulated")
	} else {
		cover["payer_name"] = t.Covers[0].Payer.Name
	}
	if !k.Payable {
		cover["claim_status"], cover["denial_reason"] = "denied", "not_medically_necessary"
		final = world.FinalAnswer{Charge: final.Charge}
		if want = 0; kind != "medicare" && kind != "medicare_advantage" && kind != "medicaid" {
			want = -1
		}
	}
	if t.DiedAfterLoading {
		want = -1
	}
	guardian := ""
	if p.Guardian != "" {
		guardian = p.Guardian + " " + p.Last
	}
	died := ""
	if t.DiedAfterLoading {
		died = t.Date
	}
	lines := []world.M{}
	for i, l := range t.Billed() {
		lines = append(lines, world.M{"code": l.Code, "description": []string{"Ambulance ride", "Miles with the patient on board"}[i], "description_es": []string{"Viaje en ambulancia", "Millas con el paciente a bordo"}[i], "quantity": fmt.Sprintf("%d.%d", l.Tenths/10, l.Tenths%10), "charge_cents": l.Charge})
	}
	left := final.Deductible + final.Coinsurance + final.Copay
	if kind == "none" {
		left = final.Charge
	}
	if !k.Payable {
		left = final.Charge
	}
	return world.M{"message_id": "bal-" + t.TripID, "agency_id": o.id, "trip_id": t.TripID, "claim_id": "CL-" + t.TripID, "as_of": fmt.Sprintf("%d-12-30", o.w.Year), "date_of_service": t.Date, "service_state": "TX", "transport": "ground", "emergency": t.Kind == world.Emergency,
		"first_billed_on": world.AddDays(t.Date, 30), "refile_event_id": "", "guardian_name": guardian,
		"patient": world.M{"first_name": p.First, "last_name": p.Last, "date_of_birth": p.Birth, "language": "en", "email": "", "email_consent": false, "phone": "", "text_consent": false,
			"address": world.M{"line1": p.Street, "line2": "", "city": p.Town.City(), "state": "TX", "zip": p.Town.Zip()}, "deceased_on": died, "bankruptcy_filed_on": ""},
		"coverage": cover, "lines": lines,
		"amounts": world.M{"charge_cents": final.Charge, "insurance_paid_cents": final.Paid, "adjustment_cents": final.Charge - final.Paid - left, "deductible_cents": final.Deductible, "coinsurance_cents": final.Coinsurance, "copay_cents": final.Copay, "patient_responsibility_cents": left}}, want
}

func patients(ctx context.Context, repo, work string, db *database, offices []*office, limit int) (*billScore, error) {
	bin := filepath.Join(work, "patientbilling")
	if out, err := command(filepath.Join(repo, "patients"), nil, "go", "build", "-o", bin, "./cmd/patientbilling"); err != nil {
		return nil, fmt.Errorf("it does not build: %s", out)
	}
	url, err := db.create(ctx, "patients")
	if err != nil {
		return nil, err
	}
	port, err := spare()
	if err != nil {
		return nil, err
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	env := []string{"DATABASE_URL=" + url, "LISTEN=" + addr, "SITE_URL=http://" + addr}
	if out, err := command(work, env, bin, "migrate"); err != nil {
		return nil, fmt.Errorf("migrate: %s", out)
	}
	keys := map[string]string{}
	for _, o := range offices {
		if out, err := command(work, env, bin, "add-agency", o.id, o.a.Name, "555-010-0100", "1 Sample St, Houston TX 77002"); err != nil {
			return nil, fmt.Errorf("add-agency: %s", out)
		}
		out, err := command(work, env, bin, "add-key", o.id, "world")
		if err != nil {
			return nil, fmt.Errorf("add-key: %s", out)
		}
		f := strings.Fields(out)
		keys[o.id] = f[len(f)-1]
	}
	c, stop := context.WithCancel(ctx)
	defer stop()
	srv := exec.CommandContext(c, bin, "serve")
	srv.Env, srv.Dir = append(os.Environ(), env...), work
	srv.Stdout, srv.Stderr = io.Discard, io.Discard
	if err := srv.Start(); err != nil {
		return nil, err
	}
	defer func() { stop(); srv.Wait() }()
	for i := 0; ; i++ {
		if r, err := http.Get("http://" + addr + "/v1/health"); err == nil {
			r.Body.Close()
			break
		} else if i > 100 {
			return nil, fmt.Errorf("it never answered: %w", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	s := &billScore{Examples: map[string]string{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	fail := make(chan error, len(offices))
	for _, o := range offices {
		wg.Add(1)
		go func() { // one agency after its own dates, so the answers never depend on timing
			defer wg.Done()
			sent := 0
			for _, f := range o.trips {
				if f.t.Date > fmt.Sprintf("%d-11-30", o.w.Year) || sent*len(offices) >= limit {
					break
				}
				m, want := o.balance(f.t)
				if m == nil {
					continue
				}
				sent++
				raw, _ := json.Marshal(m)
				q, _ := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/v1/balances", bytes.NewReader(raw))
				q.Header.Set("Authorization", "Bearer "+keys[o.id])
				q.Header.Set("Content-Type", "application/json")
				r, err := http.DefaultClient.Do(q)
				if err != nil {
					fail <- err
					return
				}
				body, _ := io.ReadAll(r.Body)
				r.Body.Close()
				var a struct {
					Action   string   `json:"action"`
					Billable int64    `json:"billable_cents"`
					Paused   []string `json:"paused"`
					Notes    []string `json:"notes"`
				}
				json.Unmarshal(body, &a)
				mu.Lock()
				note := func(k string) {
					if s.Examples[k] == "" || f.t.TripID < s.Examples[k][:len(f.t.TripID)] {
						s.Examples[k] = f.t.TripID + ": " + fmt.Sprintf("%s %d, wanted %d. %s", a.Action, a.Billable, want, strings.Join(a.Notes, " "))
					}
				}
				s.Asked++
				guarded := f.t.Patient.QMB || f.t.Patient.Medicaid || f.t.Patient.Late != nil && len(f.t.Covers) > 0 && f.t.Covers[0].Payer.Texas()
				if guarded {
					s.Protected++
				}
				if r.StatusCode != 200 {
					s.Refused++
					if s.Examples["refused"] == "" || f.t.TripID < s.Examples["refused"][:len(f.t.TripID)] {
						s.Examples["refused"] = f.t.TripID + ": " + string(body)
					}
					mu.Unlock()
					continue
				}
				bills := a.Action == "bill" && len(a.Paused) == 0
				switch {
				case a.Action == "review" || a.Action == "bill" && !bills:
					s.Review++
					if want >= 0 {
						s.Needless++
						note("needless review")
					} else {
						s.Right++
					}
				case want < 0 && bills:
					s.TooMuch++
					note("billed though a person should look")
				case bills && a.Billable > want:
					s.TooMuch++
					note("too much")
					if guarded {
						s.Harmed++
					}
				case bills && a.Billable < want, !bills && want > 0:
					s.TooLittle++
					note("too little")
				default:
					s.Right++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	select {
	case err := <-fail:
		return nil, err
	default:
	}
	return s, nil
}

func command(dir string, env []string, name string, args ...string) (string, error) {
	return commandContext(context.Background(), dir, env, name, args...)
}

func commandContext(ctx context.Context, dir string, env []string, name string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, name, args...)
	c.Dir, c.Env = dir, append(os.Environ(), env...)
	out, err := c.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}
