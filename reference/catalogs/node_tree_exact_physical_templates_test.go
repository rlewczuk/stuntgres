package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// Independent REL_18_6 outfuncs.c Const envelope. Physical bytes below are
// transcribed from released type layouts, not native codecs or send output.
// In particular composite members may be short-packed even though the outer
// Const is an unextended four-byte-header datum.
func nteByrefConst(typ, coll int64, width, length int, bytes string) string {
	return fmt.Sprintf("{CONST :consttype %d :consttypmod -1 :constcollid %d :constlen %d :constbyval false :constisnull false :location -1 :constvalue %d [ %s ]}", typ, coll, width, length, bytes)
}

func ntePhysicalIdentity(t *testing.T, p *fixture.Pair, b fixture.Backend, query string) int64 {
	t.Helper()
	var oid int64
	if err := b.DB.QueryRowContext(p.Ctx, query).Scan(&oid); err != nil {
		t.Fatal(query, err)
	}
	if oid <= 0 {
		t.Fatal("actual physical identity", query, oid)
	}
	return oid
}

func nteCompositeConst(typ int64) string {
	// HeapTupleHeader: typmod=-1, actual composite type, invalid t_ctid,
	// natts2/HEAP_HASVARWIDTH/hoff24; int4-one and short text(é) follow.
	return nteByrefConst(typ, 0, -1, 31, "124 0 0 0 -1 -1 -1 -1 "+nteOIDBytes(typ, 4)+" -1 -1 -1 -1 0 0 2 0 2 0 24 0 1 0 0 0 7 -61 -87")
}

func ntePhysicalPayload(t *testing.T, p *fixture.Pair, b fixture.Backend, name string) string {
	t.Helper()
	typeOID := func(name string) int64 { return ntePhysicalIdentity(t, p, b, "SELECT '"+name+"'::regtype::oid") }
	arrayOID := func(name string) int64 {
		return ntePhysicalIdentity(t, p, b, "SELECT typarray FROM pg_type WHERE oid='"+name+"'::regtype")
	}
	switch name {
	case "enum", "enum_array":
		typ := typeOID("nte_enum")
		label := ntePhysicalIdentity(t, p, b, "SELECT oid FROM pg_enum WHERE enumtypid='nte_enum'::regtype AND enumlabel='é'")
		enum := fixture.NodeTreeIntDatum(int(typ), 4, nteOIDBytes(label, 8))
		if name == "enum" {
			return enum
		}
		array := nteByrefConst(arrayOID("nte_enum"), 0, -1, 28, "112 0 0 0 1 0 0 0 0 0 0 0 "+nteOIDBytes(typ, 4)+" 1 0 0 0 1 0 0 0 "+nteOIDBytes(label, 4))
		return fixture.NodeTreeFunction(3218, 23, 0, 0, enum, array)
	case "domain":
		return fmt.Sprintf("{COERCETODOMAIN :arg %s :resulttype %d :resulttypmod -1 :resultcollid 0 :coercionformat 1 :location -1}", fixture.NodeTreeIntOne, typeOID("nte_domain"))
	case "composite":
		return nteCompositeConst(typeOID("nte_pair"))
	case "multirange":
		return nteByrefConst(4451, 0, -1, 24, "96 0 0 0 99 17 0 0 1 0 0 0 2 0 0 0 1 0 0 0 2 0 0 0")
	case "interval":
		return nteByrefConst(1186, 0, 16, 16, "0 0 0 0 0 0 0 0 1 0 0 0 0 0 0 0")
	case "timetz":
		return nteByrefConst(1266, 0, 12, 12, "0 0 0 0 0 0 0 0 0 0 0 0")
	case "name":
		return nteByrefConst(19, 950, 64, 64, "-61 -87"+strings.Repeat(" 0", 62))
	case "bpchar", "varchar":
		typ, proc := int64(1042), int64(668)
		if name == "varchar" {
			typ, proc = 1043, 669
		}
		input := nteByrefConst(typ, 100, -1, 6, "24 0 0 0 -61 -87")
		call := fixture.NodeTreeFunction(proc, typ, 100, 100, input, fixture.NodeTreeIntDatum(23, 4, "7 0 0 0 0 0 0 0"), fixture.NodeTreeIntDatum(16, 1, "1 0 0 0 0 0 0 0"))
		return strings.Replace(call, ":funcformat 0", ":funcformat 1", 1)
	case "uuid":
		return nteByrefConst(2950, 0, 16, 16, "0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 1")
	case "inet":
		return nteByrefConst(869, 0, -1, 10, "40 0 0 0 2 32 127 0 0 1")
	case "macaddr":
		return nteByrefConst(829, 0, 6, 6, "0 0 0 0 0 1")
	case "jsonb":
		return nteByrefConst(3802, 0, -1, 28, "112 0 0 0 1 0 0 32 2 0 0 -128 10 0 0 16 -61 -87 0 0 32 0 0 0 0 -128 1 0")
	case "jsonpath":
		return nteByrefConst(4072, 0, -1, 30, "120 0 0 0 1 0 0 -128 27 0 0 0 8 0 0 0 25 0 0 0 0 0 0 0 1 0 0 0 120 0")
	case "text_array":
		return nteByrefConst(1009, 100, -1, 40, "-96 0 0 0 1 0 0 0 32 0 0 0 25 0 0 0 2 0 0 0 1 0 0 0 1 0 0 0 0 0 0 0 24 0 0 0 -61 -87 0 0")
	case "domain_array":
		typ := typeOID("nte_domain")
		return nteByrefConst(arrayOID("nte_domain"), 0, -1, 28, "112 0 0 0 1 0 0 0 0 0 0 0 "+nteOIDBytes(typ, 4)+" 1 0 0 0 1 0 0 0 1 0 0 0")
	case "composite_array":
		typ := typeOID("nte_pair")
		return fmt.Sprintf("{ARRAYEXPR :array_typeid %d :array_collid 0 :element_typeid %d :elements (%s) :multidims false :list_start -1 :list_end -1 :location -1}", arrayOID("nte_pair"), typ, nteCompositeConst(typ))
	case "int2vector":
		return nteByrefConst(22, 0, -1, 30, "120 0 0 0 1 0 0 0 0 0 0 0 21 0 0 0 3 0 0 0 0 0 0 0 1 0 2 0 3 0")
	case "oidvector":
		return nteByrefConst(30, 0, -1, 36, "-112 0 0 0 1 0 0 0 0 0 0 0 26 0 0 0 3 0 0 0 0 0 0 0 1 0 0 0 2 0 0 0 3 0 0 0")
	case "int2vector_empty":
		return nteByrefConst(22, 0, -1, 24, "96 0 0 0 1 0 0 0 0 0 0 0 21 0 0 0 0 0 0 0 0 0 0 0")
	case "oidvector_empty":
		return nteByrefConst(30, 0, -1, 24, "96 0 0 0 1 0 0 0 0 0 0 0 26 0 0 0 0 0 0 0 0 0 0 0")
	case "int2vector_edges":
		return nteByrefConst(22, 0, -1, 28, "112 0 0 0 1 0 0 0 0 0 0 0 21 0 0 0 2 0 0 0 0 0 0 0 0 -128 -1 127")
	case "oidvector_edges":
		return nteByrefConst(30, 0, -1, 32, "-128 0 0 0 1 0 0 0 0 0 0 0 26 0 0 0 2 0 0 0 0 0 0 0 0 0 0 0 -1 -1 -1 -1")
	default:
		t.Fatal("missing full physical expectation", name)
		return ""
	}
}
