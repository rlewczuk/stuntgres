package extension

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func postgresOptionValue(options []catalog.ForeignOption, name, fallback string) string {
	for _, option := range options {
		if option.Name == name {
			return option.Value
		}
	}
	return fallback
}
func postgresSQLError(code, message string) error {
	return sqlstate.New(code, message)
}
func (*postgresFDWProvider) GetForeignRelSize(ctx context.Context, request catalog.ForeignRequest) (catalog.ForeignRelSize, error) {
	return catalog.ForeignRelSize{Rows: 1000, Width: float64(32 * len(request.RequiredAttributes))}, ctx.Err()
}
func (*postgresFDWProvider) GetForeignPaths(ctx context.Context, request catalog.ForeignRequest, size catalog.ForeignRelSize) ([]catalog.ForeignPath, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cost := func(name, fallback string) (float64, error) {
		text := postgresOptionValue(request.ServerOptions, name, fallback)
		value, suffix, valid := settings.ParseNumber(text, false)
		if !valid || suffix != "" {
			return 0, postgresSQLError("22023", fmt.Sprintf("invalid value for floating point option %q: %s", name, text))
		}
		if value < 0 {
			return 0, postgresSQLError("22023", fmt.Sprintf("%q must be a floating point value greater than or equal to zero", name))
		}
		// The callback protocol requires finite estimates. Saturation represents
		// an admitted unbounded cost, rather than rejecting the stored option.
		return min(value, math.MaxFloat64), nil
	}
	startup, err := cost("fdw_startup_cost", "100")
	if err != nil {
		return nil, err
	}
	tuple, err := cost("fdw_tuple_cost", "0.2")
	if err != nil {
		return nil, err
	}
	total := min(startup+size.Rows*tuple, math.MaxFloat64)
	return []catalog.ForeignPath{{StartupCost: startup, TotalCost: total, Attributes: slices.Clone(request.RequiredAttributes)}}, nil
}
func (*postgresFDWProvider) GetForeignPlan(ctx context.Context, _ catalog.ForeignRequest, path catalog.ForeignPath) (catalog.ForeignPlan, error) {
	return catalog.ForeignPlan{Attributes: slices.Clone(path.Attributes)}, ctx.Err()
}
func postgresFetchSize(request catalog.ForeignRequest) (int32, error) {
	text := postgresOptionValue(request.TableOptions, "fetch_size", postgresOptionValue(request.ServerOptions, "fetch_size", "100"))
	n, suffix, valid := settings.ParseNumber(text, true)
	n = math.RoundToEven(n)
	if !valid || suffix != "" || n < math.MinInt32 || n > math.MaxInt32 {
		return 0, postgresSQLError("22023", `invalid value for integer option "fetch_size": `+text)
	}
	if n <= 0 {
		return 0, postgresSQLError("22023", `"fetch_size" must be an integer value greater than zero`)
	}
	return int32(n), nil
}

