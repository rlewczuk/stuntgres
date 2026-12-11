package extension

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqltype"
)

var _ catalog.PostgresFDWModifyProvider = (*postgresFDWProvider)(nil)
var _ catalog.ForeignUpdateTargetProvider = (*postgresFDWProvider)(nil)
var _ catalog.ForeignIdentityScan = (*postgresFDWScan)(nil)

const postgresFDWIdentityColumn = "ctid"

type postgresFDWIdentityDescriptor struct{}

var errPostgresFDWIdentity = errors.New("stuntgres: postgres_fdw invalid modification row identity")

func (*postgresFDWProvider) AddForeignUpdateTargets(ctx context.Context, _ catalog.ForeignRequest, operation catalog.ForeignModifyOperation) (catalog.ForeignUpdateTargets, error) {
	if err := ctx.Err(); err != nil {
		return catalog.ForeignUpdateTargets{}, err
	}
	if operation != catalog.ForeignUpdate && operation != catalog.ForeignDelete {
		return catalog.ForeignUpdateTargets{}, errPostgresFDWIdentity
	}
	return catalog.ForeignUpdateTargets{Names: []string{postgresFDWIdentityColumn}, Private: postgresFDWIdentityDescriptor{}}, nil
}

func postgresFDWValidUpdateTargets(targets *catalog.ForeignUpdateTargets) bool {
	_, stock := targets.Private.(postgresFDWIdentityDescriptor)
	return stock && len(targets.Names) == 1 && targets.Names[0] == postgresFDWIdentityColumn
}

func postgresFDWIdentityText(identity catalog.ForeignRowIdentity) (string, error) {
	if len(identity) != 1 {
		return "", errPostgresFDWIdentity
	}
	if token, ok := identity[0].(string); ok && token != "" {
		return token, nil
	}
	return "", errPostgresFDWIdentity
}

func (*postgresFDWProvider) BeginPostgresFDWModify(ctx context.Context, request catalog.ForeignRequest, spec catalog.PostgresFDWModifySpec) (catalog.PostgresFDWModification, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tx, ok := request.Transaction.(*postgresFDWTransaction)
	if !ok || tx.lease == nil {
		return nil, errors.New("stuntgres: postgres_fdw transaction missing")
	}
	connection := tx.lease.ParameterizedConnection()
	if connection == nil {
		return nil, &catalog.ExternalSQLUnavailableError{Capability: "postgres_fdw parameterized remote execution"}
	}
	session, ok := request.ExternalSQL.(catalog.PostgresFDWSession)
	if !ok {
		return nil, &catalog.ExternalSQLUnavailableError{Capability: "postgres_fdw local column input"}
	}
	m, err := newPostgresFDWModify(request, session, spec)
	if err != nil {
		return nil, err
	}
	m.tx, m.connection = tx, connection
	return m, nil
}

// Execution-private layout, SQL and scratch on the already enlisted lease.
// No tuples, callback context or remote statement survives this modification.
type postgresFDWModify struct {
	tx         *postgresFDWTransaction
	connection catalog.ExternalSQLParameterizedConnection
	operation  catalog.ForeignModifyOperation
	tagPrefix  string

	writeSlots []int // In SQL order; -1 emits DEFAULT without binding a parameter.
	rowParams  int
	batchSize  int
	singleSQL  string
	valuesEnd  int
	batchSQL   string
	batchRows  int

	direct     *postgresFDWDirectPlan
	returnCTID bool

	decoder postgresFDWRowDecoder
	row     catalog.ForeignRow
	params  []catalog.ExternalSQLCell
}

func (m *postgresFDWModify) InsertBatchSize() int { return m.batchSize }

func (m *postgresFDWModify) ExecPostgresFDWModify(ctx context.Context, input catalog.PostgresFDWModifyInput, env sqltype.OutputEnvironment) (catalog.PostgresFDWModifyResult, error) {
	clear(m.row)
	if err := ctx.Err(); err != nil {
		return catalog.PostgresFDWModifyResult{}, err
	}
	if m.tx.lease == nil {
		return catalog.PostgresFDWModifyResult{}, errPostgresFDWTransactionSettled
	}
	params, offered, err := m.bind(ctx, input, env)
	defer clear(m.params)
	if err != nil {
		return catalog.PostgresFDWModifyResult{}, err
	}
	query := m.queryForRows(offered)
	results, err := m.connection.ExecuteParams(ctx, query, params)
	if err != nil {
		return catalog.PostgresFDWModifyResult{}, postgresRemoteError(err, query)
	}
	return m.decodeResult(ctx, results, offered)
}

