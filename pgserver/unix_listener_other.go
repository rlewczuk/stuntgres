//go:build !linux && !darwin && !dragonfly && !freebsd && !netbsd && !openbsd

package pgserver

import (
	"errors"
	"os"
)

func listenUnix(_ string, _ int, _ os.FileMode) (*unixSocketListener, error) {
	return nil, errors.New("filesystem Unix socket listeners are not supported on this platform")
}
