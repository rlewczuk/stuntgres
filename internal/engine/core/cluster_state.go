package core

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/settings"
)

// ClusterImage is committed, portable cluster authority. Database payloads are
// separately produced by native Dump, with the same ordering as Databases.
type ClusterImage struct {
	Roles                            access.RoleStoreImage
	DefaultDatabase, NextDatabaseOID ids.OID
	Databases                        []DatabaseImage
	Tablespaces, Parameters          []catalog.SharedObjectImage
}

type DatabaseImage struct {
	Registration catalog.DatabaseImage
	NextOID      ids.OID
	NextRevision ids.DefinitionRevision
	DefaultACLs  []catalog.DefaultACLImage
}

// CaptureClusterImageLocked takes one cut of the shared authority and live
// target inventory, including databases that do not accept connections.
func (e *Engine) CaptureClusterImageLocked() (ClusterImage, []*Engine, error) {
	cluster := e.Cluster
	if cluster == nil || len(cluster.Targets) == 0 {
		return ClusterImage{}, nil, fmt.Errorf("stuntgres: no registered databases to persist")
	}
	if len(cluster.logical.slots) != 0 {
		return ClusterImage{}, nil, fmt.Errorf("stuntgres: cluster state cannot serialize logical replication slots")
	}
	image := ClusterImage{Roles: e.RoleStore.ClusterImageLocked(), NextDatabaseOID: cluster.NextOID}
	if target := cluster.DefaultTarget; target != nil && cluster.Targets[target.DatabaseName] == target {
		image.DefaultDatabase = target.Catalog.DatabaseAddress().ObjectID
	}
	targets := make([]*Engine, 0, len(cluster.Targets))
	for _, target := range cluster.Targets {
		if err := target.CheckDatabaseLiveLocked(); err != nil {
			return ClusterImage{}, nil, err
		}
		targets = append(targets, target)
	}
	slices.SortFunc(targets, func(a, b *Engine) int {
		return cmp.Compare(a.Catalog.DatabaseAddress().ObjectID, b.Catalog.DatabaseAddress().ObjectID)
	})
	for _, target := range targets {
		view := target.Catalog.Current()
		roles := target.RoleStore.PublishedRead(&target.Catalog.Owner, view)
		database := view.MustDatabase(target.Catalog.DatabaseAddress())
		if err := access.ValidateACL(roles, database); err != nil {
			return ClusterImage{}, nil, err
		}
		defaults, err := catalog.CaptureDefaultACLImage(view, roles)
		if err != nil {
			return ClusterImage{}, nil, err
		}
		image.Databases = append(image.Databases, DatabaseImage{database.ClusterImage(), target.Catalog.NextOID(), target.Catalog.NextRevision(), defaults})
	}
	view := targets[0].Catalog.Current()
	roles := e.RoleStore.Published.Root.Read(authorization.PrincipalRef{})
	for _, d := range catalog.OfKind[*catalog.Tablespace](view.Descriptors()) {
		if err := access.ValidateACL(roles, d); err != nil {
			return ClusterImage{}, nil, err
		}
		image.Tablespaces = append(image.Tablespaces, d.ClusterImage())
	}
	for _, d := range catalog.OfKind[*catalog.Parameter](view.Descriptors()) {
		if err := access.ValidateACL(roles, d); err != nil {
			return ClusterImage{}, nil, err
		}
		image.Parameters = append(image.Parameters, d.ClusterImage())
	}
	slices.SortFunc(image.Tablespaces, func(a, b catalog.SharedObjectImage) int { return cmp.Compare(a.OID, b.OID) })
	slices.SortFunc(image.Parameters, func(a, b catalog.SharedObjectImage) int { return cmp.Compare(a.OID, b.OID) })
	return image, targets, nil
}

