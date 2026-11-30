package fixture

import "golang.org/x/sys/unix"

func (w *ExternalSQLWire) CheckClosed() (closed, known bool) {
	if w.socket == nil {
		return false, false
	}
	if err := w.socket.Control(func(fd uintptr) {
		poll := [1]unix.PollFd{{Fd: int32(fd), Events: unix.POLLRDHUP}}
		for {
			_, err := unix.Poll(poll[:], 0)
			if err == unix.EINTR {
				continue
			}
			if err == nil {
				closed = poll[0].Revents&(unix.POLLRDHUP|unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0
				known = true
			}
			break
		}
	}); err != nil {
		return false, false
	}
	return closed, known
}
