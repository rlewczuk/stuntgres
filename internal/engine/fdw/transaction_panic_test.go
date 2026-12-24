package fdw

import (
	"context"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/session"
)

// panicTransaction records its calls and panics with its own address at one.
type panicTransaction struct {
	calls []string
	at    string
}

func (p *panicTransaction) record(call string) error {
	p.calls = append(p.calls, call)
	if p.at == call {
		panic(p)
	}
	return nil
}
func (p *panicTransaction) BeginStatement(context.Context) error { return p.record("begin") }
func (p *panicTransaction) EndStatement(_ context.Context, success bool) error {
	if success {
		return p.record("end")
	}
	return p.record("fail")
}
func (p *panicTransaction) Commit(context.Context) error   { return p.record("commit") }
func (p *panicTransaction) Rollback(context.Context) error { return p.record("rollback") }
func (p *panicTransaction) Savepoint(_ context.Context, name string) error {
	return p.record("savepoint")
}
func (p *panicTransaction) RollbackTo(_ context.Context, name string) error {
	return p.record("rollback to")
}
func (p *panicTransaction) Release(_ context.Context, name string) error { return p.record("release") }

// The second of three participants panics. It gets no second call but one
// rollback, and the first and the third are settled.
func TestTransactionPanic(t *testing.T) {
	mark := func(action SettlementAction) func(context.Context, *Transaction) error {
		return func(ctx context.Context, f *Transaction) error { return f.Savepoint(ctx, action, 1) }
	}
	for _, test := range []struct {
		at    string
		run   func(context.Context, *Transaction) error
		calls [3]string
	}{
		{"end", func(ctx context.Context, f *Transaction) error { return EndStatements(ctx, f.participants, nil) }, [3]string{"end", "end,rollback", "fail"}},
		{"commit", func(ctx context.Context, f *Transaction) error { return f.Commit(ctx) }, [3]string{"commit", "commit", "rollback"}},
		{"savepoint", mark(CreateMark), [3]string{"savepoint,rollback", "savepoint,rollback", "rollback"}},
		{"rollback to", mark(RollbackToMark), [3]string{"rollback to,rollback", "rollback to,rollback", "rollback"}},
		{"release", mark(ReleaseMark), [3]string{"release,rollback", "release,rollback", "rollback"}},
		{"rollback", func(ctx context.Context, f *Transaction) error { return Rollback(ctx, f.participants) }, [3]string{"rollback", "rollback", "rollback"}},
	} {
		for _, stock := range []bool{false, true} {
			name := test.at
			if stock {
				name += "/stock"
			}
			t.Run(name, func(t *testing.T) {
				var f Transaction
				var all [3]*panicTransaction
				for i := range all {
					all[i] = &panicTransaction{}
					f.Enlist(&Participant{Tx: all[i], Capabilities: catalog.ForeignTransactionCapabilities{Savepoints: true}, policy: SettlementPolicy{StockPostgres: stock}})
				}
				all[1].at = test.at
				var value any
				func() {
					defer func() { value = recover() }()
					_ = test.run(context.Background(), &f)
				}()
				if value != all[1] {
					t.Fatalf("panic = %v", value)
				}
				for i, p := range all {
					if got := strings.Join(p.calls, ","); got != test.calls[i] {
						t.Errorf("participant %d: %s, want %s", i, got, test.calls[i])
					}
				}
				settled := slices.Clone(all[1].calls)
				if err := Rollback(context.Background(), f.participants); err != nil || !slices.Equal(all[1].calls, settled) {
					t.Fatal("settled again", err, all[1].calls)
				}
			})
		}
	}
}

// panicProvider begins one panicTransaction.
type panicProvider struct{ tx *panicTransaction }

func (p panicProvider) ForeignTransactionCapabilities(context.Context, catalog.ForeignRequest) (catalog.ForeignTransactionCapabilities, error) {
	return catalog.ForeignTransactionCapabilities{StatementRollback: true, TransactionRollback: true, Savepoints: true}, nil
}
func (p panicProvider) BeginForeignTransaction(context.Context, catalog.ForeignRequest) (catalog.ForeignTransaction, error) {
	return p.tx, nil
}

func TestBeginParticipantPanic(t *testing.T) {
	tx := &panicTransaction{at: "savepoint"}
	defer func() {
		if value := recover(); value != tx || !slices.Equal(tx.calls, []string{"savepoint", "rollback"}) {
			t.Fatalf("panic = %v, calls %v", value, tx.calls)
		}
	}()
	_, err := BeginParticipant(context.Background(), panicProvider{tx}, ParticipantKey{}, catalog.ForeignRequest{}, []session.SavepointMark{{Serial: 1}}, SettlementPolicy{})
	t.Fatal(err)
}
