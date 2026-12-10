package catalog

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/ids"
)

// SharedObjectImage is the domain-free identity and raw ACL of a shared
// descriptor. The surrounding record supplies its class.
type SharedObjectImage struct {
	OID      ids.OID
	Revision ids.DefinitionRevision
	Name     string
	Owner    uint64
	ACL      authorization.ACLImage
}

type DatabaseImage struct {
	SharedObjectImage
	IsTemplate, AllowConnections bool
	ConnectionLimit              int32
	DefaultTablespace            ids.OID
	CollationVersion             *string
}

func sharedObjectImage(d Descriptor, owner authorization.PrincipalRef, acl authorization.ACLValue) SharedObjectImage {
	return SharedObjectImage{d.Address().ObjectID, d.Revision(), d.Name(), owner.ID(), acl.ClusterImage()}
}

func (d *Database) ClusterImage() DatabaseImage {
	return DatabaseImage{sharedObjectImage(d, d.Owner, d.ACL), d.IsTemplate, d.AllowConnections, d.ConnectionLimit, d.DefaultTablespace, d.CollationVersion}
}

func (d *Tablespace) ClusterImage() SharedObjectImage { return sharedObjectImage(d, d.Owner, d.ACL) }
func (d *Parameter) ClusterImage() SharedObjectImage  { return sharedObjectImage(d, d.Owner, d.ACL) }

func (d SharedObjectImage) address(class ids.OID) ids.ObjectAddress {
	return ids.ObjectAddress{ClassID: class, ObjectID: d.OID}
}

func (d DatabaseImage) Restore(domain *authorization.Domain) *Database {
	// Physical maintenance horizons are rebuilt from the restored heaps.
	return &Database{
		ObjectAddress: d.address(ids.DatabaseClassID), ObjectRevision: d.Revision, ObjectName: d.Name,
		Owner: domain.Principal(d.Owner), ACL: d.ACL.Restore(domain), FrozenXID: 3,
		IsTemplate: d.IsTemplate, AllowConnections: d.AllowConnections, ConnectionLimit: d.ConnectionLimit,
		DefaultTablespace: d.DefaultTablespace, CollationVersion: d.CollationVersion,
	}
}

func (d SharedObjectImage) RestoreTablespace(domain *authorization.Domain) *Tablespace {
	return &Tablespace{d.address(ids.TablespaceClassID), d.Revision, d.Name, domain.Principal(d.Owner), d.ACL.Restore(domain)}
}

func (d SharedObjectImage) RestoreParameter(domain *authorization.Domain) *Parameter {
	return &Parameter{d.address(ids.ParameterClassID), d.Revision, d.Name, domain.Principal(d.Owner), d.ACL.Restore(domain)}
}

type DefaultACLImage struct {
	OID     ids.OID
	Creator uint64
	Schema  string // Empty means global. Local namespaces are reminted by native replay.
	Class   authorization.DefaultACLClass
	ACL     authorization.ACLImage
}

func CaptureDefaultACLImage(view Read, roles authorization.Read) ([]DefaultACLImage, error) {
	if view.State().DefaultACLCount() == 0 {
		return nil, nil
	}
	if err := ValidateDefaultACLs(roles, view); err != nil {
		return nil, err
	}
	image := make([]DefaultACLImage, 0, view.State().DefaultACLCount())
	for key, record := range view.State().DefaultACLs() {
		var schema string
		if key.Schema != (ids.ObjectAddress{}) {
			schema = view.State().MustNamespace(key.Schema).Name()
		}
		image = append(image, DefaultACLImage{record.OID, key.Creator.ID(), schema, key.Class, record.ACL.ClusterImage()})
	}
	slices.SortFunc(image, func(a, b DefaultACLImage) int { return cmp.Compare(a.OID, b.OID) })
	return image, nil
}

// RestoreDefaultACLImage installs defaults only after native object replay.
// A restored object's own ACL must not depend on these future-object defaults.
func RestoreDefaultACLImage(view Read, roles authorization.Read, domain *authorization.Domain, image []DefaultACLImage) error {
	if view.State().DefaultACLCount() != 0 {
		return fmt.Errorf("stuntgres: unexpected default privileges in database stream")
	}
	if len(image) == 0 {
		return nil
	}
	records := make(map[DefaultACLKey]*DefaultACLRecord, len(image))
	for _, row := range image {
		key := DefaultACLKey{Creator: domain.Principal(row.Creator), Class: row.Class}
		if row.Schema != "" {
			key.Schema = view.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: row.Schema})
			if key.Schema == (ids.ObjectAddress{}) {
				return fmt.Errorf("stuntgres: unknown persisted default ACL schema %q", row.Schema)
			}
		}
		if _, present := records[key]; present {
			return fmt.Errorf("stuntgres: duplicate persisted default ACL scope")
		}
		records[key] = &DefaultACLRecord{OID: row.OID, ACL: row.ACL.Restore(domain)}
	}
	view.State().SetDefaultACLs(records)
	return ValidateDefaultACLs(roles, view)
}

func (d SharedObjectImage) ValidIdentity() bool {
	return d.OID != 0 && d.Revision != 0 && d.Name != "" && !strings.ContainsRune(d.Name, 0) && d.Owner != 0
}
