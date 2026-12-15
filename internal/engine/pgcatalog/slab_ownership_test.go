package pgcatalog

import (
	"context"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func TestASCIIByteStringMatchesGoConversion(t *testing.T) {
	for b := range 256 {
		if got, want := asciiByteString(byte(b)), string(byte(b)); got != want {
			t.Fatalf("asciiByteString(%d) = %q, want %q", b, got, want)
		}
	}
}

type testDependRuntime struct {
	Runtime
}

func (testDependRuntime) Pinned(catalog.Read, ids.ObjectAddress) bool { return false }

func TestSlabRowSliceCapIsolated(t *testing.T) {
	var oidType, int4Type, charType *sqltype.Descriptor
	for _, typ := range sqltype.Builtins() {
		switch typ.ID() {
		case sqltype.Oid:
			oidType = typ
		case sqltype.Int4:
			int4Type = typ
		case sqltype.Char:
			charType = typ
		}
	}
	if oidType == nil || int4Type == nil || charType == nil {
		t.Fatal("missing builtin oid/int4/char types")
	}

	var store catalog.Store
	state := catalog.NewState(1)
	langAddr := ids.ObjectAddress{ClassID: ids.LanguageClassID, ObjectID: 20001}
	state.SetDescriptor(langAddr, &catalog.Language{
		ObjectAddress: langAddr,
		ObjectName:    "testlang",
		Procedural:    true,
		Call:          ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 20002},
		Inline:        ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 20003},
		Validator:     ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 20004},
	})
	source := &catalog.Relation{
		ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 2608},
		ObjectName:    "pg_depend",
		Columns: []catalog.Column{
			{Name: "classid", Usage: sqltype.Usage{Type: oidType}},
			{Name: "objid", Usage: sqltype.Usage{Type: oidType}},
			{Name: "objsubid", Usage: sqltype.Usage{Type: int4Type}},
			{Name: "refclassid", Usage: sqltype.Usage{Type: oidType}},
			{Name: "refobjid", Usage: sqltype.Usage{Type: oidType}},
			{Name: "refobjsubid", Usage: sqltype.Usage{Type: int4Type}},
			{Name: "deptype", Usage: sqltype.Usage{Type: charType}},
		},
	}

	rows, err := capturePGDepend(Input{
		Context: context.Background(),
		Catalog: store.Read(state),
		Source:  source,
		Runtime: testDependRuntime{},
	})
	if err != nil {
		t.Fatalf("capturePGDepend failed: %v", err)
	}
	if len(rows) < 2 {
		t.Fatalf("capturePGDepend returned %d rows, want >= 2", len(rows))
	}
	for i, row := range rows {
		if cap(row) != len(row) {
			t.Fatalf("row %d: cap(row) = %d, want len(row) = %d", i, cap(row), len(row))
		}
	}

	origRefObjID, err := rows[1][4].OID()
	if err != nil {
		t.Fatalf("rows[1][4].OID(): %v", err)
	}
	origFirstCell, err := rows[1][0].OID()
	if err != nil {
		t.Fatalf("rows[1][0].OID(): %v", err)
	}

	// Mutating and appending to row 0 must not corrupt row 1 in the shared slab.
	sentinel, err := sqltype.OIDValue(oidType, 999999)
	if err != nil {
		t.Fatalf("OIDValue: %v", err)
	}
	rows[0][0] = sentinel
	grown := append(rows[0], sentinel)
	if len(grown) != len(rows[0])+1 {
		t.Fatalf("len(grown) = %d, want %d", len(grown), len(rows[0])+1)
	}
	if got, err := rows[1][0].OID(); err != nil || got != origFirstCell {
		t.Fatalf("mutating/appending row 0 corrupted rows[1][0]: got %d (err=%v), want %d", got, err, origFirstCell)
	}
	if got, err := rows[1][4].OID(); err != nil || got != origRefObjID {
		t.Fatalf("mutating/appending row 0 corrupted rows[1][4]: got %d (err=%v), want %d", got, err, origRefObjID)
	}
}
