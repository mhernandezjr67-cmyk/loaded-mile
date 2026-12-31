package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// scores says what the score of each part looks like, to read one back.
var scores = map[string]func() any{
	"claims_and_payments": func() any { return new(MoneyScore) }, "learning": func() any { return new(learnScore) }, "charting": func() any { return new(chartScore) }, "coding": func() any { return new(codeScore) },
	"rulebook": func() any { return new(ruleScore) }, "patients": func() any { return new(billScore) }, "dispatch": func() any { return new(callScore) }, "mailroom": func() any { return new(mailScore) },
	"core": func() any { return new(heartScore) }, "workspace": func() any { return new(deskScore) }, "compliance": func() any { return new(auditScore) }, "coverage": func() any { return new(memberScore) },
	"approvals": func() any { return new(approveScore) }, "recheck": func() any { return new(bookedScore) }, "checkup": func() any { return new(lookScore) }, "gateway": func() any { return new(bankScore) },
	"series": func() any { return new(seriesScore) }, "facilities": func() any { return new(payScore) }, "accidents": func() any { return new(crashScore) }, "migrate": func() any { return new(moveScore) },
	"owed": func() any { return new(owedScore) }, "joined": func() any { return new(joinedScore) }, "storms": func() any { return new(joinedScore) }, "ops": func() any { return new(opsScore) },
}

// readCard reads a scorecard.json of an earlier run.
func readCard(name string) (*Card, error) {
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var c Card
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	var in struct {
		Parts map[string]struct {
			Score json.RawMessage `json:"score"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	for k, p := range c.Parts {
		if p.Status != "scored" {
			continue
		}
		if scores[k] == nil {
			return nil, fmt.Errorf("%s: nobody knows a part %q", name, k)
		}
		v := scores[k]()
		if err := json.Unmarshal(in.Parts[k].Score, v); err != nil {
			return nil, fmt.Errorf("%s, %s: %w", name, k, err)
		}
		p.Score = v
	}
	return &c, nil
}

// onePage makes one scorecard of several runs. The first one gives the
// headline; parts it did not run come from the others.
func onePage(list, out string) error {
	var c *Card
	for _, name := range strings.Split(list, ",") {
		x, err := readCard(name)
		if err != nil {
			return err
		}
		if c == nil {
			c = x
			continue
		}
		for k, p := range x.Parts {
			if old := c.Parts[k]; p.Status == "scored" && (old == nil || old.Status != "scored") {
				p.From = fmt.Sprintf("seed %d, commit `%s`", x.Seed, x.Commit)
				c.Parts[k] = p
			}
		}
	}
	for _, k := range allParts { // a part that is newer than the runs
		if c.Parts[k] == nil {
			c.Parts[k] = &part{Status: "not_run", Why: "not asked for"}
		}
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	return errors.Join(save(filepath.Join(out, "scorecard.json"), c), os.WriteFile(filepath.Join(out, "scorecard.md"), []byte(c.markdown()), 0o644))
}
