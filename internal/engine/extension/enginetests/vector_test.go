package enginetests_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func vectorInstallation(t *testing.T) (*core.Engine, *catalog.Extension) {
	t.Helper()
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION vector")
	v := e.CatalogRead()
	address := v.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "vector"})
	if address == (ids.ObjectAddress{}) {
		t.Fatal("missing extension")
	}
	return e, v.MustExtension(address)
}

func TestVectorProviderInstallation(t *testing.T) {
	e, ext := vectorInstallation(t)
	v := e.CatalogRead()
	if ext.Version != "0.8.7" || ext.Comment != "vector data type and ivfflat and hnsw access methods" {
		t.Fatal("control", ext.Version, ext.Comment)
	}
	if len(ext.Installation.Members) != extension.VectorMemberCount || len(ext.Members) != extension.VectorMemberCount+3 {
		t.Fatal("recipe and companions", len(ext.Installation.Members), len(ext.Members))
	}
	classes := [extension.VectorMemberCount]ids.OID{}
	for slot, address := range ext.Installation.Members {
		classes[slot] = address.ClassID
	}
	want := [extension.VectorMemberCount]ids.OID{ids.TypeClassID, ids.ProcedureClassID, ids.ProcedureClassID, ids.TypeClassID, ids.ProcedureClassID, ids.ProcedureClassID, ids.TypeClassID, ids.ProcedureClassID, ids.ProcedureClassID}
	if classes != want {
		t.Fatal("member classes", classes)
	}
	for _, tc := range []struct {
		slot int
		name string
		is   func(*sqltype.Descriptor) bool
	}{
		{0, "vector", (*sqltype.Descriptor).IsVector},
		{3, "halfvec", (*sqltype.Descriptor).IsHalfvec},
		{6, "sparsevec", (*sqltype.Descriptor).IsSparsevec},
	} {
		base := v.MustType(ext.Installation.Members[tc.slot])
		if base.Name() != tc.name || !tc.is(base.SQLType) || base.Extension != ext.Address() || base.Array == 0 || base.Origin == nil {
			t.Fatal("base type", tc.name)
		}
		if base.Origin.Declaration != tc.slot {
			t.Fatal("declaration slot", tc.name, base.Origin.Declaration)
		}
		input, output, installed, err := catalog.InstalledTypeIO(v, base)
		if err != nil || !installed {
			t.Fatal("type io", tc.name, err)
		}
		if input.Name() != tc.name+"_in" || string(input.Signature) != "2275" || input.Result != base.Address().ObjectID {
			t.Fatal("input declaration", tc.name, input.Name(), input.Signature, input.Result)
		}
		if output.Name() != tc.name+"_out" || output.Signature != signatureOf(base.SQLType.ID()) || output.Result != 2275 {
			t.Fatal("output declaration", tc.name, output.Name(), output.Signature, output.Result)
		}
		array := v.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)})
		if !array.SQLType.IsArray() || array.SQLType.Element() != base.SQLType || array.Extension != ext.Address() || array.Origin != nil || array.Namespace() != base.Namespace() || array.Owner != base.Owner {
			t.Fatal("array companion", tc.name)
		}
		if !slices.Contains(ext.Members, array.Address()) {
			t.Fatal("companion membership", tc.name)
		}
	}
	if err := extension.StockVector.ValidateExtension(v, ext); err != nil {
		t.Fatal(err)
	}
	// A forged declaration cannot pass the installation manifest.
	base := v.MustType(ext.Installation.Members[0])
	bad := *base
	bad.ObjectRevision = 0
	state := catalog.CloneState(v.State())
	state.SetDescriptor(bad.Address(), &bad)
	if err := extension.StockVector.ValidateExtension(v.WithState(state), ext); err == nil {
		t.Fatal("forged type accepted")
	}
	proc := v.MustProcedure(ext.Installation.Members[1])
	forged := *proc
	forged.Result++
	state = catalog.CloneState(v.State())
	state.SetDescriptor(forged.Address(), &forged)
	if err := extension.StockVector.ValidateProcedure(v.WithState(state), &forged); err == nil {
		t.Fatal("forged procedure accepted")
	}
	enginetest.Run(t, e, "CREATE EXTENSION IF NOT EXISTS vector")
	again := e.CatalogRead().MustExtension(ext.Address())
	if len(again.Installation.Members) != extension.VectorMemberCount || len(again.Members) != extension.VectorMemberCount+3 {
		t.Fatal("idempotent install changed members")
	}
	enginetest.Run(t, e, "DROP EXTENSION vector")
	after := e.CatalogRead()
	if _, ok := after.Extension(ext.Address()); ok {
		t.Fatal("extension survived drop")
	}
	if _, ok := after.Type(base.Address()); ok {
		t.Fatal("base type survived drop")
	}
	if _, ok := after.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)}); ok {
		t.Fatal("array companion survived drop")
	}
}

func signatureOf(id sqltype.ID) catalog.ProcedureSignature {
	return catalog.ProcedureSignature(strconv.FormatUint(uint64(id), 10))
}

func vectorQuery(t *testing.T, e *core.Engine, query string) [][]string {
	t.Helper()
	result := enginetest.Run(t, e, query)
	if result.Rows == nil {
		t.Fatal("missing rows", query)
	}
	defer func() {
		if err := result.Rows.Close(); err != nil {
			t.Error(err)
		}
	}()
	schema := result.Rows.Schema()
	var rows [][]string
	for {
		row := make([]sqltype.Value, len(schema))
		ok, err := result.Rows.Next(context.Background(), row)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		texts := make([]string, len(row))
		for i, value := range row {
			if value.IsNull() {
				texts[i] = "<null>"
				continue
			}
			texts[i], err = schema[i].Usage.Type.Output(context.Background(), value)
			if err != nil {
				t.Fatal(err)
			}
		}
		rows = append(rows, texts)
	}
	return rows
}

