package web

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"loadedmile/agencies/profile"
)

func usd(c int64) string {
	if c == 0 {
		return ""
	}
	return fmt.Sprintf("%d.%02d", c/100, c%100)
}

func whole(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func tick(b bool) string {
	if b {
		return "yes"
	}
	return ""
}

func three(b *bool) string {
	switch {
	case b == nil:
		return ""
	case *b:
		return "yes"
	}
	return "no"
}

// toForm fills the fields of the page from a profile.
func toForm(p *profile.Profile) url.Values {
	f := url.Values{}
	set := func(k, v string) { f.Set(k, v) }
	addr := func(k string, a profile.Address) {
		set(k+"street", a.Street)
		set(k+"city", a.City)
		set(k+"state", a.State)
		set(k+"zip", a.Zip)
	}
	for k, v := range map[string]string{"agency_id": p.AgencyID, "name": p.Name, "npi": p.NPI, "tax_id": p.TaxID, "taxonomy": p.Taxonomy, "time_zone": p.TimeZone, "phone": p.Phone, "c_name": p.Contact.Name, "c_email": p.Contact.Email, "c_phone": p.Contact.Phone,
		"license": p.License, "state_numbers": strings.Join(p.StateNumbers, ", "), "medicare_number": p.MedicareNumber, "medicaid_number": p.MedicaidNumber, "medicaid_since": p.MedicaidSince, "first_day": p.FirstDay, "assignment": tick(p.AcceptsAssignment),
		"als_procedures": strings.Join(p.ALSProcedures, "\n"), "bls_procedures": strings.Join(p.BLSProcedures, "\n"), "als_calls": strings.Join(p.ALSCalls, ", "), "form_assigns": tick(p.FormAssigns), "form_releases": tick(p.FormReleases), "form_lien": tick(p.FormLien),
		"no_transport": tick(p.BillsNoTransport), "home_reason": p.HomeReason, "drugs": tick(p.KeepsDrugs), "fee_percent": usd(p.Fee.PercentBps), "fee_trip": usd(p.Fee.PerTripCents), "fee_minimum": usd(p.Fee.MinimumCents)} {
		set(k, v)
	}
	addr("a_", p.Address)
	addr("m_", p.MailTo)
	for c, n := range p.PricesCents {
		set("price_"+c, usd(n))
	}
	var l []string
	for _, x := range p.Crew {
		l = append(l, strings.Join([]string{x.UserID, x.Name, x.Level, x.BirthDate, x.CertNumber, x.CertFrom, x.CertTo}, "; "))
	}
	set("crew", strings.Join(l, "\n"))
	l = nil
	for _, x := range p.Places {
		l = append(l, strings.Join([]string{x.PlaceID, x.Kind, x.Name, x.Address.Street, x.Address.City, x.Address.State, x.Address.Zip}, "; "))
	}
	set("places", strings.Join(l, "\n"))
	set("payers", strconv.Itoa(len(p.Payers)))
	for i, x := range p.Payers {
		k := fmt.Sprintf("p%d_", i)
		way, share := "", ""
		switch {
		case x.PercentBps > 0:
			way, share = "percent", usd(x.PercentBps)
		case x.MedicareBps > 0:
			way, share = "medicare", usd(x.MedicareBps)
		case len(x.RatesCents) > 0:
			way = "rates"
		}
		var rates []string
		for _, c := range slices.Sorted(maps.Keys(x.RatesCents)) {
			rates = append(rates, c+" "+usd(x.RatesCents[c]))
		}
		for n, v := range map[string]string{"id": x.PayerID, "name": x.Name, "kind": x.Kind, "oa": x.OfficeAllyID, "remit": strings.Join(x.RemitIDs, ", "), "code": x.FilingCode, "filing": whole(x.FilingDays), "appeal": whole(x.AppealDays), "pay": whole(x.PayDays),
			"correction": whole(x.CorrectionDays), "dispute": whole(x.DisputeDays), "replace": tick(x.AcceptsReplacement), "network": three(x.InNetwork), "auth": three(x.AuthNonEmergency), "pcs": three(x.PCSNonEmergency), "contract": x.ContractID,
			"way": way, "share": share, "rates": strings.Join(rates, "\n"), "fax": x.Fax, "mail": strings.Join(x.Mail, "\n")} {
			set(k+n, v)
		}
	}
	return f
}

// fromForm reads the page back. What cannot be read is named, and the rest is kept.
func fromForm(f url.Values) (*profile.Profile, []profile.Finding) {
	var bad []profile.Finding
	fault := func(field, text string, a ...any) {
		bad = append(bad, profile.Finding{Field: field, Level: "stop", Text: fmt.Sprintf(text, a...)})
	}
	get := func(k string) string { return strings.TrimSpace(f.Get(k)) }
	lines := func(k string) (out []string) {
		for _, x := range strings.Split(strings.ReplaceAll(f.Get(k), "\r\n", "\n"), "\n") {
			if x = strings.TrimSpace(x); x != "" {
				out = append(out, x)
			}
		}
		return
	}
	commas := func(k string) (out []string) {
		for _, x := range strings.Split(f.Get(k), ",") {
			if x = strings.TrimSpace(x); x != "" {
				out = append(out, x)
			}
		}
		return
	}
	// hundredths reads 12.5 as 1250: dollars into cents, and percent into hundredths of one.
	hundredths := func(field, what, s string) int64 {
		s = strings.NewReplacer("$", "", ",", "", " ", "", "%", "").Replace(s)
		if s == "" {
			return 0
		}
		a, b, _ := strings.Cut(s, ".")
		n, err := strconv.ParseUint(a, 10, 40)
		m, err2 := strconv.ParseUint((b + "00")[:2], 10, 8)
		if err != nil || err2 != nil || len(b) > 2 {
			fault(field, "%s: %q is not an amount such as 875.00.", what, s)
			return 0
		}
		return int64(n*100 + m)
	}
	days := func(field, what, s string) int {
		if s == "" {
			return 0
		}
		n, err := strconv.ParseUint(s, 10, 12)
		if err != nil {
			fault(field, "%s: %q is not a number of days.", what, s)
		}
		return int(n)
	}
	maybe := func(s string) *bool {
		yes := s == "yes"
		if s != "yes" && s != "no" {
			return nil
		}
		return &yes
	}
	addr := func(k string) profile.Address {
		return profile.Address{Street: get(k + "street"), City: get(k + "city"), State: strings.ToUpper(get(k + "state")), Zip: get(k + "zip")}
	}
	p := &profile.Profile{AgencyID: get("agency_id"), Name: get("name"), NPI: get("npi"), TaxID: get("tax_id"), Taxonomy: get("taxonomy"), TimeZone: get("time_zone"), Phone: get("phone"), Address: addr("a_"), MailTo: addr("m_"),
		Contact: profile.Contact{Name: get("c_name"), Email: get("c_email"), Phone: get("c_phone")}, License: get("license"), StateNumbers: commas("state_numbers"), MedicareNumber: get("medicare_number"), MedicaidNumber: get("medicaid_number"), MedicaidSince: get("medicaid_since"),
		FirstDay: get("first_day"), AcceptsAssignment: get("assignment") == "yes", ALSProcedures: lines("als_procedures"), BLSProcedures: lines("bls_procedures"), ALSCalls: commas("als_calls"), FormAssigns: get("form_assigns") == "yes", FormReleases: get("form_releases") == "yes",
		FormLien: get("form_lien") == "yes", BillsNoTransport: get("no_transport") == "yes", HomeReason: get("home_reason"), KeepsDrugs: get("drugs") == "yes", PricesCents: map[string]int64{},
		Fee: profile.Fee{PercentBps: hundredths("our_fee", "Our percent", get("fee_percent")), PerTripCents: hundredths("our_fee", "Our fee for a trip", get("fee_trip")), MinimumCents: hundredths("our_fee", "Our smallest fee", get("fee_minimum"))}}
	if p.MailTo.Street == "" && p.MailTo.City == "" && p.MailTo.Zip == "" {
		p.MailTo = profile.Address{} // the state alone is no address
	}
	for _, c := range profile.Codes {
		if n := hundredths("prices_cents", c, get("price_"+c)); n > 0 {
			p.PricesCents[c] = n
		}
	}
	split := func(k, what string, n int) (out [][]string) {
		for i, x := range lines(k) {
			l := strings.Split(x, ";")
			for j := range l {
				l[j] = strings.TrimSpace(l[j])
			}
			if len(l) > n {
				fault(k, "%s, line %d: there are more than %d parts between the semicolons.", what, i+1, n)
				l = l[:n]
			}
			out = append(out, append(l, make([]string, n-len(l))...))
		}
		return
	}
	for _, x := range split("crew", "Crew", 7) {
		p.Crew = append(p.Crew, profile.Person{UserID: x[0], Name: x[1], Level: strings.ToLower(x[2]), BirthDate: x[3], CertNumber: x[4], CertFrom: x[5], CertTo: x[6]})
	}
	for _, x := range split("places", "Places", 7) {
		p.Places = append(p.Places, profile.Place{PlaceID: x[0], Kind: strings.ToLower(x[1]), Name: x[2], Address: profile.Address{Street: x[3], City: x[4], State: strings.ToUpper(x[5]), Zip: x[6]}})
	}
	count, _ := strconv.Atoi(get("payers"))
	for i := range max(0, min(count, 100)) {
		k := fmt.Sprintf("p%d_", i)
		if get(k+"remove") == "yes" || get(k+"id") == "" && get(k+"name") == "" {
			continue
		}
		at, name := fmt.Sprintf("payers[%d]", len(p.Payers)), get(k+"name")
		x := profile.Payer{PayerID: get(k + "id"), Name: name, Kind: get(k + "kind"), OfficeAllyID: get(k + "oa"), RemitIDs: commas(k + "remit"), FilingCode: get(k + "code"), FilingDays: days(at, name, get(k+"filing")), AppealDays: days(at, name, get(k+"appeal")),
			PayDays: days(at, name, get(k+"pay")), CorrectionDays: days(at, name, get(k+"correction")), DisputeDays: days(at, name, get(k+"dispute")), AcceptsReplacement: get(k+"replace") == "yes", InNetwork: maybe(get(k + "network")), AuthNonEmergency: maybe(get(k + "auth")),
			PCSNonEmergency: maybe(get(k + "pcs")), ContractID: get(k + "contract"), Fax: get(k + "fax"), Mail: lines(k + "mail")}
		share := hundredths(at, name, get(k+"share"))
		switch get(k + "way") {
		case "percent":
			x.PercentBps = share
		case "medicare":
			x.MedicareBps = share
		case "rates":
			x.RatesCents = map[string]int64{}
			for _, l := range lines(k + "rates") {
				c, v, _ := strings.Cut(strings.NewReplacer(":", " ", "=", " ").Replace(l), " ")
				if n := hundredths(at, name+", "+c, v); n > 0 {
					x.RatesCents[strings.ToUpper(c)] = n
				} else {
					fault(at, "%s: write each price on its own line, such as A0428 310.00.", name)
				}
			}
		}
		if (x.PercentBps == 0 && x.MedicareBps == 0) && (get(k+"way") == "percent" || get(k+"way") == "medicare") {
			fault(at, "%s: give the percent that the contract pays.", name)
		}
		p.Payers = append(p.Payers, x)
	}
	return p, bad
}
