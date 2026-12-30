package engine_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

// used makes a folder with a busy log and closes it.
func used(t *testing.T) (dir string) {
	t.Helper()
	dir = t.TempDir()
	b := must[*engine.Book](t)(engine.Open(dir))
	must[engine.PeopleOut](t)(b.PeopleSet(sample.People()))
	must[engine.StaffOut](t)(b.StaffLoad(sample.Staff()))
	must[engine.CheckOut](t)(b.Check(sample.Batch()))
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func verify(t *testing.T, dir string, marks ...engine.Checkpoint) engine.VerifyOut {
	t.Helper()
	return must[engine.VerifyOut](t)(engine.Verify(dir, engine.VerifyIn{Checkpoints: marks}))
}

func edit(t *testing.T, dir string, change func([]byte) []byte) {
	t.Helper()
	path := filepath.Join(dir, "log.jsonl")
	raw := must[[]byte](t)(os.ReadFile(path))
	if err := os.WriteFile(path, change(raw), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLogShowsEveryKindOfTampering(t *testing.T) {
	lines := func(raw []byte) [][]byte { return bytes.SplitAfter(raw, []byte("\n")) }
	for name, c := range map[string]struct {
		change func([]byte) []byte
		want   string
	}{
		"a decision changed": {func(raw []byte) []byte {
			return bytes.Replace(raw, []byte(`"decision":"stop"`), []byte(`"decision":"clear"`), 1)
		}, "changed after it was written"},
		"a name changed": {func(raw []byte) []byte { return bytes.Replace(raw, []byte("Maria"), []byte("Marta"), 1) }, "changed after it was written"},
		"a line removed": {func(raw []byte) []byte {
			l := lines(raw)
			return bytes.Join(append(l[:4:4], l[5:]...), nil)
		}, "removed, added or moved"},
		"two lines swapped": {func(raw []byte) []byte {
			l := lines(raw)
			l[3], l[4] = l[4], l[3]
			return bytes.Join(l, nil)
		}, "removed, added or moved"},
		"a line repeated": {func(raw []byte) []byte {
			l := lines(raw)
			return bytes.Join(append(l[:4:4], l[3:]...), nil)
		}, "removed, added or moved"},
		"junk added": {func(raw []byte) []byte { return append(raw, []byte("hello\n")...) }, "not a log line"},
		"only the hash changed": {func(raw []byte) []byte {
			i := bytes.LastIndex(raw, []byte(`"hash":"`)) + 8
			raw[i] = map[bool]byte{true: 'b', false: 'a'}[raw[i] == 'a']
			return raw
		}, "changed after it was written"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := used(t)
			if v := verify(t, dir); !v.OK {
				t.Fatalf("a clean log has problems: %+v", v.Problems)
			}
			edit(t, dir, c.change)
			v := verify(t, dir)
			if v.OK || !strings.Contains(v.Problems[0].Why, c.want) {
				t.Errorf("the problems are %+v, and should mention %q", v.Problems, c.want)
			}
			_, err := engine.Open(dir)
			refused(t, err, "the log is broken")
		})
	}
}

// Someone who rewrites the whole log can make every hash agree again. Only a
// checkpoint kept somewhere else catches that, or the end being cut off.
func TestCheckpointCatchesWhatTheChainCannot(t *testing.T) {
	dir := used(t)
	b := must[*engine.Book](t)(engine.Open(dir))
	mark := must[engine.Checkpoint](t)(b.Checkpoint(struct{}{}))
	_ = b.Close()
	if v := verify(t, dir, mark); !v.OK {
		t.Fatalf("the right checkpoint was refused: %+v", v.Problems)
	}

	edit(t, dir, func(raw []byte) []byte { return raw[:bytes.LastIndexByte(raw[:len(raw)-1], '\n')+1] })
	if v := verify(t, dir); !v.OK {
		t.Errorf("without a checkpoint a missing end cannot be seen, so this test is wrong: %+v", v.Problems)
	}
	if v := verify(t, dir, mark); v.OK || !strings.Contains(v.Problems[0].Why, "ends before it") {
		t.Errorf("the cut end was not noticed: %+v", v.Problems)
	}

	other := used(t) // same steps, so the same length, but written again
	if v := verify(t, other, mark); v.OK || !strings.Contains(v.Problems[0].Why, "rewritten") {
		t.Errorf("the rewritten log was not noticed: %+v", v.Problems)
	}
}

func TestStoredFilesAreWatchedToo(t *testing.T) {
	dir := used(t)
	files := must[[]string](t)(filepath.Glob(filepath.Join(dir, "files", "*", "*")))
	raw := must[[]byte](t)(os.ReadFile(files[0]))
	if err := os.WriteFile(files[0], append(raw, ' '), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(files[1]); err != nil {
		t.Fatal(err)
	}
	v := verify(t, dir)
	all := string(must[[]byte](t)(json.Marshal(v.Problems)))
	if len(v.Problems) != 2 || !strings.Contains(all, "was changed") || !strings.Contains(all, "is missing") {
		t.Errorf("one file was changed and one removed, but the problems are %s", all)
	}
}

func TestPowerFailsWhileWriting(t *testing.T) {
	dir := used(t)
	before := verify(t, dir).Entries
	edit(t, dir, func(raw []byte) []byte { return append(raw, []byte(`{"seq":99,"at":"2026`)...) })
	if v := verify(t, dir); v.OK || !strings.Contains(v.Problems[0].Why, "never finished") {
		t.Errorf("the half line was not reported: %+v", v.Problems)
	}
	b := must[*engine.Book](t)(engine.Open(dir))
	got := must[engine.LogOut](t)(b.Log(engine.LogIn{Action: "unfinished_line_set_aside"}))
	_ = b.Close()
	if v := verify(t, dir); !v.OK || v.Entries != before+1 || len(got.Entries) != 1 {
		t.Errorf("after recovery: %+v, %d notes", v, len(got.Entries))
	}
}

func TestClockMovedBack(t *testing.T) {
	dir := used(t)
	b := must[*engine.Book](t)(engine.Open(dir))
	b.SetClock(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	must[engine.CheckOut](t)(b.Check(sample.Input(sample.Emergency("77"))))
	_ = b.Close()
	if v := verify(t, dir); v.OK || !strings.Contains(v.Problems[0].Why, "clock was moved") {
		t.Errorf("a line dated before the one above it was not reported: %+v", v.Problems)
	}
}

func TestEverythingComesBackFromTheLog(t *testing.T) {
	dir := used(t)
	see := func() string {
		b := must[*engine.Book](t)(engine.Open(dir))
		defer func() { _ = b.Close() }()
		today := must[engine.TodayOut](t)(b.Today(engine.TodayIn{AsOf: "2027-02-01"}))
		show := must[engine.ClaimShowOut](t)(b.ClaimShow(ref("C-9")))
		return string(must[[]byte](t)(json.Marshal([]any{today, show, must[engine.PeopleOut](t)(b.People(struct{}{}))})))
	}
	if one, two := see(), see(); one != two || !strings.Contains(one, "waiting for a person") {
		t.Errorf("reading the log twice gave different answers, or nothing:\n%s\n%s", one, two)
	}
}

// Two programs using one folder must take turns, or lines would be lost.
func TestProgramsTakeTurns(t *testing.T) {
	if dir := os.Getenv("COMPLIANCE_TURN_DIR"); dir != "" {
		b := must[*engine.Book](t)(engine.Open(dir))
		must[engine.CheckOut](t)(b.Check(sample.Input(sample.Emergency(os.Getenv("COMPLIANCE_TURN")))))
		_ = b.Close()
		return
	}
	dir := t.TempDir()
	self := must[string](t)(os.Executable())
	var running []*exec.Cmd
	for _, n := range []string{"1", "2", "3", "4", "5", "6"} {
		c := exec.Command(self, "-test.run", "^TestProgramsTakeTurns$") //nolint:gosec // this same test
		c.Env = append(os.Environ(), "COMPLIANCE_TURN_DIR="+dir, "COMPLIANCE_TURN="+n)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		running = append(running, c)
	}
	for _, c := range running {
		if err := c.Wait(); err != nil {
			t.Errorf("one program failed: %v", err)
		}
	}
	if v := verify(t, dir); !v.OK || v.Entries != 6 {
		t.Errorf("six programs wrote one line each, and the log has %d: %+v", v.Entries, v.Problems)
	}
}

func TestLogKeepsNoSecretsOrNames(t *testing.T) {
	raw := string(must[[]byte](t)(os.ReadFile(filepath.Join(used(t), "log.jsonl"))))
	for _, private := range []string{"Pickering", "Abernathy", "0F62-HN3-DA80", "1944-07-15", sample.Pass("maria"), `"salt"`} {
		if strings.Contains(raw, private) {
			t.Errorf("the log contains %q", private)
		}
	}
}

// Anyone must be able to check the log without this program.
func TestPythonAgreesWithTheHashes(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 here")
	}
	const script = `
import hashlib, sys
prev = "0" * 64
for n, line in enumerate(open(sys.argv[1], "rb"), 1):
    line = line.rstrip(b"\n")
    body, want = line[:-75] + b"}", line[-66:-2].decode()
    assert hashlib.sha256(body).hexdigest() == want, n
    assert b'"prev":"' + prev.encode() + b'"' in body, n
    prev = want
print(n)`
	out, err := exec.Command(python, "-c", script, filepath.Join(used(t), "log.jsonl")).CombinedOutput() //nolint:gosec // our own script
	if err != nil {
		t.Errorf("python disagrees: %s", out)
	}
}
