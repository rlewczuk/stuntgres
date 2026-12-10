package authorization

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"stuntgres/internal/engine/settings"
)

// RoleGraphImage carries the committed authority without domain pointers.
// Password is the stored verifier, never the cleartext password.
type RoleGraphImage struct {
	Roles       []RoleImage
	Memberships []MembershipImage
}

type RoleImage struct {
	ID, AuthIDVersion                                                       uint64
	Name, Password, Comment                                                 string
	Login, Superuser, CreateDB, CreateRole, Inherit, Replication, BypassRLS bool
	ConnectionLimit                                                         int32
	ValidUntil                                                              int64
	HasValidUntil                                                           bool
}

type MembershipImage struct {
	OID                   uint32
	Role, Member, Grantor uint64
	Admin, Inherit, Set   bool
}

func (r Root) ClusterImage() RoleGraphImage {
	image := RoleGraphImage{Roles: make([]RoleImage, 0, len(r.roles)), Memberships: make([]MembershipImage, 0, len(r.edges))}
	for ref, d := range r.roles {
		image.Roles = append(image.Roles, RoleImage{
			ID: ref.ID(), AuthIDVersion: d.AuthIDVersion, Name: d.Name, Password: d.Password, Comment: d.Comment,
			Login: d.Login, Superuser: d.Superuser, CreateDB: d.CreateDB, CreateRole: d.CreateRole,
			Inherit: d.Inherit, Replication: d.Replication, BypassRLS: d.BypassRLS, ConnectionLimit: d.ConnectionLimit,
			ValidUntil: d.ValidUntil, HasValidUntil: d.HasValidUntil,
		})
	}
	slices.SortFunc(image.Roles, func(a, b RoleImage) int { return cmp.Compare(a.ID, b.ID) })
	for _, d := range r.edges {
		image.Memberships = append(image.Memberships, MembershipImage{d.OID, d.Role.ID(), d.Member.ID(), d.Grantor.ID(), d.Admin, d.Inherit, d.Set})
	}
	return image
}

func (image RoleGraphImage) Restore(domain *Domain, nextPrincipal, nextMembership uint64) (Root, error) {
	invalid := func() (Root, error) { return Root{}, fmt.Errorf("stuntgres: invalid persisted role graph") }
	if nextPrincipal <= LastPredefinedRoleID || nextMembership < FirstMembershipOID+3 {
		return invalid()
	}
	root := Root{domain: domain, roles: make(map[PrincipalRef]RoleDescriptor, len(image.Roles)), names: make(map[string]PrincipalRef, len(image.Roles))}
	fixed := Seed(domain)
	for _, d := range image.Roles {
		ref := domain.Principal(d.ID)
		builtin, seeded := fixed.roles[ref]
		name, _, err := settings.NormalizeCatalogName(d.Name)
		if err != nil || name != d.Name || name == "" || d.ID == 0 || d.ID >= nextPrincipal ||
			d.AuthIDVersion == 0 || d.ConnectionLimit < -1 || root.names[name] != (PrincipalRef{}) || root.roles[ref].Ref != (PrincipalRef{}) ||
			(!seeded && d.ID <= LastPredefinedRoleID) || (builtin.predefined && name != builtin.Name) ||
			(!builtin.predefined && strings.HasPrefix(name, "pg_")) ||
			(d.Password != "" && parseRolePasswordVerifier(d.Password).Method() == "") {
			return invalid()
		}
		root.names[name] = ref
		root.roles[ref] = RoleDescriptor{
			Ref: ref, AuthIDVersion: d.AuthIDVersion, Name: d.Name, Password: d.Password, Comment: d.Comment,
			Login: d.Login, Superuser: d.Superuser, CreateDB: d.CreateDB, CreateRole: d.CreateRole,
			Inherit: d.Inherit, Replication: d.Replication, BypassRLS: d.BypassRLS, ConnectionLimit: d.ConnectionLimit,
			ValidUntil: d.ValidUntil, HasValidUntil: d.HasValidUntil, predefined: builtin.predefined,
		}
	}
	for ref := range fixed.roles {
		if _, present := root.roles[ref]; !present {
			return invalid()
		}
	}
	edges := make([]Membership, 0, len(image.Memberships))
	followers := make(map[uint64][]uint64)
	incoming := make(map[uint64]int)
	for _, edge := range image.Memberships {
		if edge.OID < uint32(FirstMembershipOID) || uint64(edge.OID) >= nextMembership {
			return invalid()
		}
		edges = append(edges, Membership{edge.OID, domain.Principal(edge.Role), domain.Principal(edge.Member), domain.Principal(edge.Grantor), edge.Admin, edge.Inherit, edge.Set})
		followers[edge.Member] = append(followers[edge.Member], edge.Role)
		incoming[edge.Role]++
	}
	root, err := root.WithMemberships(edges)
	if err != nil {
		return invalid()
	}
	queue := make([]uint64, 0, len(root.roles))
	for ref := range root.roles {
		if incoming[ref.ID()] == 0 {
			queue = append(queue, ref.ID())
		}
	}
	for i := 0; i < len(queue); i++ {
		for _, dependent := range followers[queue[i]] {
			incoming[dependent]--
			if incoming[dependent] == 0 {
				queue = append(queue, dependent)
			}
		}
	}
	if len(queue) != len(root.roles) {
		return invalid()
	}
	return root, nil
}

// WithReplayBootstrap elevates only the private native replay root. All role
// identities and name bindings remain exact, including the actual bootstrap name.
func (r Root) WithReplayBootstrap() Root {
	ref := r.domain.Principal(BootstrapPrincipalID)
	bootstrap := r.roles[ref]
	if bootstrap.Superuser && bootstrap.Login {
		return r
	}
	next := cloneRoles(&r)
	bootstrap.Superuser, bootstrap.Login = true, true
	next.roles[ref] = bootstrap
	return next
}

type ACLImage struct {
	Explicit bool
	Entries  []ACLEntryImage
}

type ACLEntryImage struct {
	Grantor, Grantee         uint64 // Grantee zero is PUBLIC.
	Privileges, GrantOptions Privileges
}

func (acl ACLValue) ClusterImage() ACLImage {
	image := ACLImage{Explicit: acl.Explicit}
	for _, entry := range acl.Entries {
		image.Entries = append(image.Entries, ACLEntryImage{entry.Grantor.ID(), entry.Grantee.Role.ID(), entry.Privileges, entry.GrantOptions})
	}
	return image
}

func (image ACLImage) Restore(domain *Domain) ACLValue {
	acl := ACLValue{Explicit: image.Explicit}
	for _, entry := range image.Entries {
		grantee := ACLGrantee{Public: entry.Grantee == 0}
		if !grantee.Public {
			grantee.Role = domain.Principal(entry.Grantee)
		}
		acl.Entries = append(acl.Entries, ACLEntry{domain.Principal(entry.Grantor), grantee, entry.Privileges, entry.GrantOptions})
	}
	return acl
}
