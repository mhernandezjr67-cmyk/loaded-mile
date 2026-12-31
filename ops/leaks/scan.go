package leaks

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Finding is one place in the code that has to be fixed. It never shows the words themselves.
type Finding struct {
	File  string `json:"file"`
	Line  int    `json:"line"`
	Rule  string `json:"rule"`
	Kind  string `json:"kind"`
	Print string `json:"print"` // identifies this exact finding in the allow list
}

func (f Finding) String() string {
	return fmt.Sprintf("%s:%d %s (%s, %s)", f.File, f.Line, explain[f.Rule], f.Rule, f.Print)
}

var explain = map[string]string{
	"private-key": "a private key", "age-key": "a backup key", "aws-key": "an AWS key", "github-token": "a GitHub token", "stripe-key": "a Stripe key",
	"slack-token": "a Slack token", "google-key": "a Google key", "signed-token": "a signed login token",
	"password": "a password written into the code", "password-in-address": "a password inside an address",
	"ssn": "a number that could be a real Social Security number", "medicare-number": "a number that could be a real Medicare number",
	"secret-file": "a file that normally holds secrets", "data-file": "a file that could hold real patient data",
	"logs-private": "a log line that prints a password or patient detail",
}

// sampleMBI is Medicare's published example, 1EG4-TE5-MK73, with any first
// digit. Tests that need several numbers of the right shape use this family.
var sampleMBI = regexp.MustCompile(`^[1-9]EG4TE5MK7[23]$`)

// Allowed is an entry in the allow list. Every entry needs a reason.
type Allowed struct {
	File  string `json:"file"`
	Print string `json:"print,omitempty"` // empty allows the whole file, for lists of examples
	Why   string `json:"why"`
}

// ReadAllowed loads the allow list. No file means nothing is allowed.
func ReadAllowed(file string) ([]Allowed, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Allowed
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	for _, a := range out {
		if len(a.Why) < 10 || a.File == "" {
			return nil, fmt.Errorf("%s: every entry needs a file and a reason", file)
		}
	}
	return out, nil
}

// ScanTree checks every file under dir.
func ScanTree(dir string, allow []Allowed) ([]Finding, error) {
	var out []Finding
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if slices.Contains([]string{".git", "node_modules", ".run", "vendor"}, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		out = append(out, ScanFile(filepath.ToSlash(rel), b, allow)...)
		return nil
	})
	return out, err
}

