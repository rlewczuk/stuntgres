package control

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
)

// Source is what the Collect tables read: the capture's catalog and role
// reads, the generation recipe plan, and locked engine state. Its reads become
// the capture's captureReads. The root fills it under Engine.mu and calls
// CaptureDump inside that window; it never outlives the window.
type Source struct {
	Scope DumpScope
	// Catalog, OriginalCatalog, the two role reads, ConstraintReplay and
	// ACLOutput become the Capture's fields of the same names.
	Catalog, OriginalCatalog   catalog.Read
	OriginalRoles, DomainRoles authorization.Read
	ConstraintReplay           *partition.ConstraintReplay
	ACLOutput                  regobj.ACLItemOutput
	// RecipePlan is the captured generation replay plan, by table.
	RecipePlan map[ids.ObjectAddress]*table.DumpRelation

	State          *catalog.State
	Relations      map[ids.ObjectAddress]*storage.Relation
	Sequences      map[ids.ObjectAddress]*storage.SequenceGenerator
	IndexRoots     map[ids.ObjectAddress]*storage.IndexRoot
	Frontier       ids.CommitSeq
	Bootstrap      authorization.PrincipalRef
	Foreign        fdw.Registry
	OriginProgress map[ids.OID]uint64
	// RelationMetadata is the engine's retained statistics by relation.
	// StatisticsCodec builds the codec that renders their values; CaptureDump
	// calls it once for each statistics kind that needs one.
	RelationMetadata map[ids.ObjectAddress]*storage.RelationMetadata
	StatisticsCodec  func() storage.StatisticsSnapshotCodec
}

// CaptureDump takes the dump capture: it runs Collect over source, then
// captures the statistics snapshots, the auxiliary fork provenance and the
// initial privileges inventory. The root calls it once, under Engine.mu;
// nothing else fills a Capture.
func CaptureDump(ctx context.Context, source Source) (*Capture, error) {
	capture, err := collectCapture(ctx, source)
	if err != nil {
		return nil, err
	}
	capture.extendedStatistics, err = storage.CaptureExtendedStatisticsSnapshots(ctx, source.OriginalCatalog, source.RelationMetadata, source.StatisticsCodec())
	if err != nil {
		return nil, err
	}
	capture.attributeStatistics, err = storage.CaptureAttributeStatisticsSnapshots(ctx, source.OriginalCatalog, source.RelationMetadata, source.StatisticsCodec())
	if err != nil {
		return nil, err
	}
	capture.relationStatistics, err = storage.CaptureRelationStatisticsSnapshots(ctx, source.OriginalCatalog, source.RelationMetadata)
	if err != nil {
		return nil, err
	}
	capture.auxiliaryForks, err = storage.CaptureAuxiliaryForkSnapshots(ctx, source.OriginalCatalog, source.Relations)
	if err != nil {
		return nil, err
	}
	capture.initialPrivileges, err = CaptureInitialPrivileges(ctx, source.OriginalCatalog, source.OriginalRoles)
	if err != nil {
		return nil, err
	}
	return capture, nil
}

// dumpCollection is one Collect pass: the capture the collectors fill and
// the source they read. It never outlives Engine.mu.
type dumpCollection struct {
	*Capture
	source                 Source
	recreatedFamilyMembers map[ids.ObjectAddress]catalog.Descriptor
	stockFamilyMembers     map[ids.ObjectAddress]bool
}

