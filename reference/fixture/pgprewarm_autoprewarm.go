package fixture

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go/exec"
)

var pgPrewarmStartup struct {
	configured, preloadDisabled bool
	intervalSeconds             int
}

// WithPgPrewarmAutoprewarm configures the package's real oracle interval and,
// optionally, preloads pg_prewarm with startup disabled. It does not configure
// the native Driver.
func WithPgPrewarmAutoprewarm(intervalSeconds int, preloadDisabled bool) StartupOption {
	return func() {
		pgPrewarmStartup.configured = true
		pgPrewarmStartup.preloadDisabled = preloadDisabled
		pgPrewarmStartup.intervalSeconds = intervalSeconds
	}
}

// AutoprewarmBlock is one actual coordinate from PostgreSQL's physical dump.
type AutoprewarmBlock struct {
	Database, Tablespace, FileNode, Fork, Block int64
}

var errAutoprewarmDumpAbsent = errors.New("autoprewarm.blocks is absent")

// ReadAutoprewarmDump reads one complete image from the pinned PostgreSQL
// oracle. Absence or any malformed or miscounted image is an error.
func ReadAutoprewarmDump(ctx context.Context) ([]AutoprewarmBlock, error) {
	if !Started || Admin == nil {
		return nil, errors.New("autoprewarm dump requires the PostgreSQL oracle")
	}
	// The pinned oracle's 128 MiB shared_buffers has 16384 slots. Even an
	// image full of maximal-width uint32 fields fits within this bound.
	const maxBytes = 2 << 20
	var raw sql.NullString
	if err := Admin.QueryRowContext(ctx, "SELECT pg_catalog.pg_read_file('autoprewarm.blocks', 0, $1::bigint, true)", maxBytes+1).Scan(&raw); err != nil {
		return nil, fmt.Errorf("read autoprewarm.blocks: %w", err)
	}
	if !raw.Valid {
		return nil, errAutoprewarmDumpAbsent
	}
	if len(raw.String) > maxBytes {
		return nil, fmt.Errorf("autoprewarm.blocks exceeds %d bytes", maxBytes)
	}
	return parseAutoprewarmDump(raw.String)
}

func parseAutoprewarmDump(raw string) ([]AutoprewarmBlock, error) {
	header, data, ok := strings.Cut(raw, "\n")
	if !ok || len(header) < len("<<0>>") || !strings.HasPrefix(header, "<<") || !strings.HasSuffix(header, ">>") {
		return nil, fmt.Errorf("invalid autoprewarm.blocks header %q", header)
	}
	count, err := strconv.ParseUint(header[2:len(header)-2], 10, 31)
	if err != nil {
		return nil, fmt.Errorf("invalid autoprewarm.blocks count: %w", err)
	}
	blocks := make([]AutoprewarmBlock, 0, strings.Count(data, "\n"))
	for data != "" {
		var line string
		line, data, ok = strings.Cut(data, "\n")
		if !ok {
			return nil, fmt.Errorf("unterminated autoprewarm.blocks record %d", len(blocks)+1)
		}
		var fields [5]int64
		i := 0
		for field := range strings.SplitSeq(line, ",") {
			if i == len(fields) {
				return nil, fmt.Errorf("too many fields in autoprewarm.blocks record %d", len(blocks)+1)
			}
			n, err := strconv.ParseUint(field, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("autoprewarm.blocks record %d field %d: %w", len(blocks)+1, i+1, err)
			}
			fields[i] = int64(n)
			i++
		}
		if i != len(fields) {
			return nil, fmt.Errorf("too few fields in autoprewarm.blocks record %d", len(blocks)+1)
		}
		blocks = append(blocks, AutoprewarmBlock{fields[0], fields[1], fields[2], fields[3], fields[4]})
	}
	if uint64(len(blocks)) != count {
		return nil, fmt.Errorf("autoprewarm.blocks header declares %d records, parsed %d", count, len(blocks))
	}
	return blocks, nil
}

