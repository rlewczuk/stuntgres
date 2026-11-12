package lock

import (
	"errors"
)

var (
	// ErrOwnerEnded is the outcome of a request whose ticket ended first.
	ErrOwnerEnded = errors.New("stuntgres: transaction ended")
	// ErrUnavailable is the outcome of a NOWAIT request that would wait.
	ErrUnavailable = errors.New("stuntgres: relation lock unavailable")
)
