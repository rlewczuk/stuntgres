package fixture

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

// Independent REL_18_6 outfuncs.c/primnodes.h expectations. These are payloads,
// not native StructuralOutput, send encodings, or varlena storage sizes.
const NodeTreeIntOne = "{CONST :consttype 23 :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull false :location -1 :constvalue 4 [ 1 0 0 0 0 0 0 0 ]}"
const NodeTreeTextEAcute = "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 6 [ 24 0 0 0 -61 -87 ]}"
const NodeTreeTimestamp = "{SQLVALUEFUNCTION :op 4 :type 1184 :typmod 2 :location -1}"
const NodeTreeHashBound = "{PARTITIONBOUNDSPEC :strategy h :is_default false :modulus 4 :remainder 1 :listdatums <> :lowerdatums <> :upperdatums <> :location -1}"

// NodeTreeIntDatum specifies the signed C-char tokens of an eight-byte Datum.
// The caller supplies independent literal physical bytes, never an engine codec.
func NodeTreeIntDatum(typeOID, width int, bytes string) string {
	return fmt.Sprintf("{CONST :consttype %d :consttypmod -1 :constcollid 0 :constlen %d :constbyval true :constisnull false :location -1 :constvalue %d [ %s ]}", typeOID, width, width, bytes)
}

func NodeTreeNull(typeOID, width int, byval bool, collOID int64) string {
	return fmt.Sprintf("{CONST :consttype %d :consttypmod -1 :constcollid %d :constlen %d :constbyval %t :constisnull true :location -1 :constvalue <>}", typeOID, collOID, width, byval)
}

// Var indices are PostgreSQL analysis namespace indices, not native frame slots.
func NodeTreeVar(varno, attnum int, typeOID, collOID int64) string {
	return fmt.Sprintf("{VAR :varno %d :varattno %d :vartype %d :vartypmod -1 :varcollid %d :varnullingrels (b) :varlevelsup 0 :varreturningtype 0 :varnosyn %d :varattnosyn %d :location -1}", varno, attnum, typeOID, collOID, varno, attnum)
}

func NodeTreeIntOp(operator int64, result int, left, right string) string {
	var function int64
	switch operator {
	case 551:
		function = 177
	case 521:
		function = 147
	case 96:
		function = 65
	default:
		panic("missing independently specified operator identity")
	}
	return fmt.Sprintf("{OPEXPR :opno %d :opfuncid %d :opresulttype %d :opretset false :opcollid 0 :inputcollid 0 :args (%s %s) :location -1}", operator, function, result, left, right)
}

func NodeTreeParameter(number int, typeOID, collOID int64) string {
	return fmt.Sprintf("{PARAM :paramkind 0 :paramid %d :paramtype %d :paramtypmod -1 :paramcollid %d :location -1}", number, typeOID, collOID)
}

func NodeTreeFunction(oid, result, collation, inputCollation int64, args ...string) string {
	arguments := "<>"
	if len(args) != 0 {
		arguments = "(" + strings.Join(args, " ") + ")"
	}
	return fmt.Sprintf("{FUNCEXPR :funcid %d :funcresulttype %d :funcretset false :funcvariadic false :funcformat 0 :funccollid %d :inputcollid %d :args %s :location -1}", oid, result, collation, inputCollation, arguments)
}

func NodeTreeSelect(expression string) string {
	query := strings.Replace(NodeTreeReturn(expression), ":isReturn true", ":isReturn false", 1)
	return strings.Replace(query, ":resname <>", ":resname ?column?", 1)
}

// Query template transcribed in declaration order from REL_18_6 parsenodes.h.
// A RETURN expression has no relation RTE or permission record. ATOMIC wraps an
// ordered Query list in a second list; neither is a native execution-plan dump.

func NodeTreeReturn(expression string) string {
	return "{QUERY :commandType 1 :querySource 0 :canSetTag true :utilityStmt <> :resultRelation 0 :hasAggs false :hasWindowFuncs false :hasTargetSRFs false :hasSubLinks false :hasDistinctOn false :hasRecursive false :hasModifyingCTE false :hasForUpdate false :hasRowSecurity false :hasGroupRTE false :isReturn true :cteList <> :rtable <> :rteperminfos <> :jointree {FROMEXPR :fromlist <> :quals <>} :mergeActionList <> :mergeTargetRelation 0 :mergeJoinCondition <> :targetList ({TARGETENTRY :expr " + expression + " :resno 1 :resname <> :ressortgroupref 0 :resorigtbl 0 :resorigcol 0 :resjunk false}) :override 0 :onConflict <> :returningOldAlias <> :returningNewAlias <> :returningList <> :groupClause <> :groupDistinct false :groupingSets <> :havingQual <> :windowClause <> :distinctClause <> :sortClause <> :limitOffset <> :limitCount <> :limitOption 0 :rowMarks <> :setOperations <> :constraintDeps <> :withCheckOptions <> :stmt_location -1 :stmt_len -1}"
}

