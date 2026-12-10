//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package pgserver

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const maxSocketLockRecord = 8192

func listenUnix(dir string, port int, mode os.FileMode) (_ *unixSocketListener, err error) {
	path := filepath.Join(dir, ".s.PGSQL."+strconv.Itoa(port))
	if len(path) >= len(syscall.RawSockaddrUnix{}.Path) {
		return nil, &os.PathError{Op: "bind Unix socket", Path: path, Err: syscall.ENAMETOOLONG}
	}
	directory, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(path)
	lockName := name + ".lock"
	lock, info, fresh, err := claimSocketLock(directory, lockName, syscall.Flock)
	if err != nil {
		return nil, errors.Join(err, directory.Close())
	}
	l := &unixSocketListener{lock: lock, path: path, directory: directory}
	defer func() {
		if err != nil {
			if l.UnixListener != nil {
				l.stop()
			}
			err = errors.Join(err, l.release())
		}
	}()

	if fresh {
		l.lockInfo = info
		if _, err := directory.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			if err == nil {
				err = &os.PathError{Op: "bind Unix socket", Path: path, Err: os.ErrExist}
			}
			return nil, err
		}
		if err := initializeSocketLock(lock); err != nil {
			return nil, err
		}
	} else if err := l.reclaim(info); err != nil {
		return nil, err
	}
	l.lockInfo = info

	if err := l.bind(mode); err != nil {
		return nil, err
	}
	if err := verifySocketInode(directory, lockName, info); err != nil {
		return nil, err
	}
	return l, nil
}

// Bound sockets are configured in a pinned private directory before they
// listen. Atomic no-replace publication then makes that inode reachable.
func (l *unixSocketListener) bind(mode os.FileMode) (err error) {
	// The listener keeps its own pin after this staging handle closes.
	parent, err := l.directory.OpenRoot(".")
	if err != nil {
		return err
	}
	stage, err := newUnixSocketStageIn(parent, filepath.Base(l.path), l.lockInfo)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, stage.close()) }()
	syscall.ForkLock.RLock()
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return os.NewSyscallError("socket", err)
	}
	file := os.NewFile(uintptr(fd), l.path)
	defer file.Close()
	if err := syscall.Bind(fd, &syscall.SockaddrUnix{Name: stage.bindPath()}); err != nil {
		return &os.PathError{Op: "bind Unix socket", Path: l.path, Err: err}
	}
	if err := stage.setMode(mode); err != nil {
		return err
	}
	if err := syscall.Listen(fd, syscall.SOMAXCONN); err != nil {
		return &os.PathError{Op: "listen on Unix socket", Path: l.path, Err: err}
	}
	listener, err := net.FileListener(file)
	if err != nil {
		return err
	}
	l.UnixListener = listener.(*net.UnixListener)
	l.UnixListener.SetUnlinkOnClose(false)
	// Complete the record before linking: after this point a process crash
	// can leave two links to the same socket, but both are accountable.
	if err := verifySocketInode(l.directory, filepath.Base(l.lock.Name()), l.lockInfo); err != nil {
		return err
	}
	record := socketStageRecord{entry: stage.entry, dir: socketInodeID(stage.entryInfo), socket: socketInodeID(stage.socket)}
	if err := writeSocketStage(l.lock, record); err != nil {
		return err
	}
	if err := stage.publish(); err != nil {
		return err
	}
	l.socketInfo = stage.socket
	if err := stage.removeBoundMember(); err != nil {
		return err
	}
	return verifySocketInode(l.directory, filepath.Base(l.path), l.socketInfo)
}

