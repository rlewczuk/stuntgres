package catalogreplace

import (
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

func TestPGInitPrivsRemap(t *testing.T) {
	source, wrapper, server, _ := fdwUnitSource()
	owner := source.Bootstrap
	acl := authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{
		{Grantor: owner, Grantee: authorization.ACLGrantee{Public: true}, Privileges: authorization.UsagePrivilege},
		{Grantor: owner, Grantee: authorization.ACLGrantee{Role: owner}, Privileges: authorization.UsagePrivilege, GrantOptions: authorization.UsagePrivilege},
	}}
	a, b := wrapper.Address(), server.Address()
	source.State.SetInitialPrivileges(map[ids.ObjectAddress]*catalog.InitialPrivilegeRecord{a: {PrivType: 'e', ACL: acl}, b: {PrivType: 'i', ACL: acl}})
	source.State.SetInitialPrivilegeBaseline(map[ids.ObjectAddress]*catalog.InitialPrivilegeRecord{a: source.State.InitialPrivilege(a)})
	next := catalog.CloneState(source.State)
	targetDomain := new(authorization.Domain)
	principal := func(ref authorization.PrincipalRef) (authorization.PrincipalRef, error) {
		return targetDomain.Principal(ref.ID()), nil
	}
	if err := catalog.RemapPrincipals(next, catalog.PrincipalRemap{Principal: principal, SeededOwner: func(ref authorization.PrincipalRef, _ bool) (authorization.PrincipalRef, error) {
		return principal(ref)
	}}); err != nil {
		t.Fatal(err)
	}
	mapped := next.InitialPrivilege(a)
	if mapped.ACL.Entries[0].Grantor == owner || mapped.ACL.Entries[1].Grantee.Role == owner || !mapped.ACL.Entries[0].Grantee.Public || source.State.InitialPrivilege(a).ACL.Entries[0].Grantor != owner {
		t.Fatal("principal remap retained foreign authority or mutated source")
	}
	for address, record := range next.InitialPrivilegeBaseline() {
		if address != a || record.ACL.Entries[0].Grantor == owner || record.ACL.Entries[0].Grantor != mapped.ACL.Entries[0].Grantor {
			t.Fatal("comparison baseline retained foreign principal authority")
		}
	}
	newA, newB := a, b
	newA.ObjectID += 100
	newB.ObjectID += 200
	if err := RemapReplacementIdentities(source.Catalog, next, nil, map[ids.ObjectAddress]ids.ObjectAddress{a: newA, b: newB}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if next.InitialPrivilege(a) != nil || next.InitialPrivilege(b) != nil || next.InitialPrivilege(newA) != mapped || next.InitialPrivilege(newB).PrivType != 'i' || source.State.InitialPrivilege(a) == nil {
		t.Fatal("historical address remap lost data or changed source")
	}
	for address := range next.InitialPrivilegeBaseline() {
		if address != newA {
			t.Fatal("comparison baseline did not follow object mapping", address)
		}
	}
	broken := catalog.CloneState(next)
	if err := remapInitialPrivilegeAddresses(broken, map[ids.ObjectAddress]ids.ObjectAddress{newA: newB}); err == nil {
		t.Fatal("cross-class mapping accepted")
	}
	if broken.InitialPrivilege(newA) != mapped {
		t.Fatal("failed remap changed historical map")
	}
}

func TestPGInitPrivsBaselineRemap(t *testing.T) {
	source, wrapper, _, _ := fdwUnitSource()
	address := wrapper.Address()
	acl := authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{
		{Grantor: source.Bootstrap, Grantee: authorization.ACLGrantee{Role: source.Bootstrap}, Privileges: authorization.UsagePrivilege},
		{Grantor: source.Bootstrap, Grantee: authorization.ACLGrantee{Public: true}, Privileges: authorization.UsagePrivilege},
	}}
	record := &catalog.InitialPrivilegeRecord{PrivType: 'i', ACL: acl}
	source.State.SetInitialPrivileges(map[ids.ObjectAddress]*catalog.InitialPrivilegeRecord{address: record})
	source.State.SetInitialPrivilegeBaseline(map[ids.ObjectAddress]*catalog.InitialPrivilegeRecord{address: record})
	absent := catalog.CloneState(source.State)
	absent.RemoveDescriptor(address)
	absent.SetInitialPrivileges(nil)
	if err := remapInitialPrivilegeAddresses(absent, map[ids.ObjectAddress]ids.ObjectAddress{address: {ClassID: address.ClassID, ObjectID: address.ObjectID + 100}}); err != nil {
		t.Fatal("baseline remap incorrectly required retired object liveness", err)
	}
}
