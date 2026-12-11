package core

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
)

// remapPreparedCatalog consumes an unpublished private candidate under the target
// install lock against captured authorities. No callbacks, source lock or external
// I/O run here. ReplaceCatalog already projected its immutable source into private
// maps, so principal remapping does not need another catalog clone.
func (e *Engine) remapPreparedCatalog(
	sourceCatalog catalog.Read,
	source, targetSnapshot authorization.Read,
	expected map[authorization.PrincipalRef]authorization.PrincipalRef,
	hiddenClusterSeed bool,
) (*catalog.State, catalog.ProcedureRemapper, error) {
	state := sourceCatalog.State()
	e.Catalog.RetainDatabasesLocked(state)
	// Foreign storage is reminted into the destination ownership universe.
	// Preserve object OIDs, not a source heap/index incarnation locator.
	for address, relation := range state.Relations() {
		if relation.StorageLocator != 0 {
			next := *relation
			next.StorageLocator = 0
			state.SetDescriptor(address, &next)
		}
	}
	tablespaces, err := takeReplacementTablespaces(state)
	if err != nil {
		return nil, nil, err
	}
	// Resolve configured destination capabilities before the principal graph
	// memoizes private declarations. A later provider COW copy would otherwise
	// look like a foreign-source declaration to that same strict source policy.
	var foreignOriginals []*catalog.Procedure
	for _, procedure := range catalog.OfKind[*catalog.Procedure](state.Descriptors()) {
		if procedure.Foreign != nil {
			foreignOriginals = append(foreignOriginals, procedure)
		}
	}
	if err := fdw.RebindReplacementProviders(sourceCatalog, e.Foreign, state); err != nil {
		return nil, nil, err
	}
	mapHost, err := e.hostReplacementMapper(state)
	if err != nil {
		return nil, nil, err
	}
	var foreignTokens map[*catalog.ForeignProcedure]*catalog.ForeignProcedure
	if len(foreignOriginals) != 0 {
		foreignTokens = make(map[*catalog.ForeignProcedure]*catalog.ForeignProcedure, len(foreignOriginals))
		for _, original := range foreignOriginals {
			destination := state.MustProcedure(original.Address()).Foreign
			foreignTokens[original.Foreign] = destination
			foreignTokens[destination] = destination
		}
	}
	policy := e.RoleStore.PrincipalRemap(&e.Catalog, source, targetSnapshot, expected, routine.OperatorSeeded)
	if hiddenClusterSeed {
		// Hidden templates never contain user catalog state. Their bootstrap
		// grantors and owners must follow OID 10 just like seeded operators,
		// not a live role that happens to have the original bootstrap name.
		bootstrap := source.BootstrapRef()
		byName, seededOwner := policy.Principal, policy.SeededOwner
		policy.Principal = func(ref authorization.PrincipalRef) (authorization.PrincipalRef, error) {
			if ref == bootstrap {
				return seededOwner(ref, true)
			}
			return byName(ref)
		}
		policy.SeededOwner = func(ref authorization.PrincipalRef, seeded bool) (authorization.PrincipalRef, error) {
			return seededOwner(ref, seeded || ref == bootstrap)
		}
	}
	var graph catalog.ProcedureRemapper
	var sepgsqlTokens map[*catalog.SepgsqlRoutine]*catalog.SepgsqlRoutine
	policy.Procedure = func(original *catalog.Procedure) (*catalog.Procedure, error) {
		mapped, err := graph(original)
		if err != nil || mapped == nil {
			return mapped, err
		}
		if err = mapHost(mapped); err != nil {
			return nil, err
		}
		if original.Sepgsql != nil {
			if e.Sepgsql == nil || original.Sepgsql.Policy().ID() != e.Sepgsql.ID() || original.Sepgsql.Policy().Version() != e.Sepgsql.Version() {
				return nil, fmt.Errorf("stuntgres: incompatible sepgsql simulation registration")
			}
			if sepgsqlTokens == nil {
				sepgsqlTokens = make(map[*catalog.SepgsqlRoutine]*catalog.SepgsqlRoutine)
			}
			token := sepgsqlTokens[original.Sepgsql]
			if token == nil {
				token, err = catalog.NewSepgsqlRoutine(e.Catalog.Read(state), e.Sepgsql, original.Sepgsql.Symbol(), mapped.Address(), original.RoutineDefinition().Formals)
				if err != nil {
					return nil, err
				}
				sepgsqlTokens[original.Sepgsql], sepgsqlTokens[token] = token, token
			}
			mapped.Sepgsql = token
		}
		if original.Foreign == nil {
			return mapped, nil
		}
		destination := foreignTokens[original.Foreign]
		if destination == nil {
			return nil, fmt.Errorf("stuntgres: replacement foreign provider is not installed in destination")
		}
		// graph owns this private clone. Historical carriers retain their own
		// declaration/revision and acquire only the checked destination token;
		// neither their original callback nor a current descriptor is borrowed.
		mapped.Foreign = destination
		return mapped, nil
	}
	graph = catalog.NewProcedureRemapper(policy)
	if err := catalog.RemapPrincipals(state, policy); err != nil {
		return nil, nil, err
	}
	if err := e.retainTablespaceAuthorityLocked(state, tablespaces); err != nil {
		return nil, nil, err
	}
	if err := catalog.ValidateDefaultACLs(e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Read(state)), e.Catalog.Read(state)); err != nil {
		return nil, nil, err
	}
	if err := catalog.ValidateInitialPrivileges(e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Read(state)), e.Catalog.Read(state)); err != nil {
		return nil, nil, err
	}
	if err := catalog.ValidateSecurityLabels(e.Catalog.Read(state)); err != nil {
		return nil, nil, err
	}
	return state, policy.Procedure, nil
}

