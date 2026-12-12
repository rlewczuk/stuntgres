package index

import (
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
)

func TestGiSTClassOptionDefaults(t *testing.T) {
	state := catalog.NewState(1)
	catalog.InstallBuiltinAccessMethods(state)
	catalog.InstallBuiltinFamilies(state, authorization.PrincipalRef{})
	catalog.InstallBuiltinClasses(state, authorization.PrincipalRef{})
	view := catalog.NewRead(&catalog.Owner{}, state)
	class, ok := view.IndexClass(10072)
	if !ok {
		t.Fatal("missing seeded tsvector class")
	}
	if effective, err := validateClassOptions(view, catalog.IndexKey{Class: class}); err != nil || effective != 124 {
		t.Fatal("absent tsvector option did not bind its own released default", effective, err)
	}
}
