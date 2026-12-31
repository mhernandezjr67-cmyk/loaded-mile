// Package coverage holds the sample setup, so the demo needs no files.
package coverage

import _ "embed"

//go:embed testdata/setup.json
var SampleSetup []byte