func (e *Engine) RestoreStage() (*Engine, error) {
	return e.restoreStage(false, 0)
}

// ClusterRestoreStage stages trusted replay for an unpublished cluster.
// The manifest already owns tablespace names and reserves its numeric IDs.
func (e *Engine) ClusterRestoreStage(firstOID ids.OID) (*Engine, error) {
	return e.restoreStage(true, firstOID)
}

func (e *Engine) restoreStage(clusterImage bool, firstOID ids.OID) (*Engine, error) {
	// Capture before reading: dropping and recreating an owner while a reader
	// is blocked cannot silently adopt the replacement role with the same name.
	e.Mu.Lock()
	if err := e.CheckDatabaseLiveLocked(); err != nil {
		e.Mu.Unlock()
		return nil, err
	}
	sourceRoles := e.RoleStore.CaptureLocked()
	dbName := e.DatabaseName
	database, hasDatabase := e.Catalog.State.Database(e.Catalog.DatabaseAddress())
	if hasDatabase {
		dbName = database.Name()
	}
	parameterPredecessor := e.Catalog.State
	originPredecessor := e.originProgressPredecessorLocked()
	tablespaceRepairs := e.captureTablespaceRepairsLocked()
	e.Mu.Unlock()
	stage, err := e.Factory(nil, dbName, false)
	if err != nil {
		return nil, err
	}
	stage.WALNames = e.WALNames
	if err := stage.InstallForeignDefinitions(e.Foreign.Definitions()); err != nil {
		return nil, err
	}
	if err := stage.InstallHostDefinitions(e.Catalog.HostRuntimes); err != nil {
		return nil, err
	}
	if err := stage.InstallSepgsqlSimulation(e.Sepgsql, false); err != nil {
		return nil, err
	}
	stage.TextSearchFiles = e.TextSearchFiles
	stage.IdentFile = e.IdentFile
	stage.HBARules = e.HBARules
	stage.Import.Targets = stage.RoleStore.InstallCapture(sourceRoles)
	stage.Import.clusterImage = clusterImage
	if clusterImage {
		published := *stage.RoleStore.Published
		published.Root = published.Root.WithReplayBootstrap()
		stage.RoleStore.PublishLocked(&published)
		stage.Catalog.InstallOIDFrontierLocked(max(firstOID, stage.Catalog.NextOID()))
	}
	stage.Import.ParameterPredecessor = parameterPredecessor
	stage.Import.originProgressPredecessor = &originPredecessor
	stage.Import.tablespaceRepairs = tablespaceRepairs
	// The private staging engine has its own principal authority, but retains
	// the selected database address rather than silently reverting to default.
	initial := stage.Catalog.State.Get(stage.Catalog.DatabaseAddress())
	stage.Catalog.State.UnbindName(catalog.DescriptorNameKey(initial))
	stage.Catalog.State.RemoveDescriptor(initial.Address())
	capturedPrincipal := func(ref authorization.PrincipalRef) (authorization.PrincipalRef, error) {
		return stage.RoleStore.Domain.Principal(ref.ID()), nil
	}
	if hasDatabase {
		retainedDatabase := *database
		stage.Catalog.Database = database.Address()
		retainedDatabase.Owner = stage.RoleStore.Domain.Principal(database.Owner.ID())
		retainedDatabase.ACL, err = catalog.RemapACL(database.ACL, capturedPrincipal)
		if err != nil {
			return nil, err
		}
		stage.Catalog.State.SetDescriptor(database.Address(), &retainedDatabase)
		stage.Catalog.State.BindName(catalog.DescriptorNameKey(&retainedDatabase), database.Address())
	} else {
		stage.Catalog.Database = e.Catalog.DatabaseAddress()
	}
	if stage.Sepgsql != nil {
		stage.Import.initializationOrigin = &restoreInitializationOrigin{
			engine: stage,
			domain: stage.Catalog.Domain,
			epoch:  stage.Catalog.State.Epoch(),
			policy: stage.Sepgsql,
		}
	}
	// Ordinary fixture replay starts with canonical names, then applies its
	// alias preamble. Cluster replay starts with the manifest's exact names.
	if clusterImage {
		for _, repair := range tablespaceRepairs {
			seed := stage.Catalog.State.Get(repair.Original.Address())
			stage.Catalog.State.UnbindName(catalog.DescriptorNameKey(seed))
		}
	}
	for _, repair := range tablespaceRepairs {
		original := repair.Original
		mapped := *stage.Catalog.State.Get(original.Address()).(*catalog.Tablespace)
		mapped.ObjectRevision = original.Revision()
		mapped.Owner = stage.RoleStore.Domain.Principal(original.Owner.ID())
		mapped.ACL, err = catalog.RemapACL(original.ACL, capturedPrincipal)
		if err != nil {
			return nil, err
		}
		if clusterImage {
			mapped.ObjectName = original.Name()
			stage.Catalog.State.BindName(catalog.DescriptorNameKey(&mapped), mapped.Address())
		}
		stage.Catalog.State.SetDescriptor(mapped.Address(), &mapped)
	}
	stage.Catalog.InstallRevisionFrontierLocked(catalog.RevisionFrontier(stage.Catalog.NextRevision(), stage.Catalog.State.Descriptors()))
	return stage, nil
}

