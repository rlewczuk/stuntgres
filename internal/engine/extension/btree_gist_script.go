package extension

import "fmt"

// btreeGiSTScriptLines locates the released btree_gist--1.2.sql statements.
var btreeGiSTScriptLines = map[string]struct{ operator, class int }{
	"int2": {142, 375}, "int4": {154, 447}, "int8": {166, 520},
	"float4": {118, 592}, "float8": {130, 664}, "numeric": {0, 1385},
	"text": {0, 1242}, "bpchar": {0, 1265}, "bytea": {0, 1324},
}

// scriptType is the input type as the released script's parsed declaration
// prints it: only NUMERIC is a grammar keyword with a qualified name.
func (c btreeGiSTClassSpec) scriptType() string {
	if c.suffix == "numeric" {
		return "pg_catalog.numeric"
	}
	return c.suffix
}

func (c btreeGiSTClassSpec) operatorContext() string {
	return fmt.Sprintf("SQL statement \"CREATE OPERATOR <-> (\n\tLEFTARG = %[1]s,\n\tRIGHTARG = %[1]s,\n\tPROCEDURE = %[1]s_dist,\n\tCOMMUTATOR = '<->'\n)\"\nextension script file \"btree_gist--1.2.sql\", near line %[2]d",
		c.suffix, btreeGiSTScriptLines[c.suffix].operator)
}

func (c btreeGiSTClassSpec) classContext() string {
	script, line := "btree_gist--1.2.sql", btreeGiSTScriptLines[c.suffix].class
	notEqual, decompress, fetch, storage := "", "gbt_decompress", "", "\t\t"
	shared, consistentArg := c.suffix, c.suffix
	switch c.suffix {
	case "bool":
		script, line = "btree_gist--1.6--1.7.sql", 60
		notEqual, fetch = "\tOPERATOR\t6\t<> ,\n", "\tFUNCTION\t9   gbt_bool_fetch (internal),\n"
	case "numeric", "text", "bytea":
		decompress, storage = "gbt_var_decompress", "\t\t\t"
	case "bpchar":
		decompress, storage = "gbt_var_decompress", "\t\t\t"
		shared, consistentArg = "text", "bpchar "
	}
	return fmt.Sprintf(`SQL statement "CREATE OPERATOR CLASS gist_%[1]s_ops
DEFAULT FOR TYPE %[1]s USING gist
AS
	OPERATOR	1	<  ,
	OPERATOR	2	<= ,
	OPERATOR	3	=  ,
	OPERATOR	4	>= ,
	OPERATOR	5	>  ,
%[2]s	FUNCTION	1	gbt_%[1]s_consistent (internal, %[9]s, int2, oid, internal),
	FUNCTION	2	gbt_%[10]s_union (internal, internal),
	FUNCTION	3	gbt_%[1]s_compress (internal),
	FUNCTION	4	%[3]s (internal),
	FUNCTION	5	gbt_%[10]s_penalty (internal, internal, internal),
	FUNCTION	6	gbt_%[10]s_picksplit (internal, internal),
	FUNCTION	7	gbt_%[10]s_same (%[4]s, %[4]s, internal),
%[5]s	STORAGE%[6]s%[4]s"
extension script file "%[7]s", near line %[8]d`,
		c.suffix, notEqual, decompress, btreeGiSTKeys[c.key].name, fetch, storage, script, line, consistentArg, shared)
}