// AutoprewarmWorker owns one serial cohort on the disposable pinned oracle.
// Only a freshly launched child of that postmaster may be signaled.
type AutoprewarmWorker struct {
	containerID, directory string
	starting, confirmed    bool
	postmaster, leader     autoprewarmProcess
}

type autoprewarmProcess struct {
	pid   int
	start uint64 // /proc start ticks, to distinguish PID reuse
}

// NewAutoprewarmWorker establishes an idle cohort without stale output and
// registers cleanup before the caller can run any worker-start or dump SQL.
func NewAutoprewarmWorker(t *testing.T, ctx context.Context) *AutoprewarmWorker {
	t.Helper()
	if !Started || Admin == nil || Container == nil || ContainerID == "" {
		t.Fatal("autoprewarm worker requires the PostgreSQL oracle")
	}
	w := &AutoprewarmWorker{containerID: ContainerID}
	if err := Admin.QueryRowContext(ctx, "SHOW data_directory").Scan(&w.directory); err != nil {
		t.Fatal("autoprewarm worker data directory", err)
	}
	if !path.IsAbs(w.directory) || path.Clean(w.directory) != w.directory || w.directory == "/" {
		t.Fatalf("invalid oracle data directory %q", w.directory)
	}
	var err error
	w.postmaster, err = w.command(ctx, "postmaster", autoprewarmProcess{})
	if err != nil {
		t.Fatal("identify oracle postmaster", err)
	}
	w.ClearDump(t, ctx)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), Liveness)
		defer cancel()
		if err := w.cleanup(cleanupCtx); err != nil {
			t.Errorf("autoprewarm fixture cleanup: %v", err)
		}
	})
	return w
}

// Starting authorizes teardown of a newly appearing leader even if a test
// aborts before its first publication. Mark before the first possible start.
func (w *AutoprewarmWorker) Starting() { w.starting = true }

// ConfirmStart records a successful SQL launch. The postmaster has forked a
// child, but the child's process title and dump might not be ready yet.
func (w *AutoprewarmWorker) ConfirmStart() { w.confirmed = true }

// ClearDump removes only the cohort's output, and only when there is no leader.
func (w *AutoprewarmWorker) ClearDump(t *testing.T, ctx context.Context) {
	t.Helper()
	if _, err := w.command(ctx, "clear", autoprewarmProcess{}); err != nil {
		t.Fatal("clear idle autoprewarm dump", err)
	}
	w.AssertIdle(t, ctx)
}

// AssertIdle independently checks that neither a leader nor its file exists.
func (w *AutoprewarmWorker) AssertIdle(t *testing.T, ctx context.Context) {
	t.Helper()
	p, err := w.command(ctx, "observe", autoprewarmProcess{})
	if p.pid != 0 || err != nil {
		t.Fatalf("autoprewarm leader before start: %+v, %v", p, err)
	}
	if _, err := ReadAutoprewarmDump(ctx); !errors.Is(err, errAutoprewarmDumpAbsent) {
		t.Fatalf("autoprewarm image before start: want no file, got %v", err)
	}
}

// Await observes a real file publication (or one satisfying ready, if provided)
// and independently acquires its real leader PID. No start calls are polled.
func (w *AutoprewarmWorker) Await(t *testing.T, ctx context.Context, ready func([]AutoprewarmBlock) bool) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, Liveness)
	defer cancel()
	if err := pollAutoprewarm(ctx, func() (bool, error) {
		if w.leader.pid == 0 {
			p, err := w.command(ctx, "observe", autoprewarmProcess{})
			if err != nil || p.pid == 0 {
				return false, err
			}
			w.leader = p
		}
		blocks, err := ReadAutoprewarmDump(ctx)
		if errors.Is(err, errAutoprewarmDumpAbsent) {
			return false, nil
		}
		if err != nil || ready != nil && !ready(blocks) {
			return false, err
		}
		p, err := w.command(ctx, "observe", autoprewarmProcess{})
		if err != nil {
			return false, err
		}
		if p != w.leader {
			return false, fmt.Errorf("autoprewarm publication without the owned leader: want %+v, observed %+v", w.leader, p)
		}
		return true, nil
	}); err != nil {
		t.Fatal("wait for autoprewarm publication", err)
	}
	return w.leader.pid
}

