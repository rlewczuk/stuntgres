package fixture

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"flag"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/lib/pq"
	"github.com/ngrok/sqlmw"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"os"
	"runtime"
	"strings"
	"stuntgres"
	"sync"
	"testing"
	"time"
)

const referenceImage = "postgres:18.6-bookworm@sha256:afc7e2d441324c0388fa80c3d24f733b4194a4eb7f47dd8ee2b08eb1a24a647c"

var Container *postgres.PostgresContainer
var Admin *sql.DB
var DSN, ContainerID string
var referenceMemoryDriver = stuntgres.NewDriver()
var Mode = flag.Bool("reference", false, "run migrated scenarios against real pinned PostgreSQL as well as native")
var referenceStartup sync.Once
var referenceStartupErr error
var Started bool

// StartupOption configures the package-owned oracle before its first startup.
type StartupOption func()

var trackCommitTimestamp bool

// WithCommitTimestampTracking enables tracking on the package's single oracle.
func WithCommitTimestampTracking() StartupOption {
	return func() { trackCommitTimestamp = true }
}

var logicalWAL bool

// WithLogicalWAL starts both backends with wal_level=logical.
func WithLogicalWAL() StartupOption {
	return func() { logicalWAL = true }
}

var alterSystemDisabled bool

// WithAlterSystemDisabled disables physical auto-configuration on this oracle.
// It does not change native setting defaults or logical session behavior.
func WithAlterSystemDisabled() StartupOption {
	return func() { alterSystemDisabled = true }
}

var pgStatStatements bool

// WithPgStatStatements preloads the genuine module on the package's oracle.
// Native scenarios still use their ordinary built-in provider configuration.
func WithPgStatStatements() StartupOption {
	return func() { pgStatStatements = true }
}

var passwordCheck bool

// WithPasswordCheck preloads the genuine stock passwordcheck module on the
// package's oracle. Native activation remains explicit per scenario Driver.
func WithPasswordCheck() StartupOption {
	return func() { passwordCheck = true }
}

var serialQuickMode bool

// WithSerialQuickMode disables top-level quick-mode test parallelism for a
// package whose tests mutate process-global state (for example via t.Setenv).
func WithSerialQuickMode() StartupOption {
	return func() { serialQuickMode = true }
}

// SerialQuickMode opts a single top-level test out of quick-mode parallelism
// (for example when it calls t.Chdir or t.Setenv). Call before NewScenario.
func SerialQuickMode(t *testing.T) {
	t.Helper()
	quickParallelTests.Store(t, struct{}{})
	t.Cleanup(func() { quickParallelTests.Delete(t) })
}

// QuickModeParallel opts a top-level test into bounded quick-mode parallelism
// before it spawns subtests that each call NewScenario. No-op in oracle mode,
// in subtests, or when WithSerialQuickMode / SerialQuickMode was used.
func QuickModeParallel(t *testing.T) {
	t.Helper()
	enterQuickModeParallel(t, false)
}

var quickParallelTests sync.Map
var quickModeSlotsOnce sync.Once
var quickModeSlots chan struct{}

func quickModeConcurrency() int {
	n := runtime.GOMAXPROCS(0)
	if n > 4 {
		return 4
	}
	if n < 1 {
		return 1
	}
	return n
}

func enterQuickModeParallel(t *testing.T, withPostgres bool) bool {
	t.Helper()
	if withPostgres || *Mode || serialQuickMode || strings.Contains(t.Name(), "/") {
		return false
	}
	if _, loaded := quickParallelTests.LoadOrStore(t, struct{}{}); loaded {
		return false
	}
	holdQuickModeSlot(t)
	return true
}

// holdQuickModeSlot makes the test parallel and holds a slot of the package's
// semaphore until the test's cleanups ran.
func holdQuickModeSlot(t *testing.T) {
	t.Helper()
	t.Parallel()
	quickModeSlotsOnce.Do(func() {
		quickModeSlots = make(chan struct{}, quickModeConcurrency())
	})
	quickModeSlots <- struct{}{}
	t.Cleanup(func() {
		releaseCleanups(t)
		<-quickModeSlots
		quickParallelTests.Delete(t)
	})
}

// releasedCleanupSlots exceeds the capacity of the cleanup list of every quick
// mode test (measured: at most 32). A test beyond it only keeps the cleanups past
// this number.
const releasedCleanupSlots = 64

// releaseCleanups drops what the cleanups of a finished test refer to. Call it
// from the cleanup registered first, which runs last.
//
// Package testing keeps every parallel test until the whole package ends, and the
// list of its cleanups keeps the functions that already ran. Those hold the pools
// of the test, hence its Driver and every database: gigabytes for a package with
// hundreds of tests. Cleanups registered here reuse the slots of that list.
func releaseCleanups(t *testing.T) {
	for range releasedCleanupSlots {
		t.Cleanup(func() {})
	}
}

// Oracle mode runs serially; quick mode runs top-level scenarios concurrently
// under a bounded per-package semaphore unless WithSerialQuickMode is set.

// collectorBallast is counted as live by the garbage collector, so the next
// collection starts only when the heap has grown by at least this much. Finished
// tests leave a small heap; collecting it all the time costs up to a tenth of the
// CPU of a package. The ballast is never written, so it takes no resident memory.
const collectorBallast = 128 << 20

func Main(m *testing.M, options ...StartupOption) (code int) {
	ballast := make([]byte, collectorBallast)
	defer runtime.KeepAlive(ballast)
	for _, option := range options {
		option()
	}
	defer func() {
		if err := cleanupServerBuild(); err != nil {
			fmt.Fprintf(os.Stderr, "server fixture binary cleanup: %v\n", err)
			code = 1
		}
	}()
	return runReferenceMain(m)
}

