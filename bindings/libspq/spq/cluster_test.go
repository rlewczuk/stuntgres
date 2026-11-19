package spq

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
)

func clusterTestName(t *testing.T) string {
	t.Helper()
	name := "t-" + t.Name() + ":5432"
	t.Cleanup(func() {
		if err := dropCluster(name); err != nil {
			t.Error(err)
		}
	})
	return name
}

func clusterTestGet(t *testing.T, name string) *cluster {
	t.Helper()
	cl, err := clusterFor(name)
	if err != nil || cl == nil {
		t.Fatalf("clusterFor(%q) = %p, %v", name, cl, err)
	}
	return cl
}

func clusterTestKnown(t *testing.T, cl *cluster) {
	t.Helper()
	for _, name := range []string{"application_name", "client_encoding", "search_path"} {
		if _, ok := cl.known[name]; !ok {
			t.Errorf("missing known setting %q", name)
		}
	}
}

func clusterTestEnd(t *testing.T, s *session.Session) {
	t.Helper()
	if s == nil {
		return
	}
	s.RequestEnd(session.CleanClose)
	if err := s.WaitEnd(context.Background()); err != nil {
		t.Error(err)
	}
}

func clusterTestDiagnostic(t *testing.T, err error, severity, code, message string) {
	t.Helper()
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) {
		t.Fatalf("expected SQL diagnostic, got %v", err)
	}
	if diagnostic.Severity != severity || diagnostic.Code != code || diagnostic.Message != message {
		t.Errorf("diagnostic = %#v; want %s/%s/%q", diagnostic, severity, code, message)
	}
}

type clusterTestResult struct {
	cl  *cluster
	err error
}

// Completion is also deferred by each caller, before any waiter starts.
func clusterTestPending(t *testing.T, name string) func(*cluster, error) {
	t.Helper()
	p := &clusterInit{done: make(chan struct{})}
	registry.mu.Lock()
	delete(registry.clusters, name)
	if registry.initializing == nil {
		registry.initializing = make(map[string]*clusterInit)
	}
	registry.initializing[name] = p
	registry.mu.Unlock()
	return func(cl *cluster, err error) {
		registry.mu.Lock()
		defer registry.mu.Unlock()
		select {
		case <-p.done:
			return
		default:
		}
		p.cl, p.err = cl, err
		if cl != nil {
			if registry.clusters == nil {
				registry.clusters = make(map[string]*cluster)
			}
			registry.clusters[name] = cl
		}
		delete(registry.initializing, name)
		close(p.done)
	}
}

func clusterTestBlocked(t *testing.T, frame string, count int, results <-chan clusterTestResult) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	buf := make([]byte, 64<<10)
	for {
		select {
		case result := <-results:
			t.Fatalf("waiter returned before completion: %+v", result)
		default:
		}
		n := runtime.Stack(buf, true)
		if n == len(buf) {
			buf = make([]byte, len(buf)*2)
			continue
		}
		blocked := 0
		for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
			header, _, _ := strings.Cut(stack, "\n")
			if strings.Contains(header, "[chan receive]") && strings.Contains(stack, "\nstuntgres/bindings/libspq/spq."+frame+"(") {
				blocked++
			}
		}
		if blocked >= count {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("did not find %d blocked %s callers\n%s", count, frame, buf[:n])
		}
		runtime.Gosched()
	}
}

