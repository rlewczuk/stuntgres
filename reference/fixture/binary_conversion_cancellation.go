package fixture

import (
	"bytes"
	"context"
	"database/sql"
	"runtime"
	"strings"
	"stuntgres"
	"sync"
	"testing"
	"time"
)

// Observe real provider/server admission before cancellation. Admission has a
// deadline and cleanup has a bounded worker join on every exit, before the
// caller closes its held statements or physical connection.
func BinaryConversionActiveCancel(t *testing.T, p *Pair, b Backend, c *sql.Conn, query string, class stuntgres.WorkClass, operation func(context.Context) RelationOutcome) {
	t.Helper()
	binaryConversionActiveCancel(t, p, b, c, query, class, "", operation)
}

// BinaryConversionActiveCancelWithContext retains the same native work-credit
// admission and joined cleanup, and requires exact PostgreSQL error provenance.
func BinaryConversionActiveCancelWithContext(t *testing.T, p *Pair, b Backend, c *sql.Conn, query string, class stuntgres.WorkClass, postgresContext string, operation func(context.Context) RelationOutcome) {
	t.Helper()
	binaryConversionActiveCancel(t, p, b, c, query, class, postgresContext, operation)
}

func binaryConversionActiveCancel(t *testing.T, p *Pair, b Backend, c *sql.Conn, query string, class stuntgres.WorkClass, postgresContext string, operation func(context.Context) RelationOutcome) {
	t.Helper()
	if b.PG {
		activeProviderCancel(t, p, b, c, query, "", "", postgresContext, nil, operation)
		return
	}
	// The admission observation waits on a loaded host, so it uses the
	// loaded-machine scenario budget rather than Liveness. The context stays
	// rooted in p.Ctx, and every exit still cancels and joins the worker.
	ctx, cancel := context.WithTimeout(p.Ctx, ScenarioBudget)
	defer cancel()
	entered := make(chan struct{}, 1)
	ctx = stuntgres.WithWorkAdmission(ctx, func(effective context.Context, actual stuntgres.WorkClass) error {
		if actual != class {
			return nil
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		<-effective.Done()
		return effective.Err()
	})
	done := make(chan RelationOutcome, 1)
	joined := false
	defer func() {
		cancel()
		if !joined {
			outcome := LockResult(t, done)
			if outcome.Rows != nil {
				outcome.Rows.Close()
			}
		}
	}()
	go func() {
		defer TrackNativeWorker(t)()
		done <- operation(ctx)
	}()
	select {
	case <-entered:
	case outcome := <-done:
		joined = true
		if outcome.Rows != nil {
			outcome.Rows.Close()
		}
		t.Fatal("conversion completed before work admission", query, outcome.Err)
	case <-ctx.Done():
		t.Fatal("conversion work admission deadline", query, ctx.Err())
	}
	cancel()
	outcome := LockResult(t, done)
	joined = true
	if outcome.Rows != nil {
		outcome.Rows.Close()
		t.Fatal("active canceled conversion published cursor")
	}
	if outcome.Result != nil {
		t.Fatal("active canceled conversion published result")
	}
	LexicalOrdinary(t, outcome.Err, context.Canceled)
}

// BinaryConversionActiveCancelAfter additionally observes caller-defined progress
// after provider/server admission and before cancellation, under the same bounded
// context and worker cleanup. The callback must not use the busy connection.
func BinaryConversionActiveCancelAfter(t *testing.T, p *Pair, b Backend, c *sql.Conn, query, provider string, admitted func(context.Context), operation func(context.Context) RelationOutcome) {
	t.Helper()
	activeProviderCancel(t, p, b, c, query, provider, "", "", admitted, operation)
}

// SleepActiveCancel observes a real wait, rather than a precancelled request.
func SleepActiveCancel(t *testing.T, p *Pair, b Backend, c *sql.Conn, query string, admitted func(context.Context), operation func(context.Context) RelationOutcome) {
	t.Helper()
	activeProviderCancel(t, p, b, c, query, "datetimeSleepWaitRemaining", "PgSleep", "", admitted, operation)
}

// SleepActiveCancelWithContext preserves the same admission and joined cleanup,
// while checking a caller's independently observed PostgreSQL error provenance.
func SleepActiveCancelWithContext(t *testing.T, p *Pair, b Backend, c *sql.Conn, query, postgresContext string, admitted func(context.Context), operation func(context.Context) RelationOutcome) {
	t.Helper()
	activeProviderCancel(t, p, b, c, query, "datetimeSleepWaitRemaining", "PgSleep", postgresContext, admitted, operation)
}

func activeProviderCancel(t *testing.T, p *Pair, b Backend, c *sql.Conn, query, provider, waitEvent, postgresContext string, admitted func(context.Context), operation func(context.Context) RelationOutcome) {
	t.Helper()
	// The admission observation waits on a loaded host, so it uses the
	// loaded-machine scenario budget rather than Liveness. The operation and
	// observation still cancel and join on every exit.
	ctx, cancel := context.WithTimeout(p.Ctx, ScenarioBudget)
	defer cancel()
	pid := 0
	if b.PG {
		pid = LockPID(t, ctx, c)
	}
	done := make(chan RelationOutcome, 1)
	joined := false
	defer func() {
		cancel()
		if !joined {
			outcome := LockResult(t, done)
			if outcome.Rows != nil {
				outcome.Rows.Close()
			}
		}
	}()
	go func() {
		defer TrackNativeWorker(t)()
		done <- operation(ctx)
	}()
	// GoroutineProfile truncates to 32 PCs. Real SQL executor decomposition can
	// place the launcher below that frontier; retain both exact frame predicates
	// with complete live stacks rather than admitting a different worker.
	var stacks, providerSymbol, workerSymbol []byte
	if !b.PG {
		stacks = make([]byte, 64<<10)
		providerSymbol, workerSymbol = []byte(provider), []byte("activeProviderCancel")
	}
	var poll *time.Timer
	defer func() {
		if poll != nil {
			poll.Stop()
		}
	}()
	observed := false
	for !observed && ctx.Err() == nil {
		select {
		case outcome := <-done:
			joined = true
			if outcome.Rows != nil {
				outcome.Rows.Close()
			}
			t.Fatal("conversion completed before active admission", query, outcome.Err)
		default:
		}
		if b.PG {
			if err := Admin.QueryRowContext(ctx, "SELECT COALESCE((SELECT state='active' AND query=$2 AND ($3='' OR wait_event=$3) FROM pg_stat_activity WHERE pid=$1),false)", pid, query, waitEvent).Scan(&observed); err != nil {
				t.Fatal("conversion admission", err)
			}
		} else {
			observed, stacks = nativeOperationStackForTest(t, stacks, providerSymbol, workerSymbol)
			if !observed {
				// Stack(all=true) stops the world. Wait after each unsuccessful
				// complete sample so observation cannot monopolize worker progress.
				// Start the delay here, not on a ticker with accumulated ticks.
				if poll == nil {
					poll = time.NewTimer(time.Millisecond)
				} else {
					poll.Reset(time.Millisecond)
				}
				select {
				case <-ctx.Done():
				case outcome := <-done:
					joined = true
					if outcome.Rows != nil {
						outcome.Rows.Close()
					}
					t.Fatal("conversion completed before active admission", query, outcome.Err)
				case <-poll.C:
				}
			}
		}
	}
	if !observed {
		t.Fatal("conversion admission deadline", query, ctx.Err())
	}
	if admitted != nil {
		admitted(ctx)
	}
	if b.PG {
		var signaled bool
		if err := Admin.QueryRowContext(ctx, "SELECT pg_cancel_backend($1)", pid).Scan(&signaled); err != nil || !signaled {
			t.Fatal("conversion backend cancellation", signaled, err)
		}
	} else {
		cancel()
	}
	outcome := LockResult(t, done)
	joined = true
	if outcome.Rows != nil {
		outcome.Rows.Close()
		t.Fatal("active canceled conversion published cursor")
	}
	if outcome.Result != nil {
		t.Fatal("active canceled conversion published result")
	}
	if b.PG {
		AssertDiagnostic(t, outcome.Err, &Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "57014", Message: "canceling statement due to user request", Context: postgresContext})
	} else {
		LexicalOrdinary(t, outcome.Err, context.Canceled)
	}
}

