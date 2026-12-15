package authorization

import (
	"context"
	"fmt"
	"math/bits"
	"slices"
	"stuntgres/internal/sqlstate"
)

const TableGrantPrivileges = SelectPrivilege | InsertPrivilege | UpdatePrivilege | DeletePrivilege | TruncatePrivilege | ReferencesPrivilege | TriggerPrivilege | MaintainPrivilege
const ColumnGrantPrivileges = SelectPrivilege | InsertPrivilege | UpdatePrivilege | ReferencesPrivilege
const DatabasePrivileges = CreatePrivilege | TemporaryPrivilege | ConnectPrivilege
const DatabasePublicPrivileges = TemporaryPrivilege | ConnectPrivilege

func MaterializeRelationACL(acl ACLValue, owner PrincipalRef) ACLValue {
	if acl.Explicit {
		return acl
	}
	return ACLValue{Explicit: true, Entries: []ACLEntry{{Grantor: owner, Grantee: ACLGrantee{Role: owner}, Privileges: TableGrantPrivileges}}}
}

// MaterializeDatabaseACL materializes only the absent ACL. Explicit empty and
// legacy explicit policies must never acquire PUBLIC privileges from this
// baseline.
func MaterializeDatabaseACL(acl ACLValue, owner PrincipalRef) ACLValue {
	if acl.Explicit {
		return acl
	}
	return ACLValue{Explicit: true, Entries: []ACLEntry{
		{Grantor: owner, Grantee: ACLGrantee{Public: true}, Privileges: DatabasePublicPrivileges},
		{Grantor: owner, Grantee: ACLGrantee{Role: owner}, Privileges: DatabasePrivileges},
	}}
}

// Choose one direct source, never a union of independently inherited sources.
// Closure order is breadth-first, providing the nearest source on equal masks.
func ObjectGrantSource(
	ctx context.Context,
	owner PrincipalRef,
	table, column ACLValue,
	principals []PrincipalRef,
	super bool,
	requested Privileges,
) (PrincipalRef, Privileges, error) {
	source := principals[0]
	if super || source == owner {
		if err := ctx.Err(); err != nil {
			return PrincipalRef{}, 0, err
		}
		return owner, requested, nil
	}
	var available Privileges
	for _, role := range principals {
		if err := ctx.Err(); err != nil {
			return PrincipalRef{}, 0, err
		}
		// An inherited owner is a full candidate at its actual closure position,
		// not a shortcut ahead of a nearer role's explicit grant options.
		if role == owner {
			return owner, requested, nil
		}
		var options Privileges
		for _, acl := range []ACLValue{table, column} {
			for i, entry := range acl.Entries {
				if i&255 == 0 {
					if err := ctx.Err(); err != nil {
						return PrincipalRef{}, 0, err
					}
				}
				if !entry.Grantee.Public && entry.Grantee.Role == role {
					options |= entry.GrantOptions
				}
			}
		}
		options &= requested
		if bits.OnesCount32(uint32(options)) > bits.OnesCount32(uint32(available)) {
			source, available = role, options
		}
		if available == requested {
			break
		}
	}
	return source, available, nil
}

func scopedACLGrantOptions(ctx context.Context, roles Read, acl ACLValue, owner, role PrincipalRef, mask Privileges) (Privileges, error) {
	principals, err := roles.RoleClosure(ctx, role, true)
	if err != nil {
		return 0, err
	}
	for _, principal := range principals {
		if principal == owner {
			return mask, nil
		}
	}
	return ACLRights(acl, PrincipalRef{}, principals, mask, true) & mask, nil
}

