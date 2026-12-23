package stored

import (
	"fmt"
	"strings"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/parser"
)

var catalogQualifiedBuiltinNames = map[string]struct{}{
	"pg_wal_lsn_diff":                     {},
	"pg_logical_emit_message":             {},
	"pg_promote":                          {},
	"pg_backup_start":                     {},
	"pg_backup_stop":                      {},
	"pg_restore_relation_stats":           {},
	"pg_clear_relation_stats":             {},
	"pg_restore_attribute_stats":          {},
	"pg_clear_attribute_stats":            {},
	"pg_create_physical_replication_slot": {},
	"pg_create_logical_replication_slot":  {},
	"pg_drop_replication_slot":            {},
	"pg_copy_physical_replication_slot":   {},
	"pg_copy_logical_replication_slot":    {},
	"pg_replication_slot_advance":         {},
	"pg_wal_summary_contents":             {},
	"pg_get_acl":                          {},
	"make_date":                           {},
	"make_time":                           {},
	"make_timestamp":                      {},
	"make_timestamptz":                    {},
	"make_interval":                       {},
	"json_strip_nulls":                    {},
	"jsonb_strip_nulls":                   {},
	"json_extract_path":                   {},
	"json_extract_path_text":              {},
	"jsonb_extract_path":                  {},
	"jsonb_extract_path_text":             {},
	"jsonb_delete":                        {},
}

func isCatalogQualifiedBuiltin(name string) bool {
	if _, ok := catalogQualifiedBuiltinNames[name]; ok {
		return true
	}
	return parser.ACLValueFunctionName(name) ||
		parser.ObjectAddressFunctionName(name) ||
		parser.RegexpFunctionName(name) ||
		parser.JSONBSetFunctionName(name) ||
		parser.JSONBPathQueryFunctionName(name)
}

var deparseBareBuiltinNames = map[string]struct{}{
	"num_nulls":        {},
	"num_nonnulls":     {},
	"convert":          {},
	"convert_from":     {},
	"convert_to":       {},
	"encode":           {},
	"decode":           {},
	"lpad":             {},
	"rpad":             {},
	"repeat":           {},
	"reverse":          {},
	"ascii":            {},
	"chr":              {},
	"to_ascii":         {},
	"unistr":           {},
	"unicode_assigned": {},
	"bit_count":        {},
	"get_bit":          {},
	"get_byte":         {},
	"set_bit":          {},
	"set_byte":         {},
}

var alwaysCatalogQualifiedBuiltinNames = map[string]struct{}{
	"btrim":            {},
	"ltrim":            {},
	"rtrim":            {},
	"normalize":        {},
	"is_normalized":    {},
	"lower":            {},
	"upper":            {},
	"casefold":         {},
	"initcap":          {},
	"bit_length":       {},
	"char_length":      {},
	"character_length": {},
	"length":           {},
	"octet_length":     {},
	"strpos":           {},
	"overlay":          {},
	"replace":          {},
	"translate":        {},
	"starts_with":      {},
	"isempty":          {},
	"lower_inc":        {},
	"upper_inc":        {},
	"lower_inf":        {},
	"upper_inf":        {},
	"range_merge":      {},
}

var deparseIdentifierBuiltinNames = map[string]struct{}{
	"generate_series":     {},
	"generate_subscripts": {},
	"format":              {},
	"json_object":         {},
	"jsonb_object":        {},
}

func isDeparseIdentifierBuiltin(name string) bool {
	if _, ok := deparseIdentifierBuiltinNames[name]; ok {
		return true
	}
	return functions.StringVariadicFunctionName(name) ||
		parser.JSONFunctionName(name) ||
		functions.JSONCreateKind(name) != 0
}

var catalogQualifiedVariadicBuiltinNames = map[string]struct{}{
	"pg_restore_relation_stats":  {},
	"pg_restore_attribute_stats": {},
	"json_strip_nulls":           {},
	"jsonb_strip_nulls":          {},
	"json_extract_path":          {},
	"json_extract_path_text":     {},
	"jsonb_extract_path":         {},
	"jsonb_extract_path_text":    {},
	"jsonb_delete":               {},
}

