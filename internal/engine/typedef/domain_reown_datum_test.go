package typedef

import (
	"testing"

	"stuntgres/internal/sqltype"
)

func TestReownDomainDatumGiSTStorageKeyBoundary(t *testing.T) {
	source, err := sqltype.GiSTStorageKey(19001, "gbtreekey8", "public.gbtreekey8", 8)
	if err != nil {
		t.Fatal(err)
	}
	same, err := sqltype.GiSTStorageKey(19002, "gbtreekey8", "public.gbtreekey8", 8)
	if err != nil {
		t.Fatal(err)
	}
	longer, err := sqltype.GiSTStorageKey(19003, "gbtreekey16", "public.gbtreekey16", 16)
	if err != nil {
		t.Fatal(err)
	}
	enum, err := sqltype.Enum(19004, "gist_enum", "public.gist_enum", []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	value := sqltype.Null(source)
	imports := map[*sqltype.Descriptor]*sqltype.Descriptor{source: same}
	mapped, err := ReownDomainDatum(value, same, nil, imports, nil)
	if err != nil || mapped.Type() != same || !mapped.IsNull() {
		t.Fatal("same-length GiST storage key import", mapped.Type(), mapped.IsNull(), err)
	}
	for _, target := range []*sqltype.Descriptor{longer, enum} {
		failed, err := ReownDomainDatum(value, target, nil, map[*sqltype.Descriptor]*sqltype.Descriptor{source: target}, nil)
		if err == nil || err.Error() != "stuntgres: invalid imported GiST storage key" || failed != (sqltype.Value{}) {
			t.Fatal("invalid GiST storage key import", target.Name(), failed, err)
		}
	}
}
