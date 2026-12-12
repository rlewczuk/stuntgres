package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Completion follows ordinary call/signature/SRF analysis, but precedes source
// schema expansion. Explicit definitions are occurrence authorities, not aliases.
func (b *Binder) CompleteFunctionDefinitions(raw parser.FunctionExpr, call expr.Expr, definitions []parser.FunctionColumnDefinition) (expr.Expr, error) {
	record, isRecord := call.(functions.JSONRecord)
	jsonb, isJSONB := call.(functions.JSONBRecord)
	routine, isRoutine := call.(plan.SQLRoutineExpr)
	connectby, isConnectby := call.(plan.InstalledConnectbyExpr)
	crosstab, isCrosstab := call.(plan.InstalledTablefuncCrosstabExpr)
	xpathTable, isXPathTable := call.(plan.InstalledXML2XPathTableExpr)
	dblink, isDblink := call.(plan.InstalledDblinkQueryExpr)
	dblinkGetResult, isDblinkGetResult := call.(plan.InstalledDblinkGetResultExpr)
	dblinkFetch, isDblinkFetch := call.(plan.InstalledDblinkFetchExpr)
	buffercache, isBuffercache := call.(plan.InstalledPgBuffercacheExpr)
	// Formal-derived tuples already own their shape, despite prorettype RECORD.
	isRoutine = isRoutine && routine.Procedure.Result == 2249 && !routine.Procedure.RoutineDefinition().DerivedResult()
	anonymous := (isRecord || isJSONB || isRoutine || isConnectby || isCrosstab || isXPathTable || isDblink || isDblinkGetResult || isDblinkFetch || isBuffercache) &&
		call.ResultUsage().Type.ID() == sqltype.Record
	if len(definitions) == 0 {
		if isRecord && anonymous ||
			JSONBRecordUnresolved(call) ||
			isRoutine ||
			isConnectby && !connectby.Defined ||
			(isCrosstab || isXPathTable || isDblink || isDblinkGetResult || isDblinkFetch || isBuffercache) && anonymous {
			return nil, expr.ErrorAt("42601", `a column definition list is required for functions returning "record"`, raw.Pos)
		}
		return call, nil
	}
	if !anonymous {
		return nil, expr.ErrorAt("42601", FunctionColumnDefinitionMessage(call), definitions[0].Name.Pos)
	}
	if isDblink {
		shape, err := b.completeDblinkRecordDefinitions(definitions)
		if err != nil {
			return nil, err
		}
		dblink.Usage = shape.Usage()
		domain := sqltype.ContainsDomainConstraints(shape)
		dblink.Property.DomainDependent = dblink.Property.DomainDependent || domain
		dblink.Property.RuntimeDomainConversion = dblink.Property.RuntimeDomainConversion || domain
		return dblink, nil
	}
	if isDblinkGetResult {
		shape, err := b.completeDblinkRecordDefinitions(definitions)
		if err != nil {
			return nil, err
		}
		dblinkGetResult.Usage = shape.Usage()
		domain := sqltype.ContainsDomainConstraints(shape)
		dblinkGetResult.Property.DomainDependent = dblinkGetResult.Property.DomainDependent || domain
		dblinkGetResult.Property.RuntimeDomainConversion = dblinkGetResult.Property.RuntimeDomainConversion || domain
		return dblinkGetResult, nil
	}
	if isDblinkFetch {
		shape, err := b.completeDblinkRecordDefinitions(definitions)
		if err != nil {
			return nil, err
		}
		dblinkFetch.Usage = shape.Usage()
		domain := sqltype.ContainsDomainConstraints(shape)
		dblinkFetch.Property.DomainDependent = dblinkFetch.Property.DomainDependent || domain
		dblinkFetch.Property.RuntimeDomainConversion = dblinkFetch.Property.RuntimeDomainConversion || domain
		return dblinkFetch, nil
	}
	if isJSONB {
		usage, err := b.BindJSONBRecordDefinition(definitions)
		if err != nil {
			return nil, err
		}
		info := jsonb.Info
		info.Usage = usage
		info.Property.DomainDependent = info.Property.DomainDependent || sqltype.ContainsDomainConstraints(usage.Type)
		jsonb.Definitions, jsonb.Unresolved = true, false
		return jsonb.Reconstruct(info, jsonb.Args)
	}
	members := make([]sqltype.CompositeMember, len(definitions))
	seen := make(map[string]bool, len(definitions))
	for i, definition := range definitions {
		if seen[definition.Name.Text] {
			return nil, sqlstate.New("42701", `column name "`+definition.Name.Text+`" specified more than once`)
		}
		seen[definition.Name.Text] = true
		u, err := b.resolveFunctionColumnUsage(definition, true)
		if err != nil {
			return nil, err
		}
		members[i] = sqltype.CompositeMember{Attribute: int32(i + 1), Name: definition.Name.Text, Usage: u}
		if isCrosstab || isXPathTable || isBuffercache {
			// Installed anonymous providers own definition-only type/collation inputs.
			// Completing another provider's stored occurrence must not add
			// authority to its already captured routine manifest.
			b.Info(u, definition.Name.Pos, expr.Properties{})
		}
	}
	shape, err := sqltype.RecordShape(members)
	if err != nil {
		return nil, err
	}
	if isConnectby {
		connectby.Usage = shape.Usage()
		connectby.Defined = true
		connectby.Property.DomainDependent = connectby.Property.DomainDependent || sqltype.ContainsDomainConstraints(shape)
		connectby.Property.RuntimeDomainConversion = connectby.Property.RuntimeDomainConversion || sqltype.ContainsDomainConstraints(shape)
		return connectby, nil
	}
	if isCrosstab {
		crosstab.Usage = shape.Usage()
		return crosstab, nil
	}
	if isXPathTable {
		xpathTable.Usage = shape.Usage()
		xpathTable.Property.DomainDependent = xpathTable.Property.DomainDependent || sqltype.ContainsDomainConstraints(shape)
		xpathTable.Property.RuntimeDomainConversion = xpathTable.Property.RuntimeDomainConversion || sqltype.ContainsDomainConstraints(shape)
		return xpathTable, nil
	}
	if isBuffercache {
		buffercache.Usage = shape.Usage()
		return buffercache, nil
	}
	if isRoutine {
		routine.Usage = shape.Usage()
		routine.Signature.Result = routine.Usage
		return routine, nil
	}
	info := record.Info
	info.Usage = shape.Usage()
	info.Property.DomainDependent = info.Property.DomainDependent || sqltype.ContainsDomainConstraints(shape)
	info.Property.RuntimeDomainConversion = info.Property.RuntimeDomainConversion || sqltype.ContainsDomainConstraints(shape)
	record.Defined = true
	return record.Reconstruct(info, record.Args)
}

