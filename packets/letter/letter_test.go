package letter

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The text must survive a round trip through a PDF reader that is not ours.
func TestReadsBack(t *testing.T) {
	s := Sheet{From: []string{"Sample EMS (made up)", "1 Sample Road"}, To: []string{"Example Plan", "Appeals"}, Date: "2026-12-30", Subject: "Appeal", About: [][2]string{{"Claim", "C-1"}, {"Empty", ""}},
		Text: strings.Repeat("Señora O’Neil and Łukasz Nguyễn (made up) needed a stretcher \\ and care. ", 120) + "\n" + strings.Repeat("W", 200) + "\nTHE END", Fax: true}
	raw, pages, err := s.Whole()
	if err != nil {
		t.Fatal(err)
	}
	again, _, _ := s.Whole()
	if !bytes.Equal(raw, again) {
		t.Fatal("the same letter printed twice is not the same")
	}
	if pages < 4 {
		t.Fatalf("%d pages", pages)
	}
	tool, err := exec.LookPath("pdftotext")
	if err != nil {
		t.Skip("pdftotext is not installed")
	}
	f := filepath.Join(t.TempDir(), "x.pdf")
	os.WriteFile(f, raw, 0o600)
	out, err := exec.Command(tool, "-layout", f, "-").CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	flat := strings.Join(strings.Fields(string(out)), " ")
	for _, want := range []string{"Señora O’Neil and Łukasz Nguyễn (made up) needed a stretcher \\ and care.", fmt.Sprintf("Pages, with this one: %d", pages), "Claim: C-1", "THE END", fmt.Sprintf("Page %d of %d", pages, pages)} {
		if !strings.Contains(flat, want) {
			t.Errorf("missing %q", want)
		}
	}
	if n := strings.Count(flat, "needed a stretcher"); n != 120 {
		t.Errorf("%d of 120 sentences came back", n)
	}
	if strings.Contains(flat, "Empty") {
		t.Error("an empty reference was printed")
	}
}

// The papers come behind the letter, and the cover page counts them.
func TestPapersBehindTheLetter(t *testing.T) {
	papers, n, err := Sheet{Date: "2026-12-30", Subject: "SECOND PAPER", Text: strings.Repeat("words\n", 100)}.Whole()
	if err != nil {
		t.Fatal(err)
	}
	raw, all, err := Sheet{Date: "2026-12-30", Subject: "Appeal", Text: "x", Fax: true, Papers: papers, Enclosed: []string{"Patient care report, 2026-12-01"}}.Whole()
	if err != nil || all != n+2 {
		t.Fatal(all, n, err)
	}
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext is not installed")
	}
	f := filepath.Join(t.TempDir(), "x.pdf")
	os.WriteFile(f, raw, 0o600)
	out, _ := exec.Command("pdftotext", f, "-").Output()
	for _, want := range []string{fmt.Sprintf("Pages, with this one: %d", all), "SECOND PAPER", "Patient care report, 2026-12-01"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q", want)
		}
	}
	if _, _, err := (Sheet{Date: "2026-12-30", Papers: []byte("%PDF-1.4 rubbish")}).Whole(); err == nil {
		t.Error("damaged papers were sent")
	}
}
