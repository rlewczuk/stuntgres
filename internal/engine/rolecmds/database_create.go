package rolecmds

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/schemadef"
	"stuntgres/internal/engine/sepgsql"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

type databaseCreateAdmission struct {
	owner, executor authorization.PrincipalRef
	source          *core.Engine
	database        *catalog.Database
	epoch           ids.CatalogEpoch
}

func databaseCreateOwnerLocked(scope *core.StatementScope, name string) (authorization.PrincipalRef, authorization.PrincipalRef, error) {
	e := scope.Engine()
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return authorization.PrincipalRef{}, authorization.PrincipalRef{}, err
	}
	owner, err := schemadef.CreateDatabaseOwner(auth.Roles, auth.State.CurrentUser, name)
	return owner, auth.State.CurrentUser, err
}

// ExecuteCreateDatabase privately copies an admitted committed source and
// registers the completed target in one publication.
func ExecuteCreateDatabase(scope *core.StatementScope, statement *parser.CreateDatabaseStmt, count int) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	ctx := scope.Op.Context()
	options, err := schemadef.ParseCreateDatabaseOptions(statement.Options)
	if err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	owner, executor, err := databaseCreateOwnerLocked(scope, options.Owner)
	var source *core.Engine
	if options.Template != "template0" {
		source = e.Cluster.Targets[options.Template]
	}
	var sourceDatabase *catalog.Database
	var sourceEpoch ids.CatalogEpoch
	if err == nil && source != nil {
		sourceDatabase = source.Catalog.State.MustDatabase(source.Catalog.DatabaseAddress())
		sourceEpoch = source.Catalog.State.Epoch()
		err = databaseTemplatePermissionLocked(scope, sourceDatabase)
	}
	if err == nil {
		err = schemadef.CheckCreateDatabase(statement.Name, options, func(name string) bool { return e.Cluster.Targets[name] != nil })
	}
	if err == nil {
		err = ctx.Err()
	}
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	if err := scope.AcquireRolePrincipal(owner, lock.AccessShare, false); err != nil {
		return core.Result{}, err
	}
	if err := scope.RoleStillPresent(owner); err != nil {
		return core.Result{}, err
	}
	if source != nil {
		if err := scope.AcquireRoleResource(e.Cluster.DatabaseResource(sourceDatabase.Address()), lock.Share); err != nil {
			return core.Result{}, err
		}
		// A current-source statement already owns this read reservation. Taking
		// it recursively could deadlock behind a waiting replacement writer.
		if source != e || !scope.ReplacementRead {
			source.ReplacementMu.RLock()
			defer source.ReplacementMu.RUnlock()
		}
		e.Mu.Lock()
		err = databaseTemplateCurrentLocked(scope, source, sourceDatabase, sourceEpoch)
		if err == nil {
			err = schemadef.CheckCreateDatabase(statement.Name, options, func(name string) bool { return e.Cluster.Targets[name] != nil })
		}
		var lease *core.DatabaseTemplateLease
		if err == nil {
			lease, err = source.AcquireDatabaseTemplateLocked(scope.Op.Session)
		}
		e.Mu.Unlock()
		if err != nil {
			return core.Result{}, err
		}
		defer lease.Release()
	}
	admitted := databaseCreateAdmission{owner: owner, executor: executor, source: source, database: sourceDatabase, epoch: sourceEpoch}
	return createDatabaseTarget(ctx, scope, statement.Name, options, admitted)
}

