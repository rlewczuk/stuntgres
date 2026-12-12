package enginetests_test

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

func TestLtreeGiSTStorageRename(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION ltree")
	enginetest.Run(t, e, "CREATE TABLE storage_values(k ltree_gist, a ltree_gist[], b ltree_gist[], c ltree_gist[])")
	enginetest.Run(t, e, "INSERT INTO storage_values VALUES (NULL, '{NULL}', '{}', NULL)")

	read := func() [4]sqltype.Value {
		t.Helper()
		rows := enginetest.Run(t, e, "SELECT k, a, b, c FROM storage_values").Rows
		var v [4]sqltype.Value
		if ok, err := rows.Next(t.Context(), v[:]); err != nil || !ok {
			t.Fatal("stored opaque row unavailable", ok, err)
		}
		return v
	}
	before := read()
	enginetest.Run(t, e, "ALTER TYPE ltree_gist RENAME TO renamed_storage")
	after := read()
	base, array := after[0].Type(), after[1].Type()
	if !base.IsLtreeGiST() || base.Name() != "renamed_storage" || base.ID() != before[0].Type().ID() ||
		array.ID() != before[1].Type().ID() || array.Element() != base {
		t.Fatal("rename did not preserve the storage and companion identities")
	}
	if after[0] != sqltype.Null(base) || after[1].IsNull() || after[1].ArrayLen() != 1 || after[1].ArrayElement(0) != sqltype.Null(base) ||
		after[2].Type() != array || after[2].IsNull() || after[2].ArrayLen() != 0 || after[3] != sqltype.Null(array) {
		t.Fatal("rename did not preserve stored opaque values")
	}
	for i, v := range before {
		if v.Type() == after[i].Type() {
			t.Fatalf("column %d retained the predecessor generation", i)
		}
		if _, err := typedef.ReownDomainDatum(v, after[i].Type(), nil, nil, nil); err == nil {
			t.Fatalf("column %d crossed generations without the rename's import authority", i)
		}
	}
}
