//go:build linux

package spq

import (
	"io"
	"os"
	"syscall"
)

func socketpair() (a, b int, err error) {
	return newSocketpair(syscall.SOCK_STREAM)
}

func cancelSocketpair() (a, b int, err error) {
	return newSocketpair(syscall.SOCK_SEQPACKET)
}

func newSocketpair(kind int) (a, b int, err error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, kind|syscall.SOCK_CLOEXEC|syscall.SOCK_NONBLOCK, 0)
	if err != nil {
		return -1, -1, err
	}
	return fds[0], fds[1], nil
}

// The reverse direction contains at most one immutable command identity.
// MSG_PEEK leaves it available to concurrent senders and long-lived duplicates.
func requestCancelFD(fd int) {
	var token [8]byte
	if n, _, err := syscall.Recvfrom(fd, token[:], syscall.MSG_PEEK|syscall.MSG_DONTWAIT); err == nil && n == len(token) {
		_ = syscall.Sendto(fd, token[:], syscall.MSG_DONTWAIT|syscall.MSG_NOSIGNAL, nil)
	}
}

// Only serial command admission replaces the mailbox, outside command locks.
// SOCK_SEQPACKET keeps a concurrent peek from observing a torn identity.
func publishCancelToken(reader *os.File, writer int, token []byte) error {
	var old [8]byte
	if _, _, err := syscall.Recvfrom(writer, old[:], syscall.MSG_DONTWAIT); err != nil && err != syscall.EAGAIN && err != syscall.EWOULDBLOCK {
		return err
	}
	n, err := reader.Write(token)
	if err == nil && n != len(token) {
		return io.ErrShortWrite
	}
	return err
}

func writeByte(fd int) {
	var buf [1]byte
	_, _ = syscall.Write(fd, buf[:])
}

func readByte(fd int) {
	var buf [1]byte
	_, _ = syscall.Read(fd, buf[:])
}

func closeFD(fd int) {
	_ = syscall.Close(fd)
}
