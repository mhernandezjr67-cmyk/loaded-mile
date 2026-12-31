package main

import (
	"strings"
	"testing"
)

func TestReasons(t *testing.T) {
	noise := strings.Repeat("2026/12/31 ERROR something the test wanted to see\n", 200)
	out := "ok  \tloadedmile/x\t0.1s\n" + noise + "--- FAIL: TestMoney (0.01s)\n    money_test.go:12: 5 cents are missing\n" + noise + "FAIL\nFAIL\tloadedmile/y\t3s\n?   \tloadedmile/z\t[no test files]\n"
	got := reasons(out)
	for _, w := range []string{"TestMoney", "5 cents are missing", "loadedmile/y"} {
		if !strings.Contains(got, w) {
			t.Errorf("%q is not in the reasons:\n%s", w, got)
		}
	}
	if n := strings.Count(got, "\n"); n > 45 || strings.Contains(got, "loadedmile/x") {
		t.Errorf("%d lines, too much noise", n)
	}
}
