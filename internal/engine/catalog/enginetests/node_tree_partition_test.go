package enginetests_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/util"
)

func TestNodeTreeExactRepresentationPartitionProducer(t *testing.T) {
	ctx := context.Background()
	types := map[sqltype.ID]*sqltype.Descriptor{}
	for _, d := range sqltype.Builtins() {
		types[d.ID()] = d
	}
	integer, text := types[sqltype.Int4], types[sqltype.Text]
	one, err := sqltype.Integer(integer, 1)
	if err != nil {
		t.Fatal(err)
	}
	constOne := "{CONST :consttype 23 :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull false :location -1 :constvalue 4 [ 1 0 0 0 0 0 0 0 ]}"
	constNull := "{CONST :consttype 23 :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull true :location -1 :constvalue <>}"
	constText := "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 6 [ 24 0 0 0 -61 -87 ]}"
	for _, tc := range []struct {
		name  string
		bound catalog.PartitionMembership
		usage sqltype.Usage
		want  string
	}{
		{"hash", catalog.PartitionMembership{Strategy: parser.PartitionHash, Modulus: 4, Remainder: 1}, integer.Usage(), "{PARTITIONBOUNDSPEC :strategy h :is_default false :modulus 4 :remainder 1 :listdatums <> :lowerdatums <> :upperdatums <> :location -1}"},
		{"default_list", catalog.PartitionMembership{Strategy: parser.PartitionList, DefaultBound: true}, integer.Usage(), "{PARTITIONBOUNDSPEC :strategy l :is_default true :modulus 0 :remainder 0 :listdatums <> :lowerdatums <> :upperdatums <> :location -1}"},
		{"default_range", catalog.PartitionMembership{Strategy: parser.PartitionRange, DefaultBound: true}, integer.Usage(), "{PARTITIONBOUNDSPEC :strategy r :is_default true :modulus 0 :remainder 0 :listdatums <> :lowerdatums <> :upperdatums <> :location -1}"},
		{"list_null", catalog.PartitionMembership{Strategy: parser.PartitionList, Values: []catalog.PartitionDatum{{Value: one}, {Value: sqltype.Null(integer)}}}, integer.Usage(), "{PARTITIONBOUNDSPEC :strategy l :is_default false :modulus 0 :remainder 0 :listdatums (" + constOne + " " + constNull + ") :lowerdatums <> :upperdatums <> :location -1}"},
		{"list_multibyte", catalog.PartitionMembership{Strategy: parser.PartitionList, Values: []catalog.PartitionDatum{{Value: sqltype.String(text, "é")}}}, text.Usage(), "{PARTITIONBOUNDSPEC :strategy l :is_default false :modulus 0 :remainder 0 :listdatums (" + constText + ") :lowerdatums <> :upperdatums <> :location -1}"},
		{"range_minimum", catalog.PartitionMembership{Strategy: parser.PartitionRange, Lower: []catalog.PartitionDatum{{Kind: -1}}, Upper: []catalog.PartitionDatum{{Value: one}}}, integer.Usage(), "{PARTITIONBOUNDSPEC :strategy r :is_default false :modulus 0 :remainder 0 :listdatums <> :lowerdatums ({PARTITIONRANGEDATUM :kind -1 :value <> :location -1}) :upperdatums ({PARTITIONRANGEDATUM :kind 0 :value " + constOne + " :location -1}) :location -1}"},
		{"range_maximum", catalog.PartitionMembership{Strategy: parser.PartitionRange, Lower: []catalog.PartitionDatum{{Value: one}}, Upper: []catalog.PartitionDatum{{Kind: 1}}}, integer.Usage(), "{PARTITIONBOUNDSPEC :strategy r :is_default false :modulus 0 :remainder 0 :listdatums <> :lowerdatums ({PARTITIONRANGEDATUM :kind 0 :value " + constOne + " :location -1}) :upperdatums ({PARTITIONRANGEDATUM :kind 1 :value <> :location -1}) :location -1}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keys := []catalog.PartitionKeyEntry{{Usage: tc.usage}}
			root, err := catalog.CapturePartitionBoundTree(ctx, &tc.bound, keys)
			if err != nil {
				t.Fatal(err)
			}
			// Construction owns its images: later scratch mutation cannot change it.
			keys[0].Usage = sqltype.Usage{}
			clear(tc.bound.Values)
			clear(tc.bound.Lower)
			clear(tc.bound.Upper)
			for range 2 {
				size, err := root.PayloadSize(ctx)
				if err != nil || size != uint64(len(tc.want)) {
					t.Fatalf("count %d/%v; want %d", size, err, len(tc.want))
				}
				data, err := root.AppendPayload(ctx, nil)
				if err != nil || string(data) != tc.want {
					t.Fatalf("payload %s/%v; want %s", data, err, tc.want)
				}
			}
			allocations, _ := util.AllocationsPerCall(100, func() { _, err = root.PayloadSize(ctx) })
			if err != nil || allocations != 0 {
				t.Fatal("count allocations", allocations, err)
			}
		})
	}
}

func TestNodeTreeExactRepresentationPartitionProducerAuthority(t *testing.T) {
	ctx := context.Background()
	var integer, foreign *sqltype.Descriptor
	for _, d := range sqltype.Builtins() {
		if d.ID() == sqltype.Int4 {
			integer = d
		}
	}
	for _, d := range sqltype.Builtins() {
		if d.ID() == sqltype.Int4 {
			foreign = d
		}
	}
	one, err := sqltype.Integer(foreign, 1)
	if err != nil {
		t.Fatal(err)
	}
	keys := []catalog.PartitionKeyEntry{{Usage: integer.Usage()}}
	for _, bound := range []*catalog.PartitionMembership{
		nil,
		{Strategy: parser.PartitionHash, Modulus: 0},
		{Strategy: parser.PartitionHash, Modulus: 4, Remainder: -1},
		{Strategy: parser.PartitionList, Values: []catalog.PartitionDatum{{Value: one}}},
		{Strategy: parser.PartitionRange, Lower: []catalog.PartitionDatum{{Kind: -1}}},
	} {
		if root, err := catalog.CapturePartitionBoundTree(ctx, bound, keys); err == nil || root != nil {
			t.Fatal("invalid bound acquired authority", root, err)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	bound := &catalog.PartitionMembership{Strategy: parser.PartitionHash, Modulus: 4, Remainder: 1}
	if root, err := catalog.CapturePartitionBoundTree(canceled, bound, keys); root != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(root, err)
	}
	if root, err := catalog.CapturePartitionBoundTree(ctx, bound, keys); root == nil || err != nil {
		t.Fatal("reuse", root, err)
	}
}
