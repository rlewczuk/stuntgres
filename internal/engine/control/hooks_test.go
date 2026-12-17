package control

import (
	"context"
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// hookTrace builds synthetic hooks that record the order they ran in.
type hookTrace struct{ ran []string }

func (t *hookTrace) before(name string, consumed bool, err error) BeforeHook {
	return BeforeHook{Name: name, Run: func(*session.Operation, parser.Statement) (bool, error) {
		t.ran = append(t.ran, name)
		return consumed, err
	}}
}

func (t *hookTrace) admit(name string, answer Admission, err error) AdmitHook {
	return AdmitHook{Name: name, Run: func(*session.Operation, parser.Statement) (Admission, error) {
		t.ran = append(t.ran, name)
		return answer, err
	}}
}

func (t *hookTrace) prepare(name string, err error) PrepareHook {
	return PrepareHook{Name: name, Run: func(*session.Operation, parser.Statement) error {
		t.ran = append(t.ran, "prepare "+name)
		return err
	}}
}

func (t *hookTrace) after(name string, err error) AfterHook {
	return AfterHook{Name: name, Run: func(*session.Operation, parser.Statement, Outcome) error {
		t.ran = append(t.ran, "after "+name)
		return err
	}}
}

func (t *hookTrace) finish(name string, err error) FinishHook {
	return FinishHook{Name: name, Run: func(context.Context, *session.Operation) error {
		t.ran = append(t.ran, "finish "+name)
		return err
	}}
}

func (t *hookTrace) decode(name string, recognized bool, err error) DecodeHook {
	return DecodeHook{Name: name, Run: func(comment string, _ parser.Position) (bool, error) {
		t.ran = append(t.ran, name+":"+comment)
		return recognized, err
	}}
}

func assertHookTrace(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("hooks ran %q, want %q", got, want)
	}
}

func TestRestoreHooksBeforeStopsAtConsumeOrError(t *testing.T) {
	failure := errors.New("before failed")
	var trace hookTrace
	consumed, err := runBefore([]BeforeHook{
		trace.before("first", false, nil),
		trace.before("consumer", true, nil),
		trace.before("unreached", false, nil),
	}, nil, nil)
	if !consumed || err != nil {
		t.Fatalf("runBefore = %v, %v; want consumed", consumed, err)
	}
	assertHookTrace(t, trace.ran, "first", "consumer")

	trace = hookTrace{}
	consumed, err = runBefore([]BeforeHook{
		trace.before("failing", false, failure),
		trace.before("unreached", false, nil),
	}, nil, nil)
	if consumed || !errors.Is(err, failure) {
		t.Fatalf("runBefore = %v, %v; want %v", consumed, err, failure)
	}
	assertHookTrace(t, trace.ran, "failing")
}

func TestRestoreHooksAdmitFirstAnswerWins(t *testing.T) {
	var trace hookTrace
	answer, err := runAdmit([]AdmitHook{
		trace.admit("other kind", NotHandled, nil),
		trace.admit("repair", Consumed, nil),
		trace.admit("unreached", Admitted, nil),
	}, nil, nil)
	if answer != Consumed || err != nil {
		t.Fatalf("runAdmit = %v, %v; want consumed", answer, err)
	}
	assertHookTrace(t, trace.ran, "other kind", "repair")

	failure := errors.New("admission failed")
	trace = hookTrace{}
	_, err = runAdmit([]AdmitHook{
		trace.admit("failing", NotHandled, failure),
		trace.admit("unreached", Admitted, nil),
	}, nil, nil)
	if !errors.Is(err, failure) {
		t.Fatalf("runAdmit error = %v, want %v", err, failure)
	}
	assertHookTrace(t, trace.ran, "failing")
}

func TestRestoreHooksAdmitRejectsUnhandledStatement(t *testing.T) {
	var trace hookTrace
	answer, err := runAdmit([]AdmitHook{
		trace.admit("other kind", NotHandled, nil),
	}, nil, nil)
	var state *sqlstate.Error
	if answer != NotHandled || !errors.As(err, &state) || state.Code != "0A000" || state.Message != rejection {
		t.Fatalf("runAdmit = %v, %v; want 0A000 %q", answer, err, rejection)
	}
	assertHookTrace(t, trace.ran, "other kind")
}

func TestRestoreHooksStepsStopAtFirstError(t *testing.T) {
	failure := errors.New("step failed")
	var trace hookTrace
	prepare := []PrepareHook{trace.prepare("first", nil), trace.prepare("failing", failure), trace.prepare("unreached", nil)}
	after := []AfterHook{trace.after("first", nil), trace.after("failing", failure), trace.after("unreached", nil)}
	finish := []FinishHook{trace.finish("first", nil), trace.finish("failing", failure), trace.finish("unreached", nil)}
	if err := runPrepare(prepare, nil, nil); !errors.Is(err, failure) {
		t.Fatalf("runPrepare error = %v, want %v", err, failure)
	}
	if err := runAfter(after, nil, nil, Outcome{}); !errors.Is(err, failure) {
		t.Fatalf("runAfter error = %v, want %v", err, failure)
	}
	if err := runFinish(context.Background(), finish, nil); !errors.Is(err, failure) {
		t.Fatalf("runFinish error = %v, want %v", err, failure)
	}
	assertHookTrace(t, trace.ran,
		"prepare first", "prepare failing",
		"after first", "after failing",
		"finish first", "finish failing")
}

func TestRestoreHooksDecodeFirstRecognizedWins(t *testing.T) {
	var trace hookTrace
	hooks := []DecodeHook{
		trace.decode("domain", false, nil),
		trace.decode("owners", true, nil),
		trace.decode("snapshot", true, nil),
	}
	if err := decodeComment(hooks, "c", parser.Position{}); err != nil {
		t.Fatalf("decodeComment: %v", err)
	}
	assertHookTrace(t, trace.ran, "domain:c", "owners:c")

	trace = hookTrace{}
	if err := decodeComment([]DecodeHook{trace.decode("domain", false, nil)}, "plain", parser.Position{}); err != nil {
		t.Fatalf("unrecognized comment: %v", err)
	}

	failure := errors.New("malformed record")
	trace = hookTrace{}
	err := decodeComment([]DecodeHook{
		trace.decode("domain", false, failure),
		trace.decode("unreached", true, nil),
	}, "bad", parser.Position{})
	if !errors.Is(err, failure) {
		t.Fatalf("decodeComment error = %v, want %v", err, failure)
	}
	assertHookTrace(t, trace.ran, "domain:bad")
}
