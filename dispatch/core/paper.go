package core

import (
	"fmt"
	"strings"
)

// Gap is one thing billing will need that the trip does not have yet. A gap never holds up a ride.
type Gap struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

var vague = map[string]bool{"": true, "transport": true, "dialysis": true, "appointment": true, "sick": true, "n/a": true,
	"na": true, "none": true, "weakness": true, "per facility": true, "medical": true, "unknown": true, "discharge": true}

func isVague(s string) bool { return vague[strings.ToLower(strings.Trim(strings.TrimSpace(s), "."))] }

func pays(kind *string) bool { return kind != nil && *kind != "self_pay" && *kind != "facility" }

// NeedsPCS: non-emergency ambulance rides that an insurer pays for. Wheelchair vans and emergencies do not need one.
func (t *Trip) NeedsPCS() bool {
	return t.Priority != "emergency" && t.Level != "WC" && (t.PayerKind == nil || pays(t.PayerKind))
}

func (t *Trip) NeedsAuth() bool {
	if t.Priority == "emergency" || t.AuthRule == nil {
		return false
	}
	return *t.AuthRule == "non_emergency" || (*t.AuthRule == "repeat" && t.RepeatID != nil)
}

func gaps(t *Trip) []Gap {
	g := []Gap{}
	if t.Status == "cancelled" {
		return g
	}
	add := func(code, msg string) { g = append(g, Gap{code, msg}) }
	if t.PatientID == nil {
		add("patient_missing", "Patient has not been identified")
	}
	if t.PayerID == nil {
		add("payer_missing", "No insurance on file")
	} else if pays(t.PayerKind) && strings.TrimSpace(t.MemberID) == "" {
		add("member_id_missing", "Insurance member number is missing")
	}
	if t.NeedsPCS() && t.PcsID == nil {
		add("pcs_missing", "No valid PCS covers "+t.ServiceDate)
	}
	if t.NeedsAuth() && t.AuthID == nil {
		add("auth_missing", "No authorization with trips left covers "+t.ServiceDate)
	}
	if isVague(t.Reason) {
		add("reason_missing", "Reason for transport is missing or too vague")
	}
	if t.Priority != "emergency" && t.Level != "WC" && isVague(t.WhyAmbulance) {
		add("why_ambulance_missing", "Say why other transport would not be safe")
	}
	if t.Status == "completed" && t.MilesLoaded == nil {
		add("mileage_missing", "Loaded mileage was not recorded")
	}
	return g
}

// linkPaperwork attaches papers already on file to trips they cover, earliest trip first, and detaches ones that no longer fit.
// It only links what a person recorded. It never creates, extends or signs anything.
func (o *op) linkPaperwork() error {
	const live = `t.agency_id = $1 AND t.claim_id IS NULL AND t.status <> 'cancelled' AND t.service_date >= $2::date - 14`
	fits := map[string]string{
		"pcs_id": `p.agency_id = t.agency_id AND p.patient_id = t.patient_id AND t.service_date <= p.expires_date
			AND (CASE WHEN t.repeat_id IS NULL THEN p.signed_date <= t.service_date + 2 ELSE p.repeat_use AND p.signed_date <= t.service_date END)`,
		"auth_id": `p.agency_id = t.agency_id AND p.patient_id = t.patient_id AND p.payer_id = t.payer_id
			AND t.service_date BETWEEN p.start_date AND p.end_date`,
	}
	table := map[string]string{"pcs_id": "pcs", "auth_id": "authorizations"}
	needs := map[string]string{
		"pcs_id": `t.priority <> 'emergency' AND t.level <> 'WC'`,
		"auth_id": `t.priority <> 'emergency' AND EXISTS (SELECT 1 FROM payers y WHERE y.payer_id = t.payer_id
			AND (y.auth_rule = 'non_emergency' OR (y.auth_rule = 'repeat' AND t.repeat_id IS NOT NULL)))`,
	}
	for _, col := range []string{"pcs_id", "auth_id"} {
		if err := o.exec(fmt.Sprintf(`UPDATE trips t SET %[1]s = NULL WHERE %[2]s AND t.%[1]s IS NOT NULL
			AND NOT (%[4]s AND EXISTS (SELECT 1 FROM %[3]s p WHERE p.%[1]s = t.%[1]s AND %[5]s))`,
			col, live, table[col], needs[col], fits[col]), o.AgencyID, o.date(o.now)); err != nil {
			return err
		}
	}
	if err := o.exec(`UPDATE trips t SET pcs_id = (SELECT p.pcs_id FROM pcs p WHERE `+fits["pcs_id"]+` ORDER BY p.expires_date DESC, p.pcs_id LIMIT 1)
		WHERE `+live+` AND t.pcs_id IS NULL AND `+needs["pcs_id"]+` AND EXISTS (SELECT 1 FROM pcs p WHERE `+fits["pcs_id"]+`)`,
		o.AgencyID, o.date(o.now)); err != nil {
		return err
	}
	// Authorizations run out, so hand their trips out one at a time in date order.
	type want struct {
		TripID string `db:"trip_id"`
		AuthID string `db:"auth_id"`
		Left   int    `db:"trips_left"`
	}
	list, err := collect[want](o, `SELECT t.trip_id, p.auth_id, p.trips_allowed - (SELECT count(*) FROM trips x WHERE x.auth_id = p.auth_id AND x.status <> 'cancelled')::int AS trips_left
		FROM trips t JOIN authorizations p ON `+fits["auth_id"]+` WHERE `+live+` AND t.auth_id IS NULL AND `+needs["auth_id"]+`
		ORDER BY t.pickup_at, t.trip_id, p.end_date, p.auth_id`, o.AgencyID, o.date(o.now))
	if err != nil {
		return err
	}
	used, done := map[string]int{}, map[string]bool{}
	for _, w := range list {
		if done[w.TripID] || used[w.AuthID] >= w.Left {
			continue
		}
		used[w.AuthID]++
		done[w.TripID] = true
		if err := o.exec(`UPDATE trips SET auth_id = $2 WHERE trip_id = $1`, w.TripID, w.AuthID); err != nil {
			return err
		}
	}
	return nil
}