var (
	codeSecret = regexp.MustCompile(`(?i)[\w.-]*(?:password|passwd|passphrase|secret|token|api[_-]?key|private[_-]?key)["']?\s*(?::=|=>|=|:)\s*["'` + "`" + `]([^"'` + "`" + `\s]{8,})["'` + "`" + `]`)
	codeURL    = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@"'` + "`" + `]+:([^\s@/"'` + "`" + `]{6,})@`)
	codeSSN    = regexp.MustCompile(`(?:^|[^0-9A-Za-z-])(\d{3}-\d{2}-\d{4})(?:$|[^0-9A-Za-z-])`)
	codeMBI    = regexp.MustCompile(`(?:^|[^0-9A-Za-z+/=])([1-9]` + strings.TrimSuffix(mbiRest, `\b`) + `)(?:$|[^0-9A-Za-z+/=])`)
	stand      = regexp.MustCompile(`(?i)[{}$%<>*]|example|sample|change|placeholder|dummy|fake|made.?up|your|xxx|redact|hidden|test|demo|not.?real|os\.getenv|process\.env`)
	madeUp     = regexp.MustCompile(`(?i)made[ -]?up|fake|synthetic|sample|not real|test data|fictional`)
	dataExt    = []string{".835", ".837", ".270", ".271", ".277", ".999", ".edi", ".x12", ".hl7", ".era", ".csv", ".tsv", ".ndjson", ".xml"}
	blobExt    = []string{".xlsx", ".xls", ".mdb", ".accdb", ".sqlite", ".db", ".dump", ".bak", ".pdf", ".tif", ".tiff", ".dcm", ".pst", ".msg", ".eml", ".docx"}
	keyExt     = []string{".pem", ".key", ".p12", ".pfx", ".jks", ".ppk", ".kdbx"}
	person     = regexp.MustCompile(`(?i)NM1\*(?:IL|QC)\*|PID\||ePatient|patient.?name|last.?name|date.?of.?birth|\bdob\b`)
)

// Numbers used in public examples, which belong to nobody.
var publicSSN = []string{"078-05-1120", "219-09-9999", "123-45-6789", "457-55-5462"}
var publicMBI = []string{"1EG4TE5MK72", "1EG4TE5MK73", "1EG4TE4MK73"}

// ScanFile checks one file. name is relative to the repository, with forward slashes.
func ScanFile(name string, body []byte, allow []Allowed) []Finding {
	var out []Finding
	add := func(line int, rule, kind, words string) {
		h := sha256.Sum256([]byte(rule + "\x00" + name + "\x00" + words))
		f := Finding{File: name, Line: line, Rule: rule, Kind: kind, Print: hex.EncodeToString(h[:6])}
		for _, a := range allow {
			if a.File == name && (a.Print == "" || a.Print == f.Print) {
				return
			}
		}
		out = append(out, f)
	}
	base, ext := strings.ToLower(filepath.Base(name)), strings.ToLower(filepath.Ext(name))
	testing := strings.Contains(base, "_test.") || strings.Contains(base, ".test.") || strings.Contains(name, "testdata/") || strings.HasPrefix(name, "test/")
	if (base == ".env" || strings.HasPrefix(base, ".env.") && !madeUp.MatchString(base) && !strings.Contains(base, "example")) || slices.Contains(keyExt, ext) || strings.HasPrefix(base, "id_rsa") || strings.HasPrefix(base, "id_ed25519") {
		add(1, "secret-file", Secret, base)
	}
	head := body[:min(len(body), 4096)]
	labelled := madeUp.MatchString(name) || testing || madeUp.Match(head)
	binary := bytes.IndexByte(body[:min(len(body), 8000)], 0) >= 0
	if slices.Contains(blobExt, ext) && !labelled || slices.Contains(dataExt, ext) && !labelled && !binary && person.Match(body) {
		add(1, "data-file", Patient, base)
	}
	if binary || len(body) > 20<<20 {
		return out
	}
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(nil, len(body)+1)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		for _, r := range exact {
			for _, m := range r.re.FindAllString(line, -1) {
				if stand.MatchString(m) || r.id == "private-key" && strings.Contains(line, "regexp") {
					continue
				}
				add(n, r.id, r.kind, m)
			}
		}
		for _, m := range codeSecret.FindAllStringSubmatch(line, -1) {
			if looksSecret(m[1], testing) {
				add(n, "password", Secret, m[1])
			}
		}
		for _, m := range codeURL.FindAllStringSubmatch(line, -1) {
			if !stand.MatchString(m[1]) && !slices.Contains([]string{"password", "postgres", "secret", "passwd"}, strings.ToLower(m[1])) {
				add(n, "password-in-address", Secret, m[1])
			}
		}
		for _, m := range codeSSN.FindAllStringSubmatch(line, -1) {
			if realSSN(m[1]) {
				add(n, "ssn", Patient, m[1])
			}
		}
		for _, m := range codeMBI.FindAllStringSubmatch(line, -1) {
			if id := strings.ReplaceAll(m[1], "-", ""); !slices.Contains(publicMBI, id) && !sampleMBI.MatchString(id) {
				add(n, "medicare-number", Patient, m[1])
			}
		}
	}
	if ext == ".go" {
		for _, l := range logCalls(name, body) {
			add(l.line, "logs-private", l.kind, l.words)
		}
	}
	return out
}

func realSSN(s string) bool {
	area, _ := strconv.Atoi(s[:3])
	return area > 0 && area != 666 && area < 900 && s[4:6] != "00" && s[7:] != "0000" && !strings.HasPrefix(s[7:], "000") && !slices.Contains(publicSSN, s)
}

// looksSecret tells a real password from a name or an example.
func looksSecret(v string, testing bool) bool {
	if stand.MatchString(v) {
		return false
	}
	var digit, letter bool
	seen := map[rune]float64{}
	for _, r := range v {
		digit = digit || r >= '0' && r <= '9'
		letter = letter || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		seen[r]++
	}
	var bits float64
	for _, c := range seen {
		p := c / float64(len([]rune(v)))
		bits -= p * math.Log2(p)
	}
	if testing {
		return digit && letter && len(v) >= 24 && bits >= 3.8 // tests may use short made-up passwords
	}
	return digit && letter && bits >= 2.8
}

type logCall struct {
	line        int
	kind, words string
}

var (
	privateName = regexp.MustCompile(`^(?:.*_)?(?:patient_name|first_name|last_name|full_name|dob|date_of_birth|birth_date|ssn|mbi|member_id|subscriber_id|narrative|crew_note)$|^patient$`)
	secretName  = regexp.MustCompile(`^(?:.*_)?(?:password|passwd|passphrase|secret|api_key|private_key|totp_secret|access_token|session_token)$`)
	safeCall    = regexp.MustCompile(`(?i)^(?:len|cap|count|redact|mask|hash|clean|scrub|hide)`)
	logMethod   = regexp.MustCompile(`^(?:Print|Printf|Println|Fatal|Fatalf|Fatalln|Panic|Panicf|Panicln|Debug|Info|Warn|Error|Log|LogAttrs|Debugf|Infof|Warnf|Errorf|DebugContext|InfoContext|WarnContext|ErrorContext)$`)
)

func nameKind(id string) string {
	w := strings.ToLower(compound.ReplaceAllString(strings.ReplaceAll(id, "ID", "Id"), "${1}_${2}"))
	w = strings.ReplaceAll(w, "-", "_")
	switch {
	case secretName.MatchString(w):
		return Secret
	case privateName.MatchString(w):
		return Patient
	}
	return ""
}

// logCalls finds Go code that would write a password or a patient detail to a log.
func logCalls(name string, body []byte) []logCall {
	set := token.NewFileSet()
	f, err := parser.ParseFile(set, name, body, parser.SkipObjectResolution)
	if err != nil {
		return nil // it does not build either, and that is reported elsewhere
	}
	var out []logCall
	ast.Inspect(f, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || !isLog(c) {
			return true
		}
		for _, a := range c.Args {
			ast.Inspect(a, func(n ast.Node) bool {
				var id string
				switch x := n.(type) {
				case *ast.CallExpr:
					if s, ok := x.Fun.(*ast.Ident); ok && safeCall.MatchString(s.Name) {
						return false
					}
					if s, ok := x.Fun.(*ast.SelectorExpr); ok && safeCall.MatchString(s.Sel.Name) {
						return false
					}
				case *ast.SelectorExpr:
					id = x.Sel.Name
				case *ast.Ident:
					id = x.Name
				case *ast.BasicLit:
					if x.Kind == token.STRING {
						id, _ = strconv.Unquote(x.Value)
						if strings.ContainsAny(id, " %") {
							id = ""
						}
					}
				}
				if k := nameKind(id); k != "" {
					out = append(out, logCall{set.Position(n.Pos()).Line, k, id})
					return false
				}
				return true
			})
		}
		return true
	})
	return out
}

func isLog(c *ast.CallExpr) bool {
	s, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	on := ""
	switch x := s.X.(type) {
	case *ast.Ident:
		on = x.Name
	case *ast.SelectorExpr:
		on = x.Sel.Name
	}
	if on == "fmt" && strings.HasPrefix(s.Sel.Name, "Fprint") && len(c.Args) > 0 {
		if o, ok := c.Args[0].(*ast.SelectorExpr); ok && o.Sel.Name == "Stderr" {
			return true
		}
	}
	return logMethod.MatchString(s.Sel.Name) && strings.Contains(strings.ToLower(on), "log")
}
