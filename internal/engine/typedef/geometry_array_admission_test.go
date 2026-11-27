package typedef

import (
	"testing"

	"stuntgres/internal/sqltype"
)

func TestGeometryArrayStorageAdmission(t *testing.T) {
	types := make(map[sqltype.ID]*sqltype.Descriptor)
	for _, d := range sqltype.Builtins() {
		types[d.ID()] = d
	}
	for _, id := range []sqltype.ID{sqltype.Lseg, sqltype.Circle} {
		element := types[id]
		if !element.IsBuiltin() || !StoredArrayElement(element) {
			t.Fatalf("builtin element %d lacks stored array admission", id)
		}
		t.Run(element.Name(), func(t *testing.T) {
			array := types[element.AssociatedArray()]
			if !StoredArrayElement(array) || array.Element() != element {
				t.Fatal("canonical companion lacks stored array admission or reciprocal identity")
			}

			domain, err := sqltype.Domain(60001, "geom_domain", "public.geom_domain", element.Usage())
			if err != nil {
				t.Fatal(err)
			}
			if !domain.Concrete() || domain.BaseType() != element || StoredArrayElement(domain) {
				t.Fatal("concrete scalar domain must resolve to the builtin but remain excluded")
			}

			// A deliberately colliding OID must not substitute for builtin provenance.
			other, err := sqltype.Enum(id, "geom_collision", "public.geom_collision", []string{"value"})
			if err != nil {
				t.Fatal(err)
			}
			if StoredArrayElement(other) {
				t.Fatal("nonbuiltin descriptor acquired geometric storage admission")
			}
		})
	}
}
