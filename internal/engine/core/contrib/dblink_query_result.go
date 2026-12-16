package contrib

import (
	"context"
	"errors"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// dblinkQueryResult decodes every tuple batch, even one that will be replaced
// by a later result. Only the retained batch owns composite rows. A local
// codec/type failure always wins over a trailing remote SQL diagnostic.
func dblinkQueryResult(ctx context.Context, view catalog.Read, shape *sqltype.Descriptor, input sqltype.InputEnvironment, results []catalog.ExternalSQLResult, terminal *sqlstate.Error, name string, named, fail bool) ([]sqltype.Value, *sqlstate.Error, error) {
	last := len(results) - 1
	keep := last
	if terminal == nil {
		if last < 0 {
			return nil, nil, errors.New("stuntgres: external SQL returned no query result")
		}
		if r := results[last]; !r.Tuple && r.CommandTag == "" && r.RowsAffected == 0 {
			terminal = dblinkSQLError("08006", "could not obtain message string for remote error")
		}
	}
	if terminal != nil {
		keep = -1
	}
	for i, r := range results {
		if !r.Tuple && r.CommandTag == "" && r.RowsAffected != 0 {
			return nil, nil, errors.New("stuntgres: external SQL result has no command tag")
		}
		if terminal != nil && !fail && r.Tuple {
			keep = i
		}
	}
	var rows []sqltype.Value
	overlay := false
	for i, r := range results {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if !r.Tuple {
			if i == keep {
				row, err := dblinkCommandResult(ctx, view, shape, input, r.CommandTag)
				if err != nil {
					return nil, nil, err
				}
				rows = []sqltype.Value{row}
			}
			continue
		}
		if shape.IsDeferredRecord() {
			return nil, nil, dblinkSQLError("0A000", "function returning record called in context that cannot accept type record")
		}
		if len(r.Columns) != shape.CompositeLen() {
			return nil, nil, dblinkSQLError("42804", "remote query result rowtype does not match the specified FROM clause rowtype")
		}
		if r.RowCount == 0 {
			continue
		}
		if !overlay {
			var err error
			overlay, err = dblinkRemoteInput(&input, r)
			if err != nil {
				return nil, nil, err
			}
		}
		batch, err := dblinkTupleRows(ctx, shape, input, r, i == keep)
		if err != nil {
			return nil, nil, err
		}
		if i == keep {
			rows = batch
		}
	}
	if terminal == nil {
		return rows, nil, nil
	}
	return rows, dblinkQueryDiagnostic(terminal, name, named, fail), nil
}

func dblinkTupleRows(ctx context.Context, shape *sqltype.Descriptor, input sqltype.InputEnvironment, r catalog.ExternalSQLResult, retain bool) ([]sqltype.Value, error) {
	var rows, fields []sqltype.Value
	if retain {
		rows = make([]sqltype.Value, r.RowCount)
		fields = make([]sqltype.Value, len(r.Cells))
	}
	width := len(r.Columns)
	for i := range r.RowCount {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		from := i * width
		for j, cell := range r.Cells[from : from+width] {
			usage := shape.CompositeMember(j).Usage
			var value sqltype.Value
			var err error
			if cell.Null {
				value = sqltype.Null(usage.Type)
				err = usage.Type.CheckDomainInput(ctx, value, input)
			} else {
				value, err = usage.Type.InputWithEnvironment(ctx, cell.Text, usage.Typmod, input)
			}
			if err != nil {
				return nil, err
			}
			if retain {
				fields[from+j] = value
			}
		}
		if retain {
			end := from + width
			var err error
			rows[i], err = sqltype.OwnedCompositeValue(shape, fields[from:end:end])
			if err != nil {
				return nil, err
			}
		}
	}
	return rows, nil
}

func dblinkRemoteInput(input *sqltype.InputEnvironment, r catalog.ExternalSQLResult) (bool, error) {
	date, interval := input.DateStyle, input.IntervalStyle
	if r.DateStyle != "" {
		var detail string
		date, detail = sqltype.ParseDateStyle(r.DateStyle, date, date)
		if detail != "" {
			return false, errors.New("stuntgres: invalid external SQL DateStyle: " + detail)
		}
	}
	switch r.IntervalStyle {
	case "":
	case "postgres", "postgres_verbose", "sql_standard", "iso_8601":
		interval = sqltype.ParseIntervalStyle(r.IntervalStyle)
	default:
		return false, errors.New("stuntgres: invalid external SQL IntervalStyle")
	}
	// PostgreSQL only starts its save level once a received setting differs;
	// until then first rows of later batches may see different parameters.
	changed := date != input.DateStyle || interval != input.IntervalStyle
	input.DateStyle, input.IntervalStyle = date, interval
	return changed, nil
}

func dblinkCommandResult(ctx context.Context, view catalog.Read, shape *sqltype.Descriptor, input sqltype.InputEnvironment, tag string) (sqltype.Value, error) {
	mismatch := func(detail string) error {
		diagnostic := dblinkSQLError("42804", "function return row and query-specified return row do not match")
		diagnostic.Detail = detail
		return diagnostic
	}
	text, _ := view.LookupType(sqltype.Text)
	value := sqltype.String(text, tag)
	if shape.IsDeferredRecord() {
		status, err := sqltype.RecordShape([]sqltype.CompositeMember{{Attribute: 1, Name: "status", Usage: text.Usage()}})
		if err != nil {
			return sqltype.Value{}, err
		}
		row, err := sqltype.OwnedCompositeValue(status, []sqltype.Value{value})
		if err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.RecordValue(shape, row)
	}
	if shape.CompositeLen() != 1 {
		return sqltype.Value{}, mismatch(fmt.Sprintf("Returned row contains 1 attribute, but query expects %d.", shape.CompositeLen()))
	}
	target := shape.CompositeMember(0).Usage.Type
	if target != text {
		if _, ok := catalog.ImplicitBinaryCast(view, sqltype.Text, target.ID()); !ok {
			name := target.DiagnosticName()
			if !target.IsBuiltin() && input.TypeDiagnosticName != nil {
				if visible := input.TypeDiagnosticName(target.ID()); visible != "" {
					name = visible
				}
			}
			return sqltype.Value{}, mismatch("Returned type text at ordinal position 1, but query expects " + name + ".")
		}
		binary, err := sqltype.PlanBinaryCoercion(text, target)
		if err != nil {
			return sqltype.Value{}, err
		}
		value, err = binary.Apply(ctx, value)
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	return sqltype.OwnedCompositeValue(shape, []sqltype.Value{value})
}

func dblinkQueryDiagnostic(upstream *sqlstate.Error, name string, named, fail bool) *sqlstate.Error {
	severity := "ERROR"
	if !fail {
		severity = "NOTICE"
	}
	if remote.EndsRemoteSession(upstream) {
		upstream = dblinkLostSession(upstream)
	}
	context := upstream.Context
	if context != "" {
		context += "\n"
	}
	if named {
		context += `while executing query on dblink connection named "` + name + `"`
	} else {
		context += "while executing query on unnamed dblink connection"
	}
	return &sqlstate.Error{
		Severity: severity, SeverityUnlocalized: severity,
		Code: upstream.Code, Message: upstream.Message, Detail: upstream.Detail,
		Hint: upstream.Hint, Context: context,
	}
}

// dblinkLostSession projects what dblink reports after the server ends the
// session: the connection's accumulated message, without the server's fields.
func dblinkLostSession(fatal *sqlstate.Error) *sqlstate.Error {
	message := fatal.Severity + ":  " + fatal.Message
	for _, field := range []struct{ label, text string }{
		{"DETAIL", fatal.Detail}, {"HINT", fatal.Hint}, {"CONTEXT", fatal.Context},
	} {
		if field.text != "" {
			message += "\n" + field.label + ":  " + field.text
		}
	}
	return &sqlstate.Error{Code: "08006", Message: message +
		"\nserver closed the connection unexpectedly\n\tThis probably means the server terminated abnormally" +
		"\n\tbefore or while processing the request.\ninvalid socket"}
}

// DblinkQueryResult is the temporary exported entry point for core's
// dblink_query body; DBLINK-HOME-REST moves it and deletes this wrapper.
func DblinkQueryResult(ctx context.Context, view catalog.Read, shape *sqltype.Descriptor, input sqltype.InputEnvironment, results []catalog.ExternalSQLResult, terminal *sqlstate.Error, name string, named, fail bool) ([]sqltype.Value, *sqlstate.Error, error) {
	return dblinkQueryResult(ctx, view, shape, input, results, terminal, name, named, fail)
}
