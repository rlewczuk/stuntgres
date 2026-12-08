package functions

import (
	"strings"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func releaseJSONFormat(kind int64, written *parser.JSONFormat) (*sqltype.NodeTreePayload, error) {
	var encoding int64
	if written != nil {
		kind = 1
		switch strings.ToLower(strings.ReplaceAll(written.Encoding, "-", "")) {
		case "utf8":
			encoding = 1
		case "utf16":
			encoding = 2
		case "utf32":
			encoding = 3
		}
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonFormat, sqltype.NodeTreeInt(kind), sqltype.NodeTreeInt(encoding), sqltype.NodeTreeLocation())
}

func releaseJSONReturning(usage sqltype.Usage, format int64, written *parser.JSONFormat) (*sqltype.NodeTreePayload, error) {
	f, err := releaseJSONFormat(format, written)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonReturning, sqltype.NodeTreeChild(f), sqltype.NodeTreeType(usage.Type), sqltype.NodeTreeInt(int64(usage.Typmod)))
}

func releaseJSONIO(root *sqltype.NodeTreePayload, target sqltype.Usage, form int64) (*sqltype.NodeTreePayload, error) {
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeCoerceViaIO, sqltype.NodeTreeChild(root), sqltype.NodeTreeType(target.Type),
		sqltype.NodeTreeUint(uint64(target.Collation.ID)), sqltype.NodeTreeInt(form), sqltype.NodeTreeLocation())
}

func releaseJSONFunction(oid uint32, usage sqltype.Usage, inputColl uint32, roots ...*sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
	args, err := sqltype.NewNodeTreeList(roots...)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeFuncExpr, sqltype.NodeTreeUint(uint64(oid)), sqltype.NodeTreeType(usage.Type),
		sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false), sqltype.NodeTreeInt(0),
		sqltype.NodeTreeUint(uint64(usage.Collation.ID)), sqltype.NodeTreeUint(uint64(inputColl)), sqltype.NodeTreeChild(args), sqltype.NodeTreeLocation())
}

func releaseJSONEncoding(b Binder, written *parser.JSONFormat) (*sqltype.NodeTreePayload, error) {
	name := b.Type(sqltype.Name)
	text := "UTF8"
	if written != nil && written.Encoding != "" {
		text = strings.ToUpper(strings.ReplaceAll(written.Encoding, "-", ""))
	}
	usage := name.Usage()
	usage.Collation = sqltype.CollationRef{}
	return sqltype.NewNodeTreeConst(b.Context(), usage, sqltype.String(name, text))
}

// CaptureFormattedJSONArgument retains the original operand beside its
// converted image; native execution only needs the latter.
func CaptureFormattedJSONArgument(b Binder, arg expr.Expr, target sqltype.Usage, written *parser.JSONFormat) (*sqltype.NodeTreePayload, error) {
	raw := releaseRoot(arg)
	if raw == nil || arg.ResultUsage().Type.BaseType().ID() == target.Type.ID() {
		return raw, nil
	}
	source := arg.ResultUsage()
	input := raw
	if source.Type.BaseType().ID() == sqltype.Bytea && target.Type.ID() == sqltype.JSON {
		encoding, err := releaseJSONEncoding(b, written)
		if err != nil {
			return nil, err
		}
		input, err = releaseJSONFunction(1714, b.Type(sqltype.Text).Usage(), 0, raw, encoding)
		if err != nil {
			return nil, err
		}
	}
	var converted *sqltype.NodeTreePayload
	var err error
	if input == raw {
		converted, err = b.CaptureReleaseCoercion(arg, target, sqltype.Explicit, 1)
	} else {
		converted, err = releaseJSONIO(input, target, 1)
	}
	if converted == nil {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	format, err := releaseJSONFormat(0, written)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonValueExpr, sqltype.NodeTreeChild(raw), sqltype.NodeTreeChild(converted), sqltype.NodeTreeChild(format))
}

