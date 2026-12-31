package table

import "testing"

// stress/FINDINGS.md 1: a cell that ends after a new row began stopped the program.
func TestCellAcrossRows(t *testing.T) {
	_, err := sheetRows([]byte(`<worksheet><sheetData><row r="1"><c r="A1"><v>1</v><row r="2"></c></row></row></sheetData></worksheet>`), nil, nil, false)
	if err == nil {
		t.Error("a broken sheet was taken")
	}
}