func vectorExecutionError(t *testing.T, e *core.Engine, sql string) *sqlstate.Error {
	t.Helper()
	_, err := enginetest.Execute(e, context.Background(), enginetest.Statement(t, sql), nil)
	if err == nil {
		t.Fatalf("%s unexpectedly succeeded", sql)
	}
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) {
		t.Fatalf("%s: missing SQL diagnostic: %v", sql, err)
	}
	return diagnostic
}

func TestVectorTypmod(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION vector")
	enginetest.Run(t, e, "CREATE TABLE vec_typmod (v vector(3), hv halfvec(3), sv sparsevec(3), va vector(3)[], hva halfvec[], sva sparsevec[])")
	want := [][]string{
		{"v", "3", "vector(3)"},
		{"hv", "3", "halfvec(3)"},
		{"sv", "3", "sparsevec(3)"},
		{"va", "3", "vector(3)[]"},
		{"hva", "-1", "halfvec[]"},
		{"sva", "-1", "sparsevec[]"},
	}
	got := vectorQuery(t, e, "SELECT a.attname, a.atttypmod, format_type(a.atttypid, a.atttypmod) FROM pg_attribute a WHERE a.attrelid='vec_typmod'::regclass AND a.attnum>0 AND NOT a.attisdropped ORDER BY a.attnum")
	if !reflect.DeepEqual(got, want) {
		t.Fatal("attributes", got)
	}
	got = vectorQuery(t, e, "SELECT column_name, data_type, udt_name FROM information_schema.columns WHERE table_name='vec_typmod' ORDER BY ordinal_position")
	want = [][]string{
		{"v", "USER-DEFINED", "vector"},
		{"hv", "USER-DEFINED", "halfvec"},
		{"sv", "USER-DEFINED", "sparsevec"},
		{"va", "ARRAY", "_vector"},
		{"hva", "ARRAY", "_halfvec"},
		{"sva", "ARRAY", "_sparsevec"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("columns", got)
	}
	enginetest.Run(t, e, `INSERT INTO vec_typmod(v,hv,sv,va,hva,sva) VALUES ('[1,2,3]','[1,2,3]','{1:1,3:2}/3','{"[1,2,3]"}','{"[1,2,3]"}','{"{1:1,3:2}/3"}')`)
	got = vectorQuery(t, e, "SELECT v::text, hv::text, sv::text, va::text, hva::text, sva::text FROM vec_typmod")
	want = [][]string{{"[1,2,3]", "[1,2,3]", "{1:1,3:2}/3", `{"[1,2,3]"}`, `{"[1,2,3]"}`, `{"{1:1,3:2}/3"}`}}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("values", got)
	}
	for _, tc := range []struct {
		sql, code, message string
	}{
		{"INSERT INTO vec_typmod(v) VALUES ('[1,2]')", "22000", "expected 3 dimensions, not 2"},
		{"INSERT INTO vec_typmod(hv) VALUES ('[1,2]')", "22000", "expected 3 dimensions, not 2"},
		{"INSERT INTO vec_typmod(sv) VALUES ('{1:1}/2')", "22000", "expected 3 dimensions, not 2"},
		{"INSERT INTO vec_typmod(v) VALUES ('[1,2,3,4]'::vector)", "22000", "expected 3 dimensions, not 4"},
		{`INSERT INTO vec_typmod(va) VALUES ('{"[1,2]"}')`, "22000", "expected 3 dimensions, not 2"},
		{"CREATE TABLE vec_zero (v vector(0))", "22023", "dimensions for type vector must be at least 1"},
		{"CREATE TABLE vec_two (v vector(1,2))", "22023", "invalid type modifier"},
		{"CREATE TABLE vec_overflow (v vector(16001))", "22023", "dimensions for type vector cannot exceed 16000"},
		{"CREATE TABLE vec_sparse_zero (v sparsevec(0))", "22023", "dimensions for type sparsevec must be at least 1"},
	} {
		diagnostic := vectorExecutionError(t, e, tc.sql)
		if diagnostic.Code != tc.code || diagnostic.Message != tc.message {
			t.Fatalf("%s = %s %q", tc.sql, diagnostic.Code, diagnostic.Message)
		}
	}
	got = vectorQuery(t, e, "SELECT '[1,2,3]'::vector::text, '[1,2,3]'::halfvec(3)::text, '{1:1}/3'::sparsevec(3)::text")
	want = [][]string{{"[1,2,3]", "[1,2,3]", "{1:1}/3"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("untyped values", got)
	}
}

func TestVectorProcedureRemap(t *testing.T) {
	e, ext := vectorInstallation(t)
	v := e.CatalogRead()
	base := v.MustType(ext.Installation.Members[extension.VectorTypeSlot()])
	mapped := base.Address()
	mapped.ObjectID += 1000
	remap := extension.ProcedureRemapper(
		extension.DescriptorRemapper(context.Background(), map[ids.ObjectAddress]ids.ObjectAddress{base.Address(): mapped}),
		nil, nil,
	)
	input, err := remap(v.MustProcedure(ext.Installation.Members[extension.VectorInputSlot()]))
	if err != nil {
		t.Fatal(err)
	}
	if input.Result != mapped.ObjectID {
		t.Fatal("input result not remapped", input.Result, mapped.ObjectID)
	}
	output, err := remap(v.MustProcedure(ext.Installation.Members[extension.VectorOutputSlot()]))
	if err != nil {
		t.Fatal(err)
	}
	if output.Signature != signatureOf(sqltype.ID(mapped.ObjectID)) || output.Result != 2275 {
		t.Fatal("output signature not remapped", output.Signature, output.Result)
	}
}
