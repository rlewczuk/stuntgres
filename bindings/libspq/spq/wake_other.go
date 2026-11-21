//go:build !linux

package spq

import (
	"errors"
	"os"
)

func socketpair() (a, b int, err error) {
	return -1, -1, errors.New("libspq is supported on Linux only")
}

func cancelSocketpair() (a, b int, err error) { return socketpair() }

func requestCancelFD(fd int) {}

func publishCancelToken(reader *os.File, writer int, token []byte) error {
	return errors.New("libspq is supported on Linux only")
}

func writeByte(fd int) {}

func readByte(fd int) {}

func closeFD(fd int) {}