func TestSPQClusterCreate(t *testing.T) {
	name := clusterTestName(t)
	cl := clusterTestGet(t, name)
	if cl.name != name || cl.engine == nil || cl.nextID != 1 || cl.open != 0 {
		t.Fatalf("initial cluster = %+v", cl)
	}
	clusterTestKnown(t, cl)
	if again := clusterTestGet(t, name); again != cl || again.open != 0 {
		t.Fatal("cluster was not reused without attaching")
	}
	t.Run("concurrent_publication", func(t *testing.T) {
		name := clusterTestName(t)
		results := make(chan clusterTestResult, 16)
		start := make(chan struct{})
		var wg sync.WaitGroup
		defer wg.Wait()
		for range 16 {
			wg.Add(1)
			go func() { defer wg.Done(); <-start; cl, err := clusterFor(name); results <- clusterTestResult{cl, err} }()
		}
		close(start)
		var first *cluster
		for range 16 {
			r := <-results
			if r.err != nil || r.cl == nil {
				t.Errorf("creation = %p, %v", r.cl, r.err)
				continue
			}
			if first == nil {
				first = r.cl
			}
			if r.cl != first {
				t.Error("different cluster published")
			}
			clusterTestKnown(t, r.cl)
		}
	})
	for _, failure := range []bool{false, true} {
		label := "pending_publication"
		if failure {
			label = "pending_failure"
		}
		t.Run(label, func(t *testing.T) {
			name := clusterTestName(t)
			var completed *cluster
			if !failure {
				completed = clusterTestGet(t, name)
			}
			finish := clusterTestPending(t, name)
			results := make(chan clusterTestResult, 2)
			var wg sync.WaitGroup
			defer func() { finish(nil, errors.New("test aborted")); wg.Wait() }()
			n := 1
			if failure {
				n = 2
			}
			for range n {
				wg.Add(1)
				go func() { defer wg.Done(); cl, err := clusterFor(name); results <- clusterTestResult{cl, err} }()
			}
			clusterTestBlocked(t, "clusterFor", n, results)
			clusterTestGet(t, clusterTestNameFor(t, "unrelated"))
			registry.mu.Lock()
			_, published := registry.clusters[name]
			registry.mu.Unlock()
			if published {
				t.Fatal("pending cluster published early")
			}
			var sentinel error
			if failure {
				sentinel = errors.New("initialization failed")
			}
			finish(completed, sentinel)
			for range n {
				r := <-results
				if r.cl != completed || r.err != sentinel {
					t.Errorf("completion = %p, %v; want %p, %v", r.cl, r.err, completed, sentinel)
				}
				if r.cl != nil {
					clusterTestKnown(t, r.cl)
				}
			}
			registry.mu.Lock()
			_, pending := registry.initializing[name]
			_, published = registry.clusters[name]
			registry.mu.Unlock()
			if pending || (failure && published) {
				t.Fatal("failed initialization retained registry state")
			}
			if failure {
				clusterTestGet(t, name)
			}
		})
	}
}

func clusterTestNameFor(t *testing.T, suffix string) string {
	t.Helper()
	name := "t-" + t.Name() + "-" + suffix + ":5432"
	t.Cleanup(func() {
		if err := dropCluster(name); err != nil {
			t.Error(err)
		}
	})
	return name
}

