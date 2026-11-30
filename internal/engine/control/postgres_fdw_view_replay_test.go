package control_test

import (
	"bytes"
	"context"
	"database/sql/driver"
	"reflect"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
)

func TestPostgresFDWViewReplayMixedOverload(t *testing.T) {
	ctx := context.Background()
	source := engine.New()
	for _, sql := range []string{
		"CREATE FUNCTION public.pending_list(check_conn boolean, extra integer DEFAULT 73) RETURNS integer LANGUAGE SQL AS 'SELECT $2'",
		"CREATE FUNCTION public.__stuntgres_fdw_view_1(value integer) RETURNS integer LANGUAGE SQL AS 'SELECT $1'",
		"CREATE VIEW public.ordinary_only AS SELECT public.pending_list(true) AS value",
		"CREATE EXTENSION postgres_fdw",
		`CREATE VIEW public.mixed_fdw_calls AS
			SELECT public.pending_list(true) AS ordinary,
			       EXISTS (SELECT 1 FROM public.postgres_fdw_get_connections(check_conn => true)) AS stock,
			       'public.postgres_fdw_get_connections(boolean)'::regprocedure AS identity`,
		"ALTER FUNCTION public.postgres_fdw_get_connections(boolean) RENAME TO shared_list",
		"ALTER FUNCTION public.pending_list(boolean, integer) RENAME TO shared_list",
		"CREATE VIEW public.unrelated_fdw_calls AS SELECT public.__stuntgres_fdw_view_1(19) AS ordinary",
	} {
		enginetest.Run(t, source, sql)
	}
	check := func(e *core.Engine) {
		t.Helper()
		got := enginetest.Tuples(enginetest.Run(t, e, `SELECT ordinary, stock,
			identity = 'public.shared_list(boolean)'::regprocedure FROM public.mixed_fdw_calls`))
		if want := ([][]driver.Value{{int64(73), false, true}}); !reflect.DeepEqual(got, want) {
			t.Fatalf("mixed view returned %v, want %v", got, want)
		}
		got = enginetest.Tuples(enginetest.Run(t, e, "SELECT * FROM public.ordinary_only"))
		if want := ([][]driver.Value{{int64(73)}}); !reflect.DeepEqual(got, want) {
			t.Fatalf("ordinary-only view returned %v, want %v", got, want)
		}
		got = enginetest.Tuples(enginetest.Run(t, e, "SELECT * FROM public.unrelated_fdw_calls"))
		if want := ([][]driver.Value{{int64(19)}}); !reflect.DeepEqual(got, want) {
			t.Fatalf("unrelated view returned %v, want %v", got, want)
		}
		_, err := enginetest.Execute(e, ctx, enginetest.Statement(t, "SELECT public.shared_list(true)"), nil)
		enginetest.State(t, err, "42725")
	}
	check(source)
	var script bytes.Buffer
	if err := engine.Dump(ctx, source, &script); err != nil {
		t.Fatal(err)
	}
	text := script.String()
	park := strings.Index(text, `RENAME TO "__stuntgres_fdw_view_2";`)
	mixed := strings.Index(text, `CREATE VIEW "public"."mixed_fdw_calls"`)
	unrelated := strings.Index(text, `CREATE VIEW "public"."unrelated_fdw_calls"`)
	if park < 0 || mixed <= park || unrelated <= mixed || !strings.Contains(text[mixed:unrelated], `RENAME TO "shared_list";`) {
		t.Fatal("stock alias did not bracket the mixed view's event")
	}
	ordinary := strings.Index(text, `CREATE VIEW "public"."ordinary_only"`)
	const install = `CREATE EXTENSION "postgres_fdw"`
	if ordinary < 0 || strings.Index(text, install) < 0 || strings.Index(text, install) >= ordinary ||
		strings.Count(text, `RENAME TO "__stuntgres_fdw_view_2";`) != 2 {
		t.Fatal("ordinary-only replay did not wait for and park its stock sibling")
	}
	check(source)
	target := engine.New()
	if err := engine.Restore(ctx, target, strings.NewReader(text)); err != nil {
		t.Fatal(err)
	}
	check(target)
}