// collectCapture builds the builtin-schema preamble, then hands every descriptor of
// source.State to the collectCapture tables and returns the filled capture. ctx
// carries the ACL output context the renderers read.
func collectCapture(ctx context.Context, source Source) (*Capture, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var preamble []string
	var bootstrapName string
	var err error
	if source.Scope == FixtureDump {
		preamble, err = dumpBuiltinSchemaPreamble(source.State, source.DomainRoles)
	} else {
		bootstrap, lookupErr := source.DomainRoles.Descriptor(source.Bootstrap)
		if lookupErr != nil {
			return nil, lookupErr
		}
		bootstrapName = bootstrap.Name
		preamble, err = dumpBuiltinSchemaPreambleAs(source.State, source.DomainRoles, bootstrapName)
	}
	if err != nil {
		return nil, err
	}
	c := &dumpCollection{
		Capture: &Capture{
			captureReads: captureReads{
				scope:                source.Scope,
				bootstrapName:        bootstrapName,
				catalog:              source.Catalog,
				originalCatalog:      source.OriginalCatalog,
				originalRoles:        source.OriginalRoles,
				domainRoles:          source.DomainRoles,
				constraintReplay:     source.ConstraintReplay,
				aclOutput:            source.ACLOutput,
				originProgress:       source.OriginProgress,
				externalRequirements: fdw.ExternalRequirements(source.Catalog, source.Foreign.DblinkProvider(), source.Foreign.PostgresFDWProvider()),
			},
			captureObjects: captureObjects{
				preamble:   preamble,
				tables:     make([]table.DumpRelation, 0),
				composites: make(map[ids.OID]*catalog.Relation),
			},
			capturePositions: capturePositions{
				viewIndices:  make(map[ids.OID]int),
				tableIndices: make(map[ids.OID]int),
				indexIndices: make(map[ids.OID]int),
			},
			captureOrder: captureOrder{
				graph: make(dump.Graph),
			},
		},
		source: source,
	}
	// Recipe-owned pg_amop/pg_amproc rows are not extension members. Index
	// their live identities before collecting ordinary family mutations.
	for _, d := range source.Catalog.UnseededDescriptors() {
		var recipe *catalog.Installation
		if ext, ok := d.(*catalog.Extension); ok {
			recipe = ext.Installation
		} else if origin := catalog.DescriptorOrigin(d); origin != nil {
			recipe = origin.Installation
		}
		if recipe == nil || len(recipe.FamilyMembers) == 0 || c.recreatedFamilyMembers[recipe.Cohort] != nil {
			continue
		}
		if c.recreatedFamilyMembers == nil {
			c.recreatedFamilyMembers = make(map[ids.ObjectAddress]catalog.Descriptor, len(recipe.FamilyMembers)+1)
		}
		c.recreatedFamilyMembers[recipe.Cohort] = d
		for address, member := range recipe.FamilyMembers {
			c.recreatedFamilyMembers[address] = member
		}
	}
	seenSeededExt := map[ids.ObjectAddress]bool{}
	for _, extAddr := range source.Catalog.ExtensionClaims() {
		if seenSeededExt[extAddr] || source.Catalog.Unseeded(extAddr) {
			continue
		}
		seenSeededExt[extAddr] = true
		if ext := source.State.Get(extAddr); ext != nil {
			if err := c.collect(ctx, extAddr, ext); err != nil {
				return nil, err
			}
		}
	}
	for a, d := range source.Catalog.UnseededDescriptors() {
		if err := c.collect(ctx, a, d); err != nil {
			return nil, err
		}
	}
	c.finishOperatorFamilyCollection()
	if err := c.captureGin(ctx); err != nil {
		return nil, err
	}
	if err := c.collectBrinMaintenance(ctx); err != nil {
		return nil, err
	}
	return c.Capture, nil
}

func temporaryDumpObject(state *catalog.State, d catalog.Descriptor) bool {
	if ns, ok := d.(*catalog.Namespace); ok {
		return ns.Temporary != (ids.SessionToken{})
	}
	nsAddr := d.Namespace()
	if nsAddr == (ids.ObjectAddress{}) || nsAddr.ObjectID == ids.PGCatalogNamespaceOID || nsAddr.ObjectID == ids.PublicNamespaceOID || nsAddr.ObjectID == ids.PGToastNamespaceOID {
		return false
	}
	ns, ok := state.Namespace(nsAddr)
	return ok && ns.Temporary != (ids.SessionToken{})
}

