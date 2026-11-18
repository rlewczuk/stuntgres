//go:build !linux

package spq

import "errors"

func socketpair() (a, b int, err error) {
	return -1, -1, errors.New("libspq is supported on Linux only")
}

func writeByte(fd int) {}

func readByte(fd int) {}

func closeFD(fd int) {}
