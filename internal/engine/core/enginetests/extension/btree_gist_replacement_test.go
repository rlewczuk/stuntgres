package extension_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
)

func TestBtreeGiSTScalarReplacementIdentity(t *testing.T) {
	target, source := engine.New(), engine.New()
	enginetest.Run(t, target, "CREATE EXTENSION btree_gist")
	for _, q := range []string{
		"CREATE TABLE shift_identities(n integer)",
		"CREATE EXTENSION btree_gist",
		"CREATE TABLE replaced(a integer, b bigint)",
		"INSERT INTO replaced VALUES (1,2),(3,NULL)",
		"ALTER OPERATOR FAMILY public.gist_int4_ops USING gist DROP FUNCTION 11 (integer, integer)",
	} {
		enginetest.Run(t, source, q)
	}
	dump := func() string {
		t.Helper()
		var b bytes.Buffer
		if err := engine.Dump(t.Context(), target, &b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	live, _ := target.CatalogRead().DefaultOperatorClass(783, 23)
	imported, _ := source.CatalogRead().DefaultOperatorClass(783, 23)
	if live.Origin.Installation.Cohort == imported.Origin.Installation.Cohort {
		t.Fatal("fixture did not distinguish installation identities")
	}
	if _, err := target.ReplaceCatalog(context.Background(), source, source.CatalogRead()); err != nil {
		t.Fatal(err)
	}
	view := target.CatalogRead()
	class, _ := view.DefaultOperatorClass(783, 23)
	installation := class.Origin.Installation
	if installation.Cohort != live.Origin.Installation.Cohort ||
		len(installation.FamilyMembers) != len(live.Origin.Installation.FamilyMembers) ||
		len(installation.FamilyMembers) < 47+75+18+30 {
		t.Fatal("replacement lost the live cohort or its sealed family rows", installation.Cohort, len(installation.FamilyMembers))
	}
	missing := 0
	for address, member := range installation.FamilyMembers {
		if member.Address() != address {
			t.Fatal("remapped family row kept its imported identity", address, member)
		}
		if !catalog.SameOperatorFamilyMember(member, view.Get(address)) {
			missing++
		}
	}
	if missing != 1 {
		t.Fatal("sealed rows that are not current:", missing)
	}
	if _, err := extension.BtreeGiSTClassBindings(view, class); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE INDEX replaced_i ON replaced USING gist(a,b)",
		"CREATE TABLE excluded(n integer, EXCLUDE USING gist(n WITH =))",
		"INSERT INTO excluded VALUES (1)",
	} {
		enginetest.Run(t, target, q)
	}
	image := dump()
	dropped := 0
	for line := range strings.Lines(image) {
		if !strings.HasPrefix(line, "ALTER OPERATOR FAMILY") {
			continue
		}
		if strings.Contains(line, " ADD ") {
			t.Fatal("image adds a released family row again:", line)
		}
		if strings.Contains(line, "DROP FUNCTION 11 (INTEGER, INTEGER)") {
			dropped++
		}
	}
	if dropped != 1 {
		t.Fatal("image lost the family row removal", dropped)
	}
	fresh := engine.New()
	if err := engine.Restore(t.Context(), fresh, strings.NewReader(image)); err != nil {
		t.Fatal(err)
	}
	enginetest.Run(t, fresh, "CREATE INDEX replaced_again ON replaced USING gist(a,b)")
}