// Recursive removal checks remaining support within this ACL only. Circularity
// uses a private copy; revocation uses the statement's private mutation candidate.
func cascadeACLBits(ctx context.Context, roles Read, acl *ACLValue, owner, role PrincipalRef, lost Privileges) error {
	if role == owner {
		return nil
	}
	options, err := scopedACLGrantOptions(ctx, roles, *acl, owner, role, lost)
	if err != nil {
		return err
	}
	lost &^= options
	if lost == 0 {
		return nil
	}
	for i := range acl.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry := &acl.Entries[i]
		if entry.Grantor != role {
			continue
		}
		removed := entry.GrantOptions & lost
		grantee := entry.Grantee
		entry.Privileges &^= lost
		entry.GrantOptions &^= lost
		if !grantee.Public && removed != 0 {
			if err := cascadeACLBits(ctx, roles, acl, owner, grantee.Role, removed); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkACLGrantCycle(ctx context.Context, roles Read, acl ACLValue, owner, source PrincipalRef, grantee ACLGrantee, mask Privileges) error {
	if grantee.Public || grantee.Role == owner || source == owner || mask == 0 {
		return nil
	}
	candidate := ACLValue{Explicit: true, Entries: slices.Clone(acl.Entries)}
	var removed Privileges
	for i := range candidate.Entries {
		entry := &candidate.Entries[i]
		if entry.Grantee == grantee {
			removed |= entry.GrantOptions
			entry.GrantOptions = 0
		}
	}
	if err := cascadeACLBits(ctx, roles, &candidate, owner, grantee.Role, removed); err != nil {
		return err
	}
	options, err := scopedACLGrantOptions(ctx, roles, candidate, owner, source, mask)
	if err != nil {
		return err
	}
	if mask&^options != 0 {
		return sqlstate.New("0LP01", "grant options cannot be granted back to your own grantor")
	}
	return nil
}

// ACLChange is one GRANT or REVOKE of Privileges on one object's ACL, made by
// Grantor for each of Grantees in order.
type ACLChange struct {
	Owner       PrincipalRef // object owner; ends grant-option support chains
	Grantor     PrincipalRef // grantor whose entries are added or reduced
	Grantees    []ACLGrantee // processed in order; cycles are checked in this order
	Privileges  Privileges   // zero makes the change a no-op
	GrantOption bool         // GRANT ... WITH GRANT OPTION; ignored when Revoke
	Revoke      bool         // REVOKE instead of GRANT
	OptionOnly  bool         // REVOKE GRANT OPTION FOR; only with Revoke
	Cascade     bool         // REVOKE ... CASCADE; only with Revoke, else dependents fail 2BP01
}

// ChangeObjectACL applies change to old and reports whether the ACL changed.
func ChangeObjectACL(ctx context.Context, roles Read, old ACLValue, change ACLChange) (ACLValue, bool, error) {
	if change.Privileges == 0 {
		return old, false, nil
	}
	needsChange := false
	for _, grantee := range change.Grantees {
		if err := ctx.Err(); err != nil {
			return old, false, err
		}
		found := false
		for _, entry := range old.Entries {
			if entry.Grantor != change.Grantor || entry.Grantee != grantee {
				continue
			}
			found = true
			if change.Revoke {
				if change.OptionOnly {
					needsChange = needsChange || entry.GrantOptions&change.Privileges != 0
				} else {
					needsChange = needsChange || entry.Privileges&change.Privileges != 0
				}
			} else {
				needsChange = needsChange || entry.Privileges&change.Privileges != change.Privileges || change.GrantOption && entry.GrantOptions&change.Privileges != change.Privileges
			}
		}
		if !change.Revoke && !found {
			needsChange = true
		}
	}
	if !needsChange {
		return old, false, nil
	}
	// Check cycles against each preceding private update, preserving input order.
	candidate := ACLValue{Explicit: true, Entries: slices.Clone(old.Entries)}
	for _, grantee := range change.Grantees {
		if err := ctx.Err(); err != nil {
			return old, false, err
		}
		if !change.Revoke && change.GrantOption {
			if err := checkACLGrantCycle(ctx, roles, candidate, change.Owner, change.Grantor, grantee, change.Privileges); err != nil {
				return old, false, err
			}
		}
		found := -1
		for i, entry := range candidate.Entries {
			if entry.Grantor == change.Grantor && entry.Grantee == grantee {
				found = i
				break
			}
		}
		if change.Revoke {
			if found < 0 {
				continue
			}
			entry := &candidate.Entries[found]
			removed := entry.GrantOptions & change.Privileges
			if !change.OptionOnly {
				entry.Privileges &^= change.Privileges
			}
			entry.GrantOptions &^= change.Privileges
			if !grantee.Public && removed != 0 && grantee.Role != change.Owner {
				if change.Cascade {
					if err := cascadeACLBits(ctx, roles, &candidate, change.Owner, grantee.Role, removed); err != nil {
						return old, false, err
					}
				} else {
					options, err := scopedACLGrantOptions(ctx, roles, candidate, change.Owner, grantee.Role, removed)
					if err != nil {
						return old, false, err
					}
					lost := removed &^ options
					for _, dependent := range candidate.Entries {
						if err := ctx.Err(); err != nil {
							return old, false, err
						}
						if dependent.Grantor == grantee.Role && dependent.Privileges&lost != 0 {
							return old, false, &sqlstate.Error{
								Severity:            "ERROR",
								SeverityUnlocalized: "ERROR",
								Code:                "2BP01",
								Message:             "dependent privileges exist",
								Hint:                "Use CASCADE to revoke them too.",
							}
						}
					}
				}
			}
		} else if found < 0 {
			entry := ACLEntry{Grantor: change.Grantor, Grantee: grantee, Privileges: change.Privileges}
			if change.GrantOption {
				entry.GrantOptions = change.Privileges
			}
			candidate.Entries = append(candidate.Entries, entry)
		} else {
			candidate.Entries[found].Privileges |= change.Privileges
			if change.GrantOption {
				candidate.Entries[found].GrantOptions |= change.Privileges
			}
		}
	}
	n := 0
	for _, entry := range candidate.Entries {
		if entry.Privileges != 0 {
			candidate.Entries[n] = entry
			n++
		}
	}
	candidate.Entries = candidate.Entries[:n]
	if old.Explicit == candidate.Explicit && slices.Equal(old.Entries, candidate.Entries) {
		return old, false, nil
	}
	return candidate, true, nil
}

// GrantWarning is the WARNING GRANT and REVOKE raise when they grant or
// revoke fewer privileges than requested; false when there is none.
func GrantWarning(relation, column string, requested, available Privileges, all, revoke bool) (sqlstate.Error, bool) {
	if available == requested || available != 0 && all {
		return sqlstate.Error{}, false
	}
	message, code := "no privileges were granted", "01007"
	if available != 0 {
		message = "not all privileges were granted"
	}
	if revoke {
		code = "01006"
		message = "no privileges could be revoked"
		if available != 0 {
			message = "not all privileges could be revoked"
		}
	}
	if column == "" {
		message += fmt.Sprintf(` for "%s"`, relation)
	} else {
		message += fmt.Sprintf(` for column "%s" of relation "%s"`, column, relation)
	}
	return sqlstate.Error{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: code, Message: message}, true
}
