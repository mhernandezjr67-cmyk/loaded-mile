package join

import (
	"testing"

	"loadedmile/app/parts"
)

// A patient has Medicare and a supplement, and coverage asks for both cards, one
// after the other. The second one read out must not push out the first.
func TestTwoCardsReadOut(t *testing.T) {
	tr := &Trip{t: &Tx{Agency: &parts.Agency{AgencyID: "BAY"}}, Stage: Preparing, Rec: Record{Chart: &parts.ChartDoc{}}}
	read := func(payer, number, last string) {
		if err := tr.takeCard("Bea", Reply{Action: "new_card", Fields: map[string]string{"payer_name": payer, "member_id": number, "last_name": last}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	has := func(payer, number, last string, others ...string) {
		t.Helper()
		q := tr.question(&Facts{})
		got := []string{}
		for _, c := range q.OtherCards {
			got = append(got, c.MemberID+c.LastName)
		}
		if q.PayerName != payer || q.MemberID != number || q.LastName != last || len(got) != len(others) || len(got) > 0 && got[0] != others[0] {
			t.Errorf("asked with %q %q %q and %q", q.PayerName, q.MemberID, q.LastName, got)
		}
	}
	read("Medicare Part B", "0N71E06XT76", "Sample")
	has("Medicare Part B", "0N71E06XT76", "Sample")
	read("Pelican Medicare Supplement", "T1", "Sample-Hale") // she married, and only this payer knows
	has("Medicare Part B", "0N71E06XT76", "Sample", "T1Sample-Hale")
	read("Pelican Medicare Supplement", "T2", "") // read wrong the first time
	has("Medicare Part B", "0N71E06XT76", "Sample", "T2")
	read("", "", "Sample-Hale") // the cards were right and the name was not
	has("Medicare Part B", "0N71E06XT76", "Sample-Hale", "T2")
}
