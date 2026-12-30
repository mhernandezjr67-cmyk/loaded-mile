package leaks

import (
	"os"
	"strings"
	"testing"
)

func TestLogCleansAcrossWrites(t *testing.T) {
	l := OpenLog(t.TempDir(), "core")
	l.Max = 4000
	var told []string
	l.OnLeak = func(k []string) { told = append(told, k...) }
	// The password arrives in pieces, as it does through a pipe.
	for _, s := range []string{"start pass", "word=hun", "ter22\nnext trip_id=T-1\n", "last line, no newline dob=1949-06-14"} {
		if _, err := l.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	long := strings.Repeat("a", longestLine+10) + " password=hunter33\nafter the long line\n"
	_, _ = l.Write([]byte("\n"))
	for i := 0; i < len(long); i += 32 << 10 {
		_, _ = l.Write([]byte(long[i:min(len(long), i+32<<10)]))
	}
	for range 200 {
		_, _ = l.Write([]byte("filler filler filler filler\n"))
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	var all string
	for i := range 4 {
		b, _ := os.ReadFile(l.old(i))
		if i > 0 && len(b) > 4000 && !strings.Contains(string(b), "line cut") {
			t.Errorf("file %d is too big: %d", i, len(b))
		}
		all = string(b) + all
	}
	for _, bad := range []string{"hunter22", "1949-06-14", "hunter33"} {
		if strings.Contains(all, bad) {
			t.Errorf("%s reached the log", bad)
		}
	}
	if len(told) != 2 {
		t.Errorf("told %v", told)
	}
	if l.Trim() == 0 {
		t.Error("nothing trimmed")
	}
}
