package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func nteOIDBytes(value int64, width int) string {
	tokens := make([]string, width)
	for i := range tokens {
		tokens[i] = nteSignedByte(byte(uint64(value) >> (8 * i)))
	}
	return strings.Join(tokens, " ")
}

func TestReferenceNodeTreeExactRepresentationIdentitySlots(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE TYPE nte_enum AS ENUM('é')", "CREATE FUNCTION nte_identity_function() RETURNS integer RETURN 1", "CREATE TABLE nte_identity(v nte_enum DEFAULT 'é'::nte_enum,a integer DEFAULT width_bucket('é'::nte_enum,'{é}'::nte_enum[]),t regtype DEFAULT 'nte_enum'::regtype,f regprocedure DEFAULT 'nte_identity_function()'::regprocedure)")
			var typ, array, label, function int64
			if err := b.DB.QueryRowContext(p.Ctx, "SELECT t.oid,t.typarray,e.oid FROM pg_type t JOIN pg_enum e ON e.enumtypid=t.oid WHERE t.typname='nte_enum' AND e.enumlabel='é'").Scan(&typ, &array, &label); err != nil {
				t.Fatal(err)
			}
			if err := b.DB.QueryRowContext(p.Ctx, "SELECT 'nte_identity_function()'::regprocedure::oid").Scan(&function); err != nil {
				t.Fatal(err)
			}
			if typ <= 0 || array <= 0 || label <= 0 || function <= 0 || typ == label || typ == array {
				t.Fatal("actual type/array/label/routine relationships", typ, array, label, function)
			}
			enum := fixture.NodeTreeIntDatum(int(typ), 4, nteOIDBytes(label, 8))
			arrayBytes := "112 0 0 0 1 0 0 0 0 0 0 0 " + nteOIDBytes(typ, 4) + " 1 0 0 0 1 0 0 0 " + nteOIDBytes(label, 4)
			arrayPayload := fmt.Sprintf("{CONST :consttype %d :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 28 [ %s ]}", array, arrayBytes)
			// Enum-array input is admitted by the threshold argument owner, not
			// an enum[] column declaration. Preserve the physical array Const
			// (and its element-type/label identity slots) under its real call.
			arrayPayload = fixture.NodeTreeFunction(3218, 23, 0, 0, enum, arrayPayload)
			for _, tc := range []struct{ column, payload string }{{"v", enum}, {"a", arrayPayload}, {"t", fixture.NodeTreeIntDatum(2206, 4, nteOIDBytes(typ, 8))}, {"f", fixture.NodeTreeIntDatum(2202, 4, nteOIDBytes(function, 8))}} {
				query := "SELECT d.adbin FROM pg_attrdef d JOIN pg_attribute a ON a.attrelid=d.adrelid AND a.attnum=d.adnum WHERE d.adrelid='nte_identity'::regclass AND a.attname='" + tc.column + "'"
				fixture.NodeTreeRoutes(t, p, b, query, tc.payload, nil, "")
			}
		})
	}
}