// CaptureJSONConstructor wraps the actual scalar, aggregate, or window
// analysis result; base is the type of that result before RETURNING coercion.
func CaptureJSONConstructor(b Binder, kind int64, args, function *sqltype.NodeTreePayload, base, returning sqltype.Usage, output *parser.JSONFormat, absent, unique bool) (*sqltype.NodeTreePayload, error) {
	if returning.Type == nil {
		returning = base
	}
	format := int64(1)
	if returning.Type.ID() == sqltype.JSONB {
		format = 2
	}
	ret, err := releaseJSONReturning(returning, format, output)
	if err != nil {
		return nil, err
	}
	var coercion *sqltype.NodeTreePayload
	if base.Type != returning.Type {
		placeholder, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeCaseTestExpr, sqltype.NodeTreeType(base.Type),
			sqltype.NodeTreeInt(int64(base.Typmod)), sqltype.NodeTreeUint(uint64(base.Collation.ID)))
		if err != nil {
			return nil, err
		}
		if returning.Type.ID() == sqltype.Bytea {
			text, e := releaseJSONIO(placeholder, b.Type(sqltype.Text).Usage(), 2)
			if e != nil {
				return nil, e
			}
			encoding, e := releaseJSONEncoding(b, output)
			if e != nil {
				return nil, e
			}
			coercion, err = releaseJSONFunction(1717, returning, 0, text, encoding)
		} else {
			coercion, err = releaseJSONIO(placeholder, returning, 2)
		}
		if err != nil {
			return nil, err
		}
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonConstructorExpr, sqltype.NodeTreeInt(kind), sqltype.NodeTreeChild(args),
		sqltype.NodeTreeChild(function), sqltype.NodeTreeChild(coercion), sqltype.NodeTreeChild(ret),
		sqltype.NodeTreeBool(absent), sqltype.NodeTreeBool(unique), sqltype.NodeTreeLocation())
}

func releaseJSONBehavior(b Binder, behavior parser.SQLJSONBehavior, fallback int64, defaultExpr expr.Expr, result sqltype.Usage) (*sqltype.NodeTreePayload, error) {
	kind := fallback
	if behavior.Kind != "" {
		kind = map[string]int64{"null": 0, "error": 1, "true": 3, "false": 4, "unknown": 5, "empty array": 6, "empty object": 7, "default": 8}[string(behavior.Kind)]
	}
	var root *sqltype.NodeTreePayload
	var value sqltype.Value
	var err error
	switch kind {
	case 0, 2, 5:
		value = sqltype.Null(b.Type(sqltype.Int4))
	case 3, 4:
		value = sqltype.Boolean(b.Type(sqltype.Bool), kind == 3)
	case 6, 7:
		text := "[]"
		if kind == 7 {
			text = "{}"
		}
		value, err = b.Type(sqltype.JSONB).Input(b.Context(), text, -1)
	case 8:
		root = releaseRoot(defaultExpr)
		if root == nil {
			return nil, nil
		}
	}
	if err != nil {
		return nil, err
	}
	coerce := false
	if value.Type() != nil {
		coerce = value.Type() != result.Type && (value.IsNull() || value.Type().ID() == sqltype.JSONB || value.Type().ID() == sqltype.Bool && result.Type.BaseType().ID() != sqltype.Int4)
		if coerce && value.Type().ID() == sqltype.Bool {
			text := "false"
			if kind == 3 {
				text = "true"
			}
			value, err = b.Type(sqltype.JSONB).Input(b.Context(), text, -1)
			if err != nil {
				return nil, err
			}
		}
		root, err = sqltype.NewNodeTreeConst(b.Context(), value.Type().Usage(), value)
		if err != nil {
			return nil, err
		}
	} else if defaultExpr != nil && (defaultExpr.ResultUsage().Type != result.Type || result.Typmod >= 0 && !b.LiteralNull(defaultExpr)) {
		source := defaultExpr.ResultUsage()
		coerce = source.Type.ID() == sqltype.JSONB || b.LiteralNull(defaultExpr) ||
			source.Type.ID() == sqltype.Bool && result.Type.BaseType().ID() != sqltype.Int4
		if !coerce {
			mode := sqltype.Explicit
			if sqltype.StringCategory(result.Type.BaseType().ID()) || result.Type.BaseType().ID() == sqltype.Bit || result.Type.BaseType().ID() == sqltype.VarBit {
				mode = sqltype.Assignment
			}
			root, err = b.CaptureReleaseCoercion(defaultExpr, result, mode, 1)
			if err != nil || root == nil {
				return nil, err
			}
		}
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonBehavior, sqltype.NodeTreeInt(kind), sqltype.NodeTreeChild(root),
		sqltype.NodeTreeBool(coerce), sqltype.NodeTreeLocation())
}
func releaseJSONPath(b Binder, raw parser.SQLJSONQueryExpr, result sqltype.Usage, document *sqltype.NodeTreePayload, args []expr.Expr) (*sqltype.NodeTreePayload, error) {
	path := releaseRoot(args[1])
	if document == nil || path == nil {
		return nil, nil
	}
	input, err := releaseJSONFormat(0, raw.Input)
	if err != nil {
		return nil, err
	}
	var op int64
	switch raw.Kind {
	case "json_query":
		op = 1
	case "json_value":
		op = 2
	case "json_table":
		op = 3
	}
	fmt := int64(0)
	if raw.Returning != nil && op != 2 {
		fmt = 1
		if result.Type.ID() == sqltype.JSONB {
			fmt = 2
		}
	}
	ret, err := releaseJSONReturning(result, fmt, raw.Output)
	if err != nil {
		return nil, err
	}
	passingNames := make([]*sqltype.NodeTreePayload, len(raw.Passing))
	passingValues := make([]*sqltype.NodeTreePayload, len(raw.Passing))
	for i, input := range raw.Passing {
		passingNames[i], err = sqltype.NewNodeTreeString(input.Name.Text)
		if err != nil {
			return nil, err
		}
		passingValues[i], err = releaseJSONPassingValue(b, args[i+2])
		if err != nil {
			return nil, err
		}
		if passingValues[i] == nil {
			return nil, nil
		}
	}
	names, err := sqltype.NewNodeTreeList(passingNames...)
	if err != nil {
		return nil, err
	}
	values, err := sqltype.NewNodeTreeList(passingValues...)
	if err != nil {
		return nil, err
	}
	var empty, onError *sqltype.NodeTreePayload
	index := 2 + len(raw.Passing)
	if op == 1 || op == 2 {
		var value expr.Expr
		if raw.Empty.Default != nil {
			value = args[index]
			index++
		}
		empty, err = releaseJSONBehavior(b, raw.Empty, 0, value, result)
		if err != nil || empty == nil {
			return nil, err
		}
	}
	var value expr.Expr
	if raw.Error.Default != nil {
		value = args[index]
	}
	fallback := [...]int64{4, 0, 0, 6}[op]
	onError, err = releaseJSONBehavior(b, raw.Error, fallback, value, result)
	if err != nil || onError == nil {
		return nil, err
	}
	omit := op == 2 || op == 1 && raw.Quotes == "omit"
	io := op == 2 && result.Type.ID() != sqltype.Text && !result.Type.HasDomainConstraints()
	json := op == 0 && result.Type.ID() != sqltype.Bool || op == 1 && (result.Type.ID() != sqltype.JSONB || omit) || op == 2 && result.Type.HasDomainConstraints()
	var wrapper int64
	if op == 1 {
		wrapper = map[string]int64{"without": 1, "conditional": 2, "unconditional": 3}[raw.Wrapper]
	}
	column := sqltype.NodeTreeNullToken()
	if raw.TableColumn != "" {
		column = sqltype.NodeTreeToken(raw.TableColumn)
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonExpr, sqltype.NodeTreeInt(op), column,
		sqltype.NodeTreeChild(document), sqltype.NodeTreeChild(input), sqltype.NodeTreeChild(path), sqltype.NodeTreeChild(ret),
		sqltype.NodeTreeChild(names), sqltype.NodeTreeChild(values), sqltype.NodeTreeChild(empty), sqltype.NodeTreeChild(onError),
		sqltype.NodeTreeBool(io), sqltype.NodeTreeBool(json), sqltype.NodeTreeInt(wrapper), sqltype.NodeTreeBool(omit),
		sqltype.NodeTreeUint(uint64(result.Collation.ID)), sqltype.NodeTreeLocation())
}

