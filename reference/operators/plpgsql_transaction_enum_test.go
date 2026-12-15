package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePLpgSQLTransactionEnum(t *testing.T) {
	const createEnum = `CREATE TYPE label AS ENUM ('QUEUED')`
	const createPartitionNameFunction = `CREATE FUNCTION p(tab text, state label) RETURNS text LANGUAGE plpgsql AS $$
DECLARE target varchar;
BEGIN
    SELECT lower(format('%s_%s', tab, state::text)) INTO target;
    RETURN target;
END;
$$;`
	const createCastFunction = `CREATE FUNCTION p(s label) RETURNS text LANGUAGE plpgsql AS $$
DECLARE t text;
BEGIN
    SELECT s::text INTO t;
    RETURN t;
END;
$$;`
	for _, tc := range []struct {
		name  string
		setup []string
		query string
		want  string
	}{
		{
			name:  "format_with_new_enum",
			setup: []string{"BEGIN", createEnum, createPartitionNameFunction},
			query: `SELECT p('foo','QUEUED')`,
			want:  "foo_queued",
		},
		{
			name:  "cast_with_new_enum",
			setup: []string{"BEGIN", createEnum, createCastFunction},
			query: `SELECT p('QUEUED')`,
			want:  "QUEUED",
		},
		{
			name:  "format_with_committed_enum",
			setup: []string{"BEGIN", createEnum, "COMMIT", "BEGIN", createPartitionNameFunction},
			query: `SELECT p('foo','QUEUED')`,
			want:  "foo_queued",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				defer func() {
					if t.Failed() {
						_, _ = c.ExecContext(p.Ctx, "ROLLBACK")
					}
				}()
				for _, stmt := range tc.setup {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(stmt, 0))
				}
				fixture.RunStep(t, p.Ctx, c, b.Recorder,
					fixture.Select(tc.query, []string{"p"}, []string{"TEXT"}, [][]any{{tc.want}}))
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("COMMIT", 0))
			})
		})
	}
}
