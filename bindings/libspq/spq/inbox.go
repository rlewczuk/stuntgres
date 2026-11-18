package spq

import (
	"errors"
	"sync"
)

const inboxLimit = 1 << 20

type message struct {
	tag  byte
	body []byte
}

var errClosing = errors.New("libspq: connection is closing")

// inbox owns queued bodies and the signaling-only readiness socketpair.
// Queue and wake-byte changes share mu so a take cannot miss a later push.
type inbox struct {
	mu      sync.Mutex
	space   *sync.Cond
	q       []message
	size    int
	wakeSet bool
	dead    bool
	closing bool
	appFD   int
	workFD  int
}

func (in *inbox) init() error {
	in.mu.Lock()
	defer in.mu.Unlock()

	in.space = sync.NewCond(&in.mu)
	var err error
	in.appFD, in.workFD, err = socketpair()
	return err
}

func (in *inbox) push(tag byte, body []byte) error {
	in.mu.Lock()
	defer in.mu.Unlock()

	for in.size >= inboxLimit && len(in.q) > 0 && !in.closing {
		in.space.Wait()
	}
	if in.closing {
		return errClosing
	}
	in.q = append(in.q, message{tag: tag, body: append([]byte(nil), body...)})
	in.size += len(body)
	if !in.wakeSet {
		writeByte(in.workFD)
		in.wakeSet = true
	}
	return nil
}

// pushNow transfers ownership without waiting, including during teardown.
func (in *inbox) pushNow(m message) {
	in.mu.Lock()
	defer in.mu.Unlock()

	in.q = append(in.q, m)
	in.size += len(m.body)
	if !in.wakeSet {
		writeByte(in.workFD)
		in.wakeSet = true
	}
}

func (in *inbox) take() (moved []message, dead bool) {
	in.mu.Lock()
	defer in.mu.Unlock()

	moved = in.q
	in.q = nil
	in.size = 0
	if in.wakeSet && !in.dead {
		readByte(in.appFD)
		in.wakeSet = false
	}
	in.space.Broadcast()
	return moved, in.dead
}

func (in *inbox) markDead() {
	in.mu.Lock()
	defer in.mu.Unlock()

	in.dead = true
	if !in.wakeSet {
		writeByte(in.workFD)
		in.wakeSet = true
	}
}

func (in *inbox) setClosing(on bool) {
	in.mu.Lock()
	defer in.mu.Unlock()

	in.closing = on
	in.space.Broadcast()
}

func (in *inbox) reset() {
	in.mu.Lock()
	defer in.mu.Unlock()

	in.q = nil
	in.size = 0
	in.dead = false
	in.closing = false
	if in.wakeSet {
		readByte(in.appFD)
		in.wakeSet = false
	}
}

// close requires the worker to have quiesced; reset instead retains the fds.
func (in *inbox) close() {
	in.mu.Lock()
	defer in.mu.Unlock()

	closeFD(in.appFD)
	closeFD(in.workFD)
	in.appFD = -1
	in.workFD = -1
}
