//go:build linux

package spq

import "syscall"

func socketpair() (a, b int, err error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC|syscall.SOCK_NONBLOCK, 0)
	if err != nil {
		return -1, -1, err
	}
	return fds[0], fds[1], nil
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
