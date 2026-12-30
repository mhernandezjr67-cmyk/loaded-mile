package engine_test

import (
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/compliance/engine"
)

func TestSourcesAreOfficial(t *testing.T) {
	// Cornell copies the Texas code word for word, and is used only because the
	// State's own page does not open for programs.
	hosts := []string{"www.ecfr.gov", "www.cms.gov", "www.govinfo.gov", "oig.hhs.gov", "tcss.legis.texas.gov", "www.tmhp.com", "www.law.cornell.edu"}
	all := engine.Sources()
	seen := map[string]bool{}
	for _, s := range all.Sources {
		u, err := url.Parse(s.URL)
		if err != nil || u.Scheme != "https" || !slices.Contains(hosts, u.Host) {
			t.Errorf("%s points to %s", s.ID, s.URL)
		}
		if len(strings.Fields(s.Quote)) < 4 || s.Title == "" || seen[s.ID] {
			t.Errorf("%s has no proper quote or title, or is there twice", s.ID)
		}
		seen[s.ID] = true
	}
	for _, u := range all.Unverified {
		if !strings.HasPrefix(u.ID, "U-") || seen[u.ID] || u.What == "" || u.Until == "" {
			t.Errorf("unverified item %+v is not complete", u)
		}
		seen[u.ID] = true
	}

	// Each one must be used somewhere, or it only pads the list.
	code := ""
	for _, f := range must[[]string](t)(filepath.Glob("*.go")) {
		if f != "sources.go" && !strings.HasSuffix(f, "_test.go") {
			code += string(must[[]byte](t)(os.ReadFile(f)))
		}
	}
	for id := range seen {
		if !strings.Contains(code, `"`+id+`"`) {
			t.Errorf("nothing uses %s", id)
		}
	}
}

var (
	tags   = regexp.MustCompile(`(?s)<(script|style).*?</(script|style)>|<[^>]+>`)
	spaces = regexp.MustCompile(`[\s\x{a0}]+`)
	quotes = strings.NewReplacer("’", "'", "‘", "'", "“", `"`, "”", `"`)
	hyphen = regexp.MustCompile(`-\n\s*`)
)

// Set COMPLIANCE_LIVE=1 to open every official page and find each quote in it.
func TestQuotesAreStillOnTheOfficialPages(t *testing.T) {
	if os.Getenv("COMPLIANCE_LIVE") == "" {
		t.Skip("set COMPLIANCE_LIVE=1 to read the official pages")
	}
	pages := map[string]string{}
	read := func(address string) string {
		if p, ok := pages[address]; ok {
			return p
		}
		get := address
		if s, ok := strings.CutPrefix(address, "https://www.ecfr.gov/current/title-"); ok { // the page itself is built by a script
			title, section, _ := strings.Cut(s, "/section-")
			part, _, _ := strings.Cut(section, ".")
			get = "https://www.ecfr.gov/api/versioner/v1/full/" + ecfrDate(t) + "/title-" + title + ".xml?part=" + part + "&section=" + section
		}
		body := fetch(t, get)
		if strings.HasPrefix(body, "%PDF") {
			path := save(t, "page.pdf", []byte(body))
			out, err := exec.Command("pdftotext", path, "-").Output() //nolint:gosec // a test tool
			if err != nil {
				t.Fatalf("pdftotext is needed to read %s: %v", address, err)
			}
			body = hyphen.ReplaceAllString(string(out), "") + "\n" + string(out)
		} else {
			body = html.UnescapeString(tags.ReplaceAllString(body, " "))
		}
		pages[address] = quotes.Replace(spaces.ReplaceAllString(body, " "))
		return pages[address]
	}
	tight := func(s string) string { return strings.ReplaceAll(s, " ", "") }
	for _, s := range engine.Sources().Sources {
		if !strings.Contains(tight(read(s.URL)), tight(quotes.Replace(s.Quote))) {
			t.Errorf("%s: %q is no longer at %s", s.ID, s.Quote, s.URL)
		}
	}
}

func ecfrDate(t *testing.T) string {
	t.Helper()
	m := regexp.MustCompile(`"number":42,[^}]*"up_to_date_as_of":"([0-9-]+)"`).FindStringSubmatch(fetch(t, "https://www.ecfr.gov/api/versioner/v1/titles.json"))
	if m == nil {
		t.Fatal("eCFR did not say how current it is")
	}
	return m[1]
}

func fetch(t *testing.T, address string) string {
	t.Helper()
	req := must[*http.Request](t)(http.NewRequest(http.MethodGet, address, nil))
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		t.Fatalf("%s: %v", address, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("%s answered %s", address, resp.Status)
	}
	return string(must[[]byte](t)(io.ReadAll(resp.Body)))
}
