package proc

import (
	"errors"
	"os"
)

// ErrHeld means another program holds the file.
var ErrHeld = errors.New("another program holds it")

// Only makes this the one program that holds a file. It ends when the file is
// closed or the program ends, however it ends, so nothing is left to clean up.
func Only(path string) (*os.File, error) { return hold(path) }
