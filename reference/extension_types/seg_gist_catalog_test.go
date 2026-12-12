package reference_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

type segGiSTCatalogNames struct {
	schema, className, familyName string
}

var segGiSTOriginal = segGiSTCatalogNames{"seg_idx", "gist_seg_ops", "gist_seg_ops"}

func (n segGiSTCatalogNames) segType() string {
	return queryIntLiteral(n.schema+".seg") + "::regtype::oid"
}
func (n segGiSTCatalogNames) namespace() string {
	return queryIntLiteral(n.schema) + "::regnamespace::oid"
}
func (n segGiSTCatalogNames) extension() string {
	return "(SELECT oid FROM pg_extension WHERE extname='seg' AND extnamespace=" + n.namespace() + ")"
}
func (n segGiSTCatalogNames) class() string {
	return "(SELECT oid FROM pg_opclass WHERE opcmethod=783 AND opcnamespace=" + n.namespace() + " AND opcname=" + queryIntLiteral(n.className) + ")"
}
func (n segGiSTCatalogNames) family() string {
	return "(SELECT oid FROM pg_opfamily WHERE opfmethod=783 AND opfnamespace=" + n.namespace() + " AND opfname=" + queryIntLiteral(n.familyName) + ")"
}

func segGiSTRelationOID(name string) string {
	return queryIntLiteral("public."+name) + "::regclass::oid"
}

// Resolve each generated address in its own live catalog. Read indclass from
// the index independently, so equality of two catalog names cannot mask a
// missing or incorrectly bound logical index.
func (n segGiSTCatalogNames) indexIDs(t *testing.T, p *fixture.Pair, c *sql.Conn, indexes ...string) map[string]int64 {
	t.Helper()
	addresses := map[string]string{"type": n.segType(), "class": n.class(), "family": n.family()}
	for _, index := range indexes {
		addresses[index] = segGiSTRelationOID(index)
	}
	ids := make(map[string]int64, len(addresses))
	for role, address := range addresses {
		var id int64
		if err := c.QueryRowContext(p.Ctx, "SELECT ("+address+")::bigint").Scan(&id); err != nil || id <= 0 {
			t.Fatalf("live %s address: %d (%v)", role, id, err)
		}
		ids[role] = id
	}
	for _, index := range indexes {
		var class int64
		if err := c.QueryRowContext(p.Ctx, "SELECT indclass[0]::bigint FROM pg_index WHERE indexrelid="+segGiSTRelationOID(index)).Scan(&class); err != nil || class != ids["class"] {
			t.Fatalf("%s indclass: %d (%v), want %d", index, class, err, ids["class"])
		}
	}
	return ids
}

type segGiSTSupport struct {
	number, nargs         int64
	name, formals, result string
	typeEdge              bool
}

var segGiSTSupports = [...]segGiSTSupport{
	{1, 5, "gseg_consistent", "internal,%s,smallint,oid,internal", "boolean", false},
	{2, 2, "gseg_union", "internal,internal", "%s", true},
	{5, 3, "gseg_penalty", "internal,internal,internal", "internal", true},
	{6, 2, "gseg_picksplit", "internal,internal", "internal", true},
	{7, 3, "gseg_same", "%s,%s,internal", "internal", false},
}

func (s segGiSTSupport) procedure(n segGiSTCatalogNames) string {
	return queryIntLiteral(n.schema+"."+s.name+"("+strings.ReplaceAll(s.formals, "%s", n.schema+".seg")+")") + "::regprocedure::oid"
}

