package control

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// driverRun is a synthetic run: it records every host call and hook step in
// the order the driver made them.
type driverRun struct {
	ran   []string
	index int
}

func (r *driverRun) record(format string, args ...any) {
	r.ran = append(r.ran, fmt.Sprintf(format, args...))
}

// driverHost is a fake Host that records into the run it serves.
type driverHost struct {
	run        *driverRun
	created    ids.ObjectRef
	startErr   error
	executeErr error
	publishErr error
}

func (h *driverHost) Begin(source string, statements []parser.Statement) error {
	h.run.record("begin %d", len(statements))
	return nil
}

func (h *driverHost) Start(context.Context) (*session.Operation, func(), error) {
	h.run.record("start")
	if h.startErr != nil {
		return nil, nil, h.startErr
	}
	return nil, func() { h.run.record("end") }, nil
}

func (h *driverHost) Statement(index int) {
	h.run.index = index
	h.run.record("statement %d", index)
}

func (h *driverHost) Execute(*session.Operation, parser.Statement) (Outcome, error) {
	h.run.record("execute %d", h.run.index)
	return Outcome{Created: h.created}, h.executeErr
}

func (h *driverHost) Publish(context.Context, *session.Operation) error {
	h.run.record("publish")
	return h.publishErr
}

// driverHooks is one entry for every phase. Statement 1 is consumed before
// admission and statement 2 by admission; afterErr fails the after step.
func driverHooks(t *testing.T, run *driverRun, want Outcome, afterErr error) Hooks {
	return Hooks{
		Decode: []DecodeHook{{Name: "every phase", Run: func(comment string, _ parser.Position) (bool, error) {
			run.record("decode %s", strings.TrimSpace(strings.TrimPrefix(comment, "--")))
			return true, nil
		}}},
		Before: []BeforeHook{{Name: "every phase", Run: func(_ *session.Operation, _ parser.Statement) (bool, error) {
			run.record("before %d", run.index)
			return run.index == 1, nil
		}}},
		Admit: []AdmitHook{{Name: "every phase", Run: func(_ *session.Operation, _ parser.Statement) (Admission, error) {
			run.record("admit %d", run.index)
			if run.index == 2 {
				return Consumed, nil
			}
			return Admitted, nil
		}}},
		Prepare: []PrepareHook{{Name: "every phase", Run: func(_ *session.Operation, _ parser.Statement) error {
			run.record("prepare %d", run.index)
			return nil
		}}},
		After: []AfterHook{{Name: "every phase", Run: func(_ *session.Operation, _ parser.Statement, outcome Outcome) error {
			if outcome != want {
				t.Errorf("after saw outcome %v, want %v", outcome, want)
			}
			run.record("after %d", run.index)
			return afterErr
		}}},
		Finish: []FinishHook{{Name: "every phase", Run: func(_ context.Context, _ *session.Operation) error {
			run.record("finish")
			return nil
		}}},
	}
}

func assertDriverTrace(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "; ") != strings.Join(want, "; ") {
		t.Fatalf("driver ran\n  %s\nwant\n  %s", strings.Join(got, "; "), strings.Join(want, "; "))
	}
}

const driverScript = "SELECT 1;\n-- record\nSELECT 2;\nSELECT 3;\n"

func TestRestoreDriverOrder(t *testing.T) {
	run := new(driverRun)
	created := ids.ObjectRef{Address: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 16384}}
	host := &driverHost{run: run, created: created}
	if err := Restore(context.Background(), host, driverHooks(t, run, Outcome{Created: created}, nil), strings.NewReader(driverScript)); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	assertDriverTrace(t, run.ran,
		"decode record", "begin 3", "start",
		"statement 0", "before 0", "admit 0", "prepare 0", "execute 0", "after 0",
		"statement 1", "before 1",
		"statement 2", "before 2", "admit 2",
		"finish", "publish", "end")
}

func TestRestoreDriverFailureSkipsPublish(t *testing.T) {
	failure := errors.New("after failed")
	run := new(driverRun)
	host := &driverHost{run: run}
	err := Restore(context.Background(), host, driverHooks(t, run, Outcome{}, failure), strings.NewReader(driverScript))
	if !errors.Is(err, failure) {
		t.Fatalf("Restore error = %v, want %v", err, failure)
	}
	assertDriverTrace(t, run.ran,
		"decode record", "begin 3", "start",
		"statement 0", "before 0", "admit 0", "prepare 0", "execute 0", "after 0",
		"end")

	failure = errors.New("execute failed")
	run = new(driverRun)
	host = &driverHost{run: run, executeErr: failure}
	if err := Restore(context.Background(), host, driverHooks(t, run, Outcome{}, nil), strings.NewReader(driverScript)); !errors.Is(err, failure) {
		t.Fatalf("Restore error = %v, want %v", err, failure)
	}
	assertDriverTrace(t, run.ran,
		"decode record", "begin 3", "start",
		"statement 0", "before 0", "admit 0", "prepare 0", "execute 0",
		"end")

	failure = errors.New("publish failed")
	run = new(driverRun)
	host = &driverHost{run: run, publishErr: failure}
	if err := Restore(context.Background(), host, Hooks{}, strings.NewReader("")); !errors.Is(err, failure) {
		t.Fatalf("Restore error = %v, want %v", err, failure)
	}
	assertDriverTrace(t, run.ran, "begin 0", "start", "publish", "end")
}

func TestRestoreDriverRejectsUnhandledStatement(t *testing.T) {
	run := new(driverRun)
	host := &driverHost{run: run}
	err := Restore(context.Background(), host, Hooks{}, strings.NewReader("SELECT 1;"))
	var state *sqlstate.Error
	if !errors.As(err, &state) || state.Code != "0A000" || state.Message != rejection {
		t.Fatalf("Restore error = %v, want 0A000 %q", err, rejection)
	}
	assertDriverTrace(t, run.ran, "begin 1", "start", "statement 0", "end")
}

func TestRestoreDriverStopsBeforeStart(t *testing.T) {
	failure := errors.New("start failed")
	run := new(driverRun)
	if err := Restore(context.Background(), &driverHost{run: run, startErr: failure}, Hooks{}, strings.NewReader("SELECT 1;")); !errors.Is(err, failure) {
		t.Fatalf("Restore error = %v, want %v", err, failure)
	}
	assertDriverTrace(t, run.ran, "begin 1", "start")

	run = new(driverRun)
	if err := Restore(context.Background(), &driverHost{run: run}, Hooks{}, strings.NewReader("SELECT (;")); err == nil {
		t.Fatal("Restore accepted a malformed script")
	}
	assertDriverTrace(t, run.ran)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	run = new(driverRun)
	if err := Restore(ctx, &driverHost{run: run}, Hooks{}, strings.NewReader("SELECT 1;")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Restore error = %v, want %v", err, context.Canceled)
	}
	assertDriverTrace(t, run.ran)
}