func runReferenceMain(m *testing.M) (code int) {
	code = 1
	defer func() {
		if p := recover(); p != nil {
			fmt.Fprintf(os.Stderr, "reference startup/runtime panic: %v\n", p)
			code = 1
		}
		if err := referenceReleaseResources(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
		}
	}()
	flag.Parse()
	sql.Register("stuntgres_reference_memory", sqlmw.Driver(referenceMemoryDriver, Interceptor{}))
	sql.Register("stuntgres_reference_postgres", sqlmw.Driver(&pq.Driver{}, Interceptor{}))
	if *Mode {
		if err := EnsureStarted(); err != nil {
			fmt.Fprintf(os.Stderr, "reference startup: %v\n", err)
			return
		}
	}
	code = m.Run()
	if Admin != nil && referenceStartupErr == nil {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		if _, err := Admin.ExecContext(cleanupCtx, "DROP OWNED BY postgres CASCADE; DROP ROLE postgres"); err != nil {
			fmt.Fprintf(os.Stderr, "reference native bootstrap cleanup: %v\n", err)
			code = 1
		}
	}
	return
}

type Pair struct {
	Memory, Postgres, Native *sql.DB
	// CopyPostgres is an unwrapped, genuine stream transport on the same oracle.
	// Ordinary SQL middleware and pq coverage continue to use Postgres.
	CopyPostgres                 *sql.DB
	MemoryRecord, PostgresRecord *Recorder
	Ctx                          context.Context
	NativeConnector              *stuntgres.Connector
	NativeDSN                    string
}

func NewPair(t *testing.T) *Pair {
	t.Helper()
	return NewFixture(t, true, false)
}

func NewFixture(t *testing.T, withPostgres, nativeRaw bool) *Pair {
	t.Helper()
	return newFixture(t, withPostgres, nativeRaw, nil)
}

// Liveness bounds a fixture wait for an outcome that must eventually happen:
// an observer condition, a worker join or an operation that should complete.
// It is a hang guard sized for a loaded machine; waits return as soon as the
// outcome occurs, so it never slows a passing test.
const Liveness = 30 * time.Second

// ScenarioBudget bounds one scenario's context. It is a hang and runaway guard
// sized for an oversubscribed machine (parallel suites), not a performance
// target; scenarios never refresh or extend it.
const ScenarioBudget = 180 * time.Second

func newFixture(t *testing.T, withPostgres, nativeRaw bool, configure func(*stuntgres.Driver) error) *Pair {
	t.Helper()
	enterQuickModeParallel(t, withPostgres)
	if withPostgres {
		if err := EnsureStarted(); err != nil {
			t.Fatalf("reference startup: %v", err)
		}
		if Container.GetContainerID() != ContainerID {
			t.Fatal("reference container identity changed")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), ScenarioBudget)
	t.Cleanup(cancel)
	reset := func() {
		if !withPostgres {
			return
		}
		resetCtx, resetCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer resetCancel()
		// Serialized fixtures return every borrowed admin handle before reset.
		// Rollback and DISCARD must be separate executions: DISCARD ALL cannot
		// run inside a transaction block, including an aborted replay.
		conn, err := Admin.Conn(resetCtx)
		if err != nil {
			t.Errorf("reference reset connection: %v", err)
			return
		}
		defer func() {
			if err := conn.Close(); err != nil {
				t.Errorf("reference reset connection close: %v", err)
			}
		}()
		for _, query := range []string{"ROLLBACK", "DISCARD ALL", "DROP SCHEMA public CASCADE; CREATE SCHEMA public;"} {
			if _, err := conn.ExecContext(resetCtx, query); err != nil {
				t.Errorf("reference schema reset %s: %v", query, err)
				return
			}
		}
	}
	reset()
	if t.Failed() {
		t.FailNow()
	}
	p := &Pair{Ctx: ctx, MemoryRecord: &Recorder{}, PostgresRecord: &Recorder{}}
	if nativeRaw {
		p.MemoryRecord.RawBackend = RawNative
		p.PostgresRecord.RawBackend = RawPostgres
	}
	t.Cleanup(func() {
		for _, db := range []*sql.DB{p.CopyPostgres, p.Memory, p.Postgres, p.Native} {
			if db != nil {
				if err := db.Close(); err != nil {
					t.Errorf("case close: %v", err)
				}
			}
		}
		reset()
	})
	nativeDriver := stuntgres.NewDriverWithConfig(stuntgres.DriverConfig{TrackCommitTimestamp: trackCommitTimestamp, LogicalWAL: logicalWAL})
	if configure != nil {
		if err := configure(nativeDriver); err != nil {
			t.Fatal(err)
		}
	}
	p.NativeDSN = "reference/" + t.Name()
	connector, err := nativeDriver.OpenConnector(p.NativeDSN)
	if err != nil {
		t.Fatal(err)
	}
	p.NativeConnector = connector.(*stuntgres.Connector)
	p.Native = sql.OpenDB(connector)
	wrapped := sqlmw.Driver(NoticeReferenceDriver{connector}, Interceptor{})
	configured, err := wrapped.(driver.DriverContext).OpenConnector("")
	if err != nil {
		t.Fatal(err)
	}
	p.Memory = sql.OpenDB(configured)
	if withPostgres {
		p.Postgres, err = sql.Open("stuntgres_reference_postgres", DSN)
		if err != nil {
			t.Fatal(err)
		}
		config, configErr := pgx.ParseConfig(DSN)
		if configErr != nil {
			t.Fatal(configErr)
		}
		p.CopyPostgres = sql.OpenDB(stdlib.GetConnector(*config))
	}
	for _, db := range []*sql.DB{p.Memory, p.Postgres, p.Native} {
		if db != nil {
			if err := db.PingContext(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	return p
}