// createDatabaseTarget constructs storage privately. Only the final no-failure
// installation below can expose a name, descriptor, target or allocator advance.
func createDatabaseTarget(
	ctx context.Context,
	scope *core.StatementScope,
	name string,
	options schemadef.CreateDatabaseOptions,
	admitted databaseCreateAdmission,
) (core.Result, error) {
	e := scope.Engine()
	owner, source := admitted.owner, admitted.source
	if source == nil {
		seed := &e.Cluster.TemplateSeed
		if options.Template == "template0" {
			seed = &e.Cluster.TemplateZeroSeed
		}
		seed.Once.Do(func() {
			candidate, err := e.Factory(nil, options.Template, e.Visibility.TracksCommitTimestamps())
			if err == nil {
				err = candidate.InstallForeignDefinitions(e.Foreign.Definitions())
			}
			if err == nil {
				err = candidate.InstallHostDefinitions(e.Catalog.HostRuntimes)
			}
			if err == nil {
				err = candidate.InstallSepgsqlSimulation(e.Sepgsql, true)
			}
			if candidate != nil {
				candidate.TextSearchFiles = e.TextSearchFiles
				candidate.IdentFile = e.IdentFile
				candidate.HBARules = e.HBARules
			}
			seed.Engine, seed.Err = candidate, err
		})
		if seed.Err != nil {
			return core.Result{}, seed.Err
		}
		source = seed.Engine
	}
	e.Mu.Lock()
	target := newDatabaseRuntime(e, source, name, owner, options)
	e.Mu.Unlock()
	if err := e.Locks.AdmitDomain(target.Catalog.Domain); err != nil {
		return core.Result{}, err
	}
	if _, err := target.ReplaceDatabaseTemplate(ctx, source, source.CatalogRead()); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	currentOwner, executor, err := databaseCreateOwnerLocked(scope, options.Owner)
	if err != nil {
		return core.Result{}, err
	}
	if currentOwner != owner || executor != admitted.executor {
		return core.Result{}, catalog.Conflict{}
	}
	if admitted.database != nil {
		if err := databaseTemplateCurrentLocked(scope, source, admitted.database, admitted.epoch); err != nil {
			return core.Result{}, err
		}
	} else if options.Template != "template0" && e.Cluster.Targets[options.Template] != nil {
		return core.Result{}, catalog.Conflict{}
	}
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return core.Result{}, err
	}
	scope.Op.Session.Mu.Lock()
	defer scope.Op.Session.Mu.Unlock()
	if err := core.PublishOperationLocked(e, scope.Op); err != nil {
		return core.Result{}, err
	}
	if scope.TxRef != (ids.TxRef{}) && scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return core.Result{}, ids.ErrCatalogReplaced
	}
	result, err := publishDatabaseTargetLocked(e, ctx, name, target, owner, source, auth)
	if err == nil {
		scope.CompleteUtility()
	}
	return result, err
}

