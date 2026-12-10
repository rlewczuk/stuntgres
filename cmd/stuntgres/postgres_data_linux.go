//go:build linux

package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	postgresPIDName   = "postmaster.pid"
	postgresStateName = "stuntgres.state"
	postgresVersion   = "18\n"
	postgresStarting  = "starting"
	postgresReady     = "ready   "
)

// The advisory lock is on the directory, not the interoperable PID file.
// Keep the directory, its Root and the PID inode pinned until server finalization.
type postgresData struct {
	path     string
	root     *os.Root
	dir, pid *os.File
	started  int64
}

func acquirePostgresData(path string, started time.Time) (_ *postgresData, err error) {
	if strings.ContainsAny(path, "\r\n") {
		return nil, errors.New("data directory contains a line break")
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	dir, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	owner := &postgresData{path: path, root: root, dir: dir, started: started.Unix()}
	defer func() {
		if err != nil {
			err = errors.Join(err, owner.close())
		}
	}()
	info, err := dir.Stat()
	if err != nil {
		return nil, err
	}
	if !postgresPrivateFile(info, 0o700) {
		return nil, fmt.Errorf("data directory %q must be owned by the serving user and have mode 0700", path)
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("could not acquire ownership of %q: %w", filepath.Join(path, postgresPIDName), err)
	}
	if err := owner.clearDeadPID(); err != nil {
		return nil, err
	}
	// No effective bound port or address exists yet. The ready publication
	// replaces these fields with the endpoints returned by the wire server.
	owner.pid, err = owner.createRecord(postgresPIDName, owner.pidRecord(0, "", "", postgresStarting))
	if err != nil {
		return nil, err
	}
	return owner, nil
}

func postgresPrivateFile(info os.FileInfo, mode os.FileMode) bool {
	return info.Mode().Perm() == mode && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func (d *postgresData) clearDeadPID() error {
	f, err := d.root.OpenFile(postgresPIDName, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !postgresPrivateFile(info, 0o600) || info.Size() > 4096 {
		return fmt.Errorf("unrecognized %s; refusing to remove it", postgresPIDName)
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return err
	}
	pid, ok := readNativePostgresPID(string(data), d.path)
	if !ok || len(data) > 4096 {
		return fmt.Errorf("unrecognized %s; refusing to remove it", postgresPIDName)
	}
	// Treat any extant PID as ambiguous, even if its process identity or start
	// time differs (it may be reused). Only ESRCH proves this PID has gone.
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("lock file %q already exists for PID %d", postgresPIDName, pid)
	}
	return d.removeRecord(postgresPIDName, info)
}

func readNativePostgresPID(record, directory string) (int, bool) {
	lines := strings.Split(record, "\n")
	// A native record has eight fields, with the physical shared-memory slot
	// empty. Do not recover a foreign or incomplete postmaster record.
	if len(lines) != 9 || lines[1] != directory || lines[6] != "" || lines[8] != "" {
		return 0, false
	}
	pid, pidErr := strconv.ParseInt(lines[0], 10, 32)
	start, startErr := strconv.ParseInt(lines[2], 10, 64)
	port, portErr := strconv.ParseUint(lines[3], 10, 16)
	if pidErr != nil || pid <= 0 || startErr != nil || start <= 0 || portErr != nil {
		return 0, false
	}
	switch lines[7] {
	case postgresStarting:
		if port != 0 || lines[4] != "" || lines[5] != "" {
			return 0, false
		}
	case postgresReady:
		if port == 0 || lines[4] == "" && lines[5] == "" {
			return 0, false
		}
	default:
		return 0, false
	}
	if lines[4] != "" && !filepath.IsAbs(lines[4]) {
		return 0, false
	}
	if lines[5] != "" {
		if _, err := netip.ParseAddr(lines[5]); err != nil {
			return 0, false
		}
	}
	return int(pid), true
}

func (d *postgresData) pidRecord(port int, socketDir, address, status string) string {
	return fmt.Sprintf("%d\n%s\n%d\n%d\n%s\n%s\n\n%s\n", os.Getpid(), d.path, d.started, port, socketDir, address, status)
}

func (d *postgresData) markReady(port int, socketDir, address string) error {
	if strings.ContainsAny(socketDir, "\r\n") {
		return errors.New("Unix socket directory contains a line break")
	}
	info, err := d.pid.Stat()
	if err != nil {
		return err
	}
	if err := d.checkRecord(postgresPIDName, info); err != nil {
		return err
	}
	record := d.pidRecord(port, socketDir, address, postgresReady)
	if _, err := io.WriteString(d.pid, record); err != nil {
		return err
	}
	if err := d.pid.Truncate(int64(len(record))); err != nil {
		return err
	}
	return d.pid.Sync()
}

// createRecord publishes a complete file without replacing an external owner.
// It returns the still-pinned inode even if the directory sync fails so its
// caller can clean up its record before releasing the directory descriptor.
func (d *postgresData) createRecord(name, content string) (*os.File, error) {
	temp := ".stuntgres-" + rand.Text()
	f, err := d.root.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	defer d.root.Remove(temp)
	if err = f.Chmod(0o600); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	// WriteAt leaves the cursor at zero for in-place PID readiness publication.
	if _, err = f.WriteAt([]byte(content), 0); err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = d.root.Link(temp, name)
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, d.dir.Sync()
}

func (d *postgresData) checkRecord(name string, expected os.FileInfo) error {
	current, err := d.root.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(current, expected) {
		return fmt.Errorf("%s has been replaced; refusing to modify it", name)
	}
	return nil
}

func (d *postgresData) removeRecord(name string, expected os.FileInfo) error {
	if err := d.checkRecord(name, expected); err != nil {
		return err
	}
	if err := d.root.Remove(name); err != nil {
		return err
	}
	return d.dir.Sync()
}

func (d *postgresData) close() error {
	var err error
	if d.pid != nil {
		var info os.FileInfo
		info, err = d.pid.Stat()
		if err == nil {
			err = d.removeRecord(postgresPIDName, info)
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		}
		err = errors.Join(err, d.pid.Close())
	}
	// Closing releases the advisory lock only after PID cleanup.
	return errors.Join(err, d.root.Close(), d.dir.Close())
}

func (d *postgresData) stateExists() (bool, error) {
	info, err := d.root.Lstat(postgresStateName)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("native cluster state %q is not a regular file", postgresStateName)
	}
	return true, nil
}

func (d *postgresData) checkState() (exists, marker bool, err error) {
	exists, err = d.stateExists()
	if err != nil {
		return false, false, err
	}
	f, err := d.root.OpenFile("PG_VERSION", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return exists, false, nil
	}
	if err != nil {
		return false, false, err
	}
	defer f.Close()
	if !exists {
		return false, false, fmt.Errorf("PG_VERSION exists but native cluster state %q is missing", postgresStateName)
	}
	info, err := f.Stat()
	if err != nil {
		return false, false, err
	}
	if !info.Mode().IsRegular() {
		return false, false, errors.New("PG_VERSION is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(len(postgresVersion)+1)))
	if err != nil {
		return false, false, err
	}
	if string(data) != postgresVersion {
		return false, false, errors.New("PG_VERSION is incompatible with native cluster state")
	}
	return true, true, nil
}

func (d *postgresData) publishVersion() error {
	exists, err := d.stateExists()
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("native cluster state %q was not published", postgresStateName)
	}
	f, err := d.createRecord("PG_VERSION", postgresVersion)
	if f != nil {
		err = errors.Join(err, f.Close())
	}
	return err
}
