package control

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
)

// dumpScript is a captured Dump made ready to emit: the ordered events and
// the statements each section and phase writes. buildDumpScript completes
// the capture's graph and its deferral decision; nothing reads the engine.
type dumpScript struct {
	*Capture

	eventTriggerReplay       []eventTriggerReplay
	subscriptionReplay       []subscriptionReplay
	publicationReplay        []publicationReplay
	largeObjectRecords       []largeObjectDump
	foreignDefaultStatements []foreignDefaultStatement
	tablespaceStatements     []string
	casts                    dumpCasts
	storedGroups             dumpStoredGroups
	seeds                    dumpSeeds
	types                    dumpTypes
	sequences                dumpSequences
	events                   dumpEvents
	installation             dumpInstallation
	providers                dumpProviders
	acls                     dumpACLs
	attributes               dumpAttributes
}

// dumpCasts is the cast and comparison replay state of a dump script.
type dumpCasts struct {
	rawFloat4            bool
	rawHelper            bool
	rawFinalDeferred     bool
	windows              map[castConsumer][]castReplay
	comparisonBindings   map[castConsumer]*dump.DefinitionBinding
	deferredDomainChecks map[ids.OID]map[string]bool
	lateForeign          map[ids.OID]bool
}

// dumpStoredGroups holds what package stored renders for a dump script: the
// policy, rule, row security and trigger groups and the foreign key mode
// records.
type dumpStoredGroups struct {
	policies        []dump.Group
	rules           []dump.Group
	security        []dump.Group
	triggers        []dump.Group
	foreignKeyModes []stored.ForeignKeyModeReplay
}

// dumpSeeds holds the collation, conversion and operator family statements of
// a dump script, including the seed statements, and the operator links.
type dumpSeeds struct {
	collationStatements  []dump.Statement
	conversionStatements []dump.Statement
	statements           []string
	conversionSeeds      []string
	familySeeds          []string
	familySeedFinal      map[ids.OID]dump.Statement
	conversionSchemas    []string
	operatorLinks        map[ids.OID]string
}

// dumpTypes is the type replay state of a dump script: domain descriptors, the
// installation type replay, and the epilogues and range creations it
// schedules.
type dumpTypes struct {
	domainNodes        map[ids.OID]*catalog.Type
	installationReplay *installationTypeReplay
	replayEpilogues    map[ids.OID]string
	rangeCreations     map[ids.OID]*rangeReplayCreation
}

// dumpSequences holds the sequence creation and completion statements of a
// dump script.
type dumpSequences struct {
	creation   []string
	completion []string
}

// dumpEvents is the ordered event graph of a dump script: the event order, the
// declaration of each event and the invalid partition replays.
type dumpEvents struct {
	invalidReplay map[ids.OID]partition.InvalidReplay
	order         []dump.Event
	declarations  map[ids.OID]dump.Statement
}

// dumpInstallation holds the extension installation replay of a dump script:
// statements, metadata and membership.
type dumpInstallation struct {
	extensionMetadata       map[ids.OID]string
	recreatedFamilies       map[ids.OID]bool
	statements              []string
	optionalDrops           []string
	membershipStatements    []string
	preservedSeedMembership map[ids.ObjectAddress]ids.ObjectAddress
	intarrayGINFamilies     map[*catalog.Installation]*catalog.OperatorFamily
	metadata                []string
}

// dumpProviders holds the provider replay of a dump script: provider,
// language, host routine and transform statements.
type dumpProviders struct {
	eventStatements          map[ids.OID][]string
	statements               []string
	languageReplayNames      map[ids.ObjectAddress]string
	languageStatements       []string
	hostProviderStatements   []string
	hostConverterDrops       []string
	hostHandlerDrops         []string
	hostAbsenceComment       string
	transformPromises        map[ids.OID]string
	transformFinalVolatility map[ids.OID]string
}

// dumpACLs holds the ACL statements of a dump script.
type dumpACLs struct {
	installation []string
	objects      []string
	initial      []string
	types        map[ids.OID][]string
}

// dumpAttributes is the attribute replay state of a dump script: attribute
// history, schedules and deferred column storage.
type dumpAttributes struct {
	history               *attributeHistory
	schedules             map[ids.ObjectAddress]*attributeSchedule
	deferredColumnStorage map[ids.ObjectAddress]bool
}

