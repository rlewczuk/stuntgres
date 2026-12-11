package fdw

import (
	"context"
	"errors"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/sqltype"
)

type postgresModification struct {
	spec      *catalog.PostgresFDWModifySpec
	execution catalog.PostgresFDWModification
	slots     []int
	output    sqltype.OutputEnvironment
}

func (p *postgresModification) admittedAttributes(scan []int32) []int32 {
	admitted := scan
	for _, column := range p.spec.ReturnColumns {
		if slices.Contains(scan, column.Attribute) {
			continue
		}
		if len(admitted) == len(scan) {
			admitted = make([]int32, len(scan), len(scan)+len(p.spec.ReturnColumns))
			copy(admitted, scan)
		}
		admitted = append(admitted, column.Attribute)
	}
	return admitted
}

func (m *Modification) UsesPostgresModify() bool { return m.postgres != nil }

// ApplyPostgres imports the sparse actual tuple before the provider can advance
// its result buffers. A legitimate count-only result never enters the importer.
func (m *Modification) ApplyPostgres(ctx context.Context, rt WriteRuntime, argument catalog.PostgresFDWModifyInput) (int64, []sqltype.Value, string, error) {
	pg := m.postgres
	ctx = catalog.ExternalSQLExecutionContext(ctx, m.Request.ExternalSQL)
	result, err := pg.execution.ExecPostgresFDWModify(ctx, argument, pg.output)
	if err != nil {
		return 0, nil, "", exec.ForeignCallbackError(m.Source.ModifyDiagnostic(err, pg.spec.ReturnColumns))
	}
	if result.Affected < 0 {
		return 0, nil, "", errors.New("stuntgres: invalid stock foreign affected row count")
	}
	if pg.spec.Direct != nil {
		// One command can legitimately update or delete many rows. Both the
		// provider count and the command outcome are int64, with no local tuple width.
		if len(result.Values) != 0 || result.CTID != "" {
			return 0, nil, "", errors.New("stuntgres: invalid stock foreign returned row width")
		}
		return result.Affected, nil, "", nil
	}
	limit := int64(1)
	if pg.spec.Operation == catalog.ForeignInsert {
		limit = int64(len(argument.InsertRows))
	}
	if result.Affected > limit || result.Affected > 1 && (len(pg.slots) != 0 || pg.spec.ReturnCTID) {
		return 0, nil, "", errors.New("stuntgres: invalid stock foreign affected row count")
	}
	expected := 0
	if result.Affected == 1 {
		expected = len(pg.slots)
	}
	if len(result.Values) != expected {
		return 0, nil, "", errors.New("stuntgres: invalid stock foreign returned row width")
	}
	if pg.spec.ReturnCTID && result.Affected == 1 {
		if result.CTID == "" {
			return 0, nil, "", errors.New("stuntgres: invalid stock foreign returned tuple identity")
		}
	} else if result.CTID != "" {
		return 0, nil, "", errors.New("stuntgres: unexpected stock foreign returned tuple identity")
	}
	if expected == 0 {
		return result.Affected, nil, result.CTID, nil
	}
	input, output := rt.Environments()
	row, err := m.Source.ImportModifyValues(ctx, result.Values, pg.slots, input, output)
	return result.Affected, row, result.CTID, err
}

func (m *Modification) InsertPostgresRows(ctx context.Context, rt WriteRuntime, rows [][]sqltype.Value, rowByRow bool, accept func([]sqltype.Value, string) error) (int64, error) {
	size := m.postgres.execution.InsertBatchSize()
	if size < 1 {
		return 0, errors.New("stuntgres: stock foreign batch size must be positive")
	}
	rowByRow = rowByRow || m.postgres.spec.RowByRow
	if rowByRow {
		size = 1
	}
	var count int64
	for offset := 0; offset < len(rows); {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n := min(size, len(rows)-offset)
		affected, row, ctid, err := m.ApplyPostgres(ctx, rt, catalog.PostgresFDWModifyInput{InsertRows: rows[offset : offset+n]})
		if err != nil {
			return 0, err
		}
		if affected != 0 {
			if rowByRow && accept != nil {
				if err := accept(row, ctid); err != nil {
					return 0, err
				}
			}
			count += affected
			exec.ObserveLogicalWrite(ctx, affected)
		}
		offset += n
	}
	return count, nil
}