func (b *Binder) completeDblinkRecordDefinitions(definitions []parser.FunctionColumnDefinition) (*sqltype.Descriptor, error) {
	if len(definitions) > 1600 {
		return nil, expr.ErrorAt("54011", "column definition lists can have at most 1600 entries", definitions[0].Name.Pos)
	}
	members := make([]sqltype.CompositeMember, len(definitions))
	names := make(map[string]struct{}, len(definitions))
	duplicate := ""
	for i, definition := range definitions {
		name := definition.Name.Text
		if definition.Type.Setof {
			return nil, expr.ErrorAt("42P16", `column "`+name+`" cannot be declared SETOF`, definition.Name.Pos)
		}
		u, err := b.resolveFunctionColumnUsage(definition, true)
		if err != nil {
			return nil, err
		}
		if _, exists := names[name]; exists && duplicate == "" {
			duplicate = name
		}
		names[name] = struct{}{}
		members[i] = sqltype.CompositeMember{Attribute: int32(i + 1), Name: name, Usage: u}
	}
	if duplicate != "" {
		return nil, sqlstate.New("42701", `column name "`+duplicate+`" specified more than once`)
	}
	for i, member := range members {
		t := member.Usage.Type
		if sqltype.IsPseudo(t.ID()) && t.ID() != sqltype.Record {
			return nil, sqlstate.New("42P16", `column "`+member.Name+`" has pseudo-type `+t.DiagnosticName())
		}
		// Declared inputs are dependencies even if the surrounding query does
		// not project the field and the invocation returns no rows.
		b.Info(member.Usage, definitions[i].Name.Pos, expr.Properties{})
	}
	return sqltype.RecordShape(members)
}

// Record providers resolve members through the same captured input authority.
// Duplicate-name ordering remains with each provider's member loop.
func (b *Binder) resolveFunctionColumnUsage(definition parser.FunctionColumnDefinition, unknownNull bool) (sqltype.Usage, error) {
	u, err := b.Host.ResolveAnnotationType(definition.Type, unknownNull)
	if err != nil {
		return sqltype.Usage{}, err
	}
	u, err = b.Host.ResolveColumnCollation(u, definition.Collation)
	if err != nil {
		return sqltype.Usage{}, err
	}
	if err := b.CaptureTypeInput(u.Type); err != nil {
		return sqltype.Usage{}, err
	}
	return u, nil
}

func functionDefinitionError(message, hint string, pos parser.Position) error {
	err := expr.ErrorAt("42601", message, pos).(*sqlstate.Error)
	err.Hint = hint
	return err
}

func (b *Binder) BindJSONBRecordDefinition(raw []parser.FunctionColumnDefinition) (sqltype.Usage, error) {
	if len(raw) > 1600 {
		return sqltype.Usage{}, expr.ErrorAt("54011", "column definition lists can have at most 1600 entries", raw[0].Name.Pos)
	}
	members := make([]sqltype.CompositeMember, len(raw))
	names := make(map[string]bool, len(raw))
	duplicate := ""
	for i, definition := range raw {
		if names[definition.Name.Text] && duplicate == "" {
			duplicate = definition.Name.Text
		}
		names[definition.Name.Text] = true
		u, err := b.resolveFunctionColumnUsage(definition, false)
		if err != nil {
			return sqltype.Usage{}, err
		}
		// Definition-only members remain dependencies even for empty/NULL calls
		// and when their output is not projected by the surrounding query.
		b.Info(u, definition.Name.Pos, expr.Properties{})
		members[i] = sqltype.CompositeMember{Attribute: int32(i + 1), Name: definition.Name.Text, Usage: u}
	}
	if duplicate != "" {
		return sqltype.Usage{}, sqlstate.New("42701", "column name \""+duplicate+"\" specified more than once")
	}
	shape, err := sqltype.RecordShape(members)
	if err != nil {
		return sqltype.Usage{}, err
	}
	return shape.Usage(), nil
}

func JSONBRecordUnresolved(expr expr.Expr) bool {
	call, ok := expr.(functions.JSONBRecord)
	return ok && call.Unresolved && call.ResultUsage().Type.ID() == sqltype.Record
}
