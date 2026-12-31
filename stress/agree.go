package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	same "loadedmile/stress/ask"
)

// careful parts may name an earlier last day than the others. They say so in their own words, and an early day never costs a claim.
var careful = map[string]string{
	"accidents":  "never moves a day off a weekend",
	"checkup":    "never moves a day off a weekend",
	"facilities": "never moves a day off a weekend",
	"core":       "never moves a day off a weekend",
}

var titles = map[string]string{
	"file-medicare":    "The last day to send a claim to Medicare",
	"file-texas":       "The last day to send a claim to Texas Medicaid",
	"file-texas-added": "The same, when Medicaid was added after the trip",
	"file-texas-after": "The same, after another insurer's answer",
	"appeal-medicare":  "The last day for a first appeal to Medicare",
	"appeal-texas":     "The last day for an appeal to Texas Medicaid",
	"first-bill":       "The last day for a patient's first bill in Texas",
	"miles-medicare":   "Miles as billed to Medicare",
	"price-medicare":   "Medicare's price for a ride",
	"price-texas":      "Texas Medicaid's price for a ride",
	"npi":              "Is this a real NPI?",
	"medicare-number":  "Has this the shape of a Medicare number?",
}

// questions are the same for every part.
func questions(seed uint64) (list []same.Q) {
	r := rand.New(rand.NewPCG(seed, 33))
	pick := func(l ...string) string { return l[r.IntN(len(l))] }
	for d := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC); d.Year() < 2029; d = d.AddDate(0, 0, 1) {
		day := d.Format(time.DateOnly)
		for _, k := range []string{"file-medicare", "file-texas", "appeal-medicare", "appeal-texas", "first-bill"} {
			list = append(list, same.Q{Kind: k, Day: day})
		}
		for _, k := range []string{"file-texas-added", "file-texas-after"} {
			for _, n := range []int{1 + r.IntN(90), 90 + r.IntN(180), 270 + r.IntN(90)} {
				list = append(list, same.Q{Kind: k, Day: day, Then: d.AddDate(0, 0, n).Format(time.DateOnly)})
			}
		}
	}
	for n := int64(1); n < 130_000; n += 1 + r.Int64N(60) {
		list = append(list, same.Q{Kind: "miles-medicare", N: n})
	}
	zips := []string{"77002", "77030", "77520", "77598", "77550", "77320", "78840", "79830", "75201", "78701", "79901", "79101", "77511", "77577", "75230", "75060", "75801", "75751", "78624", "78631", "78643", "76901"}
	for range 6000 {
		day := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, r.IntN(4*365)).Format(time.DateOnly)
		q := same.Q{Kind: "price-medicare", Day: day, Code: pick("A0426", "A0427", "A0428", "A0429", "A0433", "A0434"), Zip: pick(zips...), N: (1 + r.Int64N(999)) * 100}
		q.Yes = q.Code == "A0428" && r.IntN(2) == 0
		list = append(list, q)
		q.Kind, q.Zip, q.Yes = "price-texas", "", false
		list = append(list, q)
	}
	const letters = "ACDEFGHJKMNPQRTUVWXY"
	for range 3000 {
		b := []byte(fmt.Sprintf("%010d", r.Int64N(1e10)))
		list = append(list, same.Q{Kind: "npi", Text: string(b)})
		m := []byte{byte('0' + r.IntN(10)), letters[r.IntN(20)], letters[r.IntN(20)], byte('0' + r.IntN(10)), letters[r.IntN(20)], letters[r.IntN(20)], byte('0' + r.IntN(10)), letters[r.IntN(20)], letters[r.IntN(20)], byte('0' + r.IntN(10)), byte('0' + r.IntN(10))}
		if r.IntN(2) == 0 {
			m[r.IntN(len(m))] = "SLOIBZ09A-a "[r.IntN(12)]
		}
		list = append(list, same.Q{Kind: "medicare-number", Text: string(m)})
	}
	for _, s := range []string{"", "123456789", "12345678901", "1234567893", "12345678 3", "１234567893", "1EG4-TE5-MK73", "1EG4TE5MK73"} {
		list = append(list, same.Q{Kind: "npi", Text: s}, same.Q{Kind: "medicare-number", Text: s})
	}
	return list
}

