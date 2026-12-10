package pgserver

import (
	"errors"
	"fmt"
	"net"
	"os"
)

// The advisory lock is held from the ownership check through unlink of both
// paths. stop only interrupts accept; the lifecycle owner releases files after
// joining the accept loops and all physical clients.
type unixSocketListener struct {
	*net.UnixListener
	lock                 *os.File
	path                 string
	socketInfo, lockInfo os.FileInfo
	closeErr             error
}

// Addr reports the actual public name, not the short-lived bind path used
// while the private inode was being configured.
func (l *unixSocketListener) Addr() net.Addr { return &net.UnixAddr{Name: l.path, Net: "unix"} }

func (l *unixSocketListener) stop() {
	if err := l.Close(); !errors.Is(err, net.ErrClosed) {
		l.closeErr = err
	}
}

func (l *unixSocketListener) release() error {
	socketErr := removeSocketInode(l.path, l.socketInfo)
	lockErr := removeSocketInode(l.lock.Name(), l.lockInfo)
	return errors.Join(l.closeErr, socketErr, lockErr, l.lock.Close())
}

// A path which no longer identifies our entry can only belong to someone else.
// Compare Lstat (not Stat) so symlinks are never mistaken for a held entry.
func removeSocketInode(path string, owned os.FileInfo) error {
	if owned == nil {
		return nil
	}
	current, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(owned, current) || owned.Mode().Type() != current.Mode().Type() {
		return fmt.Errorf("Unix socket path %q was replaced; preserving it", path)
	}
	return os.Remove(path)
}