func isCatalogQualifiedVariadicBuiltin(name string) bool {
	if _, ok := catalogQualifiedVariadicBuiltinNames[name]; ok {
		return true
	}
	return parser.JSONBSetFunctionName(name) || parser.JSONBPathQueryFunctionName(name)
}

// functionExprSQL is the parser.FunctionExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) functionExprSQL(e parser.FunctionExpr) (string, error) {
	if captured, projected := f.v.parts.Capture.Composites[f.path]; projected {
		if captured.Kind != analyze.CompositeSelection || len(e.Args) != 1 {
			return "", fmt.Errorf("stuntgres: invalid frozen functional projection")
		}
		base, err := f.child(e.Args[0])
		if err != nil {
			return "", err
		}
		fields, err := f.v.frozenCompositeFields(f.ctx, f.catalogView, captured, base)
		if err != nil {
			return "", err
		}
		return fields[0], nil
	}
	name := e.Name.Parts[len(e.Name.Parts)-1].Text
	if member, selected := functions.UUIDOsspLookup(name); selected && member.Signature != "" {
		return f.uuidOsspCallSQL(e)
	}
	if tablefuncCrosstabRecipe(e) {
		qualified, err := f.v.tablefuncCrosstabRecipeName(f.catalogView, f.path)
		if err != nil {
			return "", err
		}
		text, err := f.args(e.Args)
		return qualified + "(" + text + ")", err
	}
	if name == "pgrowlocks" {
		qualified, err := f.v.pgrowlocksRecipeName(f.catalogView, f.path)
		if err != nil {
			return "", err
		}
		text, err := f.args(e.Args)
		return qualified + "(" + text + ")", err
	}
	if pgStatStatementsRecipe(e) {
		qualified, err := f.v.pgStatStatementsRecipeName(f.catalogView, f.path)
		if err != nil {
			return "", err
		}
		text, err := f.args(e.Args)
		return qualified + "(" + text + ")", err
	}
	if name == "generate_subscripts" && !f.v.Presentation.Deparse {
		return f.generateSubscriptsSQL(e)
	}
	if name == "parse_ident" || parser.ArrayTransformFunctionName(name) || parser.ArraySearchFunctionName(name) || parser.ArrayInspectFunctionName(name) {
		return f.selectedArgumentsCallSQL(e, name)
	}
	if e.Syntax == parser.SimilarEscapeFunctionSyntax {
		return f.similarEscapeSQL(e)
	}
	if f.v.parts.Capture.SimilarSubstrings[f.path] {
		return f.similarSubstringSQL(e, name)
	}
	if f.v.parts.Capture.PosixSubstrings[f.path] {
		return f.posixSubstringSQL(e, name)
	}
	if name == "overlaps" {
		ordinary := "pg_catalog.overlaps"
		if f.v.Presentation.Deparse {
			ordinary = catalog.QuoteIdentifier(name)
		}
		return RenderOverlapsCall(e.Syntax, e.Args, ordinary, func(_ int, arg parser.Expr) (string, error) { return f.child(arg) })
	}
	if parser.IdentityFunctionName(name) && len(e.Args) == 0 {
		// A bound identity call is a pg_catalog builtin. In particular,
		// decoded quoted keyword names cannot be replayed unqualified.
		return "pg_catalog." + name + "()", nil
	}
	if functions.VersionInformationKindForName(name) != 0 && len(e.Args) == 0 {
		if f.v.Presentation.Deparse {
			return name + "()", nil
		}
		return "pg_catalog." + name + "()", nil
	}
	if functions.TransactionTimeKindForName(name) != 0 && len(e.Args) == 0 {
		if f.v.Presentation.Deparse {
			return name + "()", nil
		}
		return "pg_catalog." + name + "()", nil
	}
	if e.StringSyntax == parser.TrimStringSyntax {
		return f.trimSyntaxSQL(e, name)
	}
	if e.Syntax == parser.SQLFunctionSyntax && name == "extract" {
		return f.extractSyntaxSQL(e)
	}
	if e.Syntax == parser.SQLFunctionSyntax {
		// Render every argument in order before the keyword spelling.
		parts := make([]string, len(e.Args))
		for i, arg := range e.Args {
			text, err := f.child(arg)
			if err != nil {
				return "", err
			}
			parts[i] = text
		}
		pieces, err := functions.SyntaxPieces(name, len(parts))
		if err != nil {
			return "", err
		}
		return templateSQL(pieces, nil, parts, "", "stuntgres: invalid stored syntax argument", &templateWordPolicy{kind: templateWordRaw})
	}
	if name == "position" {
		text, err := f.args(e.Args)
		return "pg_catalog.position(" + text + ")", err
	}
	if (name == "format" || functions.StringVariadicFunctionName(name) || functions.JSONCreateKind(name) != 0) && e.Variadic {
		return f.variadicCallSQL(e, name)
	}
	if isCatalogQualifiedBuiltin(name) {
		return f.catalogQualifiedCallSQL(e, name)
	}
	text, err := f.args(e.Args)
	switch name {
	case "pg_sleep", "pg_sleep_for", "pg_sleep_until":
		if err != nil {
			return "", err
		}
		if f.v.Presentation.Deparse {
			if usage, ok := f.v.parts.Capture.CastUsages[f.path]; ok {
				r := Deparser{Catalog: f.catalogView, Path: f.v.Presentation.Path, Pretty: f.v.Presentation.Pretty}
				simple := false
				switch e.Args[0].(type) {
				case parser.LiteralExpr, parser.TypedLiteralExpr, parser.ColumnExpr, parser.CastExpr:
					simple = true
				}
				text, err = r.cast(text, usage, simple)
			}
			return name + "(" + text + ")", err
		}
		return "pg_catalog." + name + "(" + text + ")", err
	case "left", "right", "substring", "substr":
		functionName := "pg_catalog." + catalog.QuoteIdentifier(name)
		if f.v.Presentation.Deparse {
			functionName = f.v.Presentation.identifier(name)
		}
		return functionName + "(" + text + ")", err
	}
	if _, ok := deparseBareBuiltinNames[name]; ok {
		if f.v.Presentation.Deparse {
			return name + "(" + text + ")", err
		}
		return "pg_catalog." + name + "(" + text + ")", err
	}
	if _, ok := alwaysCatalogQualifiedBuiltinNames[name]; ok {
		return "pg_catalog." + name + "(" + text + ")", err
	}
	if isDeparseIdentifierBuiltin(name) {
		functionName := "pg_catalog." + name
		if f.v.Presentation.Deparse {
			functionName = f.v.Presentation.identifier(name)
		}
		return functionName + "(" + text + ")", err
	}
	return catalog.ObjectNameText(e.Name) + "(" + text + ")", err
}