// ProvisionClusterImage prepares the exact registrations and roles of a
// private, newly constructed cluster. No public admission occurs before the
// caller has replayed every payload and finished the image.
func (e *Engine) ProvisionClusterImage(ctx context.Context, image ClusterImage) ([]*Engine, ids.OID, error) {
	root, floor, err := image.validateInventory()
	if err != nil {
		return nil, 0, err
	}
	cluster := e.Cluster
	targets := make([]*Engine, len(image.Databases))
	registrations := make(map[string]*Engine, len(targets))
	databases := make([]*catalog.Database, len(targets))
	tablespaces := make([]*catalog.Tablespace, len(image.Tablespaces))
	domain := &e.RoleStore.Domain
	for i, stored := range image.Tablespaces {
		tablespaces[i] = stored.RestoreTablespace(domain)
	}
	for i, stored := range image.Databases {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		database := stored.Registration.Restore(domain)
		target := e
		if i != root {
			target, err = e.Factory(nil, database.Name(), false)
			if err != nil {
				return nil, 0, err
			}
			if err := target.joinClusterImage(e); err != nil {
				return nil, 0, err
			}
		}
		databases[i], targets[i] = database, target
		registrations[database.Name()] = target
	}
	cluster.Targets, cluster.NextOID = registrations, image.NextDatabaseOID
	for i, target := range targets {
		target.installClusterRegistration(databases[i], databases, tablespaces)
		stored := image.Databases[i]
		if stored.NextOID != 0 {
			target.Catalog.InstallOIDFrontierLocked(max(target.Catalog.NextOID(), stored.NextOID))
		}
		target.Catalog.InstallRevisionFrontierLocked(catalog.RevisionFrontier(max(target.Catalog.NextRevision(), stored.NextRevision), target.Catalog.State.Descriptors()))
	}
	if root == -1 {
		// Keep the original runtime as the shared statistics and catalog owner,
		// just as DROP DATABASE does, without registering a selectable default.
		e.Catalog.PublishRetirementLocked(catalog.SharedOnlyState(targets[0].Catalog.State, e.Catalog.State.Epoch()+1))
		e.retired = true
	}
	// Shared validation needs a live database view even when the cluster
	// owner is a retained, nonselectable runtime.
	live := targets[0]
	view := live.Catalog.Current()
	if err := e.RoleStore.RestoreClusterImageLocked(image.Roles, view, e.Settings); err != nil {
		return nil, 0, err
	}
	roles := e.RoleStore.PublishedRead(&live.Catalog.Owner, view)
	for _, db := range databases {
		if err := access.ValidateACL(roles, db); err != nil {
			return nil, 0, err
		}
		if err := catalog.Validate(catalog.DatabaseProvider{}, view, db); err != nil {
			return nil, 0, err
		}
	}
	for _, ts := range tablespaces {
		if err := access.ValidateACL(roles, ts); err != nil {
			return nil, 0, err
		}
		if err := catalog.Validate(catalog.TablespaceProvider{}, view, ts); err != nil {
			return nil, 0, err
		}
	}
	return targets, floor, nil
}

func (image ClusterImage) validateInventory() (root int, floor ids.OID, err error) {
	invalid := fmt.Errorf("stuntgres: invalid persisted database inventory or allocation frontier")
	if len(image.Databases) == 0 || image.NextDatabaseOID < 16384 || len(image.Tablespaces) != len(catalog.BuiltinTablespaces) {
		return 0, 0, invalid
	}
	root = -1
	defaultFound := image.DefaultDatabase == 0
	byName := make(map[string]bool, len(image.Databases))
	sharedOIDs := make(map[ids.OID]bool, len(image.Databases)+len(image.Parameters))
	prevOID := catalog.CurrentDatabaseAddress.ObjectID - 1
	floor = 16384
	for i, stored := range image.Databases {
		db := stored.Registration
		name, _, err := settings.NormalizeCatalogName(db.Name)
		if err != nil || name != db.Name || !db.ValidIdentity() || db.OID <= prevOID || db.OID >= image.NextDatabaseOID ||
			byName[name] || stored.NextRevision < 2 || (stored.NextOID != 0 && stored.NextOID < 16384) {
			return 0, 0, invalid
		}
		if db.OID == image.DefaultDatabase {
			root, defaultFound = i, true
		}
		byName[db.Name], sharedOIDs[db.OID], prevOID = true, true, db.OID
		floor = max(floor, db.OID+1)
	}
	if !defaultFound {
		return 0, 0, invalid
	}
	tablespaceNames := make(map[string]bool, len(image.Tablespaces))
	for i, ts := range image.Tablespaces {
		name, _, err := settings.NormalizeCatalogName(ts.Name)
		builtin := catalog.BuiltinTablespaces[i]
		if err != nil || name != ts.Name || !ts.ValidIdentity() || ts.OID != builtin.OID || tablespaceNames[name] ||
			(name != builtin.Name && catalog.ValidateTablespaceName(name, false) != nil) {
			return 0, 0, invalid
		}
		tablespaceNames[name] = true
	}
	for _, parameter := range image.Parameters {
		if !parameter.ValidIdentity() || sharedOIDs[parameter.OID] || parameter.OID < 16384 || parameter.OID == ^ids.OID(0) {
			return 0, 0, invalid
		}
		sharedOIDs[parameter.OID] = true
		floor = max(floor, parameter.OID+1)
	}
	for _, stored := range image.Databases {
		for _, acl := range stored.DefaultACLs {
			if sharedOIDs[acl.OID] || acl.OID < 16384 || acl.OID == ^ids.OID(0) {
				return 0, 0, invalid
			}
			floor = max(floor, acl.OID+1)
		}
	}
	return root, floor, nil
}

