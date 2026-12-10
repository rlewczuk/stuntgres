//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package pgserver

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
)

const stagedSocketName = "s"

// unixSocketStage owns a private directory on the destination filesystem. Only
// its protected member is chmodded, never the public socket pathname. Publication
// is a hard link, which atomically fails if someone occupies the final name.
type unixSocketStage struct {
	parent, private     *os.Root
	parentFD, privateFD *os.File // Linux uses stable descriptor paths for bind/link.
	entry, final        string
	entryInfo, socket   os.FileInfo
}

func newUnixSocketStage(path string, lock os.FileInfo) (_ *unixSocketStage, err error) {
	dir, final := filepath.Split(path)
	parent, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return newUnixSocketStageIn(parent, final, lock)
}

func newUnixSocketStageIn(parent *os.Root, final string, lock os.FileInfo) (_ *unixSocketStage, err error) {
	dir := parent.Name()
	s := &unixSocketStage{parent: parent, final: final}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.close())
		}
	}()
	if err := s.verifyPublic(final+".lock", lock); err != nil {
		return nil, err
	}
	if runtime.GOOS != "linux" {
		info, err := parent.Stat(".")
		if err != nil {
			return nil, err
		}
		uid := info.Sys().(*syscall.Stat_t).Uid
		if uid != 0 && uid != uint32(os.Geteuid()) || info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0 {
			return nil, &os.PathError{Op: "stage Unix socket in an unprotected directory", Path: dir, Err: os.ErrPermission}
		}
	}
	// Keep the relative staging path no longer than the shortest .s.PGSQL.N
	// name, including the separator and socket member, for BSD sockaddr_un.
	s.entry = "." + rand.Text()[:7]
	if err := parent.Mkdir(s.entry, 0700); err != nil {
		return nil, err
	}
	info, err := parent.Lstat(s.entry)
	if err != nil {
		return nil, err
	}
	if !privateSocketDir(info) {
		return nil, &os.PathError{Op: "verify private Unix socket directory", Path: filepath.Join(dir, s.entry), Err: os.ErrPermission}
	}
	s.entryInfo = info
	if err := s.pinPrivate(dir); err != nil {
		return nil, err
	}
	if runtime.GOOS == "linux" {
		s.parentFD, err = parent.Open(".")
		if err != nil {
			return nil, err
		}
		s.privateFD, err = s.private.Open(".")
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

func privateSocketDir(info os.FileInfo) bool {
	return info.IsDir() && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid()) && info.Mode().Perm()&0077 == 0
}

func (s *unixSocketStage) pinPrivate(dir string) error {
	var err error
	s.private, err = s.parent.OpenRoot(s.entry)
	if err != nil {
		return err
	}
	pinned, err := s.private.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(s.entryInfo, pinned) || !privateSocketDir(pinned) {
		return &os.PathError{Op: "pin private Unix socket directory", Path: filepath.Join(dir, s.entry), Err: os.ErrInvalid}
	}
	return nil
}

func processFDPath(f *os.File) string {
	return "/proc/self/fd/" + strconv.FormatUint(uint64(f.Fd()), 10)
}

func (s *unixSocketStage) bindPath() string {
	if s.privateFD != nil {
		return filepath.Join(processFDPath(s.privateFD), stagedSocketName)
	}
	return filepath.Join(s.parent.Name(), s.entry, stagedSocketName)
}

func (s *unixSocketStage) setMode(mode os.FileMode) error {
	bound, err := s.private.Lstat(stagedSocketName)
	if err != nil {
		return err
	}
	if bound.Mode().Type() != os.ModeSocket || !ownedSocketFile(bound) {
		return &os.PathError{Op: "verify staged Unix socket", Path: s.bindPath(), Err: os.ErrInvalid}
	}
	s.socket = bound
	// The verified directory is pinned and 0700, so no other user can replace
	// its socket member even if they can rename the directory in its parent.
	return s.private.Chmod(stagedSocketName, mode)
}

func (s *unixSocketStage) publish() error {
	if s.parentFD != nil {
		// Both intermediate magic links designate the already-open directories.
		// Link does not follow the leaf or replace an existing destination.
		return os.Link(s.bindPath(), filepath.Join(processFDPath(s.parentFD), s.final))
	}
	source := filepath.Join(s.entry, stagedSocketName)
	if err := s.verifyPublic(source, s.socket); err != nil {
		return err
	}
	return s.parent.Link(source, s.final)
}

func (s *unixSocketStage) verifyPublic(name string, expected os.FileInfo) error {
	current, err := s.parent.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(current, expected) || current.Mode().Type() != expected.Mode().Type() || !ownedSocketFile(current) {
		return &os.PathError{Op: "verify Unix socket ownership", Path: filepath.Join(s.parent.Name(), name), Err: os.ErrInvalid}
	}
	return nil
}

func (s *unixSocketStage) removeBoundMember() error {
	if s.socket == nil {
		return nil
	}
	member, err := s.private.Lstat(stagedSocketName)
	if err != nil {
		return err
	}
	if !os.SameFile(member, s.socket) || member.Mode().Type() != os.ModeSocket {
		return &os.PathError{Op: "remove staged Unix socket", Path: s.bindPath(), Err: os.ErrInvalid}
	}
	if err := s.private.Remove(stagedSocketName); err != nil {
		return err
	}
	s.socket = nil
	return nil
}

func (s *unixSocketStage) closeHandles() error {
	var err error
	if s.privateFD != nil {
		err = errors.Join(err, s.privateFD.Close())
	}
	if s.parentFD != nil {
		err = errors.Join(err, s.parentFD.Close())
	}
	if s.private != nil {
		err = errors.Join(err, s.private.Close())
	}
	return errors.Join(err, s.parent.Close())
}

func (s *unixSocketStage) removePaths() error {
	err := s.removeBoundMember()
	if s.entryInfo != nil {
		beforeRemoval, statErr := s.parent.Lstat(s.entry)
		switch {
		case errors.Is(statErr, os.ErrNotExist):
		case statErr != nil:
			err = errors.Join(err, statErr)
		case !os.SameFile(beforeRemoval, s.entryInfo):
			err = errors.Join(err, fmt.Errorf("Unix socket staging directory %q was replaced; preserving it", s.entry))
		default:
			err = errors.Join(err, s.parent.Remove(s.entry))
		}
	}
	return err
}

func (s *unixSocketStage) close() error {
	return errors.Join(s.removePaths(), s.closeHandles())
}