// uuidOsspCallSQL renders a call of a uuid-ossp member with the formal labels of its captured arguments.
func (f *expressionSQLFrame) uuidOsspCallSQL(e parser.FunctionExpr) (string, error) {
	// Captured arguments retain lexical order. Preserve formal labels
	// instead of replaying a reordered named call as positional input.
	// Rendering operands in that same order also preserves capture ordinals.
	parts := make([]string, len(e.Args))
	identifier := catalog.QuoteIdentifier
	if f.v.Presentation.Deparse {
		identifier = f.v.Presentation.identifier
	}
	for i, arg := range e.Args {
		text, err := f.operand(arg, DeparseParent{functionArgument: true})
		if err != nil {
			return "", err
		}
		if i < len(e.ArgNames) && e.ArgNames[i].Text != "" {
			text = identifier(e.ArgNames[i].Text) + " => " + text
		}
		parts[i] = text
	}
	return catalog.ObjectNameText(e.Name) + "(" + strings.Join(parts, ", ") + ")", nil
}

// generateSubscriptsSQL renders a generate_subscripts call for Dump, keeping the captured array argument.
func (f *expressionSQLFrame) generateSubscriptsSQL(e parser.FunctionExpr) (string, error) {
	parts := make([]string, len(e.Args))
	for i, arg := range e.Args {
		var text string
		var err error
		if i == 0 {
			argumentPath := f.path
			argumentPath.Argument = 0
			text, err = f.v.subscriptsArraySQLAt(f.ctx, f.catalogView, arg, argumentPath, f.ordinal)
		} else {
			text, err = f.operand(arg, DeparseParent{functionArgument: true})
		}
		if err != nil {
			return "", err
		}
		parts[i] = text
	}
	return "pg_catalog.generate_subscripts(" + strings.Join(parts, ", ") + ")", nil
}