var (
	nativeWorkersMu sync.Mutex
	nativeWorkers   = map[string]map[string]int{}
)

func rootTestName(name string) string {
	if i := strings.IndexByte(name, '/'); i >= 0 {
		return name[:i]
	}
	return name
}

func currentGoroutinePrefix() string {
	var own [64]byte
	n := runtime.Stack(own[:], false)
	fields := strings.Fields(string(own[:n]))
	if len(fields) < 2 {
		return ""
	}
	return fields[0] + " " + fields[1] + " "
}

// TrackNativeWorker registers the calling goroutine as owned by t's top-level
// test so stack-based native admission helpers only match workers belonging to
// the same test when quick-mode tests run concurrently.
func TrackNativeWorker(t *testing.T) func() {
	root := rootTestName(t.Name())
	prefix := currentGoroutinePrefix()
	if prefix == "" {
		return func() {}
	}
	nativeWorkersMu.Lock()
	set := nativeWorkers[root]
	if set == nil {
		set = map[string]int{}
		nativeWorkers[root] = set
	}
	set[prefix]++
	nativeWorkersMu.Unlock()
	return func() {
		nativeWorkersMu.Lock()
		if set := nativeWorkers[root]; set != nil {
			if set[prefix] <= 1 {
				delete(set, prefix)
			} else {
				set[prefix]--
			}
			if len(set) == 0 {
				delete(nativeWorkers, root)
			}
		}
		nativeWorkersMu.Unlock()
	}
}

