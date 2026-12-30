package rulebook

import (
	"encoding/csv"
	"fmt"
	"sort"
	"strings"
)

// table is either a Medicare fee schedule or a list of ZIP Codes with the
// payment locality and area type CMS gives each one.
type table struct {
	rates map[string]rateRow // locality + code
	zips  map[string]zipRow
}

type rateRow struct {
	Locality, HCPCS          string
	RVU, GPCI                string
	Base                     int64
	Urban, Rural, SuperRural int64 // SuperRural is 0 where CMS lists none
	RuralFirst17             int64
}

type zipRow struct {
	Zip, Locality, Area string // urban, rural or super_rural
	From                Date   // set when the ZIP Code was added partway through
}

var rateHeader = []string{"locality", "hcpcs", "rvu", "gpci", "base_cents", "urban_cents", "rural_cents", "super_rural_cents", "rural_first_17_cents"}
var zipHeader = []string{"zip", "locality", "area", "from"}

func parseTable(text string) (*table, error) {
	rows, err := csv.NewReader(strings.NewReader(text)).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) < 2 {
		return nil, fmt.Errorf("it has no rows")
	}
	t := &table{}
	switch strings.Join(rows[0], ",") {
	case strings.Join(rateHeader, ","):
		t.rates = map[string]rateRow{}
		for i, r := range rows[1:] {
			row := rateRow{Locality: r[0], HCPCS: r[1], RVU: r[2], GPCI: r[3]}
			for j, to := range []*int64{&row.Base, &row.Urban, &row.Rural, &row.SuperRural, &row.RuralFirst17} {
				if r[4+j] == "" {
					continue
				}
				if _, err := fmt.Sscanf(r[4+j], "%d", to); err != nil || *to <= 0 {
					return nil, fmt.Errorf("row %d: %q is not an amount in cents", i+2, r[4+j])
				}
			}
			key := row.Locality + row.HCPCS
			if _, dup := t.rates[key]; dup || row.Urban == 0 || row.Rural == 0 {
				return nil, fmt.Errorf("row %d: repeated or missing rate", i+2)
			}
			t.rates[key] = row
		}
	case strings.Join(zipHeader, ","):
		t.zips = map[string]zipRow{}
		for i, r := range rows[1:] {
			row := zipRow{Zip: r[0], Locality: r[1], Area: r[2]}
			if r[3] != "" {
				if row.From, err = ParseDate(r[3]); err != nil {
					return nil, fmt.Errorf("row %d: %w", i+2, err)
				}
			}
			if _, dup := t.zips[row.Zip]; dup || len(row.Zip) != 5 || areaNames[row.Area] == "" {
				return nil, fmt.Errorf("row %d: repeated or unreadable ZIP Code", i+2)
			}
			t.zips[row.Zip] = row
		}
	default:
		return nil, fmt.Errorf("its columns are not ones this program knows")
	}
	return t, nil
}

var areaNames = map[string]string{"urban": "urban", "rural": "rural", "super_rural": "super rural"}

func (t *table) csv() string {
	var sb strings.Builder
	w := csv.NewWriter(&sb)
	if t.rates != nil {
		w.Write(rateHeader)
		for _, k := range sortedKeys(t.rates) {
			r := t.rates[k]
			rec := []string{r.Locality, r.HCPCS, r.RVU, r.GPCI}
			for _, c := range []int64{r.Base, r.Urban, r.Rural, r.SuperRural, r.RuralFirst17} {
				if c == 0 {
					rec = append(rec, "")
				} else {
					rec = append(rec, fmt.Sprint(c))
				}
			}
			w.Write(rec)
		}
	} else {
		w.Write(zipHeader)
		for _, k := range sortedKeys(t.zips) {
			r := t.zips[k]
			w.Write([]string{r.Zip, r.Locality, r.Area, string(r.From)})
		}
	}
	w.Flush()
	return sb.String()
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
