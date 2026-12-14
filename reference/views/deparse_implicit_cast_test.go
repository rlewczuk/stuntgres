package reference_test

import (
	"fmt"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceDeparseImplicitCastBinaryOperands(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run(fmt.Sprintf("prepared=%v", prepared), func(t *testing.T) {
			fixture.CheckBackends(t, func(t *testing.T, step func(fixture.Step)) {
				run := func(s fixture.Step) { s.Prepared = prepared; step(s) }
				run(fixture.Exec("CREATE TABLE users (active boolean NOT NULL, phone character varying NOT NULL)", 0))
				run(fixture.Exec("CREATE INDEX user_phone ON users (phone) WHERE active AND phone <> ''", 0))
				run(fixture.Select(
					"SELECT indexdef FROM pg_indexes WHERE indexname = 'user_phone'",
					[]string{"indexdef"},
					[]string{"TEXT"},
					[][]any{{"CREATE INDEX user_phone ON public.users USING btree (phone) WHERE (active AND ((phone)::text <> ''::text))"}},
				))

				run(fixture.Exec("CREATE TABLE media (source_uri character varying NOT NULL CHECK (source_uri <> 'entgo.io'))", 0))
				for _, mode := range []struct{ flag, want string }{
					{"false", "((source_uri)::text <> 'entgo.io'::text)"},
					{"true", "source_uri::text <> 'entgo.io'::text"},
				} {
					run(fixture.Select(
						"SELECT pg_get_expr(conbin, conrelid, "+mode.flag+") AS expr FROM pg_constraint WHERE contype = 'c' AND conrelid = 'media'::regclass",
						[]string{"expr"},
						[]string{"TEXT"},
						[][]any{{mode.want}},
					))
				}

				run(fixture.Exec("CREATE TABLE media_explicit (source_uri character varying NOT NULL CHECK (source_uri <> 'entgo.io'::varchar))", 0))
				for _, mode := range []struct{ flag, want string }{
					{"false", "((source_uri)::text <> ('entgo.io'::character varying)::text)"},
					{"true", "source_uri::text <> 'entgo.io'::character varying::text"},
				} {
					run(fixture.Select(
						"SELECT pg_get_expr(conbin, conrelid, "+mode.flag+") AS expr FROM pg_constraint WHERE contype = 'c' AND conrelid = 'media_explicit'::regclass",
						[]string{"expr"},
						[]string{"TEXT"},
						[][]any{{mode.want}},
					))
				}

				run(fixture.Exec("CREATE TABLE t_arith (id bigint NOT NULL DEFAULT ((random() * ~(1<<31))::bigint))", 0))
				run(fixture.Select(
					"SELECT column_default FROM information_schema.columns WHERE table_name = 't_arith' AND column_name = 'id'",
					[]string{"column_default"},
					[]string{"VARCHAR"},
					[][]any{{"((random() * ((~ (1 << 31)))::double precision))::bigint"}},
				))
			})
		})
	}
}
