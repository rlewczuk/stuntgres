package pgserver

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/util"
)

func TestBootstrapStatementPanic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testLiveness)
	defer cancel()
	e := engine.New()
	marker := &struct{ name string }{"bootstrap"}
	err := withBootstrapSession(ctx, e, e.Roles().BootstrapRef(), nil, func(boot *session.Session) error {
		if err := bootstrapExecute(ctx, e, boot, "CREATE TABLE t(a integer)"); err != nil {
			return err
		}
		func() {
			defer func() {
				if value := recover(); value != marker {
					t.Errorf("panic = %v", value)
				}
			}()
			err := bootstrapExecute(util.WithExecutionPause(ctx, util.NewExecutionPanic("jsonb.containment", marker)), e, boot,
				`WITH i AS (INSERT INTO t VALUES(2) RETURNING a) SELECT i.a FROM i,generate_series(1,2) g WHERE '{"a":1}'::jsonb @> ('{"a":'||g||'}')::jsonb`)
			t.Error(err)
		}()
		// The index allows one row in t, so the INSERT after it fails if the
		// panicked statement stored its row. Both fail if it kept a lock.
		if err := bootstrapExecute(ctx, e, boot, "CREATE UNIQUE INDEX ON t((1))"); err != nil {
			return err
		}
		return bootstrapExecute(ctx, e, boot, "INSERT INTO t VALUES(1)")
	})
	if err != nil {
		t.Fatal(err)
	}
}