// joinClusterImage rehomes a freshly composed secondary database against the
// cluster's role domain, retaining the constructor's database-local providers
// and storage. No store or runtime mutex is copied after construction.
func (e *Engine) joinClusterImage(root *Engine) error {
	source := e.RoleStore.Published.Root.Read(authorization.PrincipalRef{})
	principal := func(ref authorization.PrincipalRef) (authorization.PrincipalRef, error) {
		if _, err := source.Descriptor(ref); err != nil {
			return authorization.PrincipalRef{}, err
		}
		return root.RoleStore.Domain.Principal(ref.ID()), nil
	}
	err := catalog.RemapPrincipals(e.Catalog.State, catalog.PrincipalRemap{
		Principal: principal, SeededOwner: func(ref authorization.PrincipalRef, _ bool) (authorization.PrincipalRef, error) {
			return principal(ref)
		},
		OperatorSeeded: routine.OperatorSeeded,
	})
	if err != nil {
		return err
	}
	if err := root.Locks.AdmitDomain(e.Catalog.Domain); err != nil {
		return err
	}
	e.Mu, e.Cluster, e.Locks, e.RoleStore = root.Mu, root.Cluster, root.Locks, root.RoleStore
	e.Catalog.Principals, e.Catalog.ACLAuthority = &root.RoleStore.Domain, &root.RoleStore.ACLAuthority
	e.Settings, e.Factory, e.hiddenClusterSeed = root.Settings, root.Factory, false
	return nil
}

func (e *Engine) installClusterRegistration(own *catalog.Database, databases []*catalog.Database, tablespaces []*catalog.Tablespace) {
	next := catalog.CloneState(e.Catalog.State)
	seed := next.MustDatabase(e.Catalog.DatabaseAddress())
	next.UnbindName(catalog.DescriptorNameKey(seed))
	next.RemoveDescriptor(seed.Address())
	for _, ts := range tablespaces {
		next.UnbindName(catalog.DescriptorNameKey(next.Get(ts.Address())))
	}
	for _, ts := range tablespaces {
		installClusterDescriptor(next, ts)
	}
	for _, db := range databases {
		installClusterDescriptor(next, db)
	}
	e.DatabaseName, e.DatabaseNameError, e.Catalog.Database = own.Name(), nil, own.Address()
	e.Catalog.PublishLocked(next)
}

func installClusterDescriptor(next *catalog.State, d catalog.Descriptor) {
	next.SetDescriptor(d.Address(), d)
	next.BindName(catalog.DescriptorNameKey(d), d.Address())
}

// FinishClusterImage installs the deferred ACLs after native object replay.
// Tablespaces and standalone origins each have only one authoring stream.
func (e *Engine) FinishClusterImage(image ClusterImage, targets []*Engine) error {
	e = targets[0]
	original := e.Catalog.State
	next := catalog.CloneState(original)
	principal := &e.RoleStore.Domain
	roles := e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Read(next))
	for range catalog.OfKind[*catalog.Parameter](original.Descriptors()) {
		return fmt.Errorf("stuntgres: unexpected shared parameter ACL in database stream")
	}
	for _, stored := range image.Tablespaces {
		expected := stored.RestoreTablespace(principal)
		actual := original.Get(expected.Address()).(*catalog.Tablespace)
		if actual.Name() != expected.Name() || actual.Revision() != expected.Revision() || actual.Owner != expected.Owner || !authorization.EqualACL(actual.ACL, expected.ACL) {
			return fmt.Errorf("stuntgres: unexpected tablespace change in database stream")
		}
	}
	for _, stored := range image.Parameters {
		d := stored.RestoreParameter(principal)
		if catalog.ParameterBaseline(d) || next.NameAddress(catalog.DescriptorNameKey(d)) != (ids.ObjectAddress{}) {
			return fmt.Errorf("stuntgres: invalid persisted parameter ACL row")
		}
		installClusterDescriptor(next, d)
		if err := catalog.Validate(e.Catalog.Provider(ids.ParameterClassID), e.Catalog.Read(next), d); err != nil {
			return err
		}
		if err := access.ValidateACL(roles, d); err != nil {
			return err
		}
	}
	roots := e.Catalog.ProjectSharedLocked(next, e.Cluster.Catalogs)
	roots.InstallLocked()
	for i, target := range targets {
		if image.Databases[i].NextOID == 0 {
			target.Catalog.InstallOIDFrontierLocked(0)
		}
		if target.Catalog.State.DefaultACLCount() != 0 {
			return fmt.Errorf("stuntgres: unexpected default privileges in database stream")
		}
		if len(image.Databases[i].DefaultACLs) == 0 {
			continue
		}
		state := catalog.CloneState(target.Catalog.State)
		view := target.Catalog.Read(state)
		roles := target.RoleStore.PublishedRead(&target.Catalog.Owner, view)
		if err := catalog.RestoreDefaultACLImage(view, roles, principal, image.Databases[i].DefaultACLs); err != nil {
			return fmt.Errorf("database %q: %w", target.DatabaseName, err)
		}
		target.Catalog.PublishLocked(state)
	}
	return nil
}
