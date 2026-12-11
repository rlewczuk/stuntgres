package fdw

import (
	"context"
	"math"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqltype"
)

func TestPostgresFDWDirectUpdateCount(t *testing.T) {
	for _, tc := range []struct {
		name       string
		direct     bool
		returnCTID bool
		result     catalog.PostgresFDWModifyResult
		wantFail   bool
	}{
		{"no matches", true, false, catalog.PostgresFDWModifyResult{}, false},
		{"wide count", true, false, catalog.PostgresFDWModifyResult{Affected: math.MaxInt64}, false},
		{"negative count", true, false, catalog.PostgresFDWModifyResult{Affected: -1}, true},
		{"returned tuple", true, false, catalog.PostgresFDWModifyResult{Affected: 1, Values: catalog.ForeignRow{"unexpected"}}, true},
		{"direct unexpected ctid", true, false, catalog.PostgresFDWModifyResult{Affected: 1, CTID: "(0,1)"}, true},
		{"rowwise count limit", false, false, catalog.PostgresFDWModifyResult{Affected: 2}, true},
		{"ctid returned", false, true, catalog.PostgresFDWModifyResult{Affected: 1, CTID: "(0,2)"}, false},
		{"ctid missing", false, true, catalog.PostgresFDWModifyResult{Affected: 1}, true},
		{"ctid unexpected", false, false, catalog.PostgresFDWModifyResult{Affected: 1, CTID: "(0,2)"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := catalog.PostgresFDWModifySpec{Operation: catalog.ForeignUpdate, ReturnCTID: tc.returnCTID}
			if tc.direct {
				spec.Direct = &catalog.PostgresFDWDirectModify{}
			}
			m := &Modification{postgres: &postgresModification{spec: &spec, execution: postgresModifyResultProbe{tc.result}}}
			count, values, ctid, err := m.ApplyPostgres(context.Background(), nil, catalog.PostgresFDWModifyInput{})
			if tc.wantFail {
				if err == nil || count != 0 || values != nil || ctid != "" {
					t.Fatalf("invalid result published: count=%d values=%v ctid=%q err=%v", count, values, ctid, err)
				}
			} else if err != nil || count != tc.result.Affected || values != nil || ctid != tc.result.CTID {
				t.Fatalf("invalid count-only outcome: count=%d values=%v ctid=%q err=%v", count, values, ctid, err)
			}
		})
	}
}

type postgresModifyResultProbe struct{ result catalog.PostgresFDWModifyResult }

func (postgresModifyResultProbe) InsertBatchSize() int { return 1 }

func (p postgresModifyResultProbe) ExecPostgresFDWModify(context.Context, catalog.PostgresFDWModifyInput, sqltype.OutputEnvironment) (catalog.PostgresFDWModifyResult, error) {
	return p.result, nil
}
