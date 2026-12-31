package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"loadedmile/patients/internal/bill"
)

const demoPassword = "made-up-patients-only"

// demo adds made-up agencies, logins and trips. Nobody here is real.
func demo(ctx context.Context, s *bill.Service) error {
	for _, a := range [][4]string{
		{"pecan-ems", "Pecan County EMS (made up)", "555-010-0142", "100 Example Road\nPecan, TX 75000"},
		{"bayline", "Bayline Ambulance (made up)", "555-010-0177", "200 Example Avenue\nBayline, TX 77000"},
	} {
		if _, err := s.DB.Exec(ctx, "INSERT INTO agencies (agency_id, name, phone, address) VALUES ($1,$2,$3,$4)", a[0], a[1], a[2], a[3]); err != nil {
			return fmt.Errorf("the demo can be added only once: %w", err)
		}
	}
	for _, p := range [][3]string{{"biller@example.com", "Bea Biller", "biller"}, {"approver@example.com", "Avery Approver", "approver"}} {
		_, secret, err := s.AddStaff(ctx, p[0], p[1], demoPassword, map[string]string{"pecan-ems": p[2], "bayline": p[2]})
		if err != nil {
			return err
		}
		fmt.Printf("Staff login: %s, password %s, authenticator secret %s\n", p[0], demoPassword, secret)
	}
	day := func(back int) string { return s.Now().AddDate(0, 0, -back).Format(time.DateOnly) }
	dialysis := func(on string) func(map[string]any) {
		return func(b map[string]any) {
			b["date_of_service"], b["emergency"] = on, false
			b["patient"].(map[string]any)["address"].(map[string]any)["line1"] = "30 Example Street"
		}
	}
	type trip struct {
		id, first, last, birth, lang, cover, status string
		charge, paid, share                         int64
		more                                        func(map[string]any)
	}
	for i, t := range []trip{
		{"PC-1001", "Rosa", "Ejemplo", "1968-03-14", "es", "commercial", "paid", 164_250, 98_550, 32_850, nil},
		{"PC-1002", "Walter", "Sample", "1944-07-02", "en", "medicare", "paid", 121_800, 41_216, 10_304, nil},
		{"PC-1003", "Dana", "Placeholder", "1991-11-23", "en", "none", "none", 148_600, 0, 0, nil},
		{"PC-1004", "Milo", "Specimen", "2016-05-09", "en", "commercial", "paid", 133_000, 80_000, 26_500, func(b map[string]any) { b["guardian_name"] = "Kit Specimen" }},
		{"PC-1005", "Inez", "Muestra", "1957-01-30", "es", "medicaid", "paid", 118_000, 30_000, 0, nil},
		{"PC-1006", "Hal", "Testcase", "1979-09-18", "en", "commercial", "pending", 155_400, 0, 0, nil},
		// One person, three rides to dialysis in a week: one envelope.
		{"PC-1007", "Lupe", "Ejemplar", "1951-06-08", "es", "medicare", "paid", 98_300, 32_960, 8_240, dialysis(day(33))},
		{"PC-1008", "Lupe", "Ejemplar", "1951-06-08", "es", "medicare", "paid", 98_300, 32_960, 8_240, dialysis(day(31))},
		{"PC-1009", "Lupe", "Ejemplar", "1951-06-08", "es", "medicare", "paid", 98_300, 32_960, 8_240, dialysis(day(29))},
	} {
		b := map[string]any{"message_id": fmt.Sprintf("demo-%d", i+1), "agency_id": "pecan-ems", "trip_id": t.id, "claim_id": "CL-" + t.id[3:],
			"as_of": day(0), "date_of_service": day(40 + i*3), "service_state": "TX", "transport": "ground", "emergency": true,
			"patient": map[string]any{"first_name": t.first, "last_name": t.last, "date_of_birth": t.birth, "language": t.lang,
				"email": "patient@example.com", "email_consent": true, "phone": fmt.Sprintf("55501001%02d", i+10), "text_consent": true,
				"address": map[string]any{"line1": fmt.Sprintf("%d Example Street", 10+i), "city": "Pecan", "state": "TX", "zip": "75000"}},
			"coverage": map[string]any{"type": t.cover, "claim_status": t.status, "payer_name": map[string]string{"commercial": "Example Health Plan", "medicare": "Medicare", "medicaid": "Texas Medicaid"}[t.cover],
				"qmb": false, "also_medicaid": false, "notice_signed": false, "comp_final_denial": false},
			"amounts": map[string]any{"charge_cents": t.charge, "insurance_paid_cents": t.paid, "adjustment_cents": 0,
				"deductible_cents": 0, "coinsurance_cents": t.share, "copay_cents": 0, "patient_responsibility_cents": t.charge - t.paid},
			"lines": []map[string]any{
				{"code": "A0427", "description": "Advanced life support, emergency", "description_es": "Soporte vital avanzado, emergencia", "quantity": "1", "charge_cents": t.charge - 21_600},
				{"code": "A0425", "description": "Miles with the patient on board", "description_es": "Millas con el paciente a bordo", "quantity": "9.6", "charge_cents": 21_600}}}
		if t.more != nil {
			t.more(b)
		}
		raw, _ := json.Marshal(b)
		out, err := s.TakeBalance(ctx, "pecan-ems", raw)
		if err != nil {
			return fmt.Errorf("%s: %w", t.id, err)
		}
		var ans bill.Answer
		json.Unmarshal(out, &ans)
		var code string
		if err := s.DB.QueryRow(ctx, "SELECT code FROM bill_codes WHERE agency_id='pecan-ems' AND trip_id=$1", t.id).Scan(&code); err != nil {
			return err
		}
		fmt.Printf("%s %s %s: %s, owes %s. Sign in with %s and %s\n", t.id, t.first, t.last, ans.Action, bill.Dollars(ans.BalanceCents), bill.ShowCode(code), t.birth)
	}
	_, err := s.RunOnce(ctx)
	return err
}
