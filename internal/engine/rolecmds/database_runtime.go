package rolecmds

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/hostroutine"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/role"
	"stuntgres/internal/engine/schemadef"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
)

// newDatabaseRuntime allocates only database-local execution state. Immutable
// host provider configuration is retained; ReplaceCatalog remints the real seed
// catalog and storage before this runtime can be registered.
func newDatabaseRuntime(
	e *core.Engine,
	seed *core.Engine,
	name string,
	owner authorization.PrincipalRef,
	options schemadef.CreateDatabaseOptions,
) *core.Engine {
	target := &core.Engine{
		Mu:                e.Mu,
		RoleStore:         e.RoleStore,
		Settings:          e.Settings,
		Foreign:           seed.Foreign,
		DatabaseName:      name,
		DatabaseFrozenXID: 3,
		Statements:        e.Statements,
		Factory:           e.Factory,
	}
	target.WALNames = e.WALNames
	target.TextSearchFiles = seed.TextSearchFiles
	target.IdentFile = seed.IdentFile
	target.HBARules = e.HBARules
	target.Catalog = catalog.NewStore(
		catalog.Owner{
			Principals:   &e.RoleStore.Domain,
			ACLAuthority: &e.RoleStore.ACLAuthority,
			Providers:    make(map[ids.OID]catalog.Provider, len(e.Catalog.Providers)),
			Extensions:   e.Catalog.Extensions,
		},
		seed.Catalog.NextOID(),
		seed.Catalog.NextRevision(),
	)
	target.Sepgsql, target.Catalog.Sepgsql = e.Sepgsql, e.Sepgsql
	for _, registration := range seed.Catalog.HostRuntimes {
		runtime, err := hostroutine.New(registration.Definition())
		if err != nil {
			panic("stuntgres: invalid immutable host registry: " + err.Error())
		}
		target.Catalog.HostRuntimes = append(target.Catalog.HostRuntimes, runtime)
	}
	for class, provider := range e.Catalog.Providers {
		target.Catalog.Providers[class] = provider
	}
	target.Catalog.Providers[ids.ParameterClassID] = role.ParameterProvider{Settings: &target.Settings}
	target.Analysis = core.BindingHost{Engine: target}
	target.Authority = core.AuthorityInputs{Domain: target.Catalog.Domain, Settings: &target.Settings, Storage: &target.Storage}
	target.Visibility = visibility.NewRegistry(e.Visibility.TracksCommitTimestamps())
	target.Locks = e.Cluster.Locks
	target.Storage.ReplaceRelationsLocked(make(map[ids.ObjectAddress]*storage.Relation))
	target.Storage.ReplaceSequencesLocked(make(map[ids.ObjectAddress]*storage.SequenceGenerator))
	target.Catalog.PublishLocked(catalog.CloneState(seed.Catalog.State))
	previous := target.Catalog.State.MustDatabase(target.Catalog.DatabaseAddress())
	target.Catalog.State.UnbindName(catalog.DescriptorNameKey(previous))
	database := &catalog.Database{
		ObjectAddress:     previous.Address(),
		ObjectRevision:    1,
		ObjectName:        name,
		Owner:             owner,
		FrozenXID:         3,
		IsTemplate:        options.IsTemplate,
		AllowConnections:  options.AllowConnections,
		ConnectionLimit:   options.ConnectionLimit,
		DefaultTablespace: catalog.DefaultTablespaceOID,
	}
	target.Catalog.State.SetDescriptor(database.Address(), database)
	target.Catalog.State.BindName(catalog.DescriptorNameKey(database), database.Address())
	// Caller owns the shared metadata mutex. Current cluster builtins, rather
	// than hidden-seed snapshots, initialize the new private runtime.
	e.Catalog.InheritTablespacesLocked(target.Catalog.State)
	target.Catalog.InstallRevisionFrontierLocked(max(target.Catalog.NextRevision(), e.Catalog.NextRevision()))
	return target
}
