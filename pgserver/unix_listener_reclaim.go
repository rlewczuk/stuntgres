//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package pgserver

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	socketPIDWidth      = 10 // Decimal width of a positive pid_t, zero-padded.
	socketLockMarker    = "stuntgres-unix-v1\n"
	socketLockHeaderLen = socketPIDWidth + 1 + len(socketLockMarker)
)

type socketFileID struct{ dev, ino uint64 }

func socketInodeID(info os.FileInfo) socketFileID {
	stat := info.Sys().(*syscall.Stat_t)
	return socketFileID{uint64(stat.Dev), uint64(stat.Ino)}
}

type socketStageRecord struct {
	entry       string
	dir, socket socketFileID
}

func parseSocketStage(fields string) (socketStageRecord, bool) {
	parts := strings.Split(fields, " ")
	if len(parts) != 5 || len(parts[0]) != 8 || parts[0][0] != '.' {
		return socketStageRecord{}, false
	}
	// The exact generated basename grammar, never free-form paths.
	for _, c := range parts[0][1:] {
		if !(c >= 'A' && c <= 'Z' || c >= '2' && c <= '7') {
			return socketStageRecord{}, false
		}
	}
	var ids [4]uint64
	for i := range ids {
		v, err := strconv.ParseUint(parts[i+1], 10, 64)
		if err != nil {
			return socketStageRecord{}, false
		}
		ids[i] = v
	}
	return socketStageRecord{parts[0], socketFileID{ids[0], ids[1]}, socketFileID{ids[2], ids[3]}}, true
}

func appendSocketPID(dst []byte, pid int) []byte {
	return fmt.Appendf(dst, "%0*d", socketPIDWidth, pid)
}

// Transfer only the fixed-width PID field, not the newline or recovery data.
// There is no truncate between naming the new owner and retaining its witness.
func writeSocketOwnerPID(lock io.WriterAt, pid int) error {
	var field [socketPIDWidth]byte
	_, err := lock.WriteAt(appendSocketPID(field[:0], pid), 0)
	return err
}

func initializeSocketLock(lock *os.File) error {
	header := append(appendSocketPID(nil, os.Getpid()), "\n"+socketLockMarker...)
	_, err := lock.WriteAt(header, 0)
	return err
}

func writeSocketStage(lock *os.File, stage socketStageRecord) error {
	line := fmt.Appendf(nil, "%s %d %d %d %d\n", stage.entry, stage.dir.dev, stage.dir.ino, stage.socket.dev, stage.socket.ino)
	_, err := lock.WriteAt(line, int64(socketLockHeaderLen))
	return err
}

func (l *unixSocketListener) reclaim(lockInfo os.FileInfo) (err error) {
	old, err := readSocketLock(l.lock)
	if err != nil {
		return err
	}
	if err := syscall.Kill(old.pid, 0); !errors.Is(err, syscall.ESRCH) {
		return &os.PathError{Op: "take Unix socket lock", Path: l.lock.Name(), Err: fmt.Errorf("owner PID %d is live or cannot be verified dead", old.pid)}
	}
	public, err := staleSocketInode(l.path, old.stage)
	if err != nil {
		return err
	}
	var staged *unixSocketStage
	if old.stage.entry != "" {
		staged, err = openAbandonedSocketStage(l.path, lockInfo, old.stage, public)
		if err != nil {
			return err
		}
	}

	// Advertise the live claimant in the verified native record without
	// disturbing the ownership evidence needed for cleanup.
	checkLock := func() error { return verifySocketInode(l.directory, filepath.Base(l.lock.Name()), lockInfo) }
	claimed := false
	defer func() {
		if staged != nil {
			err = errors.Join(err, staged.closeHandles())
		}
		if claimed && err != nil {
			if verifyErr := checkLock(); verifyErr != nil {
				err = errors.Join(err, verifyErr)
			} else {
				err = errors.Join(err, writeSocketOwnerPID(l.lock, old.pid))
			}
		}
	}()
	if err := checkLock(); err != nil {
		return err
	}
	claimed = true
	if err := writeSocketOwnerPID(l.lock, os.Getpid()); err != nil {
		return err
	}
	if staged != nil {
		if err := checkLock(); err != nil {
			return err
		}
		if err := staged.removePaths(); err != nil {
			return err
		}
	}
	if public != nil {
		// With the exact recorded alias removed, there must remain exactly
		// one link. A socket with other or substituted aliases is not ours.
		if err := checkLock(); err != nil {
			return err
		}
		if err := verifySocketInode(l.directory, filepath.Base(l.path), public); err != nil {
			return err
		}
		if err := removeSocketInode(l.directory, filepath.Base(l.path), public); err != nil {
			return err
		}
	}
	if err := checkLock(); err != nil {
		return err
	}
	// After the old paths are gone, atomically discard only the old stage
	// metadata. Before and after this call the native header is valid.
	return l.lock.Truncate(int64(socketLockHeaderLen))
}

func openAbandonedSocketStage(path string, lock os.FileInfo, record socketStageRecord, public os.FileInfo) (_ *unixSocketStage, err error) {
	dir, final := filepath.Split(path)
	parent, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	s := &unixSocketStage{parent: parent, entry: record.entry, final: final}
	var accept bool
	defer func() {
		if !accept {
			err = errors.Join(err, s.closeHandles())
		}
	}()
	if err := s.verifyPublic(final+".lock", lock); err != nil {
		return nil, err
	}
	multiLink := public != nil && public.Sys().(*syscall.Stat_t).Nlink == 2
	invalid := &os.PathError{Op: "verify abandoned Unix socket stage", Path: filepath.Join(dir, record.entry), Err: os.ErrInvalid}
	entry, err := parent.Lstat(record.entry)
	if errors.Is(err, os.ErrNotExist) {
		if multiLink {
			return nil, invalid
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !privateSocketDir(entry) || socketInodeID(entry) != record.dir {
		return nil, invalid
	}
	s.entryInfo = entry
	if err := s.pinPrivate(dir); err != nil {
		return nil, err
	}
	member, err := s.private.Lstat(stagedSocketName)
	if errors.Is(err, os.ErrNotExist) {
		if multiLink {
			return nil, invalid
		}
	} else if err != nil {
		return nil, err
	} else {
		stat := member.Sys().(*syscall.Stat_t)
		if member.Mode().Type() != os.ModeSocket || stat.Uid != uint32(os.Geteuid()) || socketInodeID(member) != record.socket {
			return nil, invalid
		}
		if public == nil {
			// Only the recorded dead process could have bound this inode
			// inside its verified private stage. There is no dialable public
			// name and the mode may deliberately prohibit writes.
			if stat.Nlink != 1 {
				return nil, invalid
			}
		} else if !multiLink || stat.Nlink != 2 || !os.SameFile(public, member) {
			return nil, invalid
		}
		s.socket = member
	}
	accept = true
	return s, nil
}