func releaseJSONPassingValue(b Binder, arg expr.Expr) (*sqltype.NodeTreePayload, error) {
	root := releaseRoot(arg)
	if root == nil {
		return nil, nil
	}
	usage := arg.ResultUsage()
	switch usage.Type.ID() {
	case sqltype.Bool, sqltype.Numeric, sqltype.Int2, sqltype.Int4, sqltype.Int8, sqltype.Float4, sqltype.Float8,
		sqltype.Text, sqltype.VarChar, sqltype.Date, sqltype.Time, sqltype.Timetz, sqltype.Timestamp, sqltype.Timestamptz, sqltype.JSONB:
		return root, nil
	}
	if sqltype.StringCategory(usage.Type.ID()) {
		return root, nil
	}
	target := b.Type(sqltype.JSONB).Usage()
	formatted, err := b.CaptureReleaseCoercion(arg, target, sqltype.Explicit, 1)
	if err != nil {
		return nil, err
	}
	if formatted == nil {
		formatted, err = releaseJSONFunction(3787, target, usage.Collation.ID, root)
		if err != nil {
			return nil, err
		}
	}
	format, err := releaseJSONFormat(0, nil)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonValueExpr, sqltype.NodeTreeChild(root), sqltype.NodeTreeChild(formatted), sqltype.NodeTreeChild(format))
}
