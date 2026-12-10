//go:build !linux

package serverauth

import (
	"errors"
	"net"
)

// UnixPeerUser is unsupported outside Linux.
func UnixPeerUser(*net.UnixConn) (string, error) {
	return "", errors.New("stuntgres: Unix peer authentication requires Linux")
}
