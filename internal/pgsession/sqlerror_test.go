package pgsession

import (
	"context"
	"errors"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"testing"
)

type sqlErrorObserver struct {
	selectError func(error) error
	logError    func() error
	ctx         context.Context
	source      session.ProtocolContext
	err         error
	logs        int
}

func (o *sqlErrorObserver) SelectSQLError(err error) error {
	if o.selectError != nil {
		return o.selectError(err)
	}
	return err
}
func (o *sqlErrorObserver) SQLError(ctx context.Context, source session.ProtocolContext, err error) error {
	o.ctx, o.source, o.err = ctx, source, err
	o.logs++
	if o.logError != nil {
		return o.logError()
	}
	return nil
}

func (*sqlErrorObserver) BeforeReady(context.Context)                                         {}
func (*sqlErrorObserver) CopyInput(Message)                                                   {}
func (*sqlErrorObserver) Step(tag, target byte, name string, context session.ProtocolContext) {}

func TestPGSessionSQLErrorCancellation(t *testing.T) {
	original := *session.UserCancelCause
	enriched := original
	enriched.Context = "COPY server_failed_identity, line 1: \"1\""
	conversion := &sqlstate.Error{Code: "22P02", Message: "conversion remains primary", Context: "owned conversion context"}
	terminal := &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P01", Message: "terminal session", Context: "owned fatal context"}
	foreign := original
	foreign.Context = "not the registered cause"
	for _, tc := range []struct {
		name                 string
		cause, input         error
		code, message, where string
		fatal                bool
	}{
		{"registered cause", session.UserCancelCause, context.Canceled, "57014", original.Message, "", false},
		{"enriched primary with cleanup cancellation", session.UserCancelCause, errors.Join(context.Canceled, &enriched), "57014", original.Message, enriched.Context, false},
		{"conversion before cancellation", session.UserCancelCause, errors.Join(conversion, context.Canceled), "22P02", conversion.Message, conversion.Context, false},
		{"unknown plain cause", errors.New(original.Message), context.Canceled, "57014", context.Canceled.Error(), "", false},
		{"unknown typed cause identity", &foreign, context.Canceled, "57014", context.Canceled.Error(), "", false},
		{"terminal cause", terminal, context.Canceled, "57P01", terminal.Message, terminal.Context, true},
		{"later terminal primary after user cause", session.UserCancelCause, errors.Join(context.Canceled, terminal), "57P01", terminal.Message, terminal.Context, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(tc.cause)
			tr, obs := &testTransport{}, &sqlErrorObserver{}
			s := &Session{transport: tr, observer: obs}
			err := s.writeContextError(ctx, session.ProtocolContext{Source: "exact source"}, tc.input)
			if tc.fatal {
				var d *sqlstate.Error
				if !errors.As(err, &d) || d.Code != tc.code || !s.FatalSent() {
					t.Fatalf("terminal disposition: %v / %v", err, s.FatalSent())
				}
			} else if err != nil || s.FatalSent() {
				t.Fatalf("ordinary disposition: %v / %v", err, s.FatalSent())
			}
			want := 0
			if tc.fatal {
				want = 1
			}
			if s.FatalAttempted() != tc.fatal || tr.fatals != want || tr.flushes != want {
				t.Fatalf("terminal attempts: %v / %d / %d", s.FatalAttempted(), tr.fatals, tr.flushes)
			}
			if err := tr.Flush(); err != nil {
				t.Fatal(err)
			}
			if len(tr.sent) != 1 || tr.sent[0].tag != 'E' {
				t.Fatalf("error frame: %#v", tr.sent)
			}
			fields := diagnosticFieldMap(t, tr.sent[0].body)
			if fields['C'] != tc.code || fields['M'] != tc.message || fields['W'] != tc.where {
				t.Fatalf("diagnostic: %#v", fields)
			}
			severity := "ERROR"
			if tc.fatal {
				severity = "FATAL"
			}
			if fields['S'] != severity || fields['V'] != severity {
				t.Fatalf("severity: %#v", fields)
			}
			if obs.source.Source != "exact source" || Diagnostic(obs.err).Code != tc.code || Diagnostic(obs.err).Message != tc.message {
				t.Fatalf("observer: %#v / %v", obs.source, obs.err)
			}
			if *session.UserCancelCause != original {
				t.Fatal("shared cancellation cause was mutated")
			}
		})
	}
}

func TestPGSessionSQLErrorSelection(t *testing.T) {
	owned := &sqlstate.Error{Code: "22P02", Message: "owned conversion", Context: "owned context"}
	for _, input := range []error{context.Canceled, errors.Join(context.Canceled, owned)} {
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(session.UserCancelCause)
		selected := &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P01", Message: "selected primary"}
		tr, obs := &testTransport{}, &sqlErrorObserver{}
		obs.selectError = func(err error) error {
			want := error(session.UserCancelCause)
			if input != context.Canceled {
				want = input
			}
			if err != want {
				t.Fatalf("selection before normalization or lost primary: %v", err)
			}
			return selected
		}
		s := &Session{transport: tr, observer: obs}
		if err := s.WriteSQLError(ctx, "source", input); err != selected {
			t.Fatalf("selected return: %v", err)
		}
		if obs.err != selected || obs.ctx != ctx || obs.source.Source != "source" {
			t.Fatalf("selected log: %v", obs.err)
		}
		fields := diagnosticFieldMap(t, tr.sent[0].body)
		if fields['C'] != selected.Code || fields['M'] != selected.Message {
			t.Fatalf("selected wire: %#v", fields)
		}
	}
}

