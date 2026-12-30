package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestReadme(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.ReplaceAll(string(b), "\r\n", "\n")
	if !strings.Contains(doc, fieldTable()) {
		t.Error("the field table is out of date; paste the output of: go run . fields")
	}
	blocks := regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(doc, -1)
	if len(blocks) < 10 {
		t.Fatalf("only %d JSON examples", len(blocks))
	}
	for _, m := range blocks {
		if !json.Valid([]byte(m[1])) {
			t.Errorf("not JSON:\n%s", m[1])
		}
	}
}