func (m *postgresFDWModify) bind(ctx context.Context, input catalog.PostgresFDWModifyInput, env sqltype.OutputEnvironment) ([]catalog.ExternalSQLCell, int, error) {
	env.DateStyle.Style = 0 // ISO
	env.IntervalStyle = sqltype.IntervalPostgres
	env.ExtraFloatDigits, env.FloatPrecisionSet = max(env.ExtraFloatDigits, 3), true
	env.ByteaOutput = sqltype.ByteaHex
	if m.direct != nil {
		params, err := m.bindDirectModify(ctx, input, env)
		return params, 0, err
	}
	if m.operation == catalog.ForeignInsert {
		n := len(input.InsertRows)
		if n == 0 || n > m.batchSize || len(input.Identity) != 0 || len(input.UpdateRow) != 0 {
			return nil, 0, errors.New("stuntgres: postgres_fdw invalid insert batch")
		}
		if m.rowParams == 0 {
			return nil, n, nil
		}
		params := m.resizeParams(n * m.rowParams)
		for i, row := range input.InsertRows {
			if err := m.bindRow(ctx, params[i*m.rowParams:(i+1)*m.rowParams], row, &env); err != nil {
				return nil, 0, err
			}
		}
		return params, n, nil
	}
	if len(input.InsertRows) != 0 || m.operation == catalog.ForeignDelete && len(input.UpdateRow) != 0 {
		return nil, 0, errors.New("stuntgres: postgres_fdw invalid modification input")
	}
	token, err := postgresFDWIdentityText(input.Identity)
	if err != nil {
		return nil, 0, err
	}
	params := m.resizeParams(1 + m.rowParams)
	params[0] = catalog.ExternalSQLCell{Text: token}
	if err := m.bindRow(ctx, params[1:], input.UpdateRow, &env); err != nil {
		return nil, 0, err
	}
	return params, 1, nil
}

func (m *postgresFDWModify) resizeParams(n int) []catalog.ExternalSQLCell {
	if cap(m.params) < n {
		m.params = make([]catalog.ExternalSQLCell, n)
	} else {
		m.params = m.params[:n]
	}
	return m.params
}

func (m *postgresFDWModify) bindRow(ctx context.Context, params []catalog.ExternalSQLCell, row []sqltype.Value, env *sqltype.OutputEnvironment) error {
	p := 0
	for _, slot := range m.writeSlots {
		if slot < 0 {
			continue
		}
		if slot >= len(row) || row[slot].Type() == nil {
			return errors.New("stuntgres: postgres_fdw missing typed parameter")
		}
		cell, err := postgresFDWBindValue(ctx, row[slot], *env)
		if err != nil {
			return err
		}
		params[p] = cell
		p++
	}
	return nil
}

func postgresFDWBindValue(ctx context.Context, value sqltype.Value, env sqltype.OutputEnvironment) (catalog.ExternalSQLCell, error) {
	if value.IsNull() {
		return catalog.ExternalSQLCell{Null: true}, nil
	}
	text, err := value.Type().OutputWithEnvironment(ctx, value, env)
	return catalog.ExternalSQLCell{Text: text}, err
}

var errPostgresFDWModifyResult = errors.New("stuntgres: postgres_fdw invalid remote modification result")

func (m *postgresFDWModify) decodeResult(ctx context.Context, results []catalog.ExternalSQLResult, offered int) (catalog.PostgresFDWModifyResult, error) {
	if len(results) != 1 {
		return catalog.PostgresFDWModifyResult{}, errPostgresFDWModifyResult
	}
	result := results[0]
	ordinary := len(m.row)
	width := ordinary
	if m.returnCTID {
		width++
	}
	count := result.RowsAffected
	var tag [32]byte
	if count < 0 || m.direct == nil && count > int64(offered) || result.CommandTag != string(strconv.AppendInt(append(tag[:0], m.tagPrefix...), count, 10)) ||
		result.Tuple != (width != 0) || len(result.Columns) != width {
		return catalog.PostgresFDWModifyResult{}, errPostgresFDWModifyResult
	}
	if width == 0 {
		if result.RowCount != 0 || len(result.Cells) != 0 {
			return catalog.PostgresFDWModifyResult{}, errPostgresFDWModifyResult
		}
		return catalog.PostgresFDWModifyResult{Affected: count}, nil
	}
	if count > 1 || result.RowCount != int(count) || len(result.Cells) != result.RowCount*width {
		return catalog.PostgresFDWModifyResult{}, errPostgresFDWModifyResult
	}
	if count == 0 {
		return catalog.PostgresFDWModifyResult{}, nil
	}
	var values catalog.ForeignRow
	if ordinary > 0 {
		if err := m.decoder.decode(ctx, m.tx.lease, m.row, result.Cells[:ordinary]); err != nil {
			return catalog.PostgresFDWModifyResult{}, err
		}
		values = m.row
	}
	var ctid string
	if m.returnCTID {
		cell := result.Cells[ordinary]
		if cell.Null || cell.Text == "" {
			return catalog.PostgresFDWModifyResult{}, errPostgresFDWModifyResult
		}
		ctid = cell.Text
	}
	return catalog.PostgresFDWModifyResult{Affected: count, Values: values, CTID: ctid}, nil
}

func (m *postgresFDWModify) queryForRows(rows int) string {
	if m.direct != nil || rows == 1 {
		return m.singleSQL
	}
	if m.batchRows == rows {
		return m.batchSQL
	}
	var query strings.Builder
	query.WriteString(m.singleSQL[:m.valuesEnd])
	p := m.rowParams
	for i := 1; i < rows; i++ {
		query.WriteString(", ")
		p = postgresFDWAppendInsertRow(&query, m.writeSlots, p)
	}
	query.WriteString(m.singleSQL[m.valuesEnd:])
	m.batchSQL, m.batchRows = query.String(), rows
	return m.batchSQL
}