func (n segGiSTCatalogNames) familyChecks(both func(fixture.Step)) {
	owner := "(SELECT extowner FROM pg_extension WHERE oid=" + n.extension() + ")"
	both(fixture.Select(`SELECT k.opcname,a.amname,k.opcmethod::integer AS method,k.opcdefault,
		k.opcnamespace=`+n.namespace()+` AS namespace,k.opcowner=`+owner+` AS owner,
		k.opcintype=`+n.segType()+` AS input,k.opckeytype::integer AS storage,k.opcfamily=`+n.family()+` AS family
		FROM (SELECT * FROM pg_opclass WHERE oid=`+n.class()+`) k
		JOIN (SELECT oid,amname FROM pg_am WHERE oid=783) a ON a.oid=k.opcmethod`,
		[]string{"opcname", "amname", "method", "opcdefault", "namespace", "owner", "input", "storage", "family"},
		[]string{"NAME", "NAME", "INT4", "BOOL", "BOOL", "BOOL", "BOOL", "INT4", "BOOL"},
		[][]any{{n.className, "gist", int64(783), true, true, true, true, int64(0), true}}))
	both(fixture.Select(`SELECT opfname,opfmethod::integer AS method,opfnamespace=`+n.namespace()+` AS namespace,opfowner=`+owner+` AS owner
		FROM pg_opfamily WHERE oid=`+n.family(), []string{"opfname", "method", "namespace", "owner"},
		[]string{"NAME", "INT4", "BOOL", "BOOL"}, [][]any{{n.familyName, int64(783), true, true}}))

	// These are complete outgoing cuts, including schema and extension edges.
	// There is no visible edge to the pinned builtin access method.
	const fields = `SELECT refclassid::integer AS target,deptype,objsubid=0 AND refobjsubid=0 AS whole,refobjid=CASE refclassid `
	cols, types := []string{"target", "deptype", "whole", "identity"}, []string{"INT4", "CHAR", "BOOL", "BOOL"}
	common := `WHEN 2615 THEN ` + n.namespace() + ` WHEN 3079 THEN ` + n.extension() + ` END AS identity FROM pg_depend WHERE `
	both(fixture.Select(fields+`WHEN 1247 THEN `+n.segType()+` WHEN 2753 THEN `+n.family()+` `+common+
		`classid=2616 AND objid=`+n.class()+` ORDER BY refclassid`, cols, types,
		[][]any{{int64(1247), "n", true, true}, {int64(2615), "n", true, true}, {int64(2753), "a", true, true}, {int64(3079), "e", true, true}}))
	both(fixture.Select(fields+common+`classid=2753 AND objid=`+n.family()+` ORDER BY refclassid`, cols, types,
		[][]any{{int64(2615), "n", true, true}, {int64(3079), "e", true, true}}))
	n.strategyChecks(both)
	n.supportChecks(both, owner)
}

func (n segGiSTCatalogNames) strategyChecks(both func(fixture.Step)) {
	operand := n.schema + ".seg"
	var operator, proc strings.Builder
	operator.WriteString("CASE a.amopstrategy")
	proc.WriteString("CASE a.amopstrategy")
	var strategies, deps [][]any
	for i, s := range segGiSTStrategies {
		slot := int64(i + 1)
		fmt.Fprintf(&operator, " WHEN %d THEN %s::regoperator::oid", slot, queryIntLiteral(n.schema+"."+s.op+"("+operand+","+operand+")"))
		fmt.Fprintf(&proc, " WHEN %d THEN %s::regprocedure::oid", slot, queryIntLiteral(n.schema+"."+s.backer+"("+operand+","+operand+")"))
		strategies = append(strategies, []any{slot, "s", int64(783), true, true, int64(0), true, s.op, true, true, true})
		deps = append(deps, []any{slot, int64(2617), "a", true, true}, []any{slot, int64(2753), "a", true, true})
	}
	rows := `(SELECT * FROM pg_amop WHERE amopfamily=` + n.family() + `) a`
	both(fixture.Select(`SELECT a.amopstrategy,a.amoppurpose,a.amopmethod::integer AS method,
		a.amoplefttype=`+n.segType()+` AS lhs,a.amoprighttype=`+n.segType()+` AS rhs,a.amopsortfamily::integer AS sort_family,
		a.amopopr=`+operator.String()+` END AS operator_identity,o.oprname,
		o.oprleft=a.amoplefttype AND o.oprright=a.amoprighttype AS operands,
		o.oprcode::oid=`+proc.String()+` END AS procedure_identity,o.oprresult=16 AS result
		FROM `+rows+` LEFT JOIN (SELECT * FROM pg_operator WHERE oprnamespace=`+n.namespace()+`) o ON o.oid=a.amopopr
		ORDER BY a.amopstrategy`,
		[]string{"amopstrategy", "amoppurpose", "method", "lhs", "rhs", "sort_family", "operator_identity", "oprname", "operands", "procedure_identity", "result"},
		[]string{"INT2", "CHAR", "INT4", "BOOL", "BOOL", "INT4", "BOOL", "NAME", "BOOL", "BOOL", "BOOL"}, strategies))
	both(fixture.Select(`SELECT a.amopstrategy,d.refclassid::integer AS target,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,
		d.refobjid=CASE d.refclassid WHEN 2617 THEN a.amopopr WHEN 2753 THEN a.amopfamily END AS identity
		FROM `+rows+` JOIN (SELECT * FROM pg_depend WHERE classid=2602) d ON d.objid=a.oid ORDER BY a.amopstrategy,d.refclassid`,
		[]string{"amopstrategy", "target", "deptype", "whole", "identity"}, []string{"INT2", "INT4", "CHAR", "BOOL", "BOOL"}, deps))
}

