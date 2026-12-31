package proc

import (
	"os"
	"testing"
)

func TestMemory(t *testing.T) {
	all := AllMemory()
	if all < 256<<20 {
		t.Fatalf("this computer has %d bytes", all)
	}
	before, ok := Memory(os.Getpid())
	if !ok || before < 1<<20 {
		t.Fatalf("this program holds %d, %v", before, ok)
	}
	big := make([]byte, 100<<20)
	for i := range big {
		big[i] = byte(i)
	}
	after, _ := Memory(os.Getpid())
	if after-before < 80<<20 || after > all {
		t.Errorf("100 MB more is seen as %d MB more", (after-before)>>20)
	}
	if big[5] != 5 {
		t.Error("the memory is gone")
	}
	if _, ok := Memory(1 << 30); ok {
		t.Error("a program that does not exist has memory")
	}
}
