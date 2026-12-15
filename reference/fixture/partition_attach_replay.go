package fixture

import (
	"context"
	"testing"
)

func PartitionAttachReplay(t *testing.T, p *Pair, stream string, check func(*testing.T, *Pair, Executor, *Recorder, bool)) {
	t.Helper()
	conn, err := p.Postgres.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), Liveness)
		defer cancel()
		for _, q := range []string{"RESET ROLE", "RESET SESSION AUTHORIZATION", "RESET search_path", "DROP SCHEMA public CASCADE", "CREATE SCHEMA public"} {
			if _, err := conn.ExecContext(ctx, q); err != nil {
				t.Error(err)
			}
		}
	}()
	if _, err := conn.ExecContext(p.Ctx, stream); err != nil {
		t.Fatal("PostgreSQL rejected actual attachment stream", err)
	}
	check(t, p, conn, p.PostgresRecord, true)
}