type failingSQLTransport struct {
	testTransport
	fail      string
	err       error
	attempted func()
	sends     int
}

func (tr *failingSQLTransport) BeginFatal() error {
	tr.fatals++
	tr.attempted()
	if tr.fail == "begin" {
		return tr.err
	}
	return nil
}
func (tr *failingSQLTransport) Send(tag byte, body []byte) error {
	tr.sends++
	tr.attempted()
	if tr.fail == "send" {
		return tr.err
	}
	return tr.testTransport.Send(tag, body)
}
func (tr *failingSQLTransport) Flush() error {
	tr.flushes++
	tr.attempted()
	if tr.fail == "flush" {
		return tr.err
	}
	return nil
}

func TestPGSessionFatal(t *testing.T) {
	t.Run("owned copy and connection logging", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		cause := &sqlstate.Error{Code: "57014", Message: "owned", Context: "original context"}
		original := *cause
		tr, obs := &testTransport{}, &sqlErrorObserver{}
		selections := 0
		obs.selectError = func(err error) error {
			selections++
			if selections == 1 {
				if err != cause {
					t.Fatal("first selection lost cause")
				}
			} else if Diagnostic(err).Severity != "FATAL" || Diagnostic(err).SeverityUnlocalized != "FATAL" {
				t.Fatal("second selection lost forced severity")
			}
			return err
		}
		s := &Session{ctx: ctx, transport: tr, observer: obs}
		s.Fatal(cause)
		if *cause != original || selections != 2 || obs.ctx != ctx || obs.source.Source != "" {
			t.Fatal("fatal ownership/context changed")
		}
		fields := diagnosticFieldMap(t, tr.sent[0].body)
		if fields['S'] != "FATAL" || fields['V'] != "FATAL" || fields['W'] != original.Context {
			t.Fatalf("forced fatal: %#v", fields)
		}
		if !s.FatalAttempted() || !s.FatalSent() || tr.fatals != 1 || tr.flushes != 1 || obs.logs != 1 {
			t.Fatal("fatal success state")
		}
	})
	for _, fail := range []string{"begin", "log", "send", "flush", ""} {
		t.Run("attempt "+fail, func(t *testing.T) {
			injected := errors.New("injected failure")
			tr := &failingSQLTransport{fail: fail, err: injected}
			obs := &sqlErrorObserver{}
			s := &Session{ctx: context.Background(), transport: tr, observer: obs}
			tr.attempted = func() {
				if !s.FatalAttempted() || s.FatalSent() {
					t.Fatal("attempt not latched before fallible callback")
				}
			}
			obs.logError = func() error {
				tr.attempted()
				if fail == "log" {
					return injected
				}
				return nil
			}
			fatal := &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P01", Message: "terminal"}
			want := error(injected)
			if fail == "" {
				want = fatal
			}
			if err := s.WriteSQLError(s.ctx, "", fatal); err != want {
				t.Fatalf("first result: %v", err)
			}
			if !s.FatalAttempted() || s.FatalSent() != (fail == "") {
				t.Fatal("attempt/success state")
			}
			wantLogs, wantSends, wantFlushes := 1, 1, 1
			switch fail {
			case "begin":
				wantLogs, wantSends, wantFlushes = 0, 0, 0
			case "log":
				wantSends, wantFlushes = 0, 0
			case "send":
				wantFlushes = 0
			}
			if tr.fatals != 1 || obs.logs != wantLogs || tr.sends != wantSends || tr.flushes != wantFlushes {
				t.Fatalf("first callbacks: %d/%d/%d/%d", tr.fatals, obs.logs, tr.sends, tr.flushes)
			}
			s.Fatal(fatal)
			if err := s.WriteSQLError(s.ctx, "", fatal); err != fatal {
				t.Fatalf("retry disposition: %v", err)
			}
			if tr.fatals != 1 || obs.logs != wantLogs || tr.sends != wantSends || tr.flushes != wantFlushes {
				t.Fatal("terminal attempt retried")
			}
		})
	}
	t.Run("nil observer", func(t *testing.T) {
		tr := &testTransport{}
		s := &Session{ctx: context.Background(), transport: tr}
		if err := s.WriteSQLError(s.ctx, "", &sqlstate.Error{Code: "42601", Message: "ordinary"}); err != nil {
			t.Fatal(err)
		}
		if s.FatalAttempted() || s.FatalSent() || tr.fatals != 0 || tr.flushes != 0 || len(tr.sent) != 1 {
			t.Fatal("ordinary error became terminal")
		}
		s.Fatal(&sqlstate.Error{Code: "57P01", Message: "terminal"})
		if !s.FatalAttempted() || !s.FatalSent() || tr.fatals != 1 || tr.flushes != 1 || len(tr.sent) != 2 {
			t.Fatal("nil observer fatal state")
		}
	})
}
