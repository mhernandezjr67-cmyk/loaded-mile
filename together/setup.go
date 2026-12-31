package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"loadedmile/coverage/check"
	"loadedmile/coverage/link"
	"loadedmile/coverage/x12"
	"loadedmile/gateway/hub"
)

// The parts each want the agencies and payers written down in their own way.
// Everything here is worked out from the one setup of the joined program, so
// the three can never say different things.

const passwordEnv = "TOGETHER_PAYER_PASSWORD"

// askAs is the name each payer goes by in an eligibility question.
func askAs(p parts.Payer) string {
	if p.Kind == engine.Medicare {
		return "CMS"
	}
	return "PL" + p.PayerID
}

func forCoverage(s *parts.Setup, payers string) *check.Config {
	c := &check.Config{Test: true, SenderID: "PRETENDBILL", Connector: link.Settings{URL: payers, Username: "pretend", PasswordEnv: passwordEnv, TimeoutSeconds: 20}}
	seen := map[string]bool{}
	byCard := [][]string{{"member_id", "last_name", "first_name", "birth_date"}, {"last_name", "first_name", "birth_date"}}
	for _, a := range s.Agencies {
		c.Agencies = append(c.Agencies, check.Agency{AgencyID: a.AgencyID, Name: a.Billing.Name, NPI: a.Billing.NPI})
		for _, p := range a.Payers {
			if seen[p.PayerID] {
				continue
			}
			seen[p.PayerID] = true
			x := check.Payer{PayerID: p.PayerID, Name: p.Name, Kind: string(p.Kind), OfficeAllyID: p.OfficeAllyID, AskAs: askAs(p), ReceiverID: "PRETENDHUB", Ask: "when_named", Searches: byCard, PastDays: 1000, FutureDays: 30}
			switch p.Kind {
			case engine.Medicare:
				x.OtherNames, x.Ask, x.ReceiverID = []string{"Medicare"}, "from_65", "CMS"
				x.Searches = [][]string{byCard[0], {"member_id", "last_name", "birth_date"}, {"member_id", "last_name", "first_name"}}
				x.ServiceTypes = []string{"30", "45", "AG"}
				x.Separators = x12.Separators{Element: "*", Component: "|", Segment: "~", Repeat: "^"}
			case engine.TexasMedicaid:
				x.OtherNames, x.Ask = []string{"Medicaid"}, "always"
			case engine.MedicareAdvantage:
				x.Contracts = []string{"H1234"}
			}
			if p.Kind != engine.Medicare && p.Kind != engine.TexasMedicaid {
				x.Auth = &check.AuthSetup{AskAs: x.AskAs, ReceiverID: "PRETENDHUB", DateCode: "AAH"}
			}
			c.Payers = append(c.Payers, x)
		}
	}
	return c
}

func fax(n int) string { return fmt.Sprintf("713-555-%04d", 200+n) }

// account is the agency's made-up bank account.
func account(i int) string { return fmt.Sprintf("00077700%d", i+1) }

func forGateway(s *parts.Setup, coverage, carrier string) *hub.Setup {
	g := &hub.Setup{MadeUp: true, Coverage: coverage, Carrier: carrier}
	for i, a := range s.Agencies {
		b := a.Billing.Address
		x := hub.Agency{AgencyID: a.AgencyID, Name: a.Billing.Name, NPI: a.Billing.NPI, Phone: a.Phone, Address: []string{b.Street, fmt.Sprintf("%s, %s %s", b.City, b.State, b.Zip)},
			Papers:   hub.Reach{Fax: fax(90 + i)},
			Accounts: []hub.Account{{Number: account(i), Format: "bai2", NotPayers: []string{"CARD PROCESSOR", "PAYROLL"}, Bank: hub.BankDesk{Name: "Sample Bank", Reach: hub.Reach{Fax: fax(80 + i)}}}}}
		for j, p := range a.Payers {
			r := hub.Reach{Fax: fax(j), Mail: []string{p.Name + " Appeals", fmt.Sprintf("PO Box %d", 100+j), "Dallas, TX 75001"}}
			if j%3 == 2 { // this one has no fax
				r.Fax = ""
			}
			x.Payers = append(x.Payers, hub.Payer{OfficeAllyID: p.OfficeAllyID, Name: p.Name, Reach: r})
		}
		g.Agencies = append(g.Agencies, x)
	}
	return g
}

func write(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return replace(path, raw)
}

func replace(path string, raw []byte) error {
	if err := os.WriteFile(path+".new", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}
