package extension

import (
	"context"
	"errors"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
)

// Stage is the catalog stage a provider installs its members into. The
// engine implements it over its own stage, allocator and authority. Every
// method is called with the engine's catalog mutex held, so implementations
// must not call back into anything that takes it.
type Stage interface {
	ddl.Allocator
	ddl.TypeStaging
	ddl.CommandRecorder
	// Context is the borrowed installation operation context. Metadata capture
	// must finish before publication and must never detach request cancellation.
	Context() context.Context

	// Read is the catalog the stage was begun from (its base).
	// Roles is the installation authority's coherent role snapshot.
	Roles() authorization.Read
	Read() catalog.Read
	// CurrentRead includes both the immutable base and unpublished changes.
	CurrentRead() catalog.Read
	// Get reads only staged creations/replacements, as used by sealing.
	// Resolve incumbent dependencies through CurrentRead, not Get.
	Get(ids.ObjectAddress) catalog.Descriptor
	LookupName(ids.NameKey) ids.ObjectAddress
	Create(catalog.Descriptor) error
	Replace(catalog.Descriptor) error
	// ObserveNamespace fences every script target, explicit schema and actual
	// prerequisite namespace against its captured committed predecessor.
	ObserveNamespace(ids.ObjectAddress)
	// ObservePrerequisite retains the exact incumbent extension descriptor;
	// dependencies created by this stage already have CREATE observations.
	ObservePrerequisite(ids.ObjectAddress)
	// CreationRoutineACL observes the creator's ordinary routine defaults.
	CreationRoutineACL(authorization.PrincipalRef, ids.ObjectAddress) authorization.ACLValue
	// RecordInitialPrivilege records an actual script ACL event, not membership
	// or an unrelated descriptor replacement.
	RecordInitialPrivilege(ids.ObjectAddress, byte, authorization.ACLValue)
}

// PgcryptoStager performs the stock provider's physical-session C initializer
// at its actual member-validation point, not at catalog lookup.
type PgcryptoStager interface {
	InitializePgcrypto(string) error
}

// PgTrgmActivation reaches the first stock setter's C validation only after
// its declaration has passed the ordinary duplicate-name check.
type PgTrgmActivation interface {
	ActivatePgTrgm() error
}

// RoutineACLStager applies the supported script's PUBLIC EXECUTE revoke to the
// creator's global/schema routine defaults.
type RoutineACLStager interface {
	RoutineCreationACLWithoutPublic(authorization.PrincipalRef, ids.ObjectAddress) (authorization.ACLValue, error)
}

// ScriptFunctionResolver resolves helpers as owner through the actual
// extension's target and prerequisite schemas, replacing the caller path and
// excluding TEMP functions. It checks schema USAGE under that script principal.
type ScriptFunctionResolver interface {
	ScriptFunctions(authorization.PrincipalRef, *catalog.Extension, []ScriptFunction) ([]*catalog.Procedure, error)
}

// EarthCheckStager attaches the three genuine provider domain recipes using
// the engine's ordinary constraint allocator/renderer/dependency authority.
type EarthCheckStager interface {
	EarthChecks(*catalog.Type) error
}

// CompositeStager stages a standalone row type and its implicit array through
// the ordinary relation allocator, row-type codecs and creation ACLs.
type CompositeStager interface {
	Composite(ids.ObjectAddress, string, authorization.PrincipalRef, []catalog.Column, ids.ObjectAddress) (*catalog.Type, *catalog.Type, error)
}

func requirePgcryptoStage(stage Stage) (PgcryptoStager, error) {
	capability, ok := stage.(PgcryptoStager)
	if !ok {
		return nil, errors.New("stuntgres: missing pgcrypto stage")
	}
	return capability, nil
}

func requirePgTrgmActivation(stage Stage) (PgTrgmActivation, error) {
	capability, ok := stage.(PgTrgmActivation)
	if !ok {
		return nil, errors.New("stuntgres: missing pg_trgm stage")
	}
	return capability, nil
}

func requireRoutineACLStager(stage Stage) (RoutineACLStager, error) {
	capability, ok := stage.(RoutineACLStager)
	if !ok {
		return nil, errors.New("stuntgres: missing routine ACL stage")
	}
	return capability, nil
}

func requireScriptFunctionResolver(stage Stage) (ScriptFunctionResolver, error) {
	capability, ok := stage.(ScriptFunctionResolver)
	if !ok {
		return nil, errors.New("stuntgres: missing script functions stage")
	}
	return capability, nil
}

func requireEarthCheckStager(stage Stage) (EarthCheckStager, error) {
	capability, ok := stage.(EarthCheckStager)
	if !ok {
		return nil, errors.New("stuntgres: missing earth checks stage")
	}
	return capability, nil
}

func requireCompositeStager(stage Stage) (CompositeStager, error) {
	capability, ok := stage.(CompositeStager)
	if !ok {
		return nil, errors.New("stuntgres: missing composite stage")
	}
	return capability, nil
}

// ScriptFunction names one helper function an extension script looks up.
type ScriptFunction struct {
	Name      string
	Signature catalog.ProcedureSignature
}

// Installer is an extension implementation that can stage its base version.
type Installer interface {
	catalog.ExtensionImplementation
	Stage(Stage, *catalog.Extension, authorization.PrincipalRef) error
}

// updater is an implementation with executable version transitions.
type updater interface {
	Updates() []UpdateAction
}

// UpdateAction stages one version edge of an installed extension.
type UpdateAction struct {
	Edge  catalog.ExtensionVersionEdge
	Stage func(Stage, *catalog.Extension, authorization.PrincipalRef) error
}
