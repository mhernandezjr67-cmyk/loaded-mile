package engine

import "time"

// SetClock lets a test choose the time written in the log.
func (b *Book) SetClock(t time.Time) { b.clock = func() time.Time { return t } }

// Passphrases are made slow to guess on purpose. Tests do not need that.
func init() { passRounds = 1000 }

var RunOut = runOut

var Checks = func() []string {
	return []string{"right_chart", "right_patient", "transport_happened", "claim_lines", "level_of_service", "crew_certified", "crew_not_excluded", "medical_necessity", "physician_certification", "prior_authorization", "origin_destination", "mileage", "signature", "chart_changes", "duplicate", "overlapping_trips", "patient_status"}
}
