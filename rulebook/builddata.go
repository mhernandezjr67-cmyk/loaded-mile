package rulebook

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BuildData reads the official sources again and rewrites the shipped rate
// tables, ZIP Code tables and source fingerprints. It is run by whoever
// maintains this module, never by an agency. It fails if any verified rule's
// words can no longer be found in its source.
func BuildData(out string, get Fetcher, say func(string)) error {
	c, sources, err := builtInContents()
	if err != nil {
		return err
	}
	get = remember(get)
	write := func(name, text string) error {
		return os.WriteFile(filepath.Join(out, name), []byte(text), 0o644)
	}
	byID := map[string]*Source{}
	for _, s := range sources {
		byID[s.SourceID] = s
	}

	rates := byID["cms-fee-files"]
	found, err := rates.links(get, rates.URL)
	if err != nil {
		return err
	}
	for _, m := range found {
		if m[2] < "2024" {
			continue
		}
		raw, err := get(m[1])
		if err != nil {
			return err
		}
		t, err := parseRateFile(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", m[1], err)
		}
		if err := write("tables/medicare_rates_"+m[2]+".csv", t.csv()); err != nil {
			return err
		}
		say(fmt.Sprintf("rates %s: %d Texas rows from %s", m[2], len(t.rates), m[1]))
	}

	// One table serves 2024 to 2026, because every year-end file agrees. This
	// stops if that is ever not so.
	var joined *table
	for _, year := range []string{"2023", "2024", "2025", "2026"} {
		raw, err := get("https://www.cms.gov/files/zip/" + year + "-end-year-zip-code-file.zip")
		if err != nil {
			return err
		}
		t, quarter, err := parseZipFile(raw)
		if err != nil {
			return fmt.Errorf("ZIP Codes %s: %w", year, err)
		}
		if quarter != year+"4" {
			return fmt.Errorf("the %s year-end file is for quarter %s", year, quarter)
		}
		if joined == nil {
			joined = t
			continue
		}
		for z := range joined.zips {
			if _, ok := t.zips[z]; !ok {
				return fmt.Errorf("ZIP Code %s is missing from the %s file", z, year)
			}
		}
		for z, row := range t.zips {
			old, ok := joined.zips[z]
			if !ok {
				row.From = Date(year + "-10-01")
				joined.zips[z] = row
				say("ZIP Code " + z + " first appears in the " + year + " file")
			} else if old.Area != row.Area || old.Locality != row.Locality {
				return fmt.Errorf("ZIP Code %s differs in the %s file", z, year)
			}
		}
	}
	if err := write("tables/medicare_zips_2024.csv", joined.csv()); err != nil {
		return err
	}
	zips := byID["cms-zip-files"]
	if found, err = zips.links(get, zips.URL); err != nil {
		return err
	}
	raw, err := get(found[0][1])
	if err != nil {
		return err
	}
	t, quarter, err := parseZipFile(raw)
	if err != nil {
		return err
	}
	if quarter != "20271" {
		return fmt.Errorf("the current ZIP Code file is for quarter %s. Use the watcher to bring it in", quarter)
	}
	if err := write("tables/medicare_zips_2027.csv", t.csv()); err != nil {
		return err
	}
	moved := 0
	for z, row := range t.zips {
		if joined.zips[z].Area != row.Area {
			moved++
		}
	}
	say(fmt.Sprintf("ZIP Codes: %d for 2027, %d with a new area type", len(t.zips), moved))

	seen := map[string]*Seen{}
	texts := map[string]*passage{}
	today := Date(time.Now().Format(time.DateOnly))
	var faults []string
	for _, s := range sources {
		if strings.HasPrefix(s.Kind, "cms_") {
			raw, err := get(s.URL)
			if err != nil {
				return err
			}
			texts[s.SourceID] = newPassage(markupText(raw))
			continue
		}
		p, address, err := s.read(get)
		if err != nil {
			faults = append(faults, s.SourceID+": "+err.Error())
			continue
		}
		texts[s.SourceID] = p
		v := snapshot(p, address, today)
		v.Text = nil // the shipped copy keeps fingerprints only
		seen[s.SourceID] = v
		say(fmt.Sprintf("%s: %d sentences", s.SourceID, len(v.Hashes)))
	}
	for _, r := range c.Rules {
		for _, cite := range r.Sources {
			p := texts[cite.SourceID]
			if p == nil {
				continue
			}
			if cite.Quote != "" && !p.contains(cite.Quote) {
				faults = append(faults, r.Version()+": its words are not in "+cite.SourceID+": "+cite.Quote)
			}
			if cite.Extract == "" {
				continue
			}
			if prop := compare(r, cite, p); prop != nil {
				ch, _ := json.Marshal(prop.Changes)
				faults = append(faults, fmt.Sprintf("%s: the pattern for %s does not give its values: %s", r.Version(), cite.SourceID, ch))
			}
		}
	}
	if len(faults) > 0 {
		return fmt.Errorf("%d faults:\n%s", len(faults), strings.Join(faults, "\n"))
	}
	text, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	return write("seen.json", string(text)+"\n")
}
