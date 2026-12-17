package schemacmds

import (
	"errors"
	"fmt"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

// extensionHost is the family host of the extension handlers and their
// staging: core.DDLHost (the engine, the statement's operation and the
// statement-owned catalog stage) plus the captured authorization view.
// Slots.Extension retains the host's captured namespace and
// incumbent-prerequisite observations for publication. Every method runs with
// Engine.Mu held; the wrapped CatalogStage retains its lifecycle checks for
// writes.
type extensionHost struct {
	core.DDLHost
	Auth          core.AuthorizationView
	namespaces    []extensionNamespace
	prerequisites []extensionPrerequisite
	// Membership and relocation, including same-target admission, retain the
	// extension predecessor even when no descriptor is replaced.
	predecessor *catalog.Extension
}

type extensionNamespace struct {
	Address     ids.ObjectAddress
	Predecessor catalog.Descriptor
}

type extensionPrerequisite struct {
	descriptor  *catalog.Extension
	predecessor catalog.Descriptor
}

var (
	_ extension.Host                   = (*extensionHost)(nil)
	_ extension.Stage                  = (*extensionHost)(nil)
	_ extension.PgcryptoStager         = (*extensionHost)(nil)
	_ extension.PgTrgmActivation       = (*extensionHost)(nil)
	_ extension.RoutineACLStager       = (*extensionHost)(nil)
	_ extension.ScriptFunctionResolver = (*extensionHost)(nil)
	_ extension.EarthCheckStager       = (*extensionHost)(nil)
	_ extension.CompositeStager        = (*extensionHost)(nil)
	_ ddl.Authority                    = core.AuthorizationView{}
)

var errForeignExtensionStage = errors.New("stuntgres: foreign extension stage")

// extensionHostOf recovers the extension host that began stage. A nil stage,
// missing or foreign slot, or a host that did not begin this exact stage is an
// error.
func extensionHostOf(stage *core.CatalogStage) (*extensionHost, error) {
	if stage == nil {
		return nil, errForeignExtensionStage
	}
	h, ok := stage.Slots.Extension.(*extensionHost)
	if !ok || h == nil || h.CatalogStage != stage {
		return nil, errForeignExtensionStage
	}
	return h, nil
}

// stageOf returns the root stage behind a Stage that BeginStage returned.
func stageOf(s extension.Stage) (*core.CatalogStage, error) {
	h, ok := s.(*extensionHost)
	if !ok || h == nil {
		return nil, errForeignExtensionStage
	}
	if _, err := extensionHostOf(h.CatalogStage); err != nil {
		return nil, err
	}
	return h.CatalogStage, nil
}

// extensionNamespacesOf returns the captured schemas, including committed
// absence for a transaction-private schema.
func extensionNamespacesOf(stage *core.CatalogStage) ([]extensionNamespace, error) {
	h, err := extensionHostOf(stage)
	if err != nil {
		return nil, err
	}
	return h.namespaces, nil
}

func (h *extensionHost) Notice(n sqlstate.Error) { h.Op.EmitNotice(session.LevelNotice, n) }

// ActivatePgTrgm runs after the first setter's duplicate check, at its C validator.
// Engine.Mu is held; the core helper releases settings/session locks before
// these owned warnings enter the ordinary operation queue (no user callback).
func (h *extensionHost) ActivatePgTrgm() error {
	warnings, err := h.E.ActivatePgTrgmLocked(h.Op)
	for _, warning := range warnings {
		h.Op.EmitNotice(session.LevelWarning, *warning)
	}
	return err
}

func (h *extensionHost) InitializePgcrypto(scriptContext string) error {
	return h.E.InitializePgcryptoLocked(h.Op, scriptContext)
}
func (h *extensionHost) CreationPath() ([]ids.ObjectAddress, error) {
	path, _, err := core.ExplicitPath(h.Auth)
	return path, err
}
func (h *extensionHost) ReplayingTableDestination() bool {
	return core.OperationReplayOrZero(h.Op).Ambient.TableDestination
}
func (h *extensionHost) BootstrapSuperuser() authorization.PrincipalRef {
	return h.E.RoleStore.Domain.Principal(10)
}
func (h *extensionHost) BeginStage(namespace ids.ObjectAddress) extension.Stage {
	stage := h.E.BeginCatalogStage(h.Auth.Catalog)
	stage.AuthorizeLocked(h.Auth, h.Op.Session)
	h.CatalogStage = stage
	stage.Slots.Extension = h
	h.ObserveNamespace(namespace)
	return h
}

func (h *extensionHost) committedPredecessor(address ids.ObjectAddress) catalog.Descriptor {
	if h.Auth.Statement != nil {
		if journal := h.Auth.Statement.PendingCatalog(); journal != nil {
			if predecessor, exists := journal.Originals[address]; exists {
				return predecessor
			}
		}
	}
	return h.E.Catalog.State.Get(address)
}

func (h *extensionHost) ObserveNamespace(address ids.ObjectAddress) {
	for _, observed := range h.namespaces {
		if observed.Address == address {
			return
		}
	}
	h.namespaces = append(h.namespaces, extensionNamespace{Address: address, Predecessor: h.committedPredecessor(address)})
}

func (h *extensionHost) ObservePrerequisite(address ids.ObjectAddress) {
	descriptor, ok := h.CatalogStage.Base.Extension(address)
	if !ok {
		return
	} // A new closure member is already fenced by CREATE.
	for _, observed := range h.prerequisites {
		if observed.descriptor.Address() == address {
			return
		}
	}
	h.prerequisites = append(h.prerequisites, extensionPrerequisite{descriptor: descriptor, predecessor: h.committedPredecessor(address)})
}

func (h *extensionHost) Read() catalog.Read                         { return h.CatalogStage.Base }
func (h *extensionHost) CurrentRead() catalog.Read                  { return h.E.StageRead(h.CatalogStage) }
func (h *extensionHost) Get(a ids.ObjectAddress) catalog.Descriptor { return h.CatalogStage.Get(a) }
func (h *extensionHost) LookupName(key ids.NameKey) ids.ObjectAddress {
	return h.CatalogStage.LookupName(key)
}
func (h *extensionHost) Create(d catalog.Descriptor) error { return h.CatalogStage.Create(d) }
func (h *extensionHost) Replace(d catalog.Descriptor) error {
	// Sealing a script and admitting its generated companions revise objects
	// already created in this candidate, not predecessors in the base catalog.
	// Keep their CREATE name/absence observations and canonical snapshots intact.
	if d != nil && h.CatalogStage != nil && h.CatalogStage.Lifecycle == core.CatalogOpen && h.CatalogStage.Invalid == nil &&
		h.CatalogStage.Base.Get(d.Address()) == nil {
		if previous := h.CatalogStage.Get(d.Address()); previous != nil && catalog.DescriptorNameKey(previous) == catalog.DescriptorNameKey(d) {
			h.CatalogStage.UpdateDescriptor(d)
			return nil
		}
	}
	return h.CatalogStage.Replace(d)
}
func (h *extensionHost) RecordInitialPrivilege(address ids.ObjectAddress, kind byte, acl authorization.ACLValue) {
	h.CatalogStage.RecordInitialPrivilege(address, kind, acl)
}

func (h *extensionHost) Roles() authorization.Read { return h.Auth.Roles }

func (h *extensionHost) CreationRoutineACL(owner authorization.PrincipalRef, namespace ids.ObjectAddress) authorization.ACLValue {
	return h.CreationACL(owner, namespace, authorization.DefaultRoutines)
}

func (h *extensionHost) RoutineCreationACLWithoutPublic(owner authorization.PrincipalRef, namespace ids.ObjectAddress) (authorization.ACLValue, error) {
	if h.CatalogStage == nil || h.CatalogStage.Lifecycle != core.CatalogOpen || h.CatalogStage.Invalid != nil {
		return authorization.ACLValue{}, fmt.Errorf("stuntgres: invalid catalog stage")
	}
	acl := h.CatalogStage.CreationACL(owner, namespace, authorization.DefaultRoutines)
	if !acl.Explicit {
		acl = authorization.DefaultBaseline(owner, authorization.DefaultRoutines, false)
	}
	acl, _, err := authorization.ChangeObjectACL(h.Op.Context(), h.Auth.Roles, acl, authorization.ACLChange{
		Owner:      owner,
		Grantor:    owner,
		Grantees:   []authorization.ACLGrantee{{Public: true}},
		Privileges: authorization.ExecutePrivilege,
		Revoke:     true,
	})
	return acl, err
}
func (h *extensionHost) DisplaceAssociatedArray(namespace ids.ObjectAddress, name string) (bool, error) {
	return h.E.DisplaceAssociatedArrayLocked(h.CatalogStage, namespace, name)
}
func (h *extensionHost) AssociatedArrayName(namespace ids.ObjectAddress, name string) string {
	return core.AssociatedArrayName(h.CatalogStage, namespace, name)
}
func (h *extensionHost) CreationTypeACL(owner authorization.PrincipalRef, namespace ids.ObjectAddress) (authorization.ACLValue, bool) {
	return h.CatalogStage.CreationTypeACL(owner, namespace)
}

// ScriptFunctions resolves helper names against the coherent staged search
// path, under the actual script execution principal. In particular,
// unqualified function lookup excludes the installer's own TEMP namespace.
func (h *extensionHost) ScriptFunctions(
	owner authorization.PrincipalRef,
	ext *catalog.Extension,
	helpers []extension.ScriptFunction,
) ([]*catalog.Procedure, error) {
	e, auth := h.E, h.Auth
	auth.Catalog = e.StageRead(h.CatalogStage)
	auth.Recapture(auth.Catalog)
	auth.State.CurrentUser = owner
	required, err := catalog.ExtensionPrerequisites(auth.Catalog, ext)
	if err != nil {
		return nil, err
	}
	schemas := make([]ids.ObjectAddress, 1, 1+len(required))
	schemas[0] = ext.TargetNamespace
	for _, address := range required {
		prerequisite, _ := auth.Catalog.Extension(address)
		namespace := prerequisite.TargetNamespace
		if namespace.ObjectID == ids.PGCatalogNamespaceOID {
			continue
		}
		duplicate := false
		for _, previous := range schemas {
			if namespace == previous {
				duplicate = true
				break
			}
		}
		if !duplicate {
			schemas = append(schemas, namespace)
		}
	}
	for _, namespace := range schemas {
		if err := auth.CanUse(e.Catalog.Domain.Ref(auth.Catalog.Epoch(), namespace)); err != nil {
			return nil, err
		}
	}
	// EffectivePath retains implicit pg_catalog priority and excludes TEMP
	// procedures, even when the caller supplied an explicit TEMP entry.
	path, err := core.EffectivePath(auth, schemas, analyze.InstalledFunctionLookup)
	if err != nil {
		return nil, err
	}
	found := make([]*catalog.Procedure, len(helpers))
	for i, helper := range helpers {
		found[i] = analyze.ProcedureInNamespaces(auth.Catalog, analyze.NamespaceSelection{Path: path}, helper.Name, helper.Signature)
	}
	return found, nil
}