func trackedWorkerPrefixes(t *testing.T) [][]byte {
	root := rootTestName(t.Name())
	nativeWorkersMu.Lock()
	defer nativeWorkersMu.Unlock()
	set := nativeWorkers[root]
	if len(set) == 0 {
		return nil
	}
	prefixes := make([][]byte, 0, len(set))
	for p := range set {
		prefixes = append(prefixes, []byte(p))
	}
	return prefixes
}

// NativeOperationStackForTest matches live frames from a worker goroutine
// registered to t's top-level test, preventing cross-test matches under
// quick-mode parallelism.
func NativeOperationStackForTest(t *testing.T, stacks []byte, symbols ...[]byte) (bool, []byte) {
	return nativeOperationStackForTest(t, stacks, symbols...)
}

// nativeOperationStackForTest matches live frames from a worker goroutine
// registered to t's top-level test, preventing cross-test matches under
// quick-mode parallelism.
func nativeOperationStackForTest(t *testing.T, stacks []byte, symbols ...[]byte) (bool, []byte) {
	prefixes := trackedWorkerPrefixes(t)
	if len(prefixes) == 0 {
		return false, stacks[:0]
	}
	return nativeOperationStackFiltered(stacks, prefixes, symbols...)
}

// nativeOperationStack matches only live frames from one complete goroutine,
// never creation metadata or frames belonging to an unrelated worker.
func nativeOperationStack(stacks []byte, symbols ...[]byte) (bool, []byte) {
	return nativeOperationStackFiltered(stacks, nil, symbols...)
}

