// Package parts finds the programs that make up the billing software. Each
// part is a top-level folder of Go code. Nothing is hard-wired: a part that
// has not been written yet is simply not there, and appears on the next start.
package parts

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Unfinished is the note on a folder somebody has started but not finished. It is not a fault.
const Unfinished = "it has Go code but no program to start yet"

// Process is one program to keep running.
type Process struct {
	Name    string            `json:"name"`                 // core, or core-worker when a folder holds several
	Part    string            `json:"part"`                 // the top-level folder
	Package string            `json:"package"`              // folder with func main, relative to the repository
	Module  string            `json:"module"`               // folder with go.mod, relative to the repository
	Args    []string          `json:"args,omitempty"`       // placeholders: {port} {addr} {db} {data} {url:part} {read:part} {data:part}
	Setup   []string          `json:"setup,omitempty"`      // arguments for a first run that prepares the database, such as migrate
	Env     map[string]string `json:"env,omitempty"`        // same placeholders
	Health  string            `json:"health,omitempty"`     // page that answers 200 when well; empty means try the usual ones
	Ports   int               `json:"ports,omitempty"`      // how many ports in a row it uses, when more than one
	Local   []string          `json:"localArgs,omitempty"`  // more arguments when started for testing with the up command
	Sample  []string          `json:"localSetup,omitempty"` // run once, after Setup, when started with the up command: puts made-up data in an empty database
	Site    []string          `json:"siteArgs,omitempty"`   // more arguments once it has a real address, LM_SITE
	Each    []string          `json:"siteEach,omitempty"`   // the same for every page after the first: {name} is its name and {at} its address
	SignIn  []string          `json:"signInArgs,omitempty"` // more arguments once the parts stand behind one sign-in
	Worker  bool              `json:"worker,omitempty"`     // no web page, so only the process is watched
	NoTrial bool              `json:"noTrial,omitempty"`    // left out when an update is tried on a copy of the data
}

// Mentions says whether any setting of the process holds the words.
func (p Process) Mentions(words string) bool {
	for _, l := range [][]string{p.Args, p.Setup, p.Local, p.Sample, p.SignIn, p.Site, slices.Collect(maps.Values(p.Env))} {
		if slices.ContainsFunc(l, func(s string) bool { return strings.Contains(s, words) }) {
			return true
		}
	}
	return false
}

// With gives a copy with words replaced in every setting.
func (p Process) With(r *strings.Replacer) Process {
	change := func(l []string) []string {
		out := make([]string, len(l))
		for i, s := range l {
			out[i] = r.Replace(s)
		}
		return out
	}
	p.Args, p.Setup, p.Local, p.Sample, p.SignIn, p.Site = change(p.Args), change(p.Setup), change(p.Local), change(p.Sample), change(p.SignIn), change(p.Site)
	env := map[string]string{}
	for k, v := range p.Env {
		env[k] = r.Replace(v)
	}
	p.Env = env
	return p
}

// Part is one top-level folder.
type Part struct {
	Name      string    `json:"name"`
	Database  string    `json:"database"`
	Processes []Process `json:"processes"`
	Needs     []string  `json:"needs,omitempty"`
	Files     Files     `json:"files,omitempty"`
	Config    Files     `json:"config,omitempty"`
	Keys
	Sites   map[string]int `json:"sites,omitempty"`
	Tools   []string       `json:"tools,omitempty"` // programs found but not kept running, such as a data generator
	Build   []Step         `json:"build,omitempty"`
	Command bool           `json:"command,omitempty"` // it is run when needed, so there is nothing to keep running
	Problem string         `json:"problem,omitempty"` // why nothing in it can be started
}

// Keys are how programs know each other once the parts stand behind one sign-in,
// which only knows people. Every value is a made-up text that ops keeps.
type Keys struct {
	Own     string   `json:"programKey,omitempty"` // the setting that tells this part its own key, such as LM_DISPATCH_KEY
	Uses    []string `json:"usesKeysOf,omitempty"` // parts whose key this one needs
	Service string   `json:"serviceKey,omitempty"` // the setting for a key that the access part makes for this one
}

