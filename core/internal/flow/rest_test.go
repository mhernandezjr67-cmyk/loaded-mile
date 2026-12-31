package flow

import (
	"testing"
	"time"
)

func TestQuietAgenciesRest(t *testing.T) {
	var r rests
	if r.resting("a") {
		t.Fatal("resting before anybody looked")
	}
	for range 10 {
		r.begin("a")
	}
	if left := time.Until(r.at["a"].until); !r.resting("a") || left > longestRest || left < longestRest/2 {
		t.Fatalf("rests %s after ten fruitless visits", left)
	}
	if r.resting("b") {
		t.Fatal("another agency rests too")
	}
	r.end("a")
	if r.resting("a") {
		t.Fatal("still resting although there is work")
	}
	r.begin("a")
	if left := time.Until(r.at["a"].until); left > shortestRest {
		t.Fatalf("the first rest is %s", left)
	}
}