func nativeOperationStackFiltered(stacks []byte, prefixes [][]byte, symbols ...[]byte) (bool, []byte) {
	stacks = stacks[:cap(stacks)]
	n := runtime.Stack(stacks, true)
	for n == len(stacks) {
		stacks = make([]byte, len(stacks)*2)
		n = runtime.Stack(stacks, true)
	}
	remaining := stacks[:n]
	for len(remaining) != 0 {
		end := bytes.Index(remaining, []byte("\n\n"))
		if end < 0 {
			end = len(remaining)
		}
		frames := remaining[:end]
		if len(prefixes) != 0 {
			owned := false
			for _, prefix := range prefixes {
				if bytes.HasPrefix(frames, prefix) {
					owned = true
					break
				}
			}
			if !owned {
				if end == len(remaining) {
					break
				}
				remaining = remaining[end+2:]
				continue
			}
		}
		if created := bytes.Index(frames, []byte("\ncreated by ")); created >= 0 {
			frames = frames[:created]
		}
		matches := true
		for _, symbol := range symbols {
			if !bytes.Contains(frames, symbol) {
				matches = false
				break
			}
		}
		if matches {
			return true, stacks[:n]
		}
		if end == len(remaining) {
			break
		}
		remaining = remaining[end+2:]
	}
	return false, stacks[:n]
}

// NativeUpdateRowWait proves the actual LockOperation worker is parked in the
// mutation's row-request wait before its holder commits. The unified lock owner
// names this parked frame relationRequest.wait, including row resources.
func NativeUpdateRowWait(t *testing.T, ctx context.Context, completed <-chan struct{}) {
	t.Helper()
	nativeOperationRowWait(t, ctx, completed, "(*StatementScope).acquireUpdateRowMode", "fixture.LockOperation.func")
}

// NativeDeleteRowWait observes the actual LockOperation delete worker parked on
// a row request before its holder releases the conflicting transaction.
func NativeDeleteRowWait(t *testing.T, ctx context.Context, completed <-chan struct{}) {
	t.Helper()
	nativeOperationRowWait(t, ctx, completed, "(*StatementScope).acquireRow", "fixture.LockOperation.func")
}

// NativeForeignKeyRowWait observes an RI check waiting on its physical row,
// not the initiating statement's independent target acquisition.
func NativeForeignKeyRowWait(t *testing.T, ctx context.Context, completed <-chan struct{}) {
	t.Helper()
	nativeOperationRowWait(t, ctx, completed, "(*StatementScope).ForeignKeyGrant", "fixture.LockOperation.func")
}

// NativeUniqueKeyWait observes the LockOperation worker itself parked in the
// unique-key claim, not another request or a previously completed timeout probe.
func NativeUniqueKeyWait(t *testing.T, ctx context.Context, completed <-chan struct{}) {
	t.Helper()
	nativeOperationRowWait(t, ctx, completed, "(*statementHost).ClaimUniqueKey", "fixture.LockOperation.func")
}

// nativeOperationRowWait waits until the real worker stack reaches the row
// request frame, bounded by the loaded-machine scenario budget rooted in the
// caller context; it returns as soon as the frame is observed.
func nativeOperationRowWait(t *testing.T, ctx context.Context, completed <-chan struct{}, owner, worker string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, ScenarioBudget)
	defer cancel()
	stacks := make([]byte, 64<<10)
	symbols := [][]byte{[]byte("(*relationRequest).wait"), []byte(owner), []byte(worker)}
	var poll *time.Timer
	defer func() {
		if poll != nil {
			poll.Stop()
		}
	}()
	for {
		select {
		case <-completed:
			t.Fatal("native mutation completed before row-wait admission")
		case <-ctx.Done():
			t.Fatalf("native mutation row-wait admission: %v\n%s", ctx.Err(), stacks)
		default:
		}
		var observed bool
		observed, stacks = nativeOperationStackForTest(t, stacks, symbols...)
		if observed {
			return
		}
		// Preserve the existing observer's scheduling courtesy after a
		// stop-the-world sample; elapsed time never establishes admission.
		if poll == nil {
			poll = time.NewTimer(time.Millisecond)
		} else {
			poll.Reset(time.Millisecond)
		}
		select {
		case <-completed:
			t.Fatal("native mutation completed before row-wait admission")
		case <-ctx.Done():
			t.Fatalf("native mutation row-wait admission: %v\n%s", ctx.Err(), stacks)
		case <-poll.C:
		}
	}
}
