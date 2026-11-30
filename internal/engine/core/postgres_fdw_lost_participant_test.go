package core_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// lostParticipantProvider supplies transaction-command responses to the real
// stock adapter and managed lease. It does not supply any foreign data.
type lostParticipantProvider struct {
	opens, closes, commits atomic.Int32
	cancel                 context.CancelFunc
}

func (p *lostParticipantProvider) Open(context.Context, catalog.ExternalSQLConnectRequest) (catalog.ExternalSQLConnection, error) {
	p.opens.Add(1)
	return &lostParticipantWire{provider: p}, nil
}

type lostParticipantWire struct{ provider *lostParticipantProvider }

func (w *lostParticipantWire) Execute(_ context.Context, query string) ([]catalog.ExternalSQLResult, error) {
	var tag string
	switch {
	case strings.HasPrefix(query, "SET search_path = pg_catalog;"):
		return nil, nil // Session initialization does not consume command tags.
	case strings.HasPrefix(query, "START TRANSACTION ISOLATION LEVEL "):
		tag = "START TRANSACTION"
	case strings.HasPrefix(query, "SAVEPOINT "):
		if query == "SAVEPOINT pgfdw_statement" && w.provider.cancel != nil {
			cancel := w.provider.cancel
			w.provider.cancel = nil
			// The managed connection has to honor cancellation even if the
			// command returned a confirmation from the host.
			cancel()
		}
		tag = "SAVEPOINT"
	case strings.HasPrefix(query, "ROLLBACK TO SAVEPOINT "), query == "ABORT TRANSACTION":
		tag = "ROLLBACK"
	case strings.HasPrefix(query, "RELEASE SAVEPOINT "):
		tag = "RELEASE"
	case strings.HasPrefix(query, "DECLARE "):
		tag = "DECLARE CURSOR"
	case strings.HasPrefix(query, "FETCH "):
		return []catalog.ExternalSQLResult{{Tuple: true, Columns: []catalog.ExternalSQLColumn{{Name: "id", TypeOID: 23}}, CommandTag: "FETCH 0"}}, nil
	case strings.HasPrefix(query, "CLOSE "):
		tag = "CLOSE CURSOR"
	case query == "COMMIT TRANSACTION":
		w.provider.commits.Add(1)
		tag = "COMMIT"
	default:
		return nil, fmt.Errorf("unexpected owner-test command: %s", query)
	}
	return []catalog.ExternalSQLResult{{CommandTag: tag}}, nil
}

func (*lostParticipantWire) Cancel(context.Context) error { return nil }
func (*lostParticipantWire) Info() catalog.ExternalSQLConnectionInfo {
	return catalog.ExternalSQLConnectionInfo{}
}
func (*lostParticipantWire) DrainNotifications(context.Context) ([]catalog.ExternalSQLNotification, error) {
	return nil, nil
}
func (w *lostParticipantWire) Close(context.Context) error {
	w.provider.closes.Add(1)
	return nil
}

func TestPostgresFDWLostParticipant(t *testing.T) {
	for _, end := range []string{"commit", "rollback"} {
		t.Run(end, func(t *testing.T) {
			e := engine.New()
			provider := &lostParticipantProvider{}
			binding := &catalog.ExternalSQLProviderDefinition{Name: "lost-participant-unit", Version: "1", Provider: provider}
			if err := e.InstallForeignDefinitions(&catalog.ExternalSQLBindings{PostgresFDW: binding}, nil, nil,
				func(context.Context, driver.Value, sqltype.Usage, sqltype.InputEnvironment) (sqltype.Value, error) {
					return sqltype.Value{}, errors.New("owner-test transport unexpectedly produced a row")
				},
				func(context.Context, sqltype.Value, sqltype.OutputEnvironment) (driver.Value, error) {
					return nil, errors.New("owner-test transport unexpectedly exported a parameter")
				}); err != nil {
				t.Fatal(err)
			}
			owner := enginetest.StartSession(t, e, nil)
			observer := enginetest.StartSession(t, e, nil)
			const foreign = "SELECT id FROM loss_foreign"
			const local = "SELECT id FROM loss_local ORDER BY id"
			for _, q := range []string{
				"CREATE EXTENSION postgres_fdw",
				"CREATE SERVER loss_source FOREIGN DATA WRAPPER postgres_fdw",
				"CREATE USER MAPPING FOR CURRENT_USER SERVER loss_source",
				"CREATE FOREIGN TABLE loss_foreign(id integer) SERVER loss_source",
				"CREATE TABLE loss_local(id integer)",
				"BEGIN", foreign, "INSERT INTO loss_local VALUES (1)",
				"SAVEPOINT keep", "INSERT INTO loss_local VALUES (2)",
			} {
				enginetest.SessionSQL(t, owner, q)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			provider.cancel = cancel
			if err := lostParticipantStatement(t, owner, ctx, foreign); !errors.Is(err, context.Canceled) {
				t.Fatalf("expected caller cancellation, got %v", err)
			}
			if opens, closes := provider.opens.Load(), provider.closes.Load(); opens != 1 || closes != 1 {
				t.Fatalf("first lease did not settle before return: opens=%d closes=%d", opens, closes)
			}
			enginetest.SessionSQL(t, owner, "ROLLBACK TO keep")
			enginetest.TransactionRows(t, owner, local, 1)
			enginetest.TransactionRows(t, observer, local)

			if end == "commit" {
				assertLostParticipant(t, lostParticipantStatement(t, owner, context.Background(), "COMMIT"))
			} else {
				assertLostParticipant(t, lostParticipantStatement(t, owner, context.Background(), foreign))
				enginetest.SessionSQL(t, owner, "ROLLBACK TO keep")
				enginetest.SessionSQL(t, owner, "ROLLBACK")
			}
			if opens, closes, commits := provider.opens.Load(), provider.closes.Load(), provider.commits.Load(); opens != 1 || closes != 1 || commits != 0 {
				t.Errorf("disposed owner used or reopened a link: opens=%d closes=%d commits=%d", opens, closes, commits)
			}
			if rows := enginetest.Tuples(enginetest.SessionSQL(t, observer, local)); len(rows) != 0 {
				t.Errorf("lost owner published local rows: %v", rows)
			}
			for _, q := range []string{"BEGIN", foreign, "INSERT INTO loss_local VALUES (3)", "COMMIT"} {
				enginetest.SessionSQL(t, owner, q)
			}
			if opens, commits := provider.opens.Load(), provider.commits.Load(); opens != 2 || commits != 1 {
				t.Errorf("fresh owner could not complete a new lease: opens=%d commits=%d", opens, commits)
			}
			enginetest.TransactionRows(t, observer, local, 3)
		})
	}
}

func lostParticipantStatement(t *testing.T, s *session.Session, ctx context.Context, sql string) error {
	t.Helper()
	op, err := s.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	result, err := core.EngineOf(s).Execute(op, enginetest.Statement(t, sql), 0, nil)
	if result.Rows != nil {
		if closeErr := result.Rows.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}
	return err
}

func assertLostParticipant(t *testing.T, err error) {
	t.Helper()
	var d *sqlstate.Error
	if !errors.As(err, &d) || d.Code != "08000" || d.Message != `connection to server "loss_source" cannot be used due to abort cleanup failure` {
		t.Errorf("expected exact stock abort cleanup diagnostic, got %v", err)
	}
}
