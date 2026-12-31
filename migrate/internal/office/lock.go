package office

import "errors"

// errHeld means that another program is using the work folder. The lock belongs to the
// open file, not to what stands in it: it ends with the program, however that ends, and a
// copy of the folder is free.
var errHeld = errors.New("another program is using it")