// IsRestoreStage reports whether e is a restore stage: Restore installed the
// source's principals on it and recorded their mapping in Import.Targets.
func (e *Engine) IsRestoreStage() bool { return e.Import.Targets != nil }

// retainedRoutineProcedureRemapper is only for destination TEMP consumers
// selected by replacement preflight, never imported-source containers.
func (e *Engine) retainedRoutineProcedureRemapper(current catalog.Read) catalog.ProcedureRemapper {
	roles := e.RoleStore.PublishedRead(&e.Catalog.Owner, current)
	identity := func(ref authorization.PrincipalRef) (authorization.PrincipalRef, error) {
		if err := roles.ValidatePrincipal(ref); err != nil {
			return authorization.PrincipalRef{}, err
		}
		return ref, nil
	}
	graph := catalog.NewProcedureRemapper(catalog.PrincipalRemap{
		Principal:   identity,
		SeededOwner: func(ref authorization.PrincipalRef, _ bool) (authorization.PrincipalRef, error) { return identity(ref) },
	})
	return func(original *catalog.Procedure) (*catalog.Procedure, error) {
		if original == nil {
			return nil, nil
		}
		if _, err := routine.ValidateStoredRoutineDescriptor(current, original); err != nil {
			return nil, err
		}
		return graph(original)
	}
}