// NodeTreeRead consumes the actual public datum and checks metadata before Next.
// PostgreSQL has released text; native intentionally retains StructuralOutput.
// Exact native payload counting belongs to the type/owner unit seam, not SQL.
func NodeTreeRead(t *testing.T, p *Pair, b Backend, x Executor, query string, released *string) string {
	t.Helper()
	ctx := context.WithValue(p.Ctx, RecorderKey{}, b.Recorder)
	rows, err := x.QueryContext(ctx, query)
	if err != nil {
		t.Fatal(query, err)
	}
	defer rows.Close()
	return nodeTreeRows(t, b, rows, released)
}

func nodeTreeRows(t *testing.T, b Backend, rows *sql.Rows, released *string) string {
	t.Helper()
	columns, err := rows.ColumnTypes()
	if err != nil || len(columns) != 1 || columns[0].DatabaseTypeName() != "PG_NODE_TREE" {
		t.Fatalf("tree metadata: %v %v", columns, err)
	}
	if !rows.Next() {
		t.Fatalf("missing tree row: %v", rows.Err())
	}
	var raw any
	if err := rows.Scan(&raw); err != nil {
		t.Fatal(err)
	}
	AssertRawValue(t, b.PG, "PG_NODE_TREE", raw)
	value := ""
	if released == nil {
		if raw != nil {
			t.Fatalf("expected SQL NULL tree, got %#v", raw)
		}
	} else {
		if raw == nil {
			t.Fatal("non-NULL producer disappeared")
		}
		value = Normalize(raw).(string)
		if value == "" {
			t.Fatal("empty non-NULL tree")
		}
		if b.PG && value != *released {
			t.Fatalf("released payload (%d bytes), want (%d bytes)\ngot:  %s\nwant: %s", len(value), len(*released), value, *released)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatalf("extra tree row or error: %v", rows.Err())
	}
	return value
}

// NodeTreeRoutes has genuinely distinct direct, fresh-prepared and held reads.
// Mutation runs after the held statement's first execution, not before Prepare.
func NodeTreeRoutes(t *testing.T, p *Pair, b Backend, query, released string, mutate func(), successor string) {
	t.Helper()
	empty, err := b.DB.QueryContext(context.WithValue(p.Ctx, RecorderKey{}, b.Recorder), query+" AND FALSE")
	if err != nil {
		t.Fatal(err)
	}
	meta, err := empty.ColumnTypes()
	if err != nil || len(meta) != 1 || meta[0].DatabaseTypeName() != "PG_NODE_TREE" {
		empty.Close()
		t.Fatalf("empty metadata %v %v", meta, err)
	}
	if empty.Next() || empty.Err() != nil {
		empty.Close()
		t.Fatalf("empty tree result: %v", empty.Err())
	}
	if err := empty.Close(); err != nil {
		t.Fatal(err)
	}
	before := NodeTreeRead(t, p, b, b.DB, query, &released)
	fresh := IdentityHeld(t, p.Ctx, b.DB, query)
	NodeTreeRead(t, p, b, fresh, query, &released)
	if err := fresh.Statement.Close(); err != nil {
		t.Fatal(err)
	}
	held := IdentityHeld(t, p.Ctx, b.DB, query)
	defer held.Statement.Close()
	NodeTreeRead(t, p, b, held, query, &released)
	var retained *sql.Rows
	if mutate != nil && !b.PG {
		retained, err = b.DB.QueryContext(context.WithValue(p.Ctx, RecorderKey{}, b.Recorder), query)
		if err != nil {
			t.Fatal(err)
		}
		defer retained.Close()
		meta, err := retained.ColumnTypes()
		if err != nil || len(meta) != 1 || meta[0].DatabaseTypeName() != "PG_NODE_TREE" {
			t.Fatalf("retained metadata %v %v", meta, err)
		}
	}
	if mutate != nil {
		mutate()
		if retained != nil && nodeTreeRows(t, b, retained, &released) != before {
			t.Fatal("retained predecessor changed after owner replacement")
		}
		NodeTreeRead(t, p, b, held, query, &successor)
		NodeTreeRead(t, p, b, b.DB, query, &successor)
	}
}

// Resolve every identity independently on the backend consuming the template.
// Slots are exact tokens; no unconstrained regexp or decimal-width wildcard.
func NodeTreeIdentities(t *testing.T, p *Pair, b Backend, template string, slots map[string]string) string {
	t.Helper()
	for slot, query := range slots {
		var oid int64
		if err := b.DB.QueryRowContext(p.Ctx, query).Scan(&oid); err != nil {
			t.Fatal(slot, query, err)
		}
		if oid <= 0 {
			t.Fatal(slot, oid)
		}
		template = strings.ReplaceAll(template, "@"+slot+"@", fmt.Sprint(oid))
	}
	if strings.Contains(template, "@") {
		t.Fatalf("unresolved identity slot: %s", template)
	}
	return template
}