// Step is something to do before a part can be built. It runs in a copy of the
// code. {goroot} stands for the folder Go is installed in.
type Step struct {
	Run  []string          `json:"run,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
	Copy []string          `json:"copy,omitempty"` // from, to
}

// Setting overrides what detection guessed for one part. They live in ops/parts.json.
type Setting struct {
	Skip    bool     `json:"skip,omitempty"`
	Command bool     `json:"command,omitempty"`
	Needs   []string `json:"needs,omitempty"`  // programs that must be installed, such as tesseract
	Files   Files    `json:"files,omitempty"`  // put in the part's data folder when they are missing
	Config  Files    `json:"config,omitempty"` // settings files, written again at every start with the placeholders filled in
	Keys
	Sites     map[string]int `json:"sites,omitempty"` // names people use for its pages, such as "pay": 0, with how many ports after the first each one is
	Build     []Step         `json:"build,omitempty"`
	Database  string         `json:"database,omitempty"`
	Processes []Process      `json:"processes,omitempty"`
}

// Files are what a part expects to find at its first start, by name.
type Files map[string]json.RawMessage

// Lay writes the files that are not there yet. It never changes one that is.
func (f Files) Lay(dir string) error {
	for name, body := range f {
		if !filepath.IsLocal(name) {
			return fmt.Errorf("parts.json names a file outside the data folder: %s", name)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700); err != nil {
			return err
		}
		h, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, err = h.Write(append(slices.Clone(body), '\n'))
		if err := errors.Join(err, h.Close()); err != nil {
			return err
		}
	}
	return nil
}

// Write puts the files down, over any that are there. fill puts real values into the placeholders.
func (f Files) Write(dir string, fill func(string) (string, error)) error {
	for name, body := range f {
		if !filepath.IsLocal(name) {
			return fmt.Errorf("parts.json names a file outside the data folder: %s", name)
		}
		text, err := fill(string(body))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text+"\n"), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// Folders at the top of the repository that are never a part.
var notParts = []string{"ops", "dist", "docs", "doc", "licenses", "test", "tests", "tools", "scripts", "winres", "vendor", "node_modules", "testdata", "examples", "internal", "pkg"}

// Program names that are meant to stay running.
var longRunning = []string{"server", "serve", "web", "api", "app", "portal", "worker", "daemon", "service", "scheduler"}

// Settings reads parts.json. A missing file means no overrides.
func Settings(file string) (map[string]Setting, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]Setting{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]Setting{}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return out, nil
}

// OwnFile is where a part can say itself how it is started. It goes before parts.json.
const OwnFile = "ops.json"

func ownSetting(file string) (s Setting, ok bool, err error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return s, false, nil // most parts have none
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return s, false, fmt.Errorf("its %s cannot be read: %w", OwnFile, err)
	}
	return s, true, nil
}

// over puts a part's own settings over ours. What it leaves out stays as parts.json has it.
func (s Setting) over(ours Setting) Setting {
	if s.Needs == nil {
		s.Needs = ours.Needs
	}
	if s.Files == nil {
		s.Files = ours.Files
	}
	if s.Config == nil {
		s.Config = ours.Config
	}
	if s.Sites == nil {
		s.Sites = ours.Sites
	}
	if s.Build == nil {
		s.Build = ours.Build
	}
	if s.Own == "" && s.Uses == nil && s.Service == "" {
		s.Keys = ours.Keys
	}
	if s.Database == "" {
		s.Database = ours.Database
	}
	if s.Processes == nil {
		s.Processes = ours.Processes
	}
	for i := range s.Processes {
		p := &s.Processes[i]
		j := slices.IndexFunc(ours.Processes, func(o Process) bool { return o.Package == p.Package && o.Name == p.Name })
		if j < 0 {
			continue
		}
		o := ours.Processes[j]
		for _, f := range []struct{ to, from *[]string }{{&p.Args, &o.Args}, {&p.Setup, &o.Setup}, {&p.Local, &o.Local}, {&p.Sample, &o.Sample}, {&p.SignIn, &o.SignIn}, {&p.Site, &o.Site}, {&p.Each, &o.Each}} {
			if *f.to == nil {
				*f.to = *f.from
			}
		}
		if p.Health == "" {
			p.Health = o.Health
		}
		p.Ports = max(p.Ports, o.Ports)
		env := maps.Clone(o.Env)
		if env == nil {
			env = map[string]string{}
		}
		maps.Copy(env, p.Env)
		p.Env = env
	}
	return s
}

// Detect lists every part under root.
func Detect(root string, set map[string]Setting) ([]Part, error) {
	dirs, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var out []Part
	for _, d := range dirs {
		name := d.Name()
		s := set[name]
		if !d.IsDir() || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || s.Skip || (slices.Contains(notParts, name) && len(s.Processes) == 0) {
			continue
		}
		own, ok, bad := ownSetting(filepath.Join(root, name, OwnFile))
		if bad != nil {
			out = append(out, Part{Name: name, Database: DBName(name), Problem: bad.Error()})
			continue
		}
		if ok {
			if s = own.over(s); s.Skip {
				continue
			}
		}
		p, ok, err := detectOne(root, name, s)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func detectOne(root, name string, s Setting) (Part, bool, error) {
	p := Part{Name: name, Database: DBName(name), Build: s.Build, Needs: s.Needs, Files: s.Files, Config: s.Config, Keys: s.Keys, Sites: s.Sites}
	if s.Database != "" {
		p.Database = s.Database
	}
	mains, goFiles, err := findMains(root, name)
	if err != nil {
		return p, false, err
	}
	if goFiles == 0 {
		return p, false, nil
	}
	if s.Command {
		p.Command, p.Tools = true, mains
		return p, true, nil
	}
	if len(s.Processes) > 0 {
		used := map[string]bool{}
		for _, q := range s.Processes {
			q.Part = name
			if q.Name == "" {
				q.Name = name
			}
			q.Package = filepath.ToSlash(filepath.Join(name, filepath.FromSlash(q.Package)))
			q.Module = moduleOf(root, q.Package)
			used[q.Package] = true
			if !slices.Contains(mains, q.Package) {
				p.Problem = fmt.Sprintf("parts.json names %s, which has no program in it", q.Package)
				return p, true, nil
			}
			p.Processes = append(p.Processes, q)
		}
		for _, m := range mains {
			if !used[m] {
				p.Tools = append(p.Tools, m)
			}
		}
		return p, true, nil
	}
	if len(mains) == 0 {
		p.Problem = Unfinished
		return p, true, nil
	}
	pick := choose(name, mains)
	if !slices.ContainsFunc(pick, func(m string) bool { return background(filepath.Base(m)) }) && !staysUp(root, name, pick) {
		p.Command, p.Tools = true, mains
		return p, true, nil
	}
	for _, m := range mains {
		if !slices.Contains(pick, m) {
			p.Tools = append(p.Tools, m)
			continue
		}
		leaf := filepath.Base(m)
		q := Process{Name: name, Part: name, Package: m, Module: moduleOf(root, m), Worker: background(leaf), NoTrial: background(leaf)}
		dir := filepath.Join(root, filepath.FromSlash(m))
		if !q.Worker && anyFile(dir, takesServe) {
			q.Args = []string{"serve"}
		}
		if !q.Worker && anyFile(dir, takesAddr) {
			q.Args = append(q.Args, "-addr", "{addr}")
		}
		if anyFile(dir, takesMigrate) {
			q.Setup = []string{"migrate"}
		}
		if len(pick) > 1 && leaf != name {
			q.Name = name + "-" + leaf
		}
		p.Processes = append(p.Processes, q)
	}
	return p, true, nil
}

// staysUp reports whether a part opens a web page and waits. Some programs only
// name the server they build; those count when they also have a serve command.
func staysUp(root, name string, pick []string) bool {
	dir := filepath.Join(root, name)
	return anyFile(dir, listens) || anyFile(dir, serverValue) && slices.ContainsFunc(pick, func(m string) bool {
		return anyFile(filepath.Join(root, filepath.FromSlash(m)), takesServe)
	})
}

// Lacking marks the parts that need a program this computer does not have. They
// wait for it to be installed, and nothing else waits for them.
func Lacking(found []Part) {
	for i := range found {
		p := &found[i]
		var no []string
		for _, n := range p.Needs {
			if _, err := exec.LookPath(n); err != nil {
				no = append(no, n)
			}
		}
		if len(no) > 0 && p.Problem == "" {
			p.Problem = needs + strings.Join(no, " and ") + " installed on this computer"
		}
	}
}

const needs = "it needs "

// Fault reports whether a part's problem is one somebody has to fix in its code.
func Fault(why string) bool { return why != Unfinished && !strings.HasPrefix(why, needs) }

// choose decides which programs stay running: the ones with a long-running
// name together with the one named after the folder; failing that, the only one.
func choose(name string, mains []string) []string {
	var pick []string
	for _, m := range mains {
		leaf := filepath.Base(m)
		if leaf == name || slices.Contains(longRunning, leaf) || strings.HasSuffix(leaf, "d") && leaf == name+"d" {
			pick = append(pick, m)
		}
	}
	if len(pick) == 0 {
		pick = mains[:1]
	}
	return pick
}

func background(leaf string) bool { return leaf == "worker" || leaf == "scheduler" }

// Signs, in the code itself, of how a program is meant to be started.
var (
	listens      = regexp.MustCompile(`\.(?:ListenAndServe|ListenAndServeTLS)\(|\bhttp\.Serve(?:TLS)?\(`)
	helper       = regexp.MustCompile(`(?m)^\s*go [\w.]+\.(?:ListenAndServe|Serve)(?:TLS)?\(`) // it runs beside the real work, and nobody waits for it
	serverValue  = regexp.MustCompile(`&http\.Server\{`)
	takesServe   = regexp.MustCompile(`(?:case|[!=]=)\s*(?:"[a-z-]+",\s*)*"serve"|"serve":`)
	takesAddr    = regexp.MustCompile(`\.String\("addr",`)
	takesMigrate = regexp.MustCompile(`(?:case|[!=]=)\s*(?:"[a-z-]+",\s*)*"migrate"|"migrate":`)
)

func anyFile(dir string, sign *regexp.Regexp) bool {
	found := false
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return fs.SkipAll
		}
		if d.IsDir() && slices.Contains([]string{"testdata", "vendor", "node_modules"}, d.Name()) {
			return filepath.SkipDir
		}
		if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			b, err := os.ReadFile(path)
			if sign == listens {
				b = helper.ReplaceAll(b, nil)
			}
			found = err == nil && sign.Match(b)
		}
		return nil
	})
	return found
}

func findMains(root, name string) (mains []string, goFiles int, err error) {
	err = filepath.WalkDir(filepath.Join(root, name), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		base := d.Name()
		if rel != name && (strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_") || slices.Contains([]string{"testdata", "vendor", "node_modules", "examples", "tools", "scripts"}, base)) {
			return filepath.SkipDir
		}
		n, isMain, err := inspect(path)
		goFiles += n
		if isMain {
			mains = append(mains, filepath.ToSlash(rel))
		}
		return err
	})
	slices.Sort(mains)
	return mains, goFiles, err
}

func inspect(dir string) (goFiles int, isMain bool, err error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0, false, err
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		goFiles++
		if strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		if ok, err := build.Default.MatchFile(dir, e.Name()); err != nil || !ok {
			continue // for another system, or switched off
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err != nil || f.Name.Name != "main" {
			continue // half-written code is reported when it is built
		}
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "main" {
				isMain = true
			}
		}
	}
	return goFiles, isMain, nil
}

func moduleOf(root, pkg string) string {
	for d := filepath.FromSlash(pkg); ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(root, d, "go.mod")); err == nil {
			return filepath.ToSlash(d)
		}
		if d == "." || d == string(filepath.Separator) {
			return "."
		}
	}
}

// DBName turns a folder name into a safe database name.
func DBName(name string) string {
	s := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, strings.ToLower(name))
	return "lm_" + s
}
