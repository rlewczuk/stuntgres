package extension

import (
	"context"
	"errors"
	"fmt"

	"stuntgres/internal/engine/catalog"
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

func (t *postgresFDWTransaction) settle(ctx context.Context, primary error) error {
	lease := t.lease
	if lease == nil {
		return primary
	}
	t.lease = nil
	if cleanup := lease.Release(context.WithoutCancel(ctx), primary == nil); cleanup != nil {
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
	return t.settle(ctx, t.executeCommand(ctx, "ABORT TRANSACTION", "ROLLBACK"))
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
