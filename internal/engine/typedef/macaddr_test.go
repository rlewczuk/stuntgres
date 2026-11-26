package typedef

import (
	"testing"

	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestMACADDRStorageAdmission(t *testing.T) {
	if UnsupportedColumnType(parser.TypeName{Name: "macaddr"}) {
		t.Fatal("scalar still unsupported")
	}
	if UnsupportedColumnType(parser.TypeName{Name: "macaddr8"}) {
		t.Fatal("macaddr8 scalar still unsupported")
	}
	var scalar, array *sqltype.Descriptor
	for _, d := range sqltype.Builtins() {
		switch d.ID() {
		case sqltype.Macaddr:
			scalar = d
		case 1040:
			array = d
		}
	}
	if !StoredArrayElement(scalar) || !sqltype.StoredScalarCastType(scalar.ID()) {
		t.Fatal("scalar missing from cast or array-element admission", scalar)
	}
	if !StoredArrayElement(array) || array.Element() != scalar {
		t.Fatal("builtin array missing stored admission or element ownership", array)
	}
	domain, err := sqltype.Domain(60001, "mac_domain", "public.mac_domain", scalar.Usage())
	if err != nil {
		t.Fatal(err)
	}
	if StoredArrayElement(domain) {
		t.Fatal("MACADDR domain element acquired stored array admission", domain)
	}
}
