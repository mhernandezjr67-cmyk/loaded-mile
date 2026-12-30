// Package leaks recognises passwords and patient details. The same rules clean
// the logs while the software runs and check the code before it is accepted.
package leaks

import (
	"regexp"
	"strings"
)

// Kinds of finding.
const (
	Secret  = "secret"
	Patient = "patient detail"
)

type rule struct {
	id, kind string
	re       *regexp.Regexp
	group    int // the part to hide; 0 is the whole match
}

// Rules that hold wherever they are seen.
var exact = []rule{
	{"private-key", Secret, regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`), 0},
	{"age-key", Secret, regexp.MustCompile(`AGE-SECRET-KEY-(?:PQ-)?1[0-9A-Z]{50,}`), 0},
	{"aws-key", Secret, regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), 0},
	{"github-token", Secret, regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36,}|\bgithub_pat_[A-Za-z0-9_]{50,}`), 0},
	{"stripe-key", Secret, regexp.MustCompile(`\b[sr]k_(?:live|test)_[A-Za-z0-9]{16,}`), 0},
	{"slack-token", Secret, regexp.MustCompile(`\bxox[abeprs]-[A-Za-z0-9-]{10,}`), 0},
	{"google-key", Secret, regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`), 0},
	{"signed-token", Secret, regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), 0},
}

const mbiRest = `[AC-HJKMNP-RT-Y][AC-HJKMNP-RT-Y0-9][0-9]-?[AC-HJKMNP-RT-Y][AC-HJKMNP-RT-Y0-9][0-9]-?[AC-HJKMNP-RT-Y]{2}[0-9]{2}\b`

// Rules for logs only. Logs are guarded more tightly than code: made-up test
// numbers in code are fine, while anything shaped like a person in a log is not.
var inLogs = []rule{
	{"password-in-address", Secret, regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@]*:([^\s@/]+)@`), 1},
	{"bearer", Secret, regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+([A-Za-z0-9+/_.~=-]{8,})`), 1},
	{"ssn", Patient, regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`), 0},
	{"medicare-number", Patient, regexp.MustCompile(`\b[0-9]` + mbiRest), 0},
	{"claim-file-person", Patient, regexp.MustCompile(`\bNM1\*(?:IL|QC|74|03)\*[^~\r\n]*`), 0},
	{"claim-file-birth", Patient, regexp.MustCompile(`\bDMG\*D8\*[^~\r\n]*`), 0},
	{"claim-file-address", Patient, regexp.MustCompile(`\bN3\*[^~\r\n]*`), 0},
	{"hl7-person", Patient, regexp.MustCompile(`\bPID\|[^\r\n]*`), 0},
	{"nemsis-person", Patient, regexp.MustCompile(`<ePatient\.\d+[^>]*>([^<]+)<`), 1},
	{"email", Patient, regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+\.[A-Za-z0-9.-]*[A-Za-z]`), 0},
	{"phone", Patient, regexp.MustCompile(`(?:\(\d{3}\) ?|\b\d{3}[-. ])\d{3}[-.]\d{4}\b`), 0},
}

// A labelled value: password=..., "dob":"...", patient: ...
var (
	keySecret  = `password|passwd|passphrase|pwd|secret|client_secret|token|api[_-]?key|private[_-]?key|authorization|cookie|totp|otp|one[_-]?time[_-]?code|recovery[_-]?code`
	keyPatient = `patient|patient[_-]?name|first[_-]?name|last[_-]?name|middle[_-]?name|full[_-]?name|dob|date[_-]?of[_-]?birth|birth[_-]?date|birthday|ssn|social[_-]?security|mbi|hicn|member[_-]?id|subscriber[_-]?id|medicare[_-]?(?:id|number)|medicaid[_-]?(?:id|number)|policy[_-]?number|address|street|phone|email|narrative|diagnosis|crew[_-]?note`
	labelled   = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])((?:[A-Za-z0-9]+[_.-])*?(?:(` + keySecret + `)|(` + keyPatient + `)))\\?["']?\s*(=|:)\s*`)
	nextField  = regexp.MustCompile(`\s+[A-Za-z_][A-Za-z0-9_.-]*[=:]`)
	compound   = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// Hidden is what replaces a finding in a log.
func Hidden(id string) string { return "[hidden " + id + "]" }

// Clean returns a log line with secrets and patient details taken out, and the
// kinds of thing it took out. The words themselves are never returned.
func Clean(line string) (string, []string) {
	var kinds []string
	seen := map[string]bool{}
	hit := func(id string) string {
		if !seen[id] {
			seen[id] = true
			kinds = append(kinds, id)
		}
		return Hidden(id)
	}
	line = cleanLabelled(line, hit)
	for _, set := range [][]rule{exact, inLogs} {
		for _, r := range set {
			line = replace(line, r, hit)
		}
	}
	return line, kinds
}