func TestSPQClusterAdmit(t *testing.T) {
	name := clusterTestName(t)
	cl := clusterTestGet(t, name)
	ctx := context.Background()
	admit := func(t *testing.T, user, database string, defaults map[string]string) (*session.Session, ids.SessionID, error) {
		t.Helper()
		s, id, _, err := cl.admit(ctx, user, database, defaults)
		if s != nil {
			t.Cleanup(func() { clusterTestEnd(t, s) })
		}
		return s, id, err
	}
	t.Run("create_and_reuse", func(t *testing.T) {
		a, aid, err := admit(t, "alice", "app", nil)
		if err != nil || a == nil {
			t.Fatalf("first admit: %v", err)
		}
		b, bid, err := admit(t, "alice", "app", nil)
		if err != nil || b == nil {
			t.Fatalf("second admit: %v", err)
		}
		if a.DatabaseName != "app" || b.DatabaseName != "app" || aid < 2 || bid < 2 || aid == bid || !a.IsLive() || !b.IsLive() {
			t.Error("admissions not distinct live app sessions")
		}
		role, ok := cl.engine.Roles().Lookup("alice")
		if !ok || !role.Login || !role.Superuser {
			t.Errorf("alice role = %+v, %v", role, ok)
		}
	})
	if clusterTestGet(t, name) != cl || cl.open != 0 {
		t.Error("admit attached or removed cluster")
	}
	t.Run("quoted_names", func(t *testing.T) {
		s, _, err := admit(t, `we ird"x`, "My DB", nil)
		if err != nil || s == nil {
			t.Fatalf("quoted admit: %v", err)
		}
		if s.DatabaseName != "My DB" {
			t.Errorf("database = %q", s.DatabaseName)
		}
		if role, ok := cl.engine.Roles().Lookup(`we ird"x`); !ok || role.Name != `we ird"x` {
			t.Errorf("quoted role = %+v, %v", role, ok)
		}
	})
	t.Run("nologin", func(t *testing.T) {
		if err := cl.bootstrap(ctx, "CREATE ROLE nologin_role"); err != nil {
			t.Fatal(err)
		}
		s, _, err := admit(t, "nologin_role", "app", nil)
		clusterTestDiagnostic(t, err, "FATAL", "28000", `role "nologin_role" is not permitted to log in`)
		if s != nil && s.IsLive() {
			t.Error("NOLOGIN session is live")
		}
		role, ok := cl.engine.Roles().Lookup("nologin_role")
		if !ok || role.Login || role.Superuser {
			t.Errorf("NOLOGIN role altered: %+v", role)
		}
	})
	t.Run("defaults", func(t *testing.T) {
		s, _, err := admit(t, "alice", "app", map[string]string{"application_name": "t"})
		if err != nil || s == nil {
			t.Fatalf("defaults admit: %v", err)
		}
		if value, ok := s.Setting("application_name"); !ok || value != "t" {
			t.Errorf("application_name = %q, %v", value, ok)
		}
		bad, _, err := admit(t, "alice", "app", map[string]string{"not_a_real_setting": "x"})
		clusterTestDiagnostic(t, err, "FATAL", "42704", `unrecognized configuration parameter "not_a_real_setting"`)
		if bad != nil && bad.IsLive() {
			t.Error("unknown default session is live")
		}
	})
	t.Run("bootstrap_errors", func(t *testing.T) {
		clusterTestDiagnostic(t, cl.bootstrap(ctx, "CREATE ROLE alice LOGIN SUPERUSER"), "ERROR", "42710", `role "alice" already exists`)
		if err := cl.bootstrap(ctx, "CREATE ROLE after_role_error LOGIN"); err != nil {
			t.Fatal(err)
		}
		clusterTestDiagnostic(t, cl.bootstrap(ctx, "CREATE DATABASE app"), "ERROR", "42P04", `database "app" already exists`)
		if err := cl.bootstrap(ctx, "CREATE ROLE after_database_error LOGIN"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("recorder_ownership", func(t *testing.T) {
		r := &clusterRecorder{}
		body := []byte("borrowed")
		if err := r.Send('N', body); err != nil {
			t.Fatal(err)
		}
		body[0] = 'X'
		if len(r.messages) != 1 {
			t.Fatalf("recorded %d messages", len(r.messages))
		}
		if r.messages[0].tag != 'N' || !bytes.Equal(r.messages[0].body, []byte("borrowed")) {
			t.Error("recorder retained borrowed body")
		}
		if err := r.Flush(); err != nil {
			t.Error(err)
		}
		if err := r.BeginFatal(); err != nil {
			t.Error(err)
		}
		if r.Messages() != nil || r.Ended() != nil {
			t.Error("recorder created channels")
		}
		r.Release(pgsession.Message{Tag: 'Q', Body: []byte("x")})
	})
}

func TestSPQClusterAdmitRace(t *testing.T) {
	cl := clusterTestGet(t, clusterTestName(t))
	type result struct {
		s   *session.Session
		id  ids.SessionID
		err error
	}
	results := make(chan result, 16)
	start := make(chan struct{})
	var wg sync.WaitGroup
	var sessions []*session.Session
	defer func() {
		wg.Wait()
		for len(results) > 0 {
			r := <-results
			if r.s != nil {
				sessions = append(sessions, r.s)
			}
		}
		for _, s := range sessions {
			clusterTestEnd(t, s)
		}
	}()
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			s, id, _, err := cl.admit(context.Background(), "race_user", "race_db", nil)
			results <- result{s, id, err}
		}()
	}
	close(start)
	seen := make(map[ids.SessionID]bool)
	for range 16 {
		r := <-results
		if r.s != nil {
			sessions = append(sessions, r.s)
		}
		if r.err != nil || r.s == nil {
			t.Errorf("admit = %p, %v", r.s, r.err)
			continue
		}
		if r.s.DatabaseName != "race_db" || !r.s.IsLive() || r.id < 2 || seen[r.id] {
			t.Errorf("invalid racing admission: id=%v database=%q live=%v", r.id, r.s.DatabaseName, r.s.IsLive())
		}
		seen[r.id] = true
	}
	if len(seen) != 16 {
		t.Errorf("distinct successful IDs = %d", len(seen))
	}
	if cl.open != 0 {
		t.Error("admit automatically attached")
	}
}

func TestSPQClusterSessionIDs(t *testing.T) {
	cl := clusterTestGet(t, clusterTestName(t))
	for _, want := range []ids.SessionID{2, 3} {
		if got, err := cl.newSessionID(); got != want || err != nil {
			t.Errorf("ID = %v, %v; want %v", got, err, want)
		}
	}
	cl.mu.Lock()
	cl.nextID = math.MaxInt32 - 1
	cl.mu.Unlock()
	if got, err := cl.newSessionID(); got != math.MaxInt32 || err != nil {
		t.Errorf("last ID = %v, %v", got, err)
	}
	for range 2 {
		if _, err := cl.newSessionID(); err == nil || err.Error() != "backend identity exhausted" {
			t.Errorf("exhaustion = %v", err)
		}
		cl.mu.Lock()
		cl.nextID = math.MaxInt32
		cl.mu.Unlock()
	}
}

func TestSPQClusterDrop(t *testing.T) {
	name := clusterTestName(t)
	if err := dropCluster(name); err != nil {
		t.Fatal(err)
	}
	cl := clusterTestGet(t, name)
	cl.attach()
	defer func() {
		cl.mu.Lock()
		open := cl.open
		cl.mu.Unlock()
		if open != 0 {
			cl.detach()
		}
	}()
	if cl.open != 1 {
		t.Errorf("open = %d", cl.open)
	}
	want := fmt.Sprintf("cluster \"%s\" has 1 open connections", name)
	if err := dropCluster(name); err == nil || err.Error() != want {
		t.Errorf("attached drop = %v; want %q", err, want)
	}
	if clusterTestGet(t, name) != cl {
		t.Error("refused drop removed cluster")
	}
	cl.detach()
	if cl.open != 0 {
		t.Errorf("detached open = %d", cl.open)
	}
	if err := dropCluster(name); err != nil {
		t.Fatal(err)
	}
	if next := clusterTestGet(t, name); next == cl {
		t.Error("drop did not recreate cluster")
	}
	if err := dropCluster(name); err != nil {
		t.Fatal(err)
	}
	t.Run("pending_drop", func(t *testing.T) {
		for _, mode := range []string{"empty", "attached", "failed"} {
			t.Run(mode, func(t *testing.T) {
				name := clusterTestName(t)
				var completed *cluster
				if mode != "failed" {
					completed = clusterTestGet(t, name)
				}
				if mode == "attached" {
					completed.attach()
				}
				finish := clusterTestPending(t, name)
				results := make(chan clusterTestResult, 1)
				var wg sync.WaitGroup
				defer func() {
					finish(nil, errors.New("test aborted"))
					wg.Wait()
					if completed != nil {
						completed.mu.Lock()
						open := completed.open
						completed.mu.Unlock()
						if open != 0 {
							completed.detach()
						}
					}
				}()
				wg.Add(1)
				go func() { defer wg.Done(); results <- clusterTestResult{err: dropCluster(name)} }()
				clusterTestBlocked(t, "dropCluster", 1, results)
				clusterTestGet(t, clusterTestNameFor(t, "unrelated"))
				var initErr error
				if mode == "failed" {
					initErr = errors.New("initialization failed")
				}
				finish(completed, initErr)
				r := <-results
				registry.mu.Lock()
				retained := registry.clusters[name]
				registry.mu.Unlock()
				if mode == "attached" {
					want := fmt.Sprintf("cluster \"%s\" has 1 open connections", name)
					if r.err == nil || r.err.Error() != want || retained != completed {
						t.Errorf("pending attached drop = %v, %p", r.err, retained)
					}
					completed.detach()
					if err := dropCluster(name); err != nil {
						t.Error(err)
					}
				} else if r.err != nil || retained != nil {
					t.Errorf("pending drop = %v, retained %p", r.err, retained)
				}
			})
		}
	})
	t.Run("collected", func(t *testing.T) {
		warm := make(chan struct{})
		func() {
			p := new([1024]byte)
			runtime.AddCleanup(p, func(ch chan struct{}) { close(ch) }, warm)
			runtime.KeepAlive(p)
		}()
		clusterTestCollected(t, warm)
		baseline := runtime.NumGoroutine()
		collected := make(chan struct{})
		name := clusterTestName(t)
		func() {
			cl := clusterTestGet(t, name)
			runtime.AddCleanup(cl.engine, func(ch chan struct{}) { close(ch) }, collected)
			s, _, _, err := cl.admit(context.Background(), "gc_user", "gc_db", nil)
			defer func() { clusterTestEnd(t, s) }()
			if err != nil || s == nil {
				t.Fatalf("GC admit: %v", err)
			}
			clusterTestEnd(t, s)
			s = nil
			cl.attach()
			func() {
				defer cl.detach()
				want := fmt.Sprintf("cluster \"%s\" has 1 open connections", name)
				if err := dropCluster(name); err == nil || err.Error() != want {
					t.Errorf("GC attached drop = %v", err)
				}
			}()
			if err := dropCluster(name); err != nil {
				t.Fatal(err)
			}
			next := clusterTestGet(t, name)
			if next == cl {
				t.Error("GC recreation reused cluster")
			}
			if err := dropCluster(name); err != nil {
				t.Fatal(err)
			}
		}()
		clusterTestCollected(t, collected)
		deadline := time.Now().Add(10 * time.Second)
		for runtime.NumGoroutine() != baseline && time.Now().Before(deadline) {
			runtime.Gosched()
		}
		if got := runtime.NumGoroutine(); got != baseline {
			t.Errorf("goroutines = %d; baseline %d", got, baseline)
		}
	})
}

func clusterTestCollected(t *testing.T, done <-chan struct{}) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		runtime.GC()
		select {
		case <-done:
			return
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("cleanup not observed within ten seconds")
		}
		runtime.Gosched()
	}
}