func publishDatabaseTargetLocked(
	e *core.Engine,
	ctx context.Context,
	name string,
	target *core.Engine,
	owner authorization.PrincipalRef,
	source *core.Engine,
	auth core.AuthorizationView,
) (core.Result, error) {
	if e.Cluster.Targets[name] != nil {
		return core.Result{}, sqlstate.New("42P04", fmt.Sprintf(`database "%s" already exists`, name))
	}
	if target == nil ||
		target.Mu != e.Mu ||
		target.RoleStore != e.RoleStore ||
		target.Cluster != nil ||
		target.DatabaseName != name ||
		target.Catalog.Domain == e.Catalog.Domain ||
		target.Catalog.Principals != &e.RoleStore.Domain ||
		target.Catalog.ACLAuthority != &e.RoleStore.ACLAuthority {
		return core.Result{}, fmt.Errorf("stuntgres: foreign or already registered database target")
	}
	if _, err := e.RoleStore.Published.Root.Read(authorization.PrincipalRef{}).Descriptor(owner); err != nil {
		return core.Result{}, err
	}
	oid, err := catalog.DatabaseOIDLocked(e.Cluster.NextOID, &target.Catalog, e.Cluster.Catalogs)
	if err != nil {
		return core.Result{}, err
	}
	address := ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: oid}
	policy := target.Catalog.State.MustDatabase(target.Catalog.DatabaseAddress())
	database := &catalog.Database{
		ObjectAddress:     address,
		ObjectRevision:    1,
		ObjectName:        name,
		Owner:             owner,
		FrozenXID:         target.DatabaseFrozenXID,
		IsTemplate:        policy.IsTemplate,
		AllowConnections:  policy.AllowConnections,
		ConnectionLimit:   policy.ConnectionLimit,
		DefaultTablespace: policy.DefaultTablespace,
		CollationVersion:  policy.CollationVersion,
	}
	var label *catalog.SecurityLabelRecord
	if simulation := e.Sepgsql; simulation != nil {
		template := source.Catalog.State.MustDatabase(source.Catalog.DatabaseAddress())
		parent := simulation.Unlabeled()
		if record := source.Catalog.State.SecurityLabel(catalog.SecurityLabelKey{Object: template.Address(), Provider: "selinux"}); record != nil {
			parent = record.Label
		}
		if _, err := auth.View.SepgsqlDecision(parent, "db_database", catalog.DependencyIdentifier(template.Name()), sepgsql.Getattr, true); err != nil {
			return core.Result{}, err
		}
		context := simulation.CreateContext(auth.Sepgsql.Subject, parent, "db_database", name)
		if _, err := auth.View.SepgsqlDecision(context, "db_database", catalog.DependencyIdentifier(name), sepgsql.Create, true); err != nil {
			return core.Result{}, err
		}
		label = &catalog.SecurityLabelRecord{Label: context, PolicyID: simulation.ID(), PolicyVersion: simulation.Version()}
	}
	targets := make(map[string]*core.Engine, len(e.Cluster.Targets)+1)
	roots := make(catalog.SharedProjection, len(e.Cluster.Targets)+1)
	for key, runtime := range e.Cluster.Targets {
		targets[key] = runtime
	}
	targets[name] = target
	for _, runtime := range targets {
		next := catalog.CloneState(runtime.Catalog.State)
		if runtime == target {
			e.Catalog.RetainDatabasesLocked(next)
			e.Catalog.InheritSubscriptionsLocked(next)
			e.Catalog.InheritParametersLocked(next)
			e.Catalog.InheritTablespacesLocked(next)
			e.Catalog.InheritDatabaseSecurityLabelsLocked(next)
		}
		next.SetDescriptor(address, database)
		next.BindName(catalog.DescriptorNameKey(database), address)
		if label != nil {
			next.SetSecurityLabel(catalog.SecurityLabelKey{Object: address, Provider: "selinux"}, label)
		}
		roots[&runtime.Catalog] = catalog.SharedRoot{State: next, NextRevision: max(e.Catalog.NextRevision(), runtime.Catalog.NextRevision())}
	}
	if retained := e.Cluster.DefaultTarget; retained != nil && targets[retained.DatabaseName] != retained {
		next := catalog.CloneState(retained.Catalog.State)
		next.SetDescriptor(address, database)
		next.BindName(catalog.DescriptorNameKey(database), address)
		if label != nil {
			next.SetSecurityLabel(catalog.SecurityLabelKey{Object: address, Provider: "selinux"}, label)
		}
		roots[&retained.Catalog] = catalog.SharedRoot{State: next, NextRevision: max(e.Catalog.NextRevision(), retained.Catalog.NextRevision())}
	}
	if err := ctx.Err(); err != nil {
		return core.Result{}, err
	}
	target.Catalog.Database = address
	target.Cluster = e.Cluster
	roots.InstallLocked()
	target.Statistics.InheritBackendRegistrations(&e.Statistics)
	// Read authority here, after template preparation and final admission:
	// a shared reset may have occurred while the cluster mutex was released.
	target.Statistics.ResetShared(statistics.Archiver, e.Cluster.Resets.ArchiverResetAt)
	target.Statistics.ResetShared(statistics.BGWriter, e.Cluster.Resets.BGWriterResetAt)
	target.Statistics.ResetShared(statistics.Checkpointer, e.Cluster.Resets.CheckpointerResetAt)
	target.Statistics.ResetShared(statistics.SharedWAL, e.Cluster.Resets.WALResetAt)
	e.Cluster.Targets = targets
	e.Cluster.NextOID = oid + 1
	return core.Result{CommandTag: "CREATE DATABASE"}, nil
}

func databaseTemplatePermissionLocked(scope *core.StatementScope, database *catalog.Database) error {
	e := scope.Engine()
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return err
	}
	if database.IsTemplate {
		return nil
	}
	allowed, err := auth.Roles.InheritsRole(auth.State.CurrentUser, database.Owner)
	if err != nil {
		return err
	}
	if !allowed {
		return sqlstate.New("42501", fmt.Sprintf("permission denied to copy database \"%s\"", database.Name()))
	}
	return nil
}

func databaseTemplateCurrentLocked(scope *core.StatementScope, source *core.Engine, observed *catalog.Database, epoch ids.CatalogEpoch) error {
	e := scope.Engine()
	if e.Cluster.Targets[observed.Name()] != source || source.Cluster != e.Cluster || source.Catalog.State.Epoch() != epoch {
		return catalog.Conflict{}
	}
	current := source.Catalog.State.MustDatabase(source.Catalog.DatabaseAddress())
	if !catalog.DatabaseAuthorityCompatible(current, observed) {
		return catalog.Conflict{}
	}
	return databaseTemplatePermissionLocked(scope, current)
}
