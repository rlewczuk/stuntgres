package authorization

import (
	"context"
	"reflect"
	"testing"
)

func TestRoleTransactionalRootMerge(t *testing.T) {
	domain := new(Domain)
	base := Seed(domain)
	refs := []PrincipalRef{domain.Principal(20001), domain.Principal(20002), domain.Principal(20003)}
	for i, name := range []string{"a", "b", "c"} {
		next, err := base.PutDescriptor(RoleDescriptor{Ref: refs[i], Name: name, Inherit: true, AuthIDVersion: uint64(i + 2)})
		if err != nil {
			t.Fatal(err)
		}
		base = next
	}
	mutate := func(root *Root, ref PrincipalRef, version uint64, login bool) Root {
		d, err := root.Read(PrincipalRef{}).Descriptor(ref)
		if err != nil {
			t.Fatal(err)
		}
		d.AuthIDVersion, d.Login = version, login
		next, err := root.PutDescriptor(d)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	t.Run("disjoint_descriptors_and_edges", func(t *testing.T) {
		candidate := mutate(&base, refs[0], 10, true)
		current := mutate(&base, refs[1], 11, true)
		candidate.edges = append(append([]Membership(nil), candidate.edges...), Membership{Role: refs[0], Member: refs[2], Grantor: domain.Principal(BootstrapPrincipalID), Inherit: true, Set: true})
		current.edges = append(append([]Membership(nil), current.edges...), Membership{Role: refs[1], Member: refs[2], Grantor: domain.Principal(BootstrapPrincipalID), Admin: true})
		before, left, right := base.Read(PrincipalRef{}).Memberships(), candidate.Read(PrincipalRef{}).Memberships(), current.Read(PrincipalRef{}).Memberships()
		merged, err := MergeRoots(context.Background(), &base, &candidate, &current)
		if err != nil {
			t.Fatal(err)
		}
		for _, ref := range refs[:2] {
			d, _ := merged.Read(PrincipalRef{}).Find(ref)
			if !d.Login {
				t.Fatal("lost disjoint role change", ref)
			}
		}
		if len(merged.edges) != len(base.edges)+2 {
			t.Fatal("lost independent edge")
		}
		if !reflect.DeepEqual(before, base.Read(PrincipalRef{}).Memberships()) || !reflect.DeepEqual(left, candidate.Read(PrincipalRef{}).Memberships()) || !reflect.DeepEqual(right, current.Read(PrincipalRef{}).Memberships()) {
			t.Fatal("merge mutated an input")
		}
		old, _ := base.Read(PrincipalRef{}).Find(refs[0])
		if old.Login {
			t.Fatal("merge changed retained descriptor")
		}
	})
	t.Run("noop_and_changed_back_versions_conflict", func(t *testing.T) {
		candidate := mutate(&base, refs[0], 20, true)
		for _, current := range []Root{mutate(&base, refs[0], 21, false), mutate(&base, refs[0], 22, false)} {
			if _, err := MergeRoots(context.Background(), &base, &candidate, &current); err == nil {
				t.Fatal("equal semantic values concealed a different authid tuple")
			}
		}
		if merged, err := MergeRoots(context.Background(), &base, &candidate, &base); err != nil || merged != &candidate {
			t.Fatal("unchanged predecessor rejected", err)
		}
	})
	t.Run("comment_and_tuple_merge_independently", func(t *testing.T) {
		comment := func(root *Root, text string) Root {
			d := root.roles[refs[0]]
			d.Comment = text
			next, err := root.PutDescriptor(d)
			if err != nil {
				t.Fatal(err)
			}
			return next
		}
		merge := func(candidate, current Root) RoleDescriptor {
			t.Helper()
			merged, err := MergeRoots(context.Background(), &base, &candidate, &current)
			if err != nil {
				t.Fatal(err)
			}
			return merged.roles[refs[0]]
		}
		altered, commented := mutate(&base, refs[0], 25, true), comment(&base, "peer")
		want := altered.roles[refs[0]]
		want.Comment = "peer"
		if got := merge(altered, commented); got != want {
			t.Fatalf("attributes over a peer comment: %+v", got)
		}
		if got := merge(commented, altered); got != want {
			t.Fatalf("comment over peer attributes: %+v", got)
		}
		both := comment(&altered, "own")
		for name, current := range map[string]Root{"comment": commented, "attributes": mutate(&base, refs[0], 26, false)} {
			if _, err := MergeRoots(context.Background(), &base, &both, &current); err == nil {
				t.Fatalf("lost a peer's %s", name)
			}
		}
		retired := base.Retire(map[PrincipalRef]RoleDescriptor{refs[0]: base.roles[refs[0]]})
		merged, err := MergeRoots(context.Background(), &base, &retired, &commented)
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := merged.roles[refs[0]]; exists {
			t.Fatal("a peer comment revived a retired role")
		}
		if _, err := MergeRoots(context.Background(), &base, &retired, &altered); err == nil {
			t.Fatal("retirement ignored a peer's attributes")
		}
		if _, err := MergeRoots(context.Background(), &base, &commented, &retired); err == nil {
			t.Fatal("a comment ignored the role's retirement")
		}
	})
	t.Run("merged_cycle_and_retired_endpoint", func(t *testing.T) {
		candidate, current := base, base
		candidate.edges = append(append([]Membership(nil), base.edges...), Membership{Role: refs[0], Member: refs[1], Grantor: domain.Principal(BootstrapPrincipalID), Set: true})
		current.edges = append(append([]Membership(nil), base.edges...), Membership{Role: refs[1], Member: refs[0], Grantor: domain.Principal(BootstrapPrincipalID), Inherit: true})
		if _, err := MergeRoots(context.Background(), &base, &candidate, &current); err == nil {
			t.Fatal("merged cycle accepted")
		}
		retired := base.Retire(map[PrincipalRef]RoleDescriptor{refs[0]: base.roles[refs[0]]})
		if _, err := MergeRoots(context.Background(), &base, &retired, &current); err == nil {
			t.Fatal("surviving peer edge adopted a retired endpoint")
		}
	})
	t.Run("name_and_grantor_identity", func(t *testing.T) {
		candidate, err := base.PutDescriptor(RoleDescriptor{Ref: domain.Principal(30001), Name: "same", AuthIDVersion: 30})
		if err != nil {
			t.Fatal(err)
		}
		current, err := base.PutDescriptor(RoleDescriptor{Ref: domain.Principal(30002), Name: "same", AuthIDVersion: 31})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := MergeRoots(context.Background(), &base, &candidate, &current); err == nil {
			t.Fatal("same-name independent principals merged")
		}
		candidate = base
		candidate.edges = append(append([]Membership(nil), base.edges...), Membership{Role: refs[0], Member: refs[1], Grantor: refs[2], Inherit: true})
		current = base.Retire(map[PrincipalRef]RoleDescriptor{refs[2]: base.roles[refs[2]]})
		if _, err := MergeRoots(context.Background(), &base, &candidate, &current); err == nil {
			t.Fatal("retired grantor survived merged validation")
		}
	})
}