// buildDumpScript renders the captured groups and statements and orders
// the event graph.
func buildDumpScript(ctx context.Context, capture *Capture) (*dumpScript, error) {
	s := &dumpScript{Capture: capture}
	var err error
	slices.SortFunc(s.tablespaces, func(a, b *catalog.Tablespace) int {
		if a.Address().ObjectID < b.Address().ObjectID {
			return -1
		}
		if a.Address().ObjectID > b.Address().ObjectID {
			return 1
		}
		return 0
	})
	for _, tablespace := range s.tablespaces {
		for _, builtin := range catalog.BuiltinTablespaces {
			if builtin.OID == tablespace.Address().ObjectID {
				s.tablespaceStatements = append(
					s.tablespaceStatements,
					"ALTER TABLESPACE "+catalog.QuoteIdentifier(builtin.Name)+" RENAME TO "+catalog.QuoteIdentifier(tablespace.Name())+";\n",
				)
				break
			}
		}
	}
	if s.storedGroups.policies, err = stored.PolicyDumpGroups(ctx, s.originalCatalog, s.originalRoles); err != nil {
		return nil, err
	}
	if s.storedGroups.rules, err = stored.RuleDumpGroups(ctx, s.originalCatalog, s.originalRoles); err != nil {
		return nil, err
	}
	if s.storedGroups.triggers, err = stored.TriggerDumpGroups(ctx, s.originalCatalog, s.originalRoles); err != nil {
		return nil, err
	}
	if s.storedGroups.foreignKeyModes, err = stored.ForeignKeyModeRecords(ctx, s.originalCatalog); err != nil {
		return nil, err
	}
	if s.storedGroups.security, err = stored.RowSecurityDumpGroups(ctx, s.catalog, s.domainRoles); err != nil {
		return nil, err
	}
	if err := s.separateCastConsumers(); err != nil {
		return nil, err
	}
	if err := s.separateForeignCastConsumers(ctx); err != nil {
		return nil, err
	}
	if err := s.prepareIntarrayGINFamilies(); err != nil {
		return nil, err
	}
	if err := s.addDeclarationEdges(ctx); err != nil {
		return nil, err
	}
	if err := s.renderTypeStatements(ctx); err != nil {
		return nil, err
	}
	if err := s.prepareAttributeHistory(); err != nil {
		return nil, err
	}
	if err := s.prepareAttributeSchedules(ctx); err != nil {
		return nil, err
	}
	viewOrder, err := s.order(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.prepareProviderReplay(ctx); err != nil {
		return nil, err
	}
	if err := s.renderDeclarations(ctx, viewOrder); err != nil {
		return nil, err
	}
	s.sequences.creation, s.sequences.completion = sequence.DumpStatements(s.sequenceDumps)
	if s.largeObjectRecords, err = prepareLargeObjectDump(ctx, s.Capture); err != nil {
		return nil, err
	}
	if err := s.renderForeignDefaults(ctx); err != nil {
		return nil, err
	}
	if err = prepareObjectACLs(ctx, s); err != nil {
		return nil, err
	}
	if err := s.prepareEventTriggers(ctx); err != nil {
		return nil, err
	}
	if err := s.prepareSubscriptions(ctx); err != nil {
		return nil, err
	}
	if err := s.preparePublications(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Foreign defaults have no rows to evaluate before replay. Their final names
// and every referenced provider exist after the ordinary event/name phases.
// Render now so even a late default failure precedes the first output byte.
func (s *dumpScript) renderForeignDefaults(ctx context.Context) error {
	if len(s.foreignDefaults) == 0 {
		return nil
	}
	for _, event := range s.events.order {
		selected := s.foreignDefaults[event.OID]
		if event.Phase != dump.Declaration || len(selected) == 0 {
			continue
		}
		r := s.originalCatalog.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: event.OID})
		namespace := s.originalCatalog.Get(r.Namespace())
		qualified := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(r.Name())
		for i, column := range r.Columns {
			attribute := r.Attributes[i]
			if !selected[attribute] {
				continue
			}
			text, err := stored.DefaultSQL(ctx, s.originalCatalog, r.ColumnMeta.Defaults[attribute].Expression)
			if err != nil {
				return err
			}
			s.foreignDefaultStatements = append(s.foreignDefaultStatements, foreignDefaultStatement{
				Site: castConsumer{Event: dump.Event{OID: event.OID}, Attribute: attribute, ForeignDefault: true},
				SQL:  "ALTER FOREIGN TABLE " + qualified + " ALTER COLUMN " + catalog.QuoteIdentifier(column.Name) + " SET DEFAULT " + text + ";\n",
			})
		}
	}
	return nil
}

// addDeclarationEdges adds the domain, operator and SQL routine declarations
// to the graph and rewrites relation predecessors to their column sources.
func (s *dumpScript) addDeclarationEdges(ctx context.Context) error {
	s.types.domainNodes = make(map[ids.OID]*catalog.Type, len(s.domains))
	for _, method := range s.accessMethods {
		event := dump.Event{OID: method.Address().ObjectID}
		s.graph[event] = nil
		for _, dependency := range catalog.AccessMethodDependencies(method) {
			id, err := (Resolver{}).Predecessor(s.catalog, dependency.Address, method.Address())
			if err != nil {
				return err
			}
			if id != 0 {
				s.graph[event] = append(s.graph[event], dump.Event{OID: id})
			}
		}
	}
	for _, d := range s.domains {
		id := d.Address().ObjectID
		s.types.domainNodes[id] = d
		s.graph[dump.Event{OID: id}] = nil
		for _, dependency := range catalog.RangeDependencies(d) {
			predecessor, err := (Resolver{}).Predecessor(s.catalog, dependency, d.Address())
			if err != nil {
				return err
			}
			if predecessor != 0 {
				s.graph[dump.Event{OID: id}] = append(s.graph[dump.Event{OID: id}], dump.Event{OID: predecessor})
			}
		}
		if d.SQLType.IsDomain() {
			predecessor, err := Resolver{}.Predecessor(
				s.catalog,
				ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.SQLType.DomainBase().Type.ID())},
				d.Address(),
			)
			if err != nil {
				return err
			}
			if predecessor != 0 {
				s.graph[dump.Event{OID: id}] = []dump.Event{{OID: predecessor}}
			}
			if d.DomainDefault != nil {
				for _, dependency := range d.DomainDefault.Dependencies {
					predecessor, err := Resolver{}.Predecessor(s.catalog, dependency.Address, d.Address())
					if err != nil {
						return err
					}
					event, dependencyEvent := dump.Event{OID: id}, dump.Event{OID: predecessor}
					if predecessor != 0 && !slices.Contains(s.graph[event], dependencyEvent) {
						s.graph[event] = append(s.graph[event], dependencyEvent)
					}
				}
			}
			for _, check := range d.DomainChecks {
				if check.NotValid || s.casts.deferredDomainChecks[id][check.Name] {
					continue
				}
				for _, dependency := range check.Dependencies {
					predecessor, err := Resolver{}.Predecessor(s.catalog, dependency.Ref.Address, d.Address())
					if err != nil {
						return err
					}
					event := dump.Event{OID: id}
					dependencyEvent := dump.Event{OID: predecessor}
					if predecessor != 0 && !slices.Contains(s.graph[event], dependencyEvent) {
						s.graph[event] = append(s.graph[event], dependencyEvent)
					}
				}
			}
		}
		// Resolve genuine codec identities in the captured catalog, not the
		// presentation-only type generations used to render final names.
		var dependencyErr error
		if err := pgcatalog.VisitTypeProcedureDependencies(ctx, s.originalCatalog, s.originalCatalog.MustType(d.Address()), func(address ids.ObjectAddress) bool {
			predecessor, err := (Resolver{}).Predecessor(s.catalog, address, d.Address())
			if err != nil {
				dependencyErr = err
				return false
			}
			event, dependencyEvent := dump.Event{OID: id}, dump.Event{OID: predecessor}
			if predecessor != 0 && !slices.Contains(s.graph[event], dependencyEvent) {
				s.graph[event] = append(s.graph[event], dependencyEvent)
			}
			return true
		}); err != nil {
			return err
		}
		if dependencyErr != nil {
			return dependencyErr
		}
	}
	if err := index.OperatorFamilyDumpEvents(Resolver{}, s.catalog, s.operatorFamilies, s.graph); err != nil {
		return err
	}
	if err := routine.OperatorDumpDependencies(Resolver{}, s.catalog, s.operators, s.graph); err != nil {
		return err
	}
	// Reconstruct final links, not allocation history: asymmetric links remain
	// in CREATE, reciprocal defined links finish in endpoint-local ALTER events.
	routine.OperatorDumpEvents(s.catalog, s.operators, s.graph)
	if err := routine.RoutineDumpEvents(Resolver{}, s.catalog, s.ownedRoutines, s.graph); err != nil {
		return err
	}
	if err := s.castEvents(); err != nil {
		return err
	}
	if err := s.transformEvents(); err != nil {
		return err
	}
	for event, predecessors := range s.graph {
		id := event.OID
		relation, ok := s.catalog.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: id})
		if !ok {
			continue
		}
		columns, err := ColumnPredecessors(s.catalog, relation, dump.DeclarationIDs(predecessors))
		if err != nil {
			return err
		}
		if relation.TableMethod != 0 {
			method, ok := s.catalog.AccessMethod(relation.TableMethod)
			if !ok {
				return fmt.Errorf("stuntgres: missing table method declaration")
			}
			if !catalog.AccessMethodSeeded(method) {
				columns = append(columns, method.Address().ObjectID)
			}
		}
		s.graph[event] = dump.DeclarationEvents(columns)
		if inline, ok := s.inlinePredecessors[id]; ok {
			inline, err = ColumnPredecessors(s.catalog, relation, inline)
			if err != nil {
				return err
			}
			s.inlinePredecessors[id] = inline
		}
	}
	return nil
}