func (*postgresFDWProvider) BeginForeignScan(ctx context.Context, request catalog.ForeignRequest, plan catalog.ForeignPlan) (catalog.ForeignScan, error) {
	tx, ok := request.Transaction.(*postgresFDWTransaction)
	if !ok || tx.lease == nil {
		return nil, errors.New("stuntgres: postgres_fdw transaction missing")
	}
	capability, ok := request.ExternalSQL.(catalog.PostgresFDWSession)
	if !ok {
		return nil, &catalog.ExternalSQLUnavailableError{Capability: "postgres_fdw local column input"}
	}
	fetch, err := postgresFetchSize(request)
	if err != nil {
		return nil, err
	}
	columns := make([]string, len(plan.Attributes))
	var byteaColumns []int32
	for i, attribute := range plan.Attributes {
		base, err := capability.LocalColumnBaseType(attribute)
		if err != nil {
			return nil, err
		}
		if base == sqltype.Bytea {
			if byteaColumns == nil {
				byteaColumns = make([]int32, len(plan.Attributes))
			}
			byteaColumns[i] = attribute
		}
		found := false
		for _, column := range request.Columns {
			if column.Attribute == attribute {
				columns[i] = catalog.DependencyIdentifier(postgresOptionValue(column.Options, "column_name", column.Name))
				found = true
				break
			}
		}
		if !found {
			return nil, errors.New("stuntgres: postgres_fdw missing projected attribute")
		}
	}
	projection := strings.Join(columns, ", ")
	if len(columns) == 0 {
		projection = "NULL"
	}
	schema := postgresOptionValue(request.TableOptions, "schema_name", request.Schema)
	table := postgresOptionValue(request.TableOptions, "table_name", request.Table)
	query := "SELECT " + projection + " FROM " + catalog.DependencyIdentifier(schema) + "." + catalog.DependencyIdentifier(table)
	if tx.cursor == math.MaxUint64 {
		return nil, errors.New("stuntgres: postgres_fdw cursor identity exhausted")
	}
	tx.cursor++
	cursor := "c" + strconv.FormatUint(tx.cursor, 10)
	scan := &postgresFDWScan{
		tx:           tx,
		query:        query,
		cursor:       cursor,
		fetchSQL:     "FETCH " + strconv.FormatInt(int64(fetch), 10) + " FROM " + cursor,
		fetch:        fetch,
		row:          make(catalog.ForeignRow, len(columns)),
		byteaColumns: byteaColumns,
	}
	return scan, scan.declareCursor(ctx)
}

// The stock reporter emits a local ERROR with the remote logical diagnostic,
// not remote source, position or object fields. Scans supply their deparsed
// SELECT; transaction commands supply the SQL sent on the wire.
func postgresRemoteError(err error, query string) error {
	var remote *sqlstate.Error
	if !errors.As(err, &remote) {
		return err
	}
	d := sqlstate.New(remote.Code, remote.Message)
	d.Detail, d.Hint, d.Context = remote.Detail, remote.Hint, remote.Context
	if d.Context != "" {
		d.Context += "\n"
	}
	d.Context += "remote SQL command: " + query
	return sqlstate.WithDiagnostic(err, d)
}

type postgresFDWScan struct {
	tx                                    *postgresFDWTransaction
	query, cursor, fetchSQL               string
	fetch                                 int32
	fetches                               uint8                     // Saturates at two; only the first batch can be replayed.
	result                                catalog.ExternalSQLResult // Only the row-at-a-time callback retains raw results.
	index                                 int
	row                                   catalog.ForeignRow
	byteaColumns                          []int32 // Zero means non-BYTEA; otherwise the admitted stable attribute.
	cursorOpen, failed, exhausted, closed bool
}

func (s *postgresFDWScan) declareCursor(ctx context.Context) error {
	_, err := s.tx.connection().Execute(ctx, "DECLARE "+s.cursor+" CURSOR FOR\n"+s.query)
	if err != nil {
		s.failed = true
		return postgresRemoteError(err, s.query)
	}
	s.cursorOpen = true
	return nil
}

func (s *postgresFDWScan) closeCursor(ctx context.Context) error {
	s.cursorOpen = false
	query := "CLOSE " + s.cursor
	if _, err := s.tx.connection().Execute(ctx, query); err != nil {
		s.failed = true
		return postgresRemoteError(err, query)
	}
	return nil
}

