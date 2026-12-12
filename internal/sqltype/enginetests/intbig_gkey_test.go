package enginetests

import (
	"context"
	"encoding/binary"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestIntbigGkeyType(t *testing.T) {
	makeType := func(id sqltype.ID) *sqltype.Descriptor {
		d, err := sqltype.IntbigGkey(id, "intbig_gkey", "public.intbig_gkey")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d, same, destination := makeType(65000), makeType(65000), makeType(65001)
	if !d.Concrete() || !d.IsIntbigGkey() || !d.IsUserDefined() || d.IsBuiltin() || d.DatabaseName() != "INTBIG_GKEY" {
		t.Fatal("authentic support family identity")
	}
	metadata, ok := d.PGTypeMetadata()
	if !ok || metadata.Length != -1 || metadata.ByValue || metadata.Alignment != "i" || metadata.Storage != "p" || metadata.Kind != "b" || metadata.Category != "U" || metadata.Modifier != -1 || metadata.Collation != 0 {
		t.Fatal("released support metadata", metadata)
	}
	for _, tc := range []struct {
		id                sqltype.ID
		name, declaration string
	}{
		{0, "key", "public.key"}, {sqltype.Unknown, "key", "public.key"}, {65000, "", "public.key"}, {65000, "key", ""},
	} {
		if _, err := sqltype.IntbigGkey(tc.id, tc.name, tc.declaration); err == nil {
			t.Fatal("invalid support descriptor accepted", tc)
		}
	}
	want := sqlstate.New("0A000", "cannot accept a value of type intbig_gkey")
	for _, input := range []string{"", "x", "{}", "NULL", "é", "\x00"} {
		value, err := d.Input(t.Context(), input, -1)
		var diagnostic *sqlstate.Error
		if value.Type() != nil || !errors.As(err, &diagnostic) || !reflect.DeepEqual(diagnostic, want) {
			t.Fatalf("rejecting key input %q value=%v diagnostic=%#v error=%v", input, value, diagnostic, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.Input(ctx, "x", -1); !errors.Is(err, context.Canceled) {
		t.Fatal("ordinary input cancellation", err)
	}
	null := sqltype.Null(d)
	if literal, err := d.SQLLiteral(t.Context(), null); err != nil || literal != "NULL" {
		t.Fatal("typed support NULL literal", literal, err)
	}
	if value, err := null.Retag(same); err != nil || value.Type() != same || !value.IsNull() {
		t.Fatal("NULL generation retag", value, err)
	}
	if _, err := null.Retag(destination); err == nil {
		t.Fatal("ordinary retag granted cross-OID import")
	}
	if value, err := null.RemapIntbigGkey(destination); err != nil || value.Type() != destination || !value.IsNull() || null.Type() != d {
		t.Fatal("authorized NULL import changed source", value, err)
	}
	wrong, err := sqltype.QueryInt(d.ID(), "intbig_gkey", "public.intbig_gkey")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := null.Retag(wrong); err == nil {
		t.Fatal("same OID/spelling granted foreign family authority")
	}
	if _, err := null.RemapIntbigGkey(wrong); err == nil {
		t.Fatal("foreign destination granted support import")
	}
	array, err := sqltype.Array(65002, "_intbig_gkey", d)
	if err != nil || array.Element() != d || !array.Concrete() {
		t.Fatal("real generic support array", array, err)
	}
	for _, input := range []string{"{}", "{NULL}", "[0:1]={NULL,NULL}"} {
		value, err := array.Input(t.Context(), input, -1)
		if err != nil {
			t.Fatal("support array input", input, err)
		}
		if output, err := array.Output(t.Context(), value); err != nil || output != input {
			t.Fatal("support array output", output, err)
		}
	}
	if value, err := array.Input(t.Context(), "{x}", -1); err == nil || value.Type() != nil {
		t.Fatal("nonnull array element bypassed rejecting key input", value, err)
	}
	if eq, order := sqltype.ComparisonCapabilities(d); eq || order {
		t.Fatal("support storage granted leaf comparison algorithms")
	}
	// There is deliberately no public nonnull key constructor. The output
	// branch's released rejection is implemented without fabricating a datum
	// solely for a test; a public key producer belongs to the index leaf.
}

func TestLtreeGiSTStorageType(t *testing.T) {
	storage, err := sqltype.LtreeGiST(65010, "renamed", "private.renamed")
	if err != nil || !storage.IsLtreeGiST() || !storage.Concrete() || !storage.IsUserDefined() || storage.IsIntbigGkey() || storage.IsLtree() || storage.DatabaseName() != "LTREE_GIST" {
		t.Fatal("nominal storage type", storage, err)
	}
	facts, ok := storage.PGTypeMetadata()
	if !ok || facts.Length != -1 || facts.ByValue || facts.Alignment != "i" || facts.Storage != "p" || facts.Kind != "b" || facts.Category != "U" || facts.Receive != 0 || facts.Send != 0 {
		t.Fatal("released storage metadata", facts)
	}
	null := sqltype.Null(storage)
	if got, err := null.Retag(storage); err != nil || got != null {
		t.Fatal("exact typed NULL generation did not retag", got, err)
	}
	equalOID, err := sqltype.LtreeGiST(storage.ID(), storage.Name(), storage.SQLName())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := null.Retag(equalOID); err == nil {
		t.Fatal("ordinary retag accepted an equal-OID ltree_gist generation")
	}
	destination, err := sqltype.LtreeGiST(65020, "ltree_gist", "other.ltree_gist")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := null.RemapLtreeGiST(destination); err != nil || got.Type() != destination || !got.IsNull() || null.Type() != storage {
		t.Fatal("typed NULL remap lost destination identity", got, err)
	}
	foreign, err := sqltype.IntbigGkey(storage.ID(), storage.Name(), storage.SQLName())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := null.Retag(foreign); err == nil {
		t.Fatal("same spelling and OID made unrelated opaque storage equivalent")
	}
	if _, err := null.RemapLtreeGiST(foreign); err == nil {
		t.Fatal("remap conflated unrelated opaque storage")
	}
	array, err := sqltype.Array(65011, "_renamed", storage)
	if err != nil {
		t.Fatal(err)
	}
	facts, ok = array.PGTypeMetadata()
	if !ok || facts.Storage != "x" || facts.Category != "A" || facts.Element != storage.ID() {
		t.Fatal("generic reciprocal array facts", facts)
	}
	foreignArray, err := sqltype.Array(array.ID(), array.Name(), foreign)
	if err != nil {
		t.Fatal(err)
	}
	equalOIDArray, err := sqltype.Array(array.ID(), array.Name(), equalOID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqltype.Null(array).Retag(equalOIDArray); err == nil {
		t.Fatal("NULL array retag accepted an equal-OID ltree_gist element generation")
	}
	for _, text := range []string{"{}", "{NULL}", "{NULL,NULL}"} {
		got, err := array.Input(t.Context(), text, -1)
		if err != nil {
			t.Fatal(err)
		}
		if output, err := array.Output(t.Context(), got); err != nil || output != text {
			t.Fatal("array round trip invoked nonexistent payload codec", output, err)
		}
		if data, err := array.AppendBinaryWithEnvironment(t.Context(), nil, got, sqltype.OutputEnvironment{}); data != nil || !reflect.DeepEqual(err, sqlstate.New("42883", "no binary output function available for type renamed")) {
			t.Fatalf("binary array output of %q = %x, %v", text, data, err)
		}
		if _, err := got.Retag(foreignArray); err == nil {
			t.Fatal("array retag conflated unrelated opaque storage")
		}
		if _, err := got.Retag(equalOIDArray); err == nil {
			t.Fatal("array retag accepted an equal-OID ltree_gist element generation")
		}
	}
	for _, words := range [][]uint32{
		{0, 0, uint32(storage.ID())},
		{1, 1, uint32(storage.ID()), 1, 1, ^uint32(0)},
	} {
		var data []byte
		for _, word := range words {
			data = binary.BigEndian.AppendUint32(data, word)
		}
		if value, err := array.BinaryInputWithEnvironment(t.Context(), data, -1, sqltype.InputEnvironment{}); value.Type() != nil || !reflect.DeepEqual(err, sqlstate.New("42883", "no binary input function available for type renamed")) {
			t.Fatalf("binary array input of %x = %v, %v", data, value, err)
		}
	}
	if err := array.CheckBinaryInput(); err != nil {
		t.Fatalf("array binary input metadata check should defer element codec to non-NULL arrays: %v", err)
	}
	if err := array.CheckBinaryOutput(); err != nil {
		t.Fatalf("array binary output metadata check should defer element codec to non-NULL arrays: %v", err)
	}
	want := sqlstate.New("0A000", "cannot accept a value of type ltree_gist")
	for _, typ := range []*sqltype.Descriptor{storage, array} {
		text := "foo"
		if typ == array {
			text = "{foo}"
		}
		got, err := typ.Input(t.Context(), text, -1)
		var diagnostic *sqlstate.Error
		if got.Type() != nil || !errors.As(err, &diagnostic) || !reflect.DeepEqual(diagnostic, want) {
			t.Fatal("wrong rejecting input diagnostic", got, diagnostic, err)
		}
	}
}
