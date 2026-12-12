package extension

import "fmt"

// btreeGiSTScriptLines locates the released btree_gist--1.2.sql statements.
var btreeGiSTScriptLines = map[string]struct{ operator, class int }{
	"int2": {142, 375}, "int4": {154, 447}, "int8": {166, 520},
	"float4": {118, 592}, "float8": {130, 664}, "numeric": {0, 1385},
	"text": {0, 1242}, "bpchar": {0, 1265}, "bytea": {0, 1324},
	"cash": {94, 1103}, "bit": {0, 1445}, "vbit": {0, 1468},
	"date": {106, 952}, "time": {202, 857}, "timetz": {0, 881},
	"timestamp": {214, 751}, "timestamptz": {226, 775}, "interval": {178, 1030},
	"oid": {190, 298}, "macaddr": {0, 1171}, "inet": {0, 1529}, "cidr": {0, 1551},
}

// scriptType is the input type as the released script's parsed declaration
// prints it: grammar keywords (NUMERIC, BIT, TIME, TIMESTAMP, INTERVAL) carry a qualified name.
func (c btreeGiSTClassSpec) scriptType() string {
	switch c.suffix {
	case "numeric":
		return "pg_catalog.numeric"
	case "cash":
		return "money"
	case "bit":
		return "pg_catalog.bit"
	case "vbit":
		return "varbit"
	case "enum":
		return "anyenum"
	case "time":
		return "pg_catalog.time"
	case "timestamp":
		return "pg_catalog.timestamp"
	case "interval":
		return "pg_catalog.interval"
	default:
		return c.suffix
	}
}

func (c btreeGiSTClassSpec) operatorArgType() string {
	if c.suffix == "cash" {
		return "money"
	}
	return c.suffix
}

func (c btreeGiSTClassSpec) operatorContext() string {
	return fmt.Sprintf("SQL statement \"CREATE OPERATOR <-> (\n\tLEFTARG = %[1]s,\n\tRIGHTARG = %[1]s,\n\tPROCEDURE = %[2]s,\n\tCOMMUTATOR = '<->'\n)\"\nextension script file \"btree_gist--1.2.sql\", near line %[3]d",
		c.operatorArgType(), c.distanceFunc(), btreeGiSTScriptLines[c.suffix].operator)
}

func (c btreeGiSTClassSpec) classContext() string {
	script, line := "btree_gist--1.2.sql", btreeGiSTScriptLines[c.suffix].class
	sqlType, funcPrefix, shared, consistentArg := c.suffix, c.suffix, c.suffix, c.suffix
	notEqual, decompress, fetch, storage, opPad, opEqPad := "", "gbt_decompress", "", "\t\t", "  ", " "
	switch c.suffix {
	case "bool":
		script, line = "btree_gist--1.6--1.7.sql", 60
		notEqual, fetch = "\tOPERATOR\t6\t<> ,\n", "\tFUNCTION\t9   gbt_bool_fetch (internal),\n"
	case "numeric", "text", "bytea", "bit":
		decompress, storage = "gbt_var_decompress", "\t\t\t"
	case "bpchar":
		decompress, storage = "gbt_var_decompress", "\t\t\t"
		shared, consistentArg = "text", "bpchar "
	case "cash":
		sqlType, consistentArg, opPad = "money", "money", " "
	case "vbit":
		sqlType, funcPrefix, shared, consistentArg = "varbit", "bit", "bit", "bit"
		decompress, storage = "gbt_var_decompress", "\t\t\t"
	case "enum":
		script, line = "btree_gist--1.4--1.5.sql", 50
		sqlType, consistentArg = "anyenum", "anyenum"
	case "timestamp":
		funcPrefix, shared = "ts", "ts"
	case "timestamptz":
		funcPrefix, shared = "tstz", "ts"
	case "timetz":
		shared, opPad, opEqPad = "time", "   ", "  "
	case "interval":
		funcPrefix, shared, decompress, opPad = "intv", "intv", "gbt_intv_decompress", " "
	case "macaddr":
		funcPrefix, shared, opPad = "macad", "macad", " "
	case "inet":
		opPad, opEqPad = "   ", "  "
	case "cidr":
		funcPrefix, shared, consistentArg = "inet", "inet", "inet"
		opPad, opEqPad = "  (inet, inet)  ", " (inet, inet)  "
	case "uuid":
		script, line = "btree_gist--1.2--1.3.sql", 45
		opPad, opEqPad = "   ", "  "
	case "macaddr8":
		script, line = "btree_gist--1.3--1.4.sql", 45
		funcPrefix, shared, opPad = "macad8", "macad8", " "
	}
	return fmt.Sprintf(`SQL statement "CREATE OPERATOR CLASS gist_%[1]s_ops
DEFAULT FOR TYPE %[2]s USING gist
AS
	OPERATOR	1	<%[12]s,
	OPERATOR	2	<=%[14]s,
	OPERATOR	3	=%[12]s,
	OPERATOR	4	>=%[14]s,
	OPERATOR	5	>%[12]s,
%[3]s	FUNCTION	1	gbt_%[4]s_consistent (internal, %[5]s, int2, oid, internal),
	FUNCTION	2	gbt_%[13]s_union (internal, internal),
	FUNCTION	3	gbt_%[4]s_compress (internal),
	FUNCTION	4	%[6]s (internal),
	FUNCTION	5	gbt_%[13]s_penalty (internal, internal, internal),
	FUNCTION	6	gbt_%[13]s_picksplit (internal, internal),
	FUNCTION	7	gbt_%[13]s_same (%[7]s, %[7]s, internal),
%[8]s	STORAGE%[9]s%[7]s"
extension script file "%[10]s", near line %[11]d`,
		c.suffix, sqlType, notEqual, funcPrefix, consistentArg, decompress, btreeGiSTKeys[c.key].name, fetch, storage, script, line, opPad, shared, opEqPad)
}