// agree asks several parts the same questions about rules that each of them works out by itself.
// No part can see this alone: its own tests pass, and yet two pages name two last days for one claim.
func agree(ctx context.Context, root string, seed uint64, only []string) error {
	work, err := os.MkdirTemp("", "loadedmile-stress-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	helper, err := parts.ReadFile("ask/ask.go")
	if err != nil {
		return err
	}
	helper = []byte(strings.Replace(string(helper), "\npackage ask\n", "\npackage zzask\n", 1))
	list := questions(seed)
	b, _ := json.Marshal(list)
	asked := filepath.Join(work, "ask.json")
	if err := os.WriteFile(asked, b, 0o600); err != nil {
		return err
	}
	said := map[string]map[int]string{} // by part
	copied := map[string]bool{}
	trouble := 0
	for i, j := range jobs("agree") {
		if _, err := os.Stat(filepath.Join(root, j.module)); err != nil || len(only) > 0 && !slices.Contains(only, j.module) {
			continue
		}
		home, inside, err := place(root, work, "agree", "zzask/ask.go", helper, j, copied)
		if err != nil {
			return err
		}
		to := filepath.Join(work, fmt.Sprintf("say-%d.json", i))
		c := exec.CommandContext(ctx, "go", "test", "-count=1", "-run=^TestStressAgree$", "./"+strings.Trim(inside+"/"+j.pkg, "/"))
		c.Dir, c.Env = home, append(os.Environ(), "LM_ASK="+asked, "LM_SAY="+to, "GOWORK=off")
		out, err := c.CombinedOutput()
		b, readErr := os.ReadFile(to)
		if err != nil || readErr != nil {
			trouble++
			fmt.Printf("%s could not be asked: %s\n", j.module, tail(out))
			continue
		}
		one := map[int]string{}
		if err := json.Unmarshal(b, &one); err != nil {
			return err
		}
		if said[j.module] == nil {
			said[j.module] = map[int]string{}
		}
		maps.Copy(said[j.module], one)
	}
	names := slices.Sorted(maps.Keys(said))
	bad := 0
	for _, k := range slices.Sorted(maps.Keys(titles)) {
		var who []string
		n := 0
		type odd struct {
			first string
			count int
		}
		odds := map[string]*odd{}
		for i, q := range list {
			if q.Kind != k {
				continue
			}
			var l []string
			latest := ""
			for _, p := range names {
				if a, ok := said[p][i]; ok {
					l = append(l, p)
					latest = max(latest, a)
					if !slices.Contains(who, p) {
						who = append(who, p)
					}
				}
			}
			if len(l) < 2 {
				continue
			}
			n++
			days := strings.HasPrefix(k, "file-") || strings.HasPrefix(k, "appeal-")
			// The parts that move days off weekends have to agree with each other, and nobody may be later than they are.
			strict := ""
			for _, p := range l {
				if careful[p] == "" {
					strict = max(strict, said[p][i])
				}
			}
			wrong := false
			for _, p := range l {
				a := said[p][i]
				switch {
				case strings.HasPrefix(a, "crash"):
					wrong = true
				case days && careful[p] != "" && strict != "":
					wrong = wrong || a > strict || between(a, strict) > 7
				case days && careful[p] != "":
				default:
					wrong = wrong || strict != "" && a != strict
				}
			}
			if !wrong {
				continue
			}
			var groups []string
			by := map[string][]string{}
			for _, p := range l {
				by[said[p][i]] = append(by[said[p][i]], p)
			}
			for _, a := range slices.Sorted(maps.Keys(by)) {
				groups = append(groups, strings.Join(by[a], " and "))
			}
			key := strings.Join(groups, " / ")
			if odds[key] == nil {
				var b bytes.Buffer
				fmt.Fprintf(&b, "%s:", q)
				for _, a := range slices.Sorted(maps.Keys(by)) {
					fmt.Fprintf(&b, " %s says %s;", strings.Join(by[a], " and "), a)
				}
				odds[key] = &odd{first: strings.TrimRight(strings.TrimSpace(b.String()), ";")}
			}
			odds[key].count++
		}
		if n == 0 {
			continue
		}
		slices.Sort(who)
		all := 0
		for _, o := range odds {
			all += o.count
		}
		fmt.Printf("%-58s %5d asked, %5d without agreement   %s\n", titles[k], n, all, strings.Join(who, ", "))
		for _, key := range slices.SortedFunc(maps.Keys(odds), func(a, b string) int { return odds[b].count - odds[a].count }) {
			fmt.Printf("    %4d times, such as %s\n", odds[key].count, odds[key].first)
		}
		if all > 0 {
			bad++
		}
	}
	if bad+trouble > 0 {
		return fmt.Errorf("%d rules without agreement, %d parts that could not be asked", bad, trouble)
	}
	return nil
}

func between(a, b string) int {
	x, err1 := time.Parse(time.DateOnly, a)
	y, err2 := time.Parse(time.DateOnly, b)
	if err1 != nil || err2 != nil {
		return 1 << 20
	}
	return int(y.Sub(x).Hours() / 24)
}