func (n segGiSTCatalogNames) supportChecks(both func(fixture.Step), owner string) {
	var proc, result strings.Builder
	proc.WriteString("CASE a.amprocnum")
	result.WriteString("CASE a.amprocnum")
	var supports, deps, members [][]any
	for _, s := range segGiSTSupports {
		fmt.Fprintf(&proc, " WHEN %d THEN %s", s.number, s.procedure(n))
		fmt.Fprintf(&result, " WHEN %d THEN %s::regtype::oid", s.number, queryIntLiteral(strings.ReplaceAll(s.result, "%s", n.schema+".seg")))
		supports = append(supports, []any{s.number, true, true, true, s.name, s.nargs, true, true, "f", false, true, "i", "s", true, s.name, "$libdir/seg"})
		if s.typeEdge {
			deps = append(deps, []any{s.number, int64(1247), "n", true, true})
		}
		deps = append(deps, []any{s.number, int64(1255), "n", true, true}, []any{s.number, int64(2616), "i", true, true})
		members = append(members, []any{s.number, "e", true, true})
	}
	rows := `(SELECT * FROM pg_amproc WHERE amprocfamily=` + n.family() + `) a`
	both(fixture.Select(`SELECT a.amprocnum,a.amproclefttype=`+n.segType()+` AS lhs,a.amprocrighttype=`+n.segType()+` AS rhs,
		a.amproc::oid=`+proc.String()+` END AS procedure_identity,p.proname,p.pronargs,
		p.prorettype=`+result.String()+` END AS result,p.proowner=`+owner+` AS owner,p.prokind,p.proretset,p.proisstrict,
		p.provolatile,p.proparallel,p.prolang=13 AS c_language,p.prosrc,p.probin
		FROM `+rows+` LEFT JOIN (SELECT * FROM pg_proc WHERE pronamespace=`+n.namespace()+`) p ON p.oid=a.amproc::oid
		ORDER BY a.amprocnum`,
		[]string{"amprocnum", "lhs", "rhs", "procedure_identity", "proname", "pronargs", "result", "owner", "prokind", "proretset", "proisstrict", "provolatile", "proparallel", "c_language", "prosrc", "probin"},
		[]string{"INT2", "BOOL", "BOOL", "BOOL", "NAME", "INT2", "BOOL", "BOOL", "CHAR", "BOOL", "BOOL", "CHAR", "CHAR", "BOOL", "TEXT", "TEXT"}, supports))
	both(fixture.Select(`SELECT a.amprocnum,d.refclassid::integer AS target,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,
		d.refobjid=CASE d.refclassid WHEN 1247 THEN `+n.segType()+` WHEN 1255 THEN a.amproc::oid WHEN 2616 THEN `+n.class()+` END AS identity
		FROM `+rows+` JOIN (SELECT * FROM pg_depend WHERE classid=2603) d ON d.objid=a.oid ORDER BY a.amprocnum,d.refclassid`,
		[]string{"amprocnum", "target", "deptype", "whole", "identity"}, []string{"INT2", "INT4", "CHAR", "BOOL", "BOOL"}, deps))
	both(fixture.Select(`SELECT a.amprocnum,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,d.refobjid=`+n.extension()+` AS identity
		FROM `+rows+` JOIN (SELECT * FROM pg_depend WHERE classid=1255 AND refclassid=3079) d ON d.objid=a.amproc::oid
		ORDER BY a.amprocnum`, []string{"amprocnum", "deptype", "whole", "identity"}, []string{"INT2", "CHAR", "BOOL", "BOOL"}, members))
}

