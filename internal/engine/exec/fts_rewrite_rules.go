package exec

import (
	"context"
	"errors"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const textSearchFetchSize = 100

// fetchTextSearchBatch requests at most one released SPI fetch, without probing
// row 101 to discover EOF. Valid rows retain their immutable typed cells;
// invalid result shapes reuse one exact-width scratch row for their initial
// fetch, so a competing row error still precedes the shape diagnostic.
func fetchTextSearchBatch(ctx context.Context, rows RowCursor, buffer []sqltype.Value, width int, retain bool) (int, error) {
	for i := range textSearchFetchSize {
		if err := ctx.Err(); err != nil {
			return i, err
		}
		offset := 0
		if retain {
			offset = i * width
		}
		present, err := rows.Next(ctx, buffer[offset:offset+width])
		if err != nil {
			return i, err
		}
		if !present {
			return i, nil
		}
	}
	return textSearchFetchSize, nil
}

// ConsumeRewriteRules owns and closes the cursor before the caller restores
// lexical scratch. Fetch errors retain their original diagnostics. A deletion
// ends rule application, but not the unconditional fetch at the loop bottom.
func ConsumeRewriteRules(ctx context.Context, rows RowCursor, accumulator *sqltype.FTSRewriteRules) (value sqltype.Value, err error) {
	defer func() {
		if closeErr := rows.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			value = sqltype.Value{}
		}
	}()
	schema := rows.Schema()
	if len(schema) != 2 || schema[0].Usage.Type.ID() != sqltype.TSQuery || schema[1].Usage.Type.ID() != sqltype.TSQuery {
		if _, err := fetchTextSearchBatch(ctx, rows, make([]sqltype.Value, len(schema)), len(schema), false); err != nil {
			return value, err
		}
		return value, sqlstate.New("22023", "ts_rewrite query must return two tsquery columns")
	}
	var batch [textSearchFetchSize * 2]sqltype.Value
	count, err := fetchTextSearchBatch(ctx, rows, batch[:], 2, true)
	if err != nil {
		return value, err
	}
	for count > 0 {
		empty, err := accumulator.Empty()
		if err != nil {
			return value, err
		}
		if empty {
			break
		}
		for i := range count {
			if err := ctx.Err(); err != nil {
				return value, err
			}
			empty, err := accumulator.Empty()
			if err != nil {
				return value, err
			}
			if empty {
				break
			}
			if err := accumulator.Apply(batch[2*i], batch[2*i+1]); err != nil {
				return value, err
			}
		}
		count, err = fetchTextSearchBatch(ctx, rows, batch[:], 2, true)
		if err != nil {
			return value, err
		}
	}
	return accumulator.Finish()
}

// RewriteSQLDiagnostic mirrors the SPI prepare/open boundary, not FETCH.
// Diagnostics already owned by a nested query or context are left unchanged.
func RewriteSQLDiagnostic(err error, text string) error {
	return rewriteSQLDiagnostic(err, text, false)
}

// SPIStatementDiagnostic adds the context of an actual enclosing SPI command.
// Unlike RewriteSQLDiagnostic, it stacks positionless nested diagnostics.
func SPIStatementDiagnostic(err error, text string) error {
	return rewriteSQLDiagnostic(err, text, true)
}

// Copy before enrichment: stored expressions may share immutable errors.
func rewriteSQLDiagnostic(err error, text string, stack bool) error {
	if err == nil {
		return nil
	}
	var original *sqlstate.Error
	if !errors.As(err, &original) {
		return err
	}
	if !stack && (original.InternalQuery != "" || original.Position == "" && original.Context != "") {
		return err
	}
	d := *original
	if d.Position != "" {
		d.InternalPosition, d.InternalQuery, d.Position = d.Position, text, ""
	} else {
		frame := "SQL statement \"" + text + "\""
		if d.Context == "" {
			d.Context = frame
		} else {
			d.Context += "\n" + frame
		}
	}
	return &d
}