// selectedArgumentsCallSQL renders parse_ident and the array functions with the casts of their selected arguments.
func (f *expressionSQLFrame) selectedArgumentsCallSQL(e parser.FunctionExpr, name string) (string, error) {
	parts := make([]string, len(e.Args))
	for i, arg := range e.Args {
		text, err := f.selectedOperand(i, arg, DeparseParent{functionArgument: true})
		if err != nil {
			return "", err
		}
		if len(e.ArgNames) != 0 && e.ArgNames[i].Text != "" {
			text = catalog.QuoteIdentifier(e.ArgNames[i].Text) + " => " + text
		}
		parts[i] = text
	}
	functionName := "pg_catalog." + name
	if f.v.Presentation.Deparse {
		functionName = f.v.Presentation.identifier(name)
	}
	return functionName + "(" + strings.Join(parts, ", ") + ")", nil
}

// similarEscapeSQL renders the SIMILAR ... ESCAPE function syntax.
func (f *expressionSQLFrame) similarEscapeSQL(e parser.FunctionExpr) (string, error) {
	if len(e.Args) < 1 || len(e.Args) > 2 {
		return "", fmt.Errorf("stuntgres: invalid stored SIMILAR normalizer arity")
	}
	pattern, err := f.child(e.Args[0])
	if err != nil {
		return "", err
	}
	if f.v.Presentation.Deparse {
		if len(e.Args) == 1 {
			return "similar_to_escape(" + pattern + ")", nil
		}
		escape, err := f.child(e.Args[1])
		if err != nil {
			return "", err
		}
		return "similar_to_escape(" + pattern + ", " + escape + ")", nil
	}
	if len(e.Args) == 1 {
		return pattern, nil
	}
	escape, err := f.child(e.Args[1])
	if err != nil {
		return "", err
	}
	return pattern + " ESCAPE " + escape, nil
}

// similarSubstringSQL renders SUBSTRING ... SIMILAR ... ESCAPE.
func (f *expressionSQLFrame) similarSubstringSQL(e parser.FunctionExpr, name string) (string, error) {
	if name != "substring" || len(e.Args) != 3 {
		return "", fmt.Errorf("stuntgres: invalid stored SIMILAR substring occurrence")
	}
	source, err := f.child(e.Args[0])
	if err != nil {
		return "", err
	}
	pattern, err := f.child(e.Args[1])
	if err != nil {
		return "", err
	}
	escape, err := f.child(e.Args[2])
	if err != nil {
		return "", err
	}
	if e.Syntax == parser.SQLFunctionSyntax {
		return "SUBSTRING(" + source + " SIMILAR " + pattern + " ESCAPE " + escape + ")", nil
	}
	functionName := `pg_catalog."substring"`
	if f.v.Presentation.Deparse {
		functionName = `"substring"`
	}
	return functionName + "(" + source + ", " + pattern + ", " + escape + ")", nil
}

// posixSubstringSQL renders the POSIX regular-expression form of SUBSTRING.
func (f *expressionSQLFrame) posixSubstringSQL(e parser.FunctionExpr, name string) (string, error) {
	if name != "substring" || len(e.Args) != 2 {
		return "", fmt.Errorf("stuntgres: invalid stored POSIX substring occurrence")
	}
	source, err := f.child(e.Args[0])
	if err != nil {
		return "", err
	}
	pattern, err := f.child(e.Args[1])
	if err != nil {
		return "", err
	}
	if e.Syntax == parser.SQLFunctionSyntax && !f.v.Presentation.Deparse {
		return "SUBSTRING(" + source + " FROM " + pattern + ")", nil
	}
	functionName := `pg_catalog."substring"`
	if f.v.Presentation.Deparse {
		functionName = `"substring"`
	}
	return functionName + "(" + source + ", " + pattern + ")", nil
}

