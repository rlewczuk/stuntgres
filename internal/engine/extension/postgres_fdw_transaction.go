package extension

import (
	"context"
	"errors"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqlstate"
)

func (*postgresFDWProvider) ForeignTransactionCapabilities(ctx context.Context, _ catalog.ForeignRequest) (catalog.ForeignTransactionCapabilities, error) {
	return catalog.ForeignTransactionCapabilities{StatementRollback: true, TransactionRollback: true, Savepoints: true}, ctx.Err()
}
func (*postgresFDWProvider) BeginForeignTransaction(ctx context.Context, request catalog.ForeignRequest) (catalog.ForeignTransaction, error) {
	capability, ok := request.ExternalSQL.(catalog.PostgresFDWSession)
	if !ok {
		return nil, &catalog.ExternalSQLUnavailableError{Capability: "postgres_fdw execution lease"}
	}
	lease, err := capability.AcquirePostgresFDW(ctx)
	if err != nil {
		return nil, err
	}
	tx := &postgresFDWTransaction{lease: lease}
	isolation := "REPEATABLE READ"
	if request.Characteristics != nil && request.Characteristics.Isolation == "serializable" {
		isolation = "SERIALIZABLE"
	}
	if err := tx.command(ctx, "START TRANSACTION ISOLATION LEVEL "+isolation, "START TRANSACTION"); err != nil {
		return nil, err
	}
	return tx, nil
}

// There is one instance per existing FDW participant. The stock core key is the
// actual mapping, so aliases/PUBLIC callers cannot double-BEGIN/early-COMMIT.
type postgresFDWTransaction struct {
	lease  catalog.PostgresFDWLease
	cursor uint64
}

var errPostgresFDWTransactionSettled = errors.New("stuntgres: postgres_fdw transaction is settled")

func (t *postgresFDWTransaction) connection() catalog.ExternalSQLConnection {
	return t.lease.Connection()
}
func (t *postgresFDWTransaction) executeCommand(ctx context.Context, query, tag string) error {
	if t.lease == nil {
		return errPostgresFDWTransactionSettled
	}
	results, err := t.connection().Execute(ctx, query)
	if err != nil {
		return postgresRemoteError(err, query)
	}
	if len(results) != 1 || results[0].Tuple || results[0].CommandTag != tag {
		return fmt.Errorf("stuntgres: postgres_fdw remote command %q did not return a single %s result", query, tag)
	}
	return nil
}

// An unconfirmed state change cannot be repaired by issuing another command
// on the same connection. An ordinary scan failure uses the statement mark
// instead; only an unsuccessful mark transition discards that lease.
func (t *postgresFDWTransaction) command(ctx context.Context, query, tag string) error {
	if err := t.executeCommand(ctx, query, tag); err != nil {
		return t.settle(ctx, err)
	}
	return nil
}

func (t *postgresFDWTransaction) BeginStatement(ctx context.Context) error {
	return t.command(ctx, "SAVEPOINT pgfdw_statement", "SAVEPOINT")
}
func (t *postgresFDWTransaction) EndStatement(ctx context.Context, success bool) error {
	if !success {
		if err := t.command(ctx, "ROLLBACK TO SAVEPOINT pgfdw_statement", "ROLLBACK"); err != nil {
			return err
		}
	}
	return t.command(ctx, "RELEASE SAVEPOINT pgfdw_statement", "RELEASE")
}

func (t *postgresFDWTransaction) release(ctx context.Context, healthy bool) error {
	lease := t.lease
	if lease == nil {
		return nil
	}
	t.lease = nil
	return lease.Release(context.WithoutCancel(ctx), healthy)
}

func (t *postgresFDWTransaction) settle(ctx context.Context, primary error) error {
	if cleanup := t.release(ctx, primary == nil); cleanup != nil {
		if primary == nil {
			return cleanup
		}
		return errors.Join(primary, cleanup)
	}
	return primary
}
func (t *postgresFDWTransaction) Commit(ctx context.Context) error {
	return t.settle(ctx, t.executeCommand(ctx, "COMMIT TRANSACTION", "COMMIT"))
}
func (t *postgresFDWTransaction) Rollback(ctx context.Context) error {
	if t.lease == nil {
		return nil // Coordinator cleanup need not send another wire command.
	}
	ctx = context.WithoutCancel(ctx)
	const abort = "ABORT TRANSACTION"
	primary := t.executeCommand(ctx, abort, "ROLLBACK")
	var source *sqlstate.Error
	if errors.As(errors.Unwrap(primary), &source) &&
		(source.SeverityUnlocalized == "FATAL" || source.SeverityUnlocalized == "PANIC") {
		// A fatal source response terminates its transaction. The failed ABORT
		// still discards the lease, but SQL ROLLBACK reports a cleanup warning.
		cleanup := t.release(ctx, false)
		cause := primary
		if cleanup != nil {
			cause = errors.Join(primary, cleanup)
		}
		return &postgresFDWAbortWarning{
			error:   cause,
			cleanup: cleanup,
			notice: sqlstate.Error{
				Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "08006",
				Message: source.SeverityUnlocalized + ":  " + source.Message +
					"\nserver closed the connection unexpectedly\n\tThis probably means the server terminated abnormally\n\tbefore or while processing the request.",
				Context: "remote SQL command: " + abort,
			},
		}
	}
	return t.settle(ctx, primary)
}

type postgresFDWAbortWarning struct {
	error
	cleanup error
	notice  sqlstate.Error
}

func (e *postgresFDWAbortWarning) Unwrap() error { return e.error }

// ReportPostgresFDWAbortWarning separates an authentic stock cleanup warning
// from any independent host Close failure. Only a joined SQL owner emits it.
func ReportPostgresFDWAbortWarning(err error, emit func(sqlstate.Error)) error {
	if warning, ok := err.(*postgresFDWAbortWarning); ok {
		emit(warning.notice)
		return warning.cleanup
	}
	return err
}

func (t *postgresFDWTransaction) Savepoint(ctx context.Context, name string) error {
	return t.command(ctx, "SAVEPOINT "+catalog.QuoteIdentifier(name), "SAVEPOINT")
}
func (t *postgresFDWTransaction) RollbackTo(ctx context.Context, name string) error {
	return t.command(ctx, "ROLLBACK TO SAVEPOINT "+catalog.QuoteIdentifier(name), "ROLLBACK")
}
func (t *postgresFDWTransaction) Release(ctx context.Context, name string) error {
	return t.command(ctx, "RELEASE SAVEPOINT "+catalog.QuoteIdentifier(name), "RELEASE")
}