func (w *AutoprewarmWorker) cleanup(ctx context.Context) error {
	// A successful SQL start is reported after fork, before the child sets
	// its title. Even an attempted start with no returned result may have
	// launched it. Poll through a startup window rather than clearing on the
	// first miss. Only an unconfirmed attempt may finish that window idle.
	var p autoprewarmProcess
	if w.starting && w.leader.pid == 0 {
		const unconfirmedStartupWindow = time.Second
		until := time.Now().Add(unconfirmedStartupWindow)
		if err := pollAutoprewarm(ctx, func() (bool, error) {
			var err error
			p, err = w.command(ctx, "observe", autoprewarmProcess{})
			return p.pid != 0 || !w.confirmed && !time.Now().Before(until), err
		}); err != nil {
			return fmt.Errorf("wait for autoprewarm leader during cleanup (confirmed=%t): %w", w.confirmed, err)
		}
	} else {
		var err error
		p, err = w.command(ctx, "observe", autoprewarmProcess{})
		if err != nil {
			return err
		}
	}
	if p.pid == 0 {
		if w.leader.pid != 0 || w.confirmed {
			return fmt.Errorf("expected autoprewarm leader vanished before cleanup (owned %+v)", w.leader)
		}
		_, err := w.command(ctx, "clear", autoprewarmProcess{})
		return err
	}
	if !w.starting || w.leader.pid != 0 && w.leader != p {
		return fmt.Errorf("refusing to signal unowned autoprewarm process %+v (owned %+v)", p, w.leader)
	}
	if _, err := w.command(ctx, "stop", p); err != nil {
		return err
	}
	if err := pollAutoprewarm(ctx, func() (bool, error) {
		next, err := w.command(ctx, "await-exit", p)
		return next.pid == 0, err
	}); err != nil {
		return err
	}
	// The leader performs a final dump during graceful exit. Remove it only
	// after the process is gone; the command also rechecks that no successor exists.
	_, err := w.command(ctx, "clear", autoprewarmProcess{})
	return err
}

func pollAutoprewarm(ctx context.Context, observe func() (bool, error)) error {
	poll := time.NewTicker(15 * time.Millisecond)
	defer poll.Stop()
	for {
		done, err := observe()
		if done || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-poll.C:
		}
	}
}

