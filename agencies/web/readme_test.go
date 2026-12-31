package web

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"loadedmile/agencies/profile"
)

// The README's example is a real profile, and the answer beside it is the real answer.
func TestReadme(t *testing.T) {
	x := open(t)
	p := profile.Sample("BAY", 1)
	p.NPI, p.Name, p.Crew, p.StateNumbers = "1234567893", "Bayline EMS (made up)", p.Crew[:1], nil
	p.Payers = p.Payers[1:]
	p.PricesCents = map[string]int64{"A0425": 2200, "A0427": 165000, "A0428": 87500, "A0429": 115000}
	_, answer := x.api("POST", "/v1/check", key, js(p))
	b, err := os.ReadFile("../README.md")
	x.ok(err)
	if os.Getenv("SHOW") != "" {
		x.ok(os.WriteFile(os.Getenv("SHOW")+"/profile", []byte(js(p)), 0o600))
		x.ok(os.WriteFile(os.Getenv("SHOW")+"/answer", []byte(answer), 0o600))
	}
	for name, want := range map[string]string{"profile": js(p), "answer": answer} {
		m := regexp.MustCompile("(?s)<!-- " + name + " -->\n```json\n(.*?)```").FindSubmatch(b)
		var got, real any
		if m == nil || json.Unmarshal(m[1], &got) != nil || json.Unmarshal([]byte(want), &real) != nil || js(got) != js(real) {
			t.Errorf("%s in the README is not the real one", name)
		}
	}
}
