//go:build linux

package serverauth

import (
	"net"
	"os/user"
	"strconv"
	"syscall"
)

// UnixPeerUser looks up the operating-system username of an accepted Unix peer.
func UnixPeerUser(conn *net.UnixConn) (string, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return "", err
	}
	var cred *syscall.Ucred
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		cred, sockErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return "", err
	}
	if sockErr != nil {
		return "", sockErr
	}
	identity, err := user.LookupId(strconv.FormatUint(uint64(cred.Uid), 10))
	if err != nil {
		return "", err
	}
	return identity.Username, nil
}