// PostgreSQL's leader never joins pg_stat_activity. Its actual title is the
// first NUL-delimited argv field; a substring match on ps output could match
// the observation command itself. stat supplies the independent postmaster
// parent relation and start ticks, checked again immediately before SIGTERM.
const autoprewarmProcessCommand = `set -eu
 dir=$1
 action=$2
 want_pid=$3
 want_start=$4
 want_parent="$5 $6"
 postmaster() {
     IFS= read -r parent < "$dir/postmaster.pid"
     case "$parent" in ''|0|*[!0-9]*) echo 'invalid postmaster PID' >&2; return 1;; esac
     IFS= read -r stat < "/proc/$parent/stat"
     set -- ${stat##*) }
     if [ "$#" -lt 20 ] || [ "$1" = Z ]; then echo 'invalid postmaster stat' >&2; return 1; fi
     printf '%s %s\n' "$parent" "${20}"
 }
 verify_postmaster() {
     current_parent=$(postmaster)
     if [ "$current_parent" != "$want_parent" ]; then
         echo "oracle postmaster changed: want $want_parent, found $current_parent" >&2; exit 1
     fi
 }
 if [ "$action" = postmaster ]; then postmaster; exit; fi
 verify_postmaster
 parent=$5
 leader() {
     entry=$1
     if ! IFS= read -r stat 2>/dev/null < "$entry/stat"; then return 0; fi
     set -- ${stat##*) }
     if [ "$#" -lt 20 ] || [ "$2" != "$parent" ] || [ "$1" = Z ]; then return 0; fi
     start=${20}
     title=$(tr '\000' '\n' 2>/dev/null < "$entry/cmdline" | head -n 1)
     title=${title%"${title##*[! ]}"}
     if [ "$title" != 'postgres: autoprewarm leader' ]; then return 0; fi
     if ! IFS= read -r stat 2>/dev/null < "$entry/stat"; then return 0; fi
     set -- ${stat##*) }
     if [ "$#" -ge 20 ] && [ "$2" = "$parent" ] && [ "$1" != Z ] && [ "${20}" = "$start" ]; then
         printf '%s %s\n' "${entry#/proc/}" "$start"
     fi
 }
 found=
 for entry in /proc/[0-9]*; do
     current=$(leader "$entry")
     if [ -n "$current" ]; then
         if [ -n "$found" ]; then echo "multiple autoprewarm leaders: $found and $current" >&2; exit 1; fi
         found=$current
     fi
 done
 case "$action" in
 observe) printf '%s\n' "$found";;
 clear)
     if [ -n "$found" ]; then echo "refusing to clear output with active leader $found" >&2; exit 1; fi
     rm -f -- "$dir/autoprewarm.blocks";;
 stop)
     want="$want_pid $want_start"
     verify_postmaster
     if [ "$found" != "$want" ] || [ "$(leader "/proc/$want_pid")" != "$want" ]; then
         echo "owned autoprewarm leader changed: want $want, found $found" >&2; exit 1
     fi
     kill -TERM "$want_pid";;
 await-exit)
     want="$want_pid $want_start"
     if [ -n "$found" ] && [ "$found" != "$want" ]; then
         echo "unexpected autoprewarm successor $found after signaling $want" >&2; exit 1
     fi
     # Wait for postmaster reaping as well as worker shutdown (zombies have
     # neither a usable title nor a running writer).
     if IFS= read -r stat 2>/dev/null < "/proc/$want_pid/stat"; then
         set -- ${stat##*) }
         if [ "$#" -ge 20 ] && [ "${20}" = "$want_start" ]; then printf '%s\n' "$want"; fi
     fi;;
 *) exit 1;;
 esac`

func (w *AutoprewarmWorker) command(ctx context.Context, action string, p autoprewarmProcess) (autoprewarmProcess, error) {
	container := Container
	if container == nil || ContainerID != w.containerID || container.GetContainerID() != w.containerID {
		return autoprewarmProcess{}, errors.New("autoprewarm fixture container identity changed")
	}
	args := []string{"sh", "-c", autoprewarmProcessCommand, "autoprewarm-fixture", w.directory, action,
		strconv.Itoa(p.pid), strconv.FormatUint(p.start, 10), strconv.Itoa(w.postmaster.pid), strconv.FormatUint(w.postmaster.start, 10)}
	code, output, err := container.Exec(ctx, args, exec.Multiplexed())
	if err != nil {
		return autoprewarmProcess{}, fmt.Errorf("oracle autoprewarm %s: %w", action, err)
	}
	if closer, ok := output.(io.Closer); ok {
		defer closer.Close()
	}
	data, err := io.ReadAll(io.LimitReader(output, 4096))
	if err != nil || code != 0 {
		return autoprewarmProcess{}, fmt.Errorf("oracle autoprewarm %s exit=%d output=%q read error=%v", action, code, data, err)
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return autoprewarmProcess{}, nil
	}
	if (action == "postmaster" || action == "observe" || action == "await-exit") && len(fields) == 2 {
		pid, pidErr := strconv.Atoi(fields[0])
		start, startErr := strconv.ParseUint(fields[1], 10, 64)
		if pidErr == nil && pid > 0 && startErr == nil && start > 0 {
			return autoprewarmProcess{pid, start}, nil
		}
	}
	return autoprewarmProcess{}, fmt.Errorf("unexpected oracle autoprewarm %s output %q", action, data)
}
