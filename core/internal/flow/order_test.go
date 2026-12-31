package flow

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWhoPaysFirst(t *testing.T) {
	const medicare, plan = `{"kind":"medicare","name":"Medicare"}`, `{"kind":"commercial","name":"Job Plan"`
	job := func(g string) string { return medicare + "," + plan + `,"group_plan":` + g + "}" }
	big, small := `{"from_current_employment":true,"employer_size":20,"multi_employer":false}`, `{"from_current_employment":true,"employer_size":19,"multi_employer":false}`
	for name, c := range map[string]struct{ patient, payers, want string }{
		"65, job at 20 people":                    {`"medicare_basis":"age"`, job(big), "Job Plan, Medicare"},
		"65, job at 19 people":                    {`"medicare_basis":"age"`, job(small), "Medicare, Job Plan"},
		"65, small employer, shared plan":         {`"medicare_basis":"age"`, job(`{"from_current_employment":true,"employer_size":19,"multi_employer":true}`), "? Ask Job Plan whether"},
		"65, small employer, maybe shared":        {`"medicare_basis":"age"`, job(`{"from_current_employment":true,"employer_size":19}`), "? Ask Job Plan whether"},
		"65, big employer, maybe shared":          {`"medicare_basis":"age"`, job(`{"from_current_employment":true,"employer_size":400}`), "Job Plan, Medicare"},
		"65, retired":                             {`"medicare_basis":"age"`, job(`{"from_current_employment":false}`), "Medicare, Job Plan"},
		"65, size unknown":                        {`"medicare_basis":"age"`, job(`{"from_current_employment":true}`), "? The chart does not say how big"},
		"65, nothing known of the plan":           {`"medicare_basis":"age"`, medicare + "," + plan + "}", "? The chart does not say whether Job Plan comes from a job"},
		"disability, 99 people":                   {`"medicare_basis":"disability"`, job(`{"from_current_employment":true,"employer_size":99,"multi_employer":false}`), "Medicare, Job Plan"},
		"disability, 100 people":                  {`"medicare_basis":"disability"`, job(`{"from_current_employment":true,"employer_size":100}`), "Job Plan, Medicare"},
		"kidney failure, month 1":                 {`"medicare_basis":"esrd","esrd_medicare_start":"2026-12-01"`, job(`{"from_current_employment":false}`), "Job Plan, Medicare"},
		"kidney failure, month 30":                {`"medicare_basis":"esrd","esrd_medicare_start":"2024-07-01"`, job(small), "Job Plan, Medicare"},
		"kidney failure, month 31":                {`"medicare_basis":"esrd","esrd_medicare_start":"2024-06-01"`, job(big), "Medicare, Job Plan"},
		"kidney failure, no start":                {`"medicare_basis":"esrd"`, job(big), "? The patient has Medicare for kidney failure"},
		"kidney failure, starts after the trip":   {`"medicare_basis":"esrd","esrd_medicare_start":"2027-01-01"`, job(big), "? The trip came before"},
		"no reason for Medicare":                  {`"last_name":"x"`, job(big), "? The chart does not say why the patient has Medicare"},
		"plan listed first, then the rest":        {`"medicare_basis":"age"`, `{"kind":"texas_medicaid","name":"Medicaid"},` + plan + `,"group_plan":` + small + `},{"kind":"medicare_supplement","name":"Supplement"},` + medicare, "Medicare, Job Plan, Supplement, Medicaid"},
		"two job plans and Medicare":              {`"medicare_basis":"age"`, job(big) + `,{"kind":"commercial","name":"Other Plan"}`, "?"},
		"two plans":                               {`"medicare_basis":"age"`, plan + `},{"kind":"commercial","name":"Other Plan"}`, "?"},
		"Medicare Advantage and a job plan":       {`"medicare_basis":"age"`, `{"kind":"medicare_advantage","name":"Advantage"},` + plan + `,"group_plan":` + big + "}", "Job Plan, Advantage"},
		"Medicare under two numbers":              {`"last_name":"x"`, medicare + `,{"kind":"texas_medicaid","name":"Medicaid"},{"kind":"medicare","name":"New card"}`, "Medicare, New card, Medicaid"},
		"Medicare twice and a job plan":           {`"medicare_basis":"age"`, medicare + "," + job(big)[len(medicare)+1:] + `,{"kind":"medicare","name":"New card"}`, "Job Plan, Medicare, New card"},
		"Medicare and Advantage":                  {`"last_name":"x"`, medicare + `,{"kind":"medicare_advantage","name":"Advantage"}`, "Advantage, Medicare"},
		"the state and a Texas plan":              {`"last_name":"x"`, `{"kind":"texas_medicaid","name":"Medicaid"},{"kind":"other_medicaid","name":"Plan","texas_medicaid_plan":true}`, "Plan, Medicaid"},
		"Medicaid of two states":                  {`"last_name":"x"`, `{"kind":"texas_medicaid","name":"Medicaid"},{"kind":"other_medicaid","name":"Other state"}`, "?"},
		"workers' compensation before everything": {`"medicare_basis":"age"`, medicare + `,{"kind":"workers_comp","name":"Comp"}`, "Comp, Medicare"},
	} {
		var x Chart
		if err := json.Unmarshal([]byte(`{"date_of_service":"2026-12-28","patient":{`+c.patient+`},"payers":[`+c.payers+`]}`), &x); err != nil {
			t.Fatal(name, err)
		}
		list, ask := x.inOrder()
		var names []string
		for _, p := range list {
			names = append(names, p.Name)
		}
		got := strings.Join(names, ", ")
		if ask != "" {
			got = "?" + ask[strings.Index(ask, "?")+1:]
		}
		if want, asks := strings.CutPrefix(c.want, "?"); asks && !strings.HasPrefix(got, "?"+want) || !asks && got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
