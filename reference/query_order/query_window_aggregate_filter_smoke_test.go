package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceWindowAggregateFilterFeatureSmoke(t *testing.T) {
	windowAggregateFilterScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		queryWindowRun(t, p, b, fixture.Select("SELECT a, sum(a) FILTER (WHERE b IS NOT NULL) OVER (ORDER BY a) AS s, count(*) FILTER (WHERE g=1) OVER () AS n FROM wf ORDER BY a",
			[]string{"a", "s", "n"}, []string{"INT4", "INT8", "INT8"},
			[][]any{{int64(1), int64(1), int64(2)}, {int64(2), int64(1), int64(2)}, {int64(3), int64(4), int64(2)}}))

		const q = "SELECT a,count(*) FILTER (WHERE g=$1) OVER () AS n FROM wf ORDER BY a"
		held := holdWindowAggregateFilter(t, p, b, q)
		for _, tc := range []struct {
			arg  any
			want int64
		}{{int64(1), 2}, {nil, 0}} {
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q,
				[]string{"a", "n"}, []string{"INT4", "INT8"}, queryWindowValues(tc.want, tc.want, tc.want), tc.arg))
		}

		failure := fixture.ImplicitError("SELECT row_number() FILTER(WHERE true) OVER()", fixture.Diagnostic{
			Code: "0A000", Message: windowAggregateFilterPureMessage, Position: "8",
		})
		failure.SelectRows = true
		queryWindowRoutes(t, p, b, failure)
	})
}
