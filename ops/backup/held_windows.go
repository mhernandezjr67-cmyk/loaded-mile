package backup

import (
	"errors"
	"syscall"
)

const lockViolation syscall.Errno = 33 // ERROR_LOCK_VIOLATION

func heldByOther(err error) bool { return errors.Is(err, lockViolation) }