// renderTypeStatements renders the collation and conversion declarations and
// the seeded ones a changed catalog must recreate.
func (s *dumpScript) renderTypeStatements(ctx context.Context) error {
	var err error
	if s.seeds.collationStatements, err = typedef.CollationDumpStatements(ctx, s.catalog, s.domainRoles, s.collations); err != nil {
		return err
	}
	if s.seeds.statements, err = typedef.CollationSeedDumpStatements(ctx, s.catalog, s.domainRoles); err != nil {
		return err
	}
	if s.seeds.conversionStatements, s.seeds.conversionSchemas, err = typedef.ConversionDumpStatements(ctx, s.catalog, s.domainRoles, s.conversions); err != nil {
		return err
	}
	if s.seeds.conversionSeeds, err = typedef.ConversionSeedDumpStatements(ctx, s.catalog, s.domainRoles); err != nil {
		return err
	}
	s.seeds.familySeeds, s.seeds.familySeedFinal, err = index.OperatorFamilySeedDumpStatements(ctx, s.catalog, s.domainRoles, s.operatorFamilies)
	return err
}

// order sorts the declarations, decides default deferral, adds the later
// phases and sorts every event. It returns the declaration order.
func (s *dumpScript) order(ctx context.Context) ([]ids.OID, error) {
	if s.deferDefaults {
		for oid, predecessors := range s.inlinePredecessors {
			event := dump.Event{OID: oid}
			deferred := dump.DeclarationEvents(predecessors)
			for _, dependency := range s.graph[event] {
				if dependency.Phase == dump.TransformCompletion {
					deferred = append(deferred, dependency)
				}
			}
			s.graph[event] = deferred
		}
	}
	if err := s.orderExtensionTypes(ctx); err != nil {
		return nil, err
	}
	// Capture collision-remap provenance from the same immutable snapshot as
	// the graph, before any dump-private naming substitutions.
	var priorities map[ids.OID]ids.OID
	for address, priority := range s.originalCatalog.State().DumpPriorities() {
		if _, emitted := s.graph[dump.Event{OID: address.ObjectID}]; emitted {
			if priorities == nil {
				priorities = make(map[ids.OID]ids.OID)
			}
			priorities[address.ObjectID] = priority
		}
	}
	if err := table.PhysicalNotNullDumpDependencies(Resolver{}, s.originalCatalog, s.graph); err != nil {
		return nil, err
	}
	routine.NormalizeOperatorDumpPredecessors(s.catalog, s.graph)
	declarationOrder, err := dump.Order(ctx, s.graph, priorities)
	if err != nil && !s.deferDefaults && ctx.Err() == nil && len(s.inlinePredecessors) != 0 {
		for oid, predecessors := range s.inlinePredecessors {
			event := dump.Event{OID: oid}
			deferred := dump.DeclarationEvents(predecessors)
			for _, dependency := range s.graph[event] {
				if dependency.Phase == dump.TransformCompletion {
					deferred = append(deferred, dependency)
				}
			}
			s.graph[event] = deferred
		}
		if err := table.PhysicalNotNullDumpDependencies(Resolver{}, s.originalCatalog, s.graph); err != nil {
			return nil, err
		}
		routine.NormalizeOperatorDumpPredecessors(s.catalog, s.graph)
		declarationOrder, err = dump.Order(ctx, s.graph, priorities)
		s.deferDefaults = err == nil
	}
	if err != nil {
		return nil, err
	}
	for i := range s.tables {
		if err := s.tables[i].PrepareInheritedRecipes(s.originalCatalog); err != nil {
			return nil, err
		}
	}
	s.installAttributeScheduleGraph()
	declarationOrder, err = dump.Order(ctx, s.graph, priorities)
	if err != nil {
		return nil, err
	}
	viewOrder := dump.DeclarationIDs(declarationOrder)
	// Cast rows are ordered by their real consumers, not the generic early
	// declaration chain. A historical recipe used by a deferred DEFAULT or
	// NOT VALID CHECK must finish before its conflicting final row exists.
	phaseDeclarations := make([]dump.Event, 0, len(viewOrder))
	for _, oid := range viewOrder {
		if _, statistics := s.catalog.Statistics(ids.ObjectAddress{ClassID: ids.StatisticExtClassID, ObjectID: oid}); statistics {
			continue
		}
		if _, cast := s.catalog.Descriptor(ids.ObjectAddress{ClassID: ids.CastClassID, ObjectID: oid}); !cast {
			phaseDeclarations = append(phaseDeclarations, dump.Event{OID: oid})
		}
	}
	if err := partition.DumpEvents(
		ctx,
		Resolver{},
		s.originalCatalog,
		s.graph,
		phaseDeclarations,
		s.tables,
		s.indexIndices,
		s.constraintReplay,
		s.deferDefaults,
	); err != nil {
		return nil, err
	}
	s.addAttributeRetirementEvents()
	if err := s.addSeparatedCheckEvents(); err != nil {
		return nil, err
	}
	s.events.invalidReplay, err = partition.InvalidDumpEvents(Resolver{}, s.originalCatalog, s.graph, s.indexIndices, s.tables)
	if err != nil {
		return nil, err
	}
	if err := regobj.DomainInvalidDumpEvents(ctx, Resolver{}, s.catalog, s.graph, s.types.domainNodes); err != nil {
		return nil, err
	}
	if err := s.addSeparatedDomainCheckEvents(); err != nil {
		return nil, err
	}
	s.finishAttributeScheduleGraph()
	s.finishStatisticsGraph()
	// Deferral, inherited recipes and invalid-check phases are now final.
	// Attach windows to the events that actually emit each expression.
	if err := s.prepareCastWindows(); err != nil {
		return nil, err
	}
	if err := s.prepareComparisonBindings(ctx); err != nil {
		return nil, err
	}
	routine.NormalizeOperatorDumpPredecessors(s.catalog, s.graph)
	lateRows := partition.ForeignKeyReplayRows(s.originalCatalog, s.tables)
	if err := partition.CompleteEmptyInvalidDumpEvents(ctx, s.originalCatalog, s.graph, priorities, lateRows, s.indexIndices, s.events.invalidReplay); err != nil {
		return nil, err
	}
	if s.events.order, err = dump.OrderWithLateRows(ctx, s.graph, priorities, lateRows); err != nil {
		return nil, err
	}
	return viewOrder, nil
}

