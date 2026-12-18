package pgcatalog

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// validateInfoACLSource checks the current source against the capture runtime
// and resolves the fixed information_schema text domains of its columns.
func validateInfoACLSource(in Input, sourceOID ids.OID, sourceName string, count int, domainIDs []sqltype.ID) (domains, bases []*sqltype.Descriptor, err error) {
	ctx := in.Context
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := in.Runtime.ValidateCapture(in.Catalog, in.Roles, in.Ref, in.Source, sourceOID); err != nil {
		return nil, nil, err
	}
	if in.CatalogOwner != in.Catalog.CatalogOwner() || len(in.Source.Columns) != count {
		return nil, nil, fmt.Errorf("stuntgres: invalid %s source", sourceName)
	}
	domains = make([]*sqltype.Descriptor, len(domainIDs))
	bases = make([]*sqltype.Descriptor, len(domainIDs))
	for i, id := range domainIDs {
		baseID := sqltype.Name
		if id != 13248 {
			baseID = sqltype.VarChar
		}
		domain, ok := in.Catalog.LookupType(id)
		base, baseOK := in.Catalog.LookupType(baseID)
		if !ok || !baseOK || !domain.IsDomain() || domain.BaseType() != base || in.Source.Columns[i].Usage.Type != domain {
			return nil, nil, fmt.Errorf("stuntgres: invalid %s domain", sourceName)
		}
		domains[i], bases[i] = domain, base
	}
	return domains, bases, nil
}

// ownerPair keys the owner-grantee closure cache; ownership depends only on the
// captured role/catalog frontier, not on descriptor attributes.
type ownerPair struct{ grantee, owner authorization.PrincipalRef }

// aclOriginProjector resolves information_schema ACL origins for one capture:
// actor visibility, lazy grantee closures and cached owner-grantee authority.
type aclOriginProjector struct {
	in           Input
	actor        authorization.RoleDescriptor
	actorClosure []authorization.PrincipalRef
	closures     map[authorization.PrincipalRef][]authorization.PrincipalRef
	ownership    map[ownerPair]bool
}

func newACLOriginProjector(in Input) (*aclOriginProjector, error) {
	actor, err := in.Roles.Descriptor(in.Runtime.CurrentPrincipal())
	if err != nil {
		return nil, err
	}
	p := &aclOriginProjector{in: in, actor: actor}
	if !actor.Superuser {
		p.actorClosure, err = in.Roles.RoleClosure(in.Context, actor.Ref, true)
		if err != nil {
			return nil, err
		}
	}
	return p, nil
}

// origin resolves one ACL entry's grantor/grantee names, visibility, owner
// grantee status and entry-level grantability. The exposed mask gates owner
// closure computation; a zero mask (column privileges) checks ownership
// unconditionally. Multi-privilege views ignore the entry-level grantable and
// call aclEntryGrantable per privilege instead. No context checks live here:
// producers keep their checkpoints around the call.
func (p *aclOriginProjector) origin(
	ctx context.Context,
	entry authorization.ACLEntry,
	owner authorization.PrincipalRef,
	includePublic bool,
	publicByName bool,
	exposed authorization.Privileges,
) (grantorName, granteeName string, ownerGrantee, visible, grantable bool, err error) {
	grantor, err := p.in.Roles.Descriptor(entry.Grantor)
	if err != nil {
		return "", "", false, false, false, err
	}
	grantorName = grantor.Name
	granteeName = "PUBLIC"
	visible = p.actor.Superuser || containsPrincipal(p.actorClosure, entry.Grantor) || (includePublic && entry.Grantee.Public)
	if !entry.Grantee.Public {
		grantee, err := p.in.Roles.Descriptor(entry.Grantee.Role)
		if err != nil {
			return "", "", false, false, false, err
		}
		granteeName = grantee.Name
		// Column privileges compare the resolved name, not the ACL identity.
		visible = visible || containsPrincipal(p.actorClosure, grantee.Ref) || (publicByName && granteeName == "PUBLIC")
		if visible && (exposed == 0 || entry.Privileges&exposed&^entry.GrantOptions != 0) {
			ownerGrantee = grantee.Superuser || grantee.Ref == owner
			if !ownerGrantee {
				pair := ownerPair{grantee.Ref, owner}
				var known bool
				ownerGrantee, known = p.ownership[pair]
				if !known {
					closure := p.actorClosure
					if grantee.Ref != p.actor.Ref {
						var known bool
						closure, known = p.closures[grantee.Ref]
						if !known {
							closure, err = p.in.Roles.RoleClosure(ctx, grantee.Ref, true)
							if err != nil {
								return "", "", false, false, false, err
							}
							if p.closures == nil {
								p.closures = make(map[authorization.PrincipalRef][]authorization.PrincipalRef)
							}
							p.closures[grantee.Ref] = closure
						}
					}
					ownerGrantee = containsPrincipal(closure, owner)
					if p.ownership == nil {
						p.ownership = make(map[ownerPair]bool)
					}
					p.ownership[pair] = ownerGrantee
				}
			}
		}
	}
	return grantorName, granteeName, ownerGrantee, visible, aclEntryGrantable(entry, ownerGrantee, exposed), nil
}

func containsPrincipal(closure []authorization.PrincipalRef, ref authorization.PrincipalRef) bool {
	for _, member := range closure {
		if member == ref {
			return true
		}
	}
	return false
}

func aclEntryGrantable(entry authorization.ACLEntry, ownerGrantee bool, mask authorization.Privileges) bool {
	return !entry.Grantee.Public && (ownerGrantee || entry.GrantOptions&mask != 0)
}
