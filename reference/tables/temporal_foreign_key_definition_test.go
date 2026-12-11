package reference_test

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/reference/fixture"
)

func temporalFKScenario(t *testing.T, body func(*testing.T, *fixture.Pair, fixture.Backend, func(fixture.Step))) {
	t.Helper()
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		body(t, p, b, run)
	})
}

func temporalFKParseFail(q string, d fixture.Diagnostic, prepared bool) fixture.Step {
	s := fixture.ErrorDiagnostic(q, d)
	s.Prepared = prepared
	if prepared {
		s.ErrorStage = "prepare"
	}
	return s
}

func TestReferenceTemporalForeignKeyDefinition(t *testing.T) {
	t.Run("shapes_and_types", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			for _, q := range []string{
				"CREATE TYPE custom_int_range AS RANGE (SUBTYPE = int4)",
				"CREATE DOMAIN pos_int4range AS int4range",
				"CREATE TABLE p_int(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				"CREATE TABLE c_explicit(id INT, valid_at int4range, CONSTRAINT fk_explicit FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_int(id, PERIOD valid_at))",
				"CREATE TABLE c_implicit(id INT, valid_at int4range, CONSTRAINT fk_implicit FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_int)",
				"CREATE TABLE c_alter(id INT, valid_at int4range)",
				"ALTER TABLE c_alter ADD CONSTRAINT fk_alter FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_int(id, PERIOD valid_at)",
				"CREATE TABLE c_no_action(id INT, valid_at int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_int(id, PERIOD valid_at) ON UPDATE NO ACTION ON DELETE NO ACTION)",
				"CREATE TABLE p_comp(id1 INT, id2 BIGINT, valid_at int4range, PRIMARY KEY(id1, id2, valid_at WITHOUT OVERLAPS))",
				"CREATE TABLE c_comp(id1 INT, id2 BIGINT, valid_at int4range, FOREIGN KEY(id1, id2, PERIOD valid_at) REFERENCES p_comp(id1, id2, PERIOD valid_at))",
				"CREATE TABLE c_reordered(id2 BIGINT, id1 INT, valid_at int4range, CONSTRAINT fk_reordered FOREIGN KEY(id2, id1, PERIOD valid_at) REFERENCES p_comp(id2, id1, PERIOD valid_at))",
				"CREATE TABLE p_date(id INT, valid_at daterange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				"CREATE TABLE c_date(id INT, valid_at daterange, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_date(id, PERIOD valid_at))",
				"CREATE TABLE p_tstz(id INT, valid_at tstzrange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				"CREATE TABLE c_tstz(id INT, valid_at tstzrange, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_tstz(id, PERIOD valid_at))",
				"CREATE TABLE p_custom(id INT, valid_at custom_int_range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				"CREATE TABLE c_custom(id INT, valid_at custom_int_range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_custom(id, PERIOD valid_at))",
				"CREATE TABLE p_dom(id INT, valid_at pos_int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				"CREATE TABLE c_dom(id INT, valid_at pos_int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_dom(id, PERIOD valid_at))",
				"CREATE TABLE p_mr(id INT, valid_at int4multirange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				"CREATE TABLE c_mr(id INT, valid_at int4multirange, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_mr(id, PERIOD valid_at))",
				"CREATE TABLE p_mr8(id INT, valid_at int8multirange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				"CREATE TABLE c_mr8(id INT, valid_at int8multirange, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_mr8(id, PERIOD valid_at))",
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("INSERT INTO p_int VALUES(1,'[1,3)'),(1,'[3,5)')", 2))
			run(fixture.Prepared(fixture.Exec("INSERT INTO c_explicit VALUES($1,$2)", 1, 1, "[2,4)")))
			run(fixture.Exec("INSERT INTO c_implicit VALUES(1,'[2,4)')", 1))
			run(fixture.Exec("INSERT INTO c_alter VALUES(1,'[2,4)')", 1))
			run(fixture.Exec("INSERT INTO c_no_action VALUES(1,'[2,4)')", 1))
			run(fixture.Exec("INSERT INTO p_comp VALUES(1,10,'[1,3)'),(1,10,'[3,5)')", 2))
			run(fixture.Exec("INSERT INTO c_comp VALUES(1,10,'[2,4)')", 1))
			run(fixture.Exec("INSERT INTO c_reordered VALUES(10,1,'[2,4)')", 1))
			run(fixture.ForeignKeyFail("INSERT INTO c_reordered VALUES(20,1,'[2,4)')",
				fixture.ForeignKeyChild("c_reordered", "fk_reordered", `Key (id2, id1, valid_at)=(20, 1, [2,4)) is not present in table "p_comp".`), false))
			run(fixture.Exec("INSERT INTO p_date VALUES(1,'[2026-01-01,2026-01-10)'),(1,'[2026-01-10,2026-01-20)')", 2))
			run(fixture.Exec("INSERT INTO c_date VALUES(1,'[2026-01-05,2026-01-15)')", 1))
			run(fixture.Exec("INSERT INTO p_tstz VALUES(1,'[2026-01-01 00:00+00,2026-01-02 00:00+00)'),(1,'[2026-01-02 00:00+00,2026-01-03 00:00+00)')", 2))
			run(fixture.Exec("INSERT INTO c_tstz VALUES(1,'[2026-01-01 12:00+00,2026-01-02 12:00+00)')", 1))
			run(fixture.Exec("INSERT INTO p_custom VALUES(1,'[1,3)'),(1,'[3,5)')", 2))
			run(fixture.Exec("INSERT INTO c_custom VALUES(1,'[2,4)')", 1))
			run(fixture.Exec("INSERT INTO p_dom VALUES(1,'[1,3)'),(1,'[3,5)')", 2))
			run(fixture.Exec("INSERT INTO c_dom VALUES(1,'[2,4)')", 1))
			run(fixture.Exec("INSERT INTO p_mr VALUES(1,'{[1,3)}'),(1,'{[3,5)}')", 2))
			run(fixture.Exec("INSERT INTO c_mr VALUES(1,'{[2,4)}')", 1))
			run(fixture.Exec("INSERT INTO p_mr8 VALUES(1,'{[1,10)}'),(1,'{[10,20)}')", 2))
			run(fixture.Exec("INSERT INTO c_mr8 VALUES(1,'{[5,15)}')", 1))
		})
	})

	t.Run("builtin_gist_without_btree_gist", func(t *testing.T) {
		foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE p_dr(k daterange, valid_at int4range, PRIMARY KEY(k, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE c_dr(k daterange, valid_at int4range, CONSTRAINT fk_dr FOREIGN KEY(k, PERIOD valid_at) REFERENCES p_dr(k, PERIOD valid_at))", 0))
			run(fixture.Exec("INSERT INTO p_dr VALUES('[2026-01-01,2026-02-01)','[1,3)'),('[2026-01-01,2026-02-01)','[3,5)')", 2))
			run(fixture.Exec("INSERT INTO c_dr VALUES('[2026-01-01,2026-02-01)','[2,4)')", 1))
			run(fixture.ForeignKeyFail("INSERT INTO c_dr VALUES('[2026-03-01,2026-04-01)','[2,4)')",
				fixture.ForeignKeyChild("c_dr", "fk_dr", `Key (k, valid_at)=([2026-03-01,2026-04-01), [2,4)) is not present in table "p_dr".`), false))
			run(fixture.Exec("CREATE TABLE p_rr(k int4range, valid_at int4range, PRIMARY KEY(k, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE c_rr(k int4range, valid_at int4range, FOREIGN KEY(k, PERIOD valid_at) REFERENCES p_rr(k, PERIOD valid_at))", 0))
			run(fixture.Exec("INSERT INTO p_rr VALUES('[10,20)','[1,3)'),('[10,20)','[3,5)')", 2))
			run(fixture.Exec("INSERT INTO c_rr VALUES('[10,20)','[2,4)')", 1))
		})
	})

	t.Run("standalone_exclude_constraint", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE p_excl(id INT, valid_at int4range, EXCLUDE USING gist(id WITH =, valid_at WITH &&))", 0))
			run(fixture.Exec("CREATE TABLE c_excl(id INT, valid_at int4range, CONSTRAINT fk_excl FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_excl(id, PERIOD valid_at))", 0))
			run(fixture.Exec("INSERT INTO p_excl VALUES(1,'[1,3)'),(1,'[3,5)')", 2))
			run(fixture.Exec("INSERT INTO c_excl VALUES(1,'[2,4)')", 1))
			run(fixture.ForeignKeyFail("INSERT INTO c_excl VALUES(1,'[2,6)')",
				fixture.ForeignKeyChild("c_excl", "fk_excl", `Key (id, valid_at)=(1, [2,6)) is not present in table "p_excl".`), false))
		})
	})

	t.Run("cross_type_non_period_keys", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE p_big(id BIGINT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE c_small(id INT, valid_at int4range, CONSTRAINT fk_s2b FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_big(id, PERIOD valid_at))", 0))
			run(fixture.Exec("INSERT INTO p_big VALUES(1,'[1,3)'),(1,'[3,5)')", 2))
			run(fixture.Exec("INSERT INTO c_small VALUES(1,'[2,4)')", 1))
			run(fixture.ForeignKeyFail("INSERT INTO c_small VALUES(2,'[2,4)')",
				fixture.ForeignKeyChild("c_small", "fk_s2b", `Key (id, valid_at)=(2, [2,4)) is not present in table "p_big".`), false))

			run(fixture.Exec("CREATE TABLE p_small(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			for _, prepared := range []bool{false, true} {
				run(fixture.ForeignKeyFail(
					"CREATE TABLE c_big(id BIGINT, valid_at int4range, CONSTRAINT fk_b2s FOREIGN KEY(id, PERIOD valid_at) REFERENCES p_small(id, PERIOD valid_at))",
					fixture.ForeignKeyError("42804", `foreign key constraint "fk_b2s" cannot be implemented`,
						`Key columns "id" of the referencing table and "id" of the referenced table are of incompatible types: bigint and integer.`, "", ""),
					prepared,
				))
			}
		})
	})

	t.Run("syntax_errors", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			for _, q := range []string{
				"CREATE TABLE c(valid_at int4range, FOREIGN KEY(PERIOD valid_at) REFERENCES p(PERIOD valid_at))",
				"CREATE TABLE c(valid_at int4range REFERENCES p(PERIOD valid_at))",
			} {
				periodIdx := strings.Index(q, "PERIOD")
				tokIdx := periodIdx + strings.Index(q[periodIdx:], "valid_at")
				d := fixture.ForeignKeyError("42601", `syntax error at or near "valid_at"`, "", "", "")
				d.Position = fixture.Position(utf8.RuneCountInString(q[:tokIdx]) + 1)
				for _, prepared := range []bool{false, true} {
					run(temporalFKParseFail(q, d, prepared))
				}
			}
			q := "CREATE TABLE c(id INT, valid_at int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at) MATCH PARTIAL)"
			d := fixture.ForeignKeyError("0A000", "MATCH PARTIAL not yet implemented", "", "", "")
			d.Position = fixture.Position(utf8.RuneCountInString(q[:strings.Index(q, "MATCH")]) + 1)
			for _, prepared := range []bool{false, true} {
				run(temporalFKParseFail(q, d, prepared))
			}
		})
	})

	t.Run("period_mismatch_and_index_eligibility", func(t *testing.T) {
		cases := []struct {
			name, setup, query, code, message, detail string
		}{
			{
				name:    "fk_period_without_pk_period",
				setup:   "CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				query:   "CREATE TABLE c(id INT, valid_at int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, valid_at))",
				code:    "42830",
				message: "foreign key uses PERIOD on the referencing table but not the referenced table",
			},
			{
				name:    "pk_period_without_fk_period",
				setup:   "CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				query:   "CREATE TABLE c(id INT, valid_at int4range, FOREIGN KEY(id, valid_at) REFERENCES p(id, PERIOD valid_at))",
				code:    "42830",
				message: "foreign key uses PERIOD on the referenced table but not the referencing table",
			},
			{
				name:    "implicit_to_temporal_pk_without_period",
				setup:   "CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				query:   "CREATE TABLE c(id INT, valid_at int4range, FOREIGN KEY(id, valid_at) REFERENCES p)",
				code:    "42830",
				message: "foreign key uses PERIOD on the referenced table but not the referencing table",
			},
			{
				name:    "implicit_with_period_to_non_temporal_pk",
				setup:   "CREATE TABLE p(id INT, valid_at INT, PRIMARY KEY(id, valid_at))",
				query:   "CREATE TABLE c(id INT, valid_at int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p)",
				code:    "42704",
				message: "could not identify an overlaps operator for foreign key",
				detail:  `Could not translate compare type 7 for operator family "integer_ops" of access method "btree".`,
			},
			{
				name:    "implicit_with_period_to_no_pk",
				setup:   "CREATE TABLE p(id INT, valid_at int4range, UNIQUE(id, valid_at WITHOUT OVERLAPS))",
				query:   "CREATE TABLE c(id INT, valid_at int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p)",
				code:    "42704",
				message: `there is no primary key for referenced table "p"`,
			},
			{
				name:    "explicit_non_temporal_to_without_overlaps",
				setup:   "CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				query:   "CREATE TABLE c(id INT, valid_at int4range, FOREIGN KEY(id, valid_at) REFERENCES p(id, valid_at))",
				code:    "42830",
				message: "foreign key must use PERIOD when referencing a primary key using WITHOUT OVERLAPS",
			},
			{
				name:    "non_temporal_unique_parent",
				setup:   "CREATE TABLE p(id INT, valid_at INT, UNIQUE(id, valid_at))",
				query:   "CREATE TABLE c(id INT, valid_at int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))",
				code:    "42830",
				message: `there is no unique constraint matching given keys for referenced table "p"`,
			},
			{
				name:    "deferrable_temporal_parent",
				setup:   "CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS) DEFERRABLE)",
				query:   "CREATE TABLE c(id INT, valid_at int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))",
				code:    "55000",
				message: `cannot use a deferrable unique constraint for referenced table "p"`,
			},
			{
				name:    "duplicate_referenced_columns",
				setup:   "CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				query:   "CREATE TABLE c(a INT, b INT, valid_at int4range, FOREIGN KEY(a, b, PERIOD valid_at) REFERENCES p(id, id, PERIOD valid_at))",
				code:    "42830",
				message: "foreign key referenced-columns list must not contain duplicates",
			},
			{
				name:    "arity_mismatch",
				setup:   "CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				query:   "CREATE TABLE c(a INT, b INT, valid_at int4range, FOREIGN KEY(a, b, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))",
				code:    "42830",
				message: "number of referencing and referenced columns for foreign key disagree",
			},
			{
				name:    "type_mismatch_range_to_daterange",
				setup:   "CREATE TABLE p(id INT, valid_at daterange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				query:   "CREATE TABLE c(id INT, valid_at int4range, CONSTRAINT fk_bad FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))",
				code:    "42804",
				message: `foreign key constraint "fk_bad" cannot be implemented`,
				detail:  `Key columns "valid_at" of the referencing table and "valid_at" of the referenced table are of incompatible types: int4range and daterange.`,
			},
			{
				name:    "type_mismatch_range_to_multirange",
				setup:   "CREATE TABLE p(id INT, valid_at int4multirange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				query:   "CREATE TABLE c(id INT, valid_at int4range, CONSTRAINT fk_bad FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))",
				code:    "42804",
				message: `foreign key constraint "fk_bad" cannot be implemented`,
				detail:  `Key columns "valid_at" of the referencing table and "valid_at" of the referenced table are of incompatible types: int4range and int4multirange.`,
			},
			{
				name:    "type_mismatch_int_to_range",
				setup:   "CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))",
				query:   "CREATE TABLE c(id INT, valid_at INT, CONSTRAINT fk_bad FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))",
				code:    "42804",
				message: `foreign key constraint "fk_bad" cannot be implemented`,
				detail:  `Key columns "valid_at" of the referencing table and "valid_at" of the referenced table are of incompatible types: integer and int4range.`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
					run(fixture.Exec(tc.setup, 0))
					for _, prepared := range []bool{false, true} {
						run(fixture.ForeignKeyFail(tc.query, fixture.ForeignKeyError(tc.code, tc.message, tc.detail, "", ""), prepared))
					}
					run(fixture.Select("SELECT relname FROM pg_class WHERE relname='c'", []string{"relname"}, []string{"NAME"}, nil))
				})
			})
		}
	})

	t.Run("forbidden_actions", func(t *testing.T) {
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			for _, tc := range []struct{ clause, msg string }{
				{"ON UPDATE RESTRICT", "unsupported ON UPDATE action for foreign key constraint using PERIOD"},
				{"ON UPDATE CASCADE", "unsupported ON UPDATE action for foreign key constraint using PERIOD"},
				{"ON UPDATE SET NULL", "unsupported ON UPDATE action for foreign key constraint using PERIOD"},
				{"ON UPDATE SET DEFAULT", "unsupported ON UPDATE action for foreign key constraint using PERIOD"},
				{"ON DELETE RESTRICT", "unsupported ON DELETE action for foreign key constraint using PERIOD"},
				{"ON DELETE CASCADE", "unsupported ON DELETE action for foreign key constraint using PERIOD"},
				{"ON DELETE SET NULL", "unsupported ON DELETE action for foreign key constraint using PERIOD"},
				{"ON DELETE SET DEFAULT", "unsupported ON DELETE action for foreign key constraint using PERIOD"},
				{"ON DELETE CASCADE ON UPDATE RESTRICT", "unsupported ON UPDATE action for foreign key constraint using PERIOD"},
			} {
				q := "CREATE TABLE c(id INT DEFAULT 1, valid_at int4range DEFAULT '[1,2)', FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at) " + tc.clause + ")"
				for _, prepared := range []bool{false, true} {
					run(fixture.ForeignKeyFail(q, fixture.ForeignKeyError("0A000", tc.msg, "", "", ""), prepared))
				}
			}
			run(fixture.Select("SELECT relname FROM pg_class WHERE relname='c'", []string{"relname"}, []string{"NAME"}, nil))
		})
	})

	t.Run("authorization_and_redaction", func(t *testing.T) {
		const builder, writer = "tfk_auth_builder", "tfk_auth_writer"
		fixture.RoleReferenceCleanup(t, []string{builder, writer})
		temporalFKScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			run(fixture.Exec("CREATE ROLE "+builder, 0))
			run(fixture.Exec("CREATE ROLE "+writer, 0))
			run(fixture.Exec("GRANT USAGE, CREATE ON SCHEMA public TO "+builder, 0))
			run(fixture.Exec("GRANT USAGE ON SCHEMA public TO "+writer, 0))
			run(fixture.Exec("CREATE TABLE p(id INT, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO p VALUES(1,'[1,3)'),(1,'[3,5)')", 2))

			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			defer conn.ExecContext(context.Background(), "RESET SESSION AUTHORIZATION")
			step := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, b.Recorder, s) }

			step(fixture.Exec("SET SESSION AUTHORIZATION "+builder, 0))
			denied := fixture.ForeignKeyError("42501", "permission denied for table p", "", "", "")
			for _, prepared := range []bool{false, true} {
				step(fixture.ForeignKeyFail("CREATE TABLE c_denied(id INT, valid_at int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))", denied, prepared))
			}
			step(fixture.Exec("RESET SESSION AUTHORIZATION", 0))

			run(fixture.Exec("GRANT REFERENCES ON TABLE p TO "+builder, 0))
			step(fixture.Exec("SET SESSION AUTHORIZATION "+builder, 0))
			step(fixture.Exec("CREATE TABLE c_ref(id INT, valid_at int4range, CONSTRAINT fk_ref FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))", 0))
			step(fixture.Exec("INSERT INTO c_ref VALUES(1,'[2,4)')", 1))
			step(fixture.Exec("RESET SESSION AUTHORIZATION", 0))

			run(fixture.Exec("GRANT SELECT, UPDATE ON TABLE p TO "+builder, 0))
			run(fixture.Exec("GRANT INSERT ON TABLE c_ref TO "+writer, 0))
			run(fixture.Exec("GRANT DELETE ON TABLE p TO "+writer, 0))
			step(fixture.Exec("SET SESSION AUTHORIZATION "+writer, 0))
			for _, prepared := range []bool{false, true} {
				step(fixture.ForeignKeyFail("INSERT INTO c_ref VALUES(1,'[2,6)')",
					fixture.ForeignKeyChild("c_ref", "fk_ref", `Key is not present in table "p".`), prepared))
				step(fixture.ForeignKeyFail("DELETE FROM p",
					fixture.ForeignKeyParent("p", "c_ref", "fk_ref", `Key is still referenced from table "c_ref".`), prepared))
			}
			step(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
		})
	})
}
