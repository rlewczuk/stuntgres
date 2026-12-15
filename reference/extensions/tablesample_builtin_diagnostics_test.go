package reference_test

import (
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceTablesampleBuiltinDiagnostics(t *testing.T) {
	srScenario(t, false, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		prefix := "SELECT * FROM sr TABLESAMPLE "
		cases := []struct {
			name, clause, code, message string
			position                    int
			runtime                     bool
		}{
			{"bernoulli_null", "bernoulli(NULL)", "2202H", "TABLESAMPLE parameter cannot be null", 0, true},
			{"bernoulli_negative", "bernoulli(-1)", "2202H", "sample percentage must be between 0 and 100", 0, true},
			{"bernoulli_over", "bernoulli(101)", "2202H", "sample percentage must be between 0 and 100", 0, true},
			{"bernoulli_nan", "bernoulli('NaN'::real)", "2202H", "sample percentage must be between 0 and 100", 0, true},
			{"system_null", "system(NULL)", "2202H", "TABLESAMPLE parameter cannot be null", 0, true},
			{"system_negative", "system(-1)", "2202H", "sample percentage must be between 0 and 100", 0, true},
			{"system_over", "system(101)", "2202H", "sample percentage must be between 0 and 100", 0, true},
			{"system_nan", "system('NaN'::real)", "2202H", "sample percentage must be between 0 and 100", 0, true},
			{"bernoulli_text", "bernoulli('x'::text)", "42804", "argument of TABLESAMPLE must be type real, not type text", 40, false},
			{"system_text", "system('x'::text)", "42804", "argument of TABLESAMPLE must be type real, not type text", 37, false},
			{"bernoulli_arity", "bernoulli(1,2)", "2202H", "tablesample method bernoulli requires 1 argument, not 2", 30, false},
			{"system_arity", "system(1,2)", "2202H", "tablesample method system requires 1 argument, not 2", 30, false},
			{"missing", "missing(1)", "42704", "tablesample method missing does not exist", 30, false},
			{"bernoulli_null_seed", "bernoulli(50) REPEATABLE (NULL)", "2202G", "TABLESAMPLE REPEATABLE parameter cannot be null", 0, true},
			{"system_null_seed", "system(50) REPEATABLE (NULL)", "2202G", "TABLESAMPLE REPEATABLE parameter cannot be null", 0, true},
			{"null_seed_before_percentage", "bernoulli(-1) REPEATABLE (NULL)", "2202G", "TABLESAMPLE REPEATABLE parameter cannot be null", 0, true},
			{"bernoulli_seed_text", "bernoulli(50) REPEATABLE ('x'::text)", "42804", "argument of REPEATABLE must be type double precision, not type text", 56, false},
			{"system_seed_text", "system(50) REPEATABLE ('x'::text)", "42804", "argument of REPEATABLE must be type double precision, not type text", 53, false},
		}
		for _, item := range cases {
			t.Run(item.name, func(t *testing.T) {
				for _, prepared := range []bool{false, true} {
					t.Run(fmt.Sprintf("prepared_%t", prepared), func(t *testing.T) {
						s := srError(prefix+item.clause, item.code, item.message, item.position)
						s.Prepared = prepared
						s.ErrorStage = "execute"
						if prepared && !item.runtime {
							s.ErrorStage = "prepare"
						}
						srRun(t, p, b, c, s)
					})
				}
			})
		}
	})
}
