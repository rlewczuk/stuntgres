package reference_test

import (
	"database/sql"
	"strconv"
	"strings"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceRelationOptionsCreate(t *testing.T) {
	relationOptionsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		syntaxError := func(query, token string, last, prepared bool) {
			t.Helper()
			d := fixture.ControlsReferenceDiagnostic("42601", `syntax error at or near "`+token+`"`)
			at := strings.Index(query, token)
			if last {
				at = strings.LastIndex(query, token)
			}
			d.Position = strconv.Itoa(at + 1)
			s := fixture.ErrorDiagnostic(query, d)
			if prepared {
				s.ErrorStage = "prepare"
			} else {
				s.ErrorStage = "execute"
			}
			run(s)
		}
		absent := func(name string) {
			t.Helper()
			run(fixture.Select("SELECT count(*) FROM pg_class WHERE relname='"+name+"'", []string{"count"}, []string{"INT8"}, [][]any{{int64(0)}}))
			run(fixture.Error("SELECT * FROM "+name, "42P01"))
		}
		partitionedError := func(query string) {
			t.Helper()
			d := relationOptionsDiagnostic("42809", "cannot specify storage parameters for a partitioned table", "")
			d.Hint = "Specify storage parameters for its leaf partitions instead."
			s := fixture.ErrorDiagnostic(query, d)
			s.ErrorStage = "execute"
			run(s)
		}

		run(fixture.Exec("CREATE TABLE t (id int) WITH (fillfactor = 80)", 0))
		run(relationOptionsState("t", "fillfactor=80"))
		run(fixture.Exec("ALTER TABLE t SET (fillfactor = 70)", 0))
		run(relationOptionsState("t", "fillfactor=70"))

		run(fixture.Exec("CREATE TABLE ro_multi (id INT, payload TEXT) WITH (fillfactor='070', autovacuum_enabled='OFF', parallel_workers=2)", 0))
		run(relationOptionsState("ro_multi", "fillfactor=070", "autovacuum_enabled=OFF", "parallel_workers=2"))
		run(fixture.Exec("CREATE TABLE ro_bare (id INT) WITH (autovacuum_enabled)", 0))
		run(relationOptionsState("ro_bare", "autovacuum_enabled=true"))
		run(fixture.Exec("CREATE TABLE ro_ns (id INT, payload TEXT) WITH (fillfactor=80, toast.autovacuum_enabled=false)", 0))
		run(relationOptionsState("ro_ns", "fillfactor=80"))
		run(fixture.Exec("CREATE TABLE ro_toast (id INT, payload TEXT) WITH (toast.autovacuum_enabled=false)", 0))
		run(relationOptionsState("ro_toast"))

		syntaxError("CREATE TABLE ro_empty (id INT) WITH ()", ")", true, prepared)
		syntaxError("CREATE TABLE ro_with_oids (id INT) WITH OIDS", "OIDS", false, prepared)
		run(fixture.Exec("CREATE TABLE ro_without_oids (id INT) WITHOUT OIDS", 0))
		run(relationOptionsState("ro_without_oids"))
		absent("ro_empty")
		absent("ro_with_oids")

		for _, tc := range []struct {
			query, message, detail string
		}{
			{"CREATE TABLE ro_bad_bogus (id INT) WITH (bogus=1)", `unrecognized parameter "bogus"`, ""},
			{"CREATE TABLE ro_bad_bounds (id INT) WITH (fillfactor=9)", `value 9 out of bounds for option "fillfactor"`, `Valid values are between "10" and "100".`},
			{"CREATE TABLE ro_bad_dup (id INT) WITH (fillfactor=70, fillfactor=80)", `parameter "fillfactor" specified more than once`, ""},
			{"CREATE TABLE ro_bad_ns (id INT) WITH (bogus.fillfactor=70)", `unrecognized parameter namespace "bogus"`, ""},
			{`CREATE TABLE ro_bad_name (id INT) WITH ("a=b"=1)`, `invalid option name "a=b": must not contain "="`, ""},
			{"CREATE TABLE ro_bad_toast (id INT) WITH (toast.fillfactor=70)", `unrecognized parameter "fillfactor"`, ""},
		} {
			run(relationOptionsError(tc.query, "22023", tc.message, tc.detail))
		}
		for _, name := range []string{"ro_bad_bogus", "ro_bad_bounds", "ro_bad_dup", "ro_bad_ns", "ro_bad_name", "ro_bad_toast"} {
			absent(name)
		}

		run(fixture.Exec("CREATE TABLE ro_exists (id INT)", 0))
		run(fixture.Exec("CREATE TABLE IF NOT EXISTS ro_exists (id INT) WITH (bogus=1)", 0))
		run(relationOptionsState("ro_exists"))

		run(fixture.Exec("CREATE TYPE ro_create_pair AS (id INT, payload TEXT)", 0))
		run(fixture.Exec("CREATE TABLE ro_typed OF ro_create_pair WITH (fillfactor=80)", 0))
		run(relationOptionsState("ro_typed", "fillfactor=80"))
		run(fixture.Exec("CREATE TABLE ro_typed_cols OF ro_create_pair (id WITH OPTIONS NOT NULL) WITH (fillfactor=80)", 0))
		run(relationOptionsState("ro_typed_cols", "fillfactor=80"))

		partitionedError("CREATE TABLE ro_part_root (id INT) PARTITION BY RANGE(id) WITH (fillfactor=80)")
		absent("ro_part_root")
		partitionedError("CREATE TABLE ro_part_bogus (id INT) PARTITION BY RANGE(id) WITH (bogus=1)")
		absent("ro_part_bogus")
		partitionedError("CREATE TABLE ro_part_bounds (id INT) PARTITION BY RANGE(id) WITH (fillfactor=9)")
		absent("ro_part_bounds")
		partitionedError("CREATE TABLE ro_part_dup (id INT) PARTITION BY RANGE(id) WITH (fillfactor=80, fillfactor=90)")
		absent("ro_part_dup")
		run(relationOptionsError("CREATE TABLE ro_part_ns (id INT) PARTITION BY RANGE(id) WITH (bogus.fillfactor=80)", "22023", `unrecognized parameter namespace "bogus"`, ""))
		absent("ro_part_ns")
		run(relationOptionsError(`CREATE TABLE ro_part_name (id INT) PARTITION BY RANGE(id) WITH ("a=b"=1)`, "22023", `invalid option name "a=b": must not contain "="`, ""))
		absent("ro_part_name")
		run(fixture.Exec("CREATE TABLE ro_part_parent (id INT) PARTITION BY RANGE(id)", 0))
		partitionedError("ALTER TABLE ro_part_parent SET (fillfactor=9)")
		partitionedError("ALTER TABLE ro_part_parent SET (bogus=1)")
		run(relationOptionsState("ro_part_parent"))
		run(fixture.Exec("CREATE TABLE ro_part_leaf PARTITION OF ro_part_parent FOR VALUES FROM (0) TO (10) WITH (fillfactor=80)", 0))
		run(relationOptionsState("ro_part_leaf", "fillfactor=80"))
		partitionedError("CREATE TABLE ro_sub_mid PARTITION OF ro_part_parent FOR VALUES FROM (10) TO (100) PARTITION BY RANGE(id) WITH (fillfactor=80)")
		absent("ro_sub_mid")
		partitionedError("CREATE TABLE ro_sub_bogus PARTITION OF ro_part_parent FOR VALUES FROM (10) TO (100) PARTITION BY RANGE(id) WITH (bogus=1)")
		absent("ro_sub_bogus")
		run(fixture.Exec("CREATE TABLE ro_sub_mid PARTITION OF ro_part_parent FOR VALUES FROM (10) TO (100) PARTITION BY RANGE(id)", 0))
		run(fixture.Exec("CREATE TABLE ro_sub_leaf PARTITION OF ro_sub_mid FOR VALUES FROM (10) TO (20) WITH (fillfactor=80)", 0))
		run(relationOptionsState("ro_sub_leaf", "fillfactor=80"))

		run(fixture.Exec(`CREATE TABLE v1_stream_topic (
    tenant_id UUID NOT NULL,
    namespace TEXT NOT NULL DEFAULT '',
    topic TEXT NOT NULL,
    inserted_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    last_published_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    -- the last offset reserved (see v1_stream_message)
    last_offset BIGINT NOT NULL DEFAULT 0,

    CONSTRAINT v1_stream_topic_pkey PRIMARY KEY (tenant_id, namespace, topic)
) WITH (fillfactor = 80)`, 0))
		run(relationOptionsState("v1_stream_topic", "fillfactor=80"))
	})
}
