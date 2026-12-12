package schemacmds_test

import (
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
)

func TestIntarrayGiSTOwnerReplay(t *testing.T) {
	e, ext, _ := intarrayUnitInstalled(t)
	view := e.CatalogRead()
	members := ext.Installation.Members
	roles := e.RoleStore.PublishedRead(&e.Catalog.Owner, view)
	readRecord := func(view catalog.Read) extension.OwnerRecord {
		t.Helper()
		current := view.MustExtension(ext.Address())
		metadata, err := extension.OwnerMetadata(view, roles, current)
		if err != nil {
			t.Fatal(err)
		}
		record, found, err := extension.DecodeOwners(strings.TrimPrefix(metadata, "-- "))
		if err != nil || !found || record.Declarations != extension.IntarrayMemberCount {
			t.Fatal("current cohort must emit its release count", record.Declarations, err)
		}
		return record
	}
	predecessor := func(record extension.OwnerRecord) extension.OwnerRecord {
		record.Declarations = 0
		record.Members = slices.DeleteFunc(slices.Clone(record.Members), func(m extension.MemberOwner) bool {
			return m.Declaration != nil && *m.Declaration >= 49
		})
		return record
	}
	admit := func(t *testing.T, current catalog.Read, record extension.OwnerRecord, want bool) {
		t.Helper()
		records := []extension.OwnerRecord{record}
		if err := extension.ValidateOwnerReplay(t.Context(), current, roles, records); (err == nil) != want {
			t.Fatalf("interim replay admission (want %t): %v", want, err)
		}
		candidate := current.WithState(catalog.CloneState(current.State()))
		changed, err := extension.ImportOwners(t.Context(), candidate, roles, records)
		if (err == nil) != want || changed {
			t.Fatalf("final replay admission (want %t): changed=%t err=%v", want, changed, err)
		}
	}
	current := readRecord(view)
	legacy := predecessor(current)
	admit(t, view, current, true)
	admit(t, view, legacy, true)
	for _, test := range []struct {
		name   string
		record extension.OwnerRecord
	}{
		{"old_missing_sealed_survivor", func() extension.OwnerRecord {
			r := legacy
			r.Members = slices.DeleteFunc(slices.Clone(r.Members), func(m extension.MemberOwner) bool { return m.Declaration != nil && *m.Declaration == 48 })
			return r
		}()},
		{"marked_missing_suffix", func() extension.OwnerRecord { r := legacy; r.Declarations = extension.IntarrayMemberCount; return r }()},
		{"explicit_old_count", func() extension.OwnerRecord { r := legacy; r.Declarations = 49; return r }()},
		{"unmarked_partial_suffix", func() extension.OwnerRecord {
			r := legacy
			for _, m := range current.Members {
				if m.Declaration != nil && *m.Declaration == 49 {
					r.Members = append(slices.Clone(r.Members), m)
				}
			}
			return r
		}()},
	} {
		t.Run(test.name, func(t *testing.T) { admit(t, view, test.record, false) })
	}
	for _, test := range []struct {
		name   string
		change func(*catalog.State)
	}{
		{"changed_suffix_cost", func(state *catalog.State) {
			proc := *view.MustProcedure(members[56])
			proc.Cost = 9
			state.SetDescriptor(proc.Address(), &proc)
		}},
		{"changed_suffix_acl", func(state *catalog.State) {
			proc := *view.MustProcedure(members[56])
			proc.ACL = authorization.ACLValue{Explicit: true}
			state.SetDescriptor(proc.Address(), &proc)
		}},
		{"absent_loose_callback", func(state *catalog.State) {
			row, _ := view.FamilySupport(members[65].ObjectID, 1007, 1007, 3)
			state.RemoveDescriptor(row.Address())
		}},
		{"absent_live_strategy", func(state *catalog.State) {
			row, _ := view.FamilyOperator(members[65].ObjectID, 1007, 1007, 3, 's')
			state.RemoveDescriptor(row.Address())
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := catalog.CloneState(view.State())
			test.change(state)
			admit(t, view.WithState(state), legacy, false)
		})
	}
	t.Run("current_allows_independent_loose_membership", func(t *testing.T) {
		state := catalog.CloneState(view.State())
		row, _ := view.FamilySupport(members[65].ObjectID, 1007, 1007, 3)
		state.RemoveDescriptor(row.Address())
		admit(t, view.WithState(state), current, true)
	})
	t.Run("lawful_old_strategy_retirement", func(t *testing.T) {
		op, done := enginetest.RoleOperation(t, e, "postgres")
		defer done()
		enginetest.RoleExecute(t, e, op, "ALTER EXTENSION intarray DROP OPERATOR public.&&(integer[],integer[])")
		enginetest.RoleExecute(t, e, op, "DROP OPERATOR public.&&(integer[],integer[])")
		retired := e.CatalogRead()
		if retired.Get(members[22]) != nil || view.Get(members[22]) == nil {
			t.Fatal("resolved operator did not retire independently")
		}
		for _, family := range []ids.OID{members[65].ObjectID, members[67].ObjectID} {
			if _, ok := retired.FamilyOperator(family, 1007, 1007, 3, 's'); ok {
				t.Fatal("retired declaration retained AUTO family member")
			}
		}
		retiredLegacy := predecessor(readRecord(retired))
		admit(t, retired, retiredLegacy, true)
		enginetest.RoleExecute(t, e, op, "CREATE FUNCTION public.overlap_shadow(integer[],integer[]) RETURNS boolean LANGUAGE sql IMMUTABLE AS 'SELECT false'")
		enginetest.RoleExecute(t, e, op, "CREATE OPERATOR public.&& (LEFTARG=integer[], RIGHTARG=integer[], FUNCTION=public.overlap_shadow)")
		admit(t, e.CatalogRead(), retiredLegacy, false)
	})
}