// renderDeclarations renders the domain, composite, SQL routine and operator
// declarations and the operators' deferred link statements.
func (s *dumpScript) renderDeclarations(ctx context.Context, viewOrder []ids.OID) error {
	var err error
	if err := s.renderOperatorFamilyDrops(); err != nil {
		return err
	}
	// Omit only checks with their own later real ALTER declaration. The
	// catalog and retained runtime domain metadata remain untouched.
	domains := make(map[ids.OID]*catalog.Type, len(s.types.domainNodes))
	for oid, domain := range s.types.domainNodes {
		domains[oid] = domain
		if len(s.casts.deferredDomainChecks[oid]) == 0 {
			continue
		}
		copy := *domain
		copy.DomainChecks = nil
		for _, check := range domain.DomainChecks {
			if !s.casts.deferredDomainChecks[oid][check.Name] {
				copy.DomainChecks = append(copy.DomainChecks, check)
			}
		}
		domains[oid] = &copy
	}
	// The real installation prefix and ordinary creators share one predicted
	// namespace state; never reseed generated arrays from idealized final roots.
	replay := s.types.installationReplay.names
	s.types.replayEpilogues = make(map[ids.OID]string)
	s.types.rangeCreations = make(map[ids.OID]*rangeReplayCreation)
	if s.events.declarations, err = typedef.MixedDumpStatements(
		ctx,
		Presenter{},
		s.catalog,
		s.domainRoles,
		viewOrder,
		domains,
		s.composites,
		replay,
		s.beforeTypeCreate,
		s.ordinaryTypeArrayReplay,
	); err != nil {
		return err
	}
	for oid, statement := range s.foreignDeclarations {
		if _, foreign := s.foreignTables[oid]; foreign {
			statement.SQL, err = s.foreignTableDeclaration(ctx, oid)
			if err != nil {
				return err
			}
		}
		s.events.declarations[oid] = statement
	}
	for oid, statement := range s.seeds.familySeedFinal {
		statement.Owner = s.bootstrapOwner()
		s.events.declarations[oid] = statement
	}
	for _, template := range s.templates {
		declaration, err := extension.TemplateDumpStatement(s.catalog, template)
		if err != nil {
			return err
		}
		s.events.declarations[template.Address().ObjectID] = declaration
	}
	for _, dictionary := range s.dictionaries {
		declaration, err := extension.DictionaryDumpStatement(s.catalog, s.domainRoles, dictionary)
		if err != nil {
			return err
		}
		s.events.declarations[dictionary.Address().ObjectID] = declaration
	}
	for _, statistics := range s.statistics {
		declaration, err := statisticsDumpStatement(s.catalog, s.domainRoles, statistics)
		if err != nil {
			return err
		}
		s.events.declarations[statistics.Address().ObjectID] = declaration
	}
	for _, parser := range s.parsers {
		declaration, err := parserDumpStatement(s.catalog, parser)
		if err != nil {
			return err
		}
		declaration.Owner = s.bootstrapOwner()
		s.events.declarations[parser.Address().ObjectID] = declaration
	}
	for _, config := range s.configurations {
		declaration, err := configurationDumpStatement(s.catalog, s.domainRoles, config)
		if err != nil {
			return err
		}
		s.events.declarations[config.Address().ObjectID] = declaration
	}
	for _, pair := range s.transforms {
		declaration, err := routine.TransformDumpStatement(s.catalog, pair, pair.Runtime != nil)
		if err != nil {
			return err
		}
		declaration.Owner = s.bootstrapOwner()
		s.events.declarations[pair.Address().ObjectID] = declaration
	}
	for _, d := range s.ownedRoutines {
		declaration, err := routine.RoutineDumpStatement(Presenter{}, s.catalog, s.domainRoles, d)
		if err != nil {
			return err
		}
		s.events.declarations[d.Address().ObjectID] = declaration
	}
	for _, method := range s.accessMethods {
		text, err := index.AccessMethodSQL(s.catalog, method)
		if err != nil {
			return err
		}
		s.events.declarations[method.Address().ObjectID] = dump.Statement{Owner: s.bootstrapOwner(), SQL: text + "\n"}
	}
	if err := s.castDeclarations(); err != nil {
		return err
	}
	if err := index.OperatorFamilyDumpStatements(ctx, Presenter{}, s.catalog, s.domainRoles, s.operatorFamilies, s.events.declarations); err != nil {
		return err
	}
	for _, family := range s.operatorFamilies {
		oid := family.Address().ObjectID
		if declaration, ok := s.events.declarations[oid]; ok {
			declaration.Owner = s.bootstrapOwner()
			s.events.declarations[oid] = declaration
		}
	}
	for oid := range s.installation.recreatedFamilies {
		// Keep the graph event so ordinary consumers can still depend on it.
		s.events.declarations[oid] = dump.Statement{Owner: s.bootstrapOwner()}
	}
	s.seeds.operatorLinks, err = routine.OperatorDumpStatements(ctx, Presenter{}, s.catalog, s.domainRoles, s.operators, s.events.declarations)
	for _, operator := range s.operators {
		oid := operator.Address().ObjectID
		if declaration, ok := s.events.declarations[oid]; ok {
			declaration.Owner = s.bootstrapOwner()
			s.events.declarations[oid] = declaration
		}
	}
	return err
}