func claimSocketLock(directory *os.Root, name string, flock func(int, int) error) (_ *os.File, _ os.FileInfo, _ bool, err error) {
	path := filepath.Join(directory.Name(), name)
	lock, fresh, err := openSocketLock(directory, name)
	if err != nil {
		return nil, nil, false, err
	}
	var owned os.FileInfo
	defer func() {
		if err != nil {
			err = errors.Join(err, removeSocketInode(directory, name, owned), lock.Close())
		}
	}()
	info, err := lock.Stat()
	if err != nil {
		return nil, nil, false, err
	}
	if !info.Mode().IsRegular() || !ownedSocketFile(info) || (!fresh && info.Size() == 0) {
		return nil, nil, false, invalidSocketLock(path)
	}
	if fresh {
		// Exclusive creation owns this inode even if the advisory syscall fails.
		owned = info
	}
	// Never flock someone else's newly created empty file. Its creator must be
	// able to acquire the advisory lock and publish its PID without that race.
	if err := flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, nil, false, &os.PathError{Op: "take Unix socket lock", Path: path, Err: err}
	}
	if err := verifySocketInode(directory, name, info); err != nil {
		return nil, nil, false, err
	}
	return lock, info, fresh, nil
}

func openSocketLock(directory *os.Root, name string) (*os.File, bool, error) {
	flags := os.O_RDWR | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	lock, err := directory.OpenFile(name, flags|os.O_CREATE|os.O_EXCL, 0600)
	if !errors.Is(err, os.ErrExist) {
		return lock, err == nil, err
	}
	lock, err = directory.OpenFile(name, flags, 0)
	return lock, false, err
}

func ownedSocketFile(info os.FileInfo) bool {
	stat := info.Sys().(*syscall.Stat_t)
	return stat.Uid == uint32(os.Geteuid()) && stat.Nlink == 1
}

func verifySocketInode(directory *os.Root, name string, expected os.FileInfo) error {
	current, err := directory.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(current, expected) || !ownedSocketFile(current) {
		return &os.PathError{Op: "verify Unix socket ownership", Path: filepath.Join(directory.Name(), name), Err: os.ErrInvalid}
	}
	return nil
}

func invalidSocketLock(path string) error {
	return &os.PathError{Op: "invalid Unix socket lock", Path: path, Err: os.ErrInvalid}
}

type unixSocketLockRecord struct {
	pid   int
	stage socketStageRecord
}

func readSocketLock(lock *os.File) (unixSocketLockRecord, error) {
	record, err := io.ReadAll(io.LimitReader(lock, maxSocketLockRecord+1))
	if err != nil {
		return unixSocketLockRecord{}, err
	}
	if len(record) < socketLockHeaderLen || len(record) > maxSocketLockRecord {
		return unixSocketLockRecord{}, invalidSocketLock(lock.Name())
	}
	pidText, tail, _ := strings.Cut(string(record), "\n")
	stage, native := strings.CutPrefix(tail, socketLockMarker)
	pid, err := strconv.ParseUint(pidText, 10, 31)
	if !native || len(pidText) != socketPIDWidth || err != nil || pid == 0 {
		return unixSocketLockRecord{}, invalidSocketLock(lock.Name())
	}
	owner := unixSocketLockRecord{pid: int(pid)}
	if stage != "" {
		line, terminated := strings.CutSuffix(stage, "\n")
		parsed, ok := parseSocketStage(line)
		if !terminated || !ok {
			return unixSocketLockRecord{}, invalidSocketLock(lock.Name())
		}
		owner.stage = parsed
	}
	return owner, nil
}

func staleSocketInode(path string, stage socketStageRecord) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if stage.entry == "" || info.Mode().Type() != os.ModeSocket || stat.Uid != uint32(os.Geteuid()) ||
		(stat.Nlink != 1 && stat.Nlink != 2) || socketInodeID(info) != stage.socket {
		return nil, &os.PathError{Op: "reclaim Unix socket", Path: path, Err: os.ErrInvalid}
	}
	if err := deadSocketEndpoint(path); err != nil {
		return nil, err
	}
	return info, nil
}

func deadSocketEndpoint(path string) error {
	// A dead PID is not evidence that the endpoint itself is dead. An
	// independent process may have bound this pathname, so only a definite
	// connection refusal permits reclaim. Recheck the inode before removal.
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		_ = conn.Close()
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return &os.PathError{Op: "reclaim Unix socket", Path: path, Err: errors.New("socket is live or cannot be verified dead")}
	}
	return nil
}