// trimSyntaxSQL renders the TRIM syntax.
func (f *expressionSQLFrame) trimSyntaxSQL(e parser.FunctionExpr, name string) (string, error) {
	if len(e.Args) < 1 || len(e.Args) > 2 {
		return "", fmt.Errorf("stuntgres: invalid stored TRIM arity")
	}
	source, err := f.child(e.Args[0])
	if err != nil {
		return "", err
	}
	set := ""
	if len(e.Args) == 2 {
		set, err = f.child(e.Args[1])
		if err != nil {
			return "", err
		}
	}
	pieces, err := functions.TrimPieces(name, len(e.Args))
	if err != nil {
		return "", err
	}
	return templateSQL(pieces, nil, []string{source, set}, "", "stuntgres: invalid stored syntax argument", &templateWordPolicy{kind: templateWordRaw})
}

// extractSyntaxSQL renders the EXTRACT syntax.
func (f *expressionSQLFrame) extractSyntaxSQL(e parser.FunctionExpr) (string, error) {
	if len(e.Args) != 2 {
		return "", fmt.Errorf("stuntgres: invalid stored EXTRACT arity")
	}
	field, err := f.child(e.Args[0])
	if err != nil {
		return "", err
	}
	if f.v.Presentation.Deparse {
		literal, ok := e.Args[0].(parser.LiteralExpr)
		if !ok {
			return "", fmt.Errorf("stuntgres: invalid stored EXTRACT field")
		}
		// PG's catalog renderer quotes the field as an identifier. The
		// child call above still advances literal capture.
		field = f.v.Presentation.identifier(literal.Value.Text)
	}
	source, err := f.child(e.Args[1])
	if err != nil {
		return "", err
	}
	return "EXTRACT(" + field + " FROM " + source + ")", nil
}

// variadicCallSQL renders a VARIADIC call of format and the variadic string and JSON constructors.
func (f *expressionSQLFrame) variadicCallSQL(e parser.FunctionExpr, name string) (string, error) {
	parts := make([]string, len(e.Args))
	for i, arg := range e.Args {
		text, err := f.child(arg)
		if err != nil {
			return "", err
		}
		if i == len(e.Args)-1 {
			text = "VARIADIC " + text
		}
		parts[i] = text
	}
	functionName := catalog.ObjectNameText(e.Name)
	if functions.JSONCreateKind(name) != 0 {
		functionName = "pg_catalog." + name
	}
	if f.v.Presentation.Deparse {
		functionName = f.v.Presentation.identifier(name)
	}
	return functionName + "(" + strings.Join(parts, ", ") + ")", nil
}

// catalogQualifiedCallSQL renders the functions that keep a pg_catalog-qualified name and named arguments.
func (f *expressionSQLFrame) catalogQualifiedCallSQL(e parser.FunctionExpr, name string) (string, error) {
	functionName, identifier := "pg_catalog."+name, catalog.QuoteIdentifier
	if f.v.Presentation.Deparse {
		functionName, identifier = f.v.Presentation.identifier(name), f.v.Presentation.identifier
	}
	parts := make([]string, len(e.Args))
	for i, arg := range e.Args {
		text, err := f.operand(arg, DeparseParent{functionArgument: true})
		if err != nil {
			return "", err
		}
		if len(e.ArgNames) > i && e.ArgNames[i].Text != "" {
			text = identifier(e.ArgNames[i].Text) + " => " + text
		}
		if isCatalogQualifiedVariadicBuiltin(name) && e.Variadic && i == len(e.Args)-1 {
			text = "VARIADIC " + text
		}
		parts[i] = text
	}
	return functionName + "(" + strings.Join(parts, ", ") + ")", nil
}