func (n segGiSTCatalogNames) indexChecks(both func(fixture.Step), index, table, column string, explicitOptions bool) {
	indexOID := segGiSTRelationOID(index)
	both(fixture.Select(`SELECT c.relam::integer AS method,i.indclass[0]=`+n.class()+` AS class_identity,
		i.indrelid=`+segGiSTRelationOID(table)+` AS table_identity,i.indnkeyatts,i.indnatts
		FROM (SELECT * FROM pg_index WHERE indexrelid=`+indexOID+`) i
		JOIN (SELECT oid,relam FROM pg_class WHERE oid=`+indexOID+`) c ON c.oid=i.indexrelid`,
		[]string{"method", "class_identity", "table_identity", "indnkeyatts", "indnatts"}, []string{"INT4", "BOOL", "BOOL", "INT2", "INT2"},
		[][]any{{int64(783), true, true, int64(1), int64(1)}}))
	both(fixture.Select(`SELECT deptype,refobjid=`+n.class()+` AS class_identity,objsubid=0 AND refobjsubid=0 AS whole
		FROM pg_depend WHERE classid=1259 AND objid=`+indexOID+` AND refclassid IN (2616,3079) ORDER BY refclassid`,
		[]string{"deptype", "class_identity", "whole"}, []string{"CHAR", "BOOL", "BOOL"}, [][]any{{"n", true, true}}))
	both(fixture.Select(`SELECT attnum,attname,atttypid=`+n.segType()+` AS key_type,attoptions::text AS key_options,
		pg_index_column_has_property(attrelid,attnum::integer,'returnable') AS returnable,
		pg_index_column_has_property(attrelid,attnum::integer,'distance_orderable') AS distance_orderable,
		pg_index_column_has_property(attrelid,attnum::integer,'orderable') AS orderable
		FROM pg_attribute WHERE attrelid=`+indexOID+` AND attnum>0 ORDER BY attnum`,
		[]string{"attnum", "attname", "key_type", "key_options", "returnable", "distance_orderable", "orderable"},
		[]string{"INT2", "NAME", "BOOL", "TEXT", "BOOL", "BOOL", "BOOL"}, [][]any{{int64(1), column, true, nil, true, false, false}}))
	var options any
	definition := "CREATE INDEX " + index + " ON public." + table + " USING gist (" + column + ")"
	if explicitOptions {
		options = "{buffering=off,fillfactor=80}"
		definition += " WITH (buffering=off, fillfactor='80')"
	}
	// Deparse omits a currently default class even when CREATE named it.
	// indclass and the dependency above prove identity separately.
	both(fixture.Select(`SELECT reloptions::text AS options,pg_get_indexdef(oid) AS definition FROM pg_class WHERE oid=`+indexOID,
		[]string{"options", "definition"}, []string{"TEXT", "TEXT"}, [][]any{{options, definition}}))
}

func TestReferenceSegGiSTCatalog(t *testing.T) {
	segGiSTScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		segGiSTSeed(t, p, b, c)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(segGiSTDefault, 0))
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(fixture.Exec(segGiSTCreateExplicit(segGiSTExplicit, segGiSTTable, "s", "seg_idx.gist_seg_ops"), 0)))
		both := func(step fixture.Step) { segIntervalBoth(t, p, b, c, step) }
		segGiSTOriginal.familyChecks(both)
		segGiSTOriginal.indexChecks(both, segGiSTIndex, "seg_oracle", "s", false)
		segGiSTOriginal.indexChecks(both, segGiSTExplicit, "seg_oracle", "s", true)
	})
}