func replace(line string, r rule, hit func(string) string) string {
	m := r.re.FindAllStringSubmatchIndex(line, -1)
	if m == nil {
		return line
	}
	var b strings.Builder
	at := 0
	for _, x := range m {
		s, e := x[2*r.group], x[2*r.group+1]
		if s < at || strings.HasPrefix(line[s:e], "[hidden ") {
			continue
		}
		b.WriteString(line[at:s])
		b.WriteString(hit(r.id))
		at = e
	}
	b.WriteString(line[at:])
	return b.String()
}

func cleanLabelled(line string, hit func(string) string) string {
	// patientName and memberID read the same as patient_name and member_id. The
	// split copy is only used to find labels; same-length matching keeps offsets.
	var b strings.Builder
	rest := line
	for {
		s, e, valueAt, id := nextLabel(rest)
		if s < 0 {
			b.WriteString(rest)
			return b.String()
		}
		_ = e
		end, quoted := valueEnd(rest, valueAt)
		v := strings.TrimSpace(rest[valueAt:end])
		if network.MatchString(strings.Trim(v, `"'`)) || v == "" || v == "null" || v == "nil" || v == "true" || v == "false" || v == "{" || v == "[" {
			b.WriteString(rest[:max(end, valueAt)])
			rest = rest[max(end, valueAt):]
			continue
		}
		start := valueAt
		b.WriteString(rest[:start])
		if quoted > 0 {
			b.WriteString(rest[start : start+quoted])
		}
		b.WriteString(hit(id))
		if quoted > 0 {
			b.WriteString(rest[end-quoted : end])
		}
		rest = rest[end:]
	}
}

func nextLabel(s string) (start, end, valueAt int, id string) {
	m := labelled.FindStringSubmatchIndex(s)
	c := camelLabel.FindStringSubmatchIndex(s)
	if c != nil && (m == nil || c[2] < m[2]) {
		word := strings.ToLower(compound.ReplaceAllString(s[c[2]:c[3]], "${1}_${2}"))
		if k := labelKind(word); k != "" {
			return c[2], c[3], c[1], k
		}
	}
	if m == nil {
		return -1, 0, 0, ""
	}
	id = "patient detail"
	if m[4] >= 0 {
		id = "password"
	}
	return m[2], m[3], m[1], id
}

var (
	camelLabel  = regexp.MustCompile(`\b([A-Za-z]*(?:Password|Secret|Token|ApiKey|APIKey|PatientName|patientName|FirstName|firstName|LastName|lastName|FullName|fullName|DateOfBirth|dateOfBirth|BirthDate|birthDate|MemberID|memberID|memberId|MemberId|SubscriberID|subscriberId|Narrative))\\?["']?\s*[=:]\s*`)
	secretWords = regexp.MustCompile(`(?:^|_)(?:` + keySecret + `)$`)
	personWords = regexp.MustCompile(`(?:^|_)(?:` + keyPatient + `)$`)
)

func labelKind(word string) string {
	switch {
	case secretWords.MatchString(word):
		return "password"
	case personWords.MatchString(word):
		return "patient detail"
	}
	return ""
}

// An address on a network is not where somebody lives.
var network = regexp.MustCompile(`^(?:https?://|unix:)?(?:localhost|\[?::[0-9a-f]*\]?|\d{1,3}(?:\.\d{1,3}){3})?(?::\d{1,5})?(?:/[\w./-]*)?$`)

// valueEnd finds where a labelled value stops. quoted is the length of the
// quote mark on each side. When it cannot tell, it hides too much, not too little.
func valueEnd(s string, at int) (end, quoted int) {
	for _, q := range []string{`\"`, `"`, `'`, "`"} {
		if !strings.HasPrefix(s[at:], q) {
			continue
		}
		for i := at + len(q); i < len(s); i++ {
			if q != `\"` && s[i] == '\\' {
				i++
				continue
			}
			if strings.HasPrefix(s[i:], q) {
				return i + len(q), len(q)
			}
		}
		return len(s), 0 // the quote never closes, so hide the rest
	}
	if m := nextField.FindStringIndex(s[at:]); m != nil {
		return at + m[0], 0
	}
	if i := strings.IndexAny(s[at:], "}]&"); i >= 0 && strings.HasPrefix(strings.TrimSpace(s), "{") {
		return at + i, 0
	}
	return len(s), 0
}