// collect hands one descriptor to its Collect handler.
// Objects in temporary namespaces are never dumped.
func (c *dumpCollection) collect(ctx context.Context, a ids.ObjectAddress, d catalog.Descriptor) error {
	if temporaryDumpObject(c.source.State, d) {
		return nil
	}
	switch d := d.(type) {
	case *catalog.Procedure:
		return collectProcedureDump(ctx, c, a, d)
	case *catalog.Operator:
		return collectOperatorDump(ctx, c, a, d)
	case *catalog.Type:
		return collectTypeDump(ctx, c, a, d)
	case *catalog.Relation:
		return collectRelationDump(ctx, c, a, d)
	case *catalog.Cast:
		return collectCastDump(ctx, c, a, d)
	case *catalog.Collation:
		return collectCollationDump(ctx, c, a, d)
	case *catalog.Conversion:
		return collectConversionDump(ctx, c, a, d)
	case *catalog.OperatorClass, *catalog.OperatorFamily, *catalog.OperatorFamilyOperator, *catalog.OperatorFamilySupport:
		return collectOperatorFamilyDump(ctx, c, a, d)
	case *catalog.TSTemplate, *catalog.TSDictionary:
		return collectTextSearchDump(ctx, c, a, d)
	case *catalog.TSConfiguration:
		return collectConfigurationDump(ctx, c, a, d)
	case *catalog.TSParser:
		return collectParserDump(ctx, c, a, d)
	case *catalog.Namespace:
		return collectNamespaceDump(ctx, c, a, d)
	case *catalog.AccessMethod:
		return collectAccessMethodDump(ctx, c, a, d)
	case *catalog.Extension:
		return collectExtensionDump(ctx, c, a, d)
	case *catalog.Language:
		return collectLanguageDump(ctx, c, a, d)
	case *catalog.Database:
		return collectDatabaseDump(ctx, c, a, d)
	case *catalog.Tablespace:
		return collectTablespaceDump(ctx, c, a, d)
	case *catalog.Parameter:
		return collectParameterDump(ctx, c, a, d)
	case *catalog.LargeObject:
		return collectLargeObjectDump(ctx, c, a, d)
	case *catalog.ForeignObject:
		return collectForeignDump(ctx, c, a, d)
	case *catalog.Transform:
		if err := (catalog.TransformProvider{}).Validate(c.catalog, d); err != nil {
			return err
		}
		c.transforms = append(c.transforms, d)
		return nil
	case *catalog.EventTrigger:
		return collectEventTriggerDump(ctx, c, a, d)
	case *catalog.Subscription:
		return collectSubscriptionDump(ctx, c, a, d)
	case *catalog.ReplicationOrigin:
		return collectReplicationOriginDump(ctx, c, a, d)
	case *catalog.Publication, *catalog.PublicationRelation, *catalog.PublicationNamespace:
		return collectPublicationDump(ctx, c, a, d)
	case *catalog.Statistics:
		return collectStatisticsDump(ctx, c, a, d)
	default:
		if d.Kind() == ids.NamespaceObject {
			return collectNamespaceDump(ctx, c, a, d)
		}
		return fmt.Errorf("stuntgres: unsupported catalog descriptor kind")
	}
}

func collectLargeObjectDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, d catalog.Descriptor) error {
	object := d.(*catalog.LargeObject)
	if err := catalog.Validate(catalog.LargeObjectProvider{}, c.catalog, object); err != nil {
		return err
	}
	if err := access.ValidateACL(c.originalRoles, object); err != nil {
		return err
	}
	c.largeObjects = append(c.largeObjects, object)
	return nil
}

func collectDatabaseDump(context.Context, *dumpCollection, ids.ObjectAddress, catalog.Descriptor) error {
	return nil // Destination attachment authority is never serialized.
}

func collectParameterDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, d catalog.Descriptor) error {
	provider := c.catalog.CatalogOwner().Provider(ids.ParameterClassID)
	if provider == nil {
		return fmt.Errorf("stuntgres: missing parameter catalog provider")
	}
	if err := catalog.Validate(provider, c.catalog, d); err != nil {
		return err
	}
	return access.ValidateACL(c.originalRoles, d)
}

func collectTablespaceDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, d catalog.Descriptor) error {
	t := d.(*catalog.Tablespace)
	if err := catalog.Validate(catalog.TablespaceProvider{}, c.catalog, t); err != nil {
		return err
	}
	if c.scope != FixtureDump {
		return nil
	}
	for _, builtin := range catalog.BuiltinTablespaces {
		if t.Address().ObjectID == builtin.OID && t.Name() != builtin.Name {
			c.tablespaces = append(c.tablespaces, t)
			break
		}
	}
	return nil
}

func collectLanguageDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, descriptor catalog.Descriptor) error {
	d := descriptor.(*catalog.Language)
	if err := catalog.Validate(catalog.LanguageProvider{}, c.catalog, d); err != nil {
		return err
	}
	return nil
}

func collectOperatorDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, d catalog.Descriptor) error {
	t := d.(*catalog.Operator)
	dumped, err := routine.OperatorDumped(c.catalog, t)
	if dumped {
		c.operators = append(c.operators, t)
	}
	return err
}

func collectProcedureDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, d catalog.Descriptor) error {
	if catalog.DescriptorOrigin(d) != nil {
		return (stored.ProcedureProvider{}).Validate(c.catalog, d)
	}
	t := d.(*catalog.Procedure)
	if t.HostHandler != nil || t.HostConversion != nil {
		if err := catalog.Validate(stored.ProcedureProvider{}, c.catalog, t); err != nil {
			return err
		}
		return c.collectProvider(t)
	}
	if t.RangeConstructor != nil {
		if err := catalog.Validate(stored.ProcedureProvider{}, c.catalog, t); err != nil {
			return err
		}
		return c.collectProvider(t)
	}
	if t.PLHandler != catalog.NoPLHandler {
		if err := catalog.ValidatePLHandler(c.catalog, t); err != nil {
			return err
		}
		if t.Owner != c.source.Bootstrap || t.ACL.Explicit {
			return fmt.Errorf("stuntgres: dump cannot serialize altered PL handler authority")
		}
		return c.collectProvider(t)
	}
	if t.SnowballHelper != catalog.NoSnowballHelper {
		if err := catalog.Validate(stored.ProcedureProvider{}, c.catalog, t); err != nil {
			return err
		}
		return c.collectProvider(t)
	}
	if t.DynamicCallable() {
		if err := catalog.Validate(stored.ProcedureProvider{}, c.catalog, t); err != nil {
			return err
		}
		c.ownedRoutines = append(c.ownedRoutines, t)
		return nil
	}
	if t.Foreign != nil {
		if err := catalog.Validate(stored.ProcedureProvider{}, c.catalog, t); err != nil {
			return err
		}
		return c.collectProvider(t)
	}
	if t.Builtin != nil {
		if c.catalog.SeedIdentical(t) &&
			t.Owner == c.source.Bootstrap &&
			t.Parallel == 0 &&
			t.Rows == 0 &&
			!t.SecurityDefiner &&
			t.Configuration == nil &&
			t.Namespace().ObjectID == ids.PGCatalogNamespaceOID &&
			(t.Cost == 0 || t.Cost == routine.BuiltinRoutineCost(t.Builtin)) {
			return nil
		}
		if err := catalog.Validate(stored.ProcedureProvider{}, c.catalog, t); err != nil {
			return err
		}
		return c.collectProvider(t)
	}
	if t.AccessMethod != catalog.NoAccessMethod && t.Origin == nil || t.BrinSupport != 0 || t.GinSupport != 0 {
		if err := catalog.Validate(stored.ProcedureProvider{}, c.catalog, t); err != nil {
			return err
		}
		return c.collectProvider(t)
	}
	if t.Conversion.Name() != "" {
		if err := catalog.Validate(stored.ProcedureProvider{}, c.catalog, t); err != nil {
			return err
		}
		return c.collectProvider(t)
	}
	return c.collectProvider(t)
}

func collectTextSearchDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, d catalog.Descriptor) error {
	if err := catalog.Validate(extension.CatalogProvider{Class: d.Address().ClassID}, c.catalog, d); err != nil {
		return err
	}
	if catalog.DescriptorOrigin(d) != nil {
		return nil
	}
	switch d := d.(type) {
	case *catalog.TSTemplate:
		if d.Seeded() {
			return nil
		}
		c.templates = append(c.templates, d)
		event := dump.Event{OID: d.Address().ObjectID}
		c.graph[event] = nil
		for _, address := range [3]ids.ObjectAddress{d.Namespace(), d.Init, d.Lexize} {
			if address == (ids.ObjectAddress{}) {
				continue
			}
			oid, err := predecessor(c.catalog, address, d.Address())
			if err != nil {
				return err
			}
			dependency := dump.Event{OID: oid}
			if oid != 0 && oid != event.OID && !slices.Contains(c.graph[event], dependency) {
				c.graph[event] = append(c.graph[event], dependency)
			}
		}
	case *catalog.TSDictionary:
		if d.Seeded() {
			return nil
		}
		c.dictionaries = append(c.dictionaries, d)
		event := dump.Event{OID: d.Address().ObjectID}
		c.graph[event] = nil
		oid, err := predecessor(c.catalog, d.Template, d.Address())
		if err != nil {
			return err
		}
		if oid != 0 {
			c.graph[event] = []dump.Event{{OID: oid}}
		}
		normalizer, err := extension.ThesaurusReplayNormalizer(c.catalog, d)
		if err != nil {
			return err
		}
		if normalizer != nil {
			oid, err := predecessor(c.catalog, normalizer.Address(), d.Address())
			if err != nil {
				return err
			}
			if oid != 0 {
				c.graph[event] = append(c.graph[event], dump.Event{OID: oid})
			}
		}
	}
	return nil
}

func collectExtensionDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, d catalog.Descriptor) error {
	t := d.(*catalog.Extension)
	if err := catalog.Validate(extension.CatalogProvider{Class: ids.ExtensionClassID}, c.catalog, t); err != nil {
		return err
	}
	ns := c.catalog.MustNamespace(t.TargetNamespace)
	if ns.Temporary != (ids.SessionToken{}) {
		return fmt.Errorf("stuntgres: temporary extension installation is not portable")
	}
	for _, a := range t.Members {
		member := c.catalog.Get(a)
		if member == nil {
			return extension.InvalidProviderDescriptor()
		}
		if temporaryDumpObject(c.source.State, member) {
			return fmt.Errorf("stuntgres: temporary extension membership is not portable")
		}
		if namespace, ok := member.(*catalog.Namespace); ok && namespace.Temporary != (ids.SessionToken{}) {
			return fmt.Errorf("stuntgres: temporary extension membership is not portable")
		}
	}
	principal, err := c.domainRoles.Descriptor(t.Owner)
	if err != nil {
		return err
	}
	text := ""
	c.graph[dump.Event{OID: t.Address().ObjectID}] = nil
	required, err := catalog.ExtensionPrerequisites(c.catalog, t)
	if err != nil {
		return err
	}
	for _, predecessor := range required {
		c.graph[dump.Event{OID: t.Address().ObjectID}] = append(c.graph[dump.Event{OID: t.Address().ObjectID}], dump.Event{OID: predecessor.ObjectID})
	}
	c.viewIndices[t.Address().ObjectID] = len(c.views)
	c.views = append(c.views, ownedStatement{principal.Name, text})
	return nil
}

func collectTypeDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, d catalog.Descriptor) error {
	t := d.(*catalog.Type)
	if t.SQLType.IsMultirange() && t.SQLType.IsUserDefined() {
		return catalog.Validate(stored.TypeProvider{}, c.catalog, t)
	}
	if err := catalog.Validate(stored.TypeProvider{}, c.catalog, t); err != nil {
		return err
	}
	if catalog.DescriptorOrigin(t) != nil {
		return nil
	}
	if t.SQLType.IsUserDefined() && !t.SQLType.IsComposite() {
		c.domains = append(c.domains, t)
	} else if t.SQLType.IsArray() {
		if err := catalog.Validate(stored.TypeProvider{}, c.catalog, t); err != nil {
			return err
		}
	} else if t.Namespace().ObjectID != ids.PGCatalogNamespaceOID && t.Namespace().ObjectID != 13229 && t.OwningRelation == (ids.ObjectAddress{}) {
		return fmt.Errorf("stuntgres: dump cannot serialize unsupported user type")
	}
	return nil
}

func collectCollationDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, d catalog.Descriptor) error {
	t := d.(*catalog.Collation)
	if err := catalog.Validate(catalog.CollationProvider{}, c.catalog, t); err != nil {
		return err
	}
	if !t.Seeded() {
		c.collations = append(c.collations, t)
	}
	return nil
}

func collectConversionDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, d catalog.Descriptor) error {
	t := d.(*catalog.Conversion)
	if err := catalog.Validate(catalog.ConversionProvider{}, c.catalog, t); err != nil {
		return err
	}
	if !t.Seeded() {
		c.conversions = append(c.conversions, t)
	}
	return nil
}

func collectAccessMethodDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, d catalog.Descriptor) error {
	method := d.(*catalog.AccessMethod)
	if err := catalog.Validate(catalog.AccessMethodProvider{}, c.catalog, method); err != nil {
		return err
	}
	if !catalog.AccessMethodSeeded(method) && method.Origin == nil {
		c.accessMethods = append(c.accessMethods, method)
	}
	return nil
}

func collectNamespaceDump(_ context.Context, c *dumpCollection, a ids.ObjectAddress, d catalog.Descriptor) error {
	ns, valid := d.(*catalog.Namespace)
	if valid && ns.Temporary != (ids.SessionToken{}) {
		return nil
	}
	if err := catalog.Validate(catalog.NamespaceProvider{}, c.catalog, d); err != nil {
		return err
	}
	if valid && ns.Comment != catalog.NamespaceCommentBaseline(a.ObjectID) {
		c.schemaComments = append(c.schemaComments, schemaComment{ns.Name(), ns.Comment})
	}
	if valid && a.ObjectID != ids.PublicNamespaceOID && a.ObjectID != ids.PGCatalogNamespaceOID && a.ObjectID != ids.PGToastNamespaceOID && a.ObjectID != 13229 {
		role, err := c.domainRoles.Descriptor(ns.Owner)
		if err != nil {
			return err
		}
		_, configured := c.source.Foreign.NamespaceName(a)
		for _, runtime := range c.catalog.CatalogOwner().HostRuntimes {
			configured = configured || runtime.ConfiguredNamespace(ns.Name())
		}
		c.schemas = append(c.schemas, capturedSchema{Name: ns.Name(), Owner: role.Name, Configured: configured})
	}
	return nil
}

// BootstrapNamespaceDumpable compares the effective bootstrap ACL payload for
// baseline consumers. It is not an admission gate: serialization preserves raw
// entry multiplicity and all changed authority through exact catalog repairs.
func BootstrapNamespaceDumpable(d *catalog.Namespace) bool {
	if d.Address().ObjectID == ids.PGToastNamespaceOID {
		return !d.ACL.Explicit && len(d.ACL.Entries) == 0
	}
	if !d.ACL.Explicit {
		return false
	}
	publicRights := authorization.UsagePrivilege
	var publicUse, publicOptions, ownerUse, ownerOptions authorization.Privileges
	for _, entry := range d.ACL.Entries {
		if entry.Grantor != d.Owner {
			return false
		}
		if entry.Grantee.Public {
			if entry.Grantee.Role != (authorization.PrincipalRef{}) {
				return false
			}
			publicUse |= entry.Privileges
			publicOptions |= entry.GrantOptions
		} else {
			if entry.Grantee.Role != d.Owner {
				return false
			}
			ownerUse |= entry.Privileges
			ownerOptions |= entry.GrantOptions
		}
	}
	return publicUse == publicRights && publicOptions == 0 &&
		ownerUse == authorization.UsagePrivilege|authorization.CreatePrivilege && ownerOptions == 0
}