func (s *postgresFDWScan) checkReadable(ctx context.Context) error {
	if s.closed {
		return errors.New("stuntgres: postgres_fdw scan is closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.tx.lease == nil {
		return errPostgresFDWTransactionSettled
	}
	return nil
}

func (s *postgresFDWScan) fetchBatch(ctx context.Context) (catalog.ExternalSQLResult, error) {
	if !s.cursorOpen {
		if err := s.declareCursor(ctx); err != nil {
			return catalog.ExternalSQLResult{}, err
		}
	}
	results, err := s.tx.connection().Execute(ctx, s.fetchSQL)
	if err != nil {
		s.failed = true
		return catalog.ExternalSQLResult{}, postgresRemoteError(err, s.query)
	}
	if len(results) != 1 || !results[0].Tuple || len(results[0].Columns) != max(1, len(s.row)) {
		s.failed = true
		return catalog.ExternalSQLResult{}, errors.New("stuntgres: postgres_fdw remote descriptor mismatch")
	}
	result := results[0]
	if s.fetches < 2 {
		s.fetches++
	}
	s.exhausted = result.RowCount < int(s.fetch)
	return result, nil
}

func (s *postgresFDWScan) decodeRow(ctx context.Context, cells []catalog.ExternalSQLCell) error {
	for i := range s.row {
		cell := cells[i]
		if cell.Null {
			s.row[i] = nil
			continue
		}
		if s.byteaColumns != nil && s.byteaColumns[i] != 0 {
			value, err := s.tx.lease.ByteaDescriptor().Input(ctx, cell.Text, -1)
			if err != nil {
				s.failed = true
				return &catalog.ForeignColumnInputError{Attribute: s.byteaColumns[i], Err: err}
			}
			raw, err := value.Binary()
			if err != nil {
				s.failed = true
				return &catalog.ForeignColumnInputError{Attribute: s.byteaColumns[i], Err: err}
			}
			s.row[i] = raw
		} else {
			s.row[i] = cell.Text
		}
	}
	return nil
}

func (s *postgresFDWScan) IterateForeignScan(ctx context.Context) (catalog.ForeignRow, bool, error) {
	if err := s.checkReadable(ctx); err != nil {
		return nil, false, err
	}
	if s.index == s.result.RowCount {
		if s.exhausted {
			return nil, false, nil
		}
		result, err := s.fetchBatch(ctx)
		if err != nil {
			return nil, false, err
		}
		s.result, s.index = result, 0
		if result.RowCount == 0 {
			return nil, false, nil
		}
	}
	if err := s.decodeRow(ctx, s.result.Cells[s.index*len(s.result.Columns):]); err != nil {
		return nil, false, err
	}
	s.index++
	return s.row, true, nil
}

// IterateForeignBatch visits a single FETCH using one borrowed row. The
// executor owns the converted batch; this path never retains raw results.
func (s *postgresFDWScan) IterateForeignBatch(ctx context.Context, consume func(catalog.ForeignRow) error) error {
	if err := s.checkReadable(ctx); err != nil {
		return err
	}
	if s.exhausted {
		return nil
	}
	result, err := s.fetchBatch(ctx)
	if err != nil {
		return err
	}
	defer clear(s.row)
	width := len(result.Columns)
	for i := range result.RowCount {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.decodeRow(ctx, result.Cells[i*width:]); err != nil {
			return err
		}
		if err := consume(s.row); err != nil {
			return err
		}
	}
	// The final import may cancel the demand without returning an error.
	return ctx.Err()
}

func (s *postgresFDWScan) ReScanForeignBatch(ctx context.Context, _ catalog.ForeignScanParameters) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if s.closed || s.failed {
		return false, errors.New("stuntgres: postgres_fdw scan cannot rewind")
	}
	if s.tx.lease == nil {
		return false, errPostgresFDWTransactionSettled
	}
	// The projection query has no remote parameters. Reuse the first
	// batch, or recreate the cursor on the next demand if it has advanced.
	if s.fetches < 2 {
		return true, nil
	}
	if err := s.closeCursor(ctx); err != nil {
		return false, err
	}
	s.fetches, s.exhausted = 0, false
	return false, nil
}

func (s *postgresFDWScan) ReScanForeignScan(ctx context.Context, params catalog.ForeignScanParameters) error {
	reuse, err := s.ReScanForeignBatch(ctx, params)
	if err != nil {
		return err
	}
	s.index = 0
	clear(s.row)
	if !reuse {
		s.result = catalog.ExternalSQLResult{}
	}
	return nil
}

func (s *postgresFDWScan) EndForeignScan(ctx context.Context) error {
	if s.closed {
		return nil
	}
	s.closed = true
	s.result, s.row = catalog.ExternalSQLResult{}, nil
	s.byteaColumns = nil
	if !s.cursorOpen || s.failed || s.tx.lease == nil {
		return nil // Statement rollback or physical discard owns any remaining cursor.
	}
	return s.closeCursor(ctx)
}
