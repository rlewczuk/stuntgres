package schemacmds

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Use the genuine catalog relation descriptor, not a synthetic lock identity.
func acquireCollationCatalog(s *core.StatementScope, base catalog.Read) error {
	if base.Domain() != s.Engine().Catalog.Domain || base.Epoch() != s.TxRef.Epoch() {
		return ids.ErrCatalogReplaced
	}
	key := ids.NameKey{
		ClassID:   ids.RelationClassID,
		Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID},
		Name:      "pg_collation",
	}
	relation, ok := base.Relation(base.NameAddress(key))
	if !ok || relation.RelationKind != catalog.CatalogRelation {
		return fmt.Errorf("stuntgres: missing collation catalog lock authority")
	}
	ref := s.Engine().Catalog.Domain.Ref(base.Epoch(), relation.Address())
	return s.AcquireCatalogResource(lock.Resource{ObjectRef: ref}, lock.ShareRowExclusive)
}

// definitionMutation says how admitDefinitionMutation treats a schema
// statement after its first staging.
type definitionMutation uint8

const (
	// definitionUnadmitted: the first stage is final; nothing is locked or
	// staged again.
	definitionUnadmitted definitionMutation = iota
	// definitionReplaced: the definitions the stage replaces or removes are
	// locked, and the statement is staged again when authority moved meanwhile.
	definitionReplaced
	// definitionAltered: as definitionReplaced, and the definitions the
	// statement resolved as its targets are locked and must keep their names.
	definitionAltered
)

// definitionMutationOf classifies stmt for admitDefinitionMutation. Every
// statement type that is admitted again is listed here once.
func definitionMutationOf(stmt parser.Statement) definitionMutation {
	switch s := stmt.(type) {
	case *parser.Subscription:
		if s.Action != "create" && s.Action != "drop" {
			return definitionAltered
		}
		return definitionReplaced
	case *parser.Publication:
		if s.Action != parser.PublicationActionCreate && s.Action != parser.PublicationActionDrop {
			return definitionAltered
		}
		return definitionReplaced
	case *parser.AlterLanguage,
		*parser.AlterParser,
		*parser.AlterTemplate,
		*parser.AlterStatisticsTarget,
		*parser.AlterStatisticsRename,
		*parser.AlterStatisticsSchema,
		*parser.AlterCollation,
		*parser.AlterConversion,
		*parser.AlterDictionary,
		*parser.AlterConfiguration,
		*parser.AlterEventTrigger:
		return definitionAltered
	case *parser.CreateLanguage, *parser.DropLanguage, *parser.CreateTransform, *parser.DropTransform, *parser.DropStatistics, *parser.DropParser,
		*parser.DropTemplate, *parser.DropConfiguration, *parser.DropDictionary, *parser.DropCollation, *parser.DropConversion, *parser.DropCast,
		*parser.DropRoutine, *parser.CreateFunction, *parser.DropEventTrigger:
		return definitionReplaced
	}
	return definitionUnadmitted
}

// Capture stages are effect-free catalog candidates. Hold their original object
// identities before dependency discovery, then construct at most one final stage
// from current authority. This is admission recapture, not a command retry.
func admitDefinitionMutation(
	s *core.StatementScope,
	stage *core.CatalogStage,
	stmt parser.Statement,
	input sqltype.InputEnvironment,
	noticeMark int,
) (*core.CatalogStage, error) {
	if stage == nil || stage.Owner != s.Engine() || stage.Base.Domain() != s.Engine().Catalog.Domain || stage.Base.Epoch() != s.TxRef.Epoch() {
		return stage, ids.ErrCatalogReplaced
	}
	mutation := definitionMutationOf(stmt)
	if mutation == definitionUnadmitted {
		return stage, nil
	}
	alter := mutation == definitionAltered
	var scratch [8]ids.ObjectAddress
	addresses := scratch[:0]
	var relations []ids.ObjectAddress
	if _, publication := stmt.(*parser.Publication); publication {
		for _, original := range stage.DomainBases {
			if _, relation := original.(*catalog.Relation); relation {
				relations = append(relations, original.Address())
			}
		}
		slices.SortFunc(relations, ids.CompareClassObject)
		relations = slices.Compact(relations)
	}
	if alter {
		for _, original := range stage.DomainBases {
			if core.DefinitionObjectClass(original.Address().ClassID) {
				addresses = append(addresses, original.Address())
			}
		}
	}
	for address, descriptor := range stage.Descriptors() {
		if core.DefinitionObjectClass(address.ClassID) && stage.Base.Get(address) != nil && descriptor != stage.Base.Get(address) {
			addresses = append(addresses, address)
		}
	}
	for address := range stage.Removals() {
		if core.DefinitionObjectClass(address.ClassID) {
			addresses = append(addresses, address)
		}
	}
	for _, address := range stage.DomainTargets {
		if core.DefinitionObjectClass(address.ClassID) {
			addresses = append(addresses, address)
		}
	}
	if len(addresses) == 0 && len(relations) == 0 {
		return stage, nil
	}
	slices.SortFunc(addresses, ids.CompareClassObject)
	addresses = slices.Compact(addresses)
	for _, address := range addresses {
		ref := s.Engine().Catalog.Domain.Ref(stage.Base.Epoch(), address)
		mode := lock.AccessExclusive
		if _, configuration := stmt.(*parser.AlterConfiguration); configuration &&
			(address.ClassID == ids.TSDictionaryClassID || address.ClassID == ids.TSParserClassID) {
			mode = lock.AccessShare
		}
		if err := s.AcquireCatalogResource(lock.Resource{ObjectRef: ref}, mode); err != nil {
			return stage, err
		}
	}
	// Publication membership takes the real table's ShareUpdateExclusive lock,
	// including CREATE and every expanded inheritance member. A cancellation
	// while waiting cannot publish the provisional mapping candidate.
	for _, address := range relations {
		ref := s.Engine().Catalog.Domain.Ref(stage.Base.Epoch(), address)
		if err := s.AcquireCatalogResource(lock.Resource{ObjectRef: ref}, lock.ShareUpdateExclusive); err != nil {
			return stage, err
		}
	}
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := schemaAuthorizationLocked(e, s.Op)
	if err != nil {
		return stage, err
	}
	if auth.Catalog.Domain() != stage.Base.Domain() || auth.Catalog.Epoch() != stage.Base.Epoch() {
		return stage, ids.ErrCatalogReplaced
	}
	if auth.Catalog.State() == stage.Base.State() &&
		auth.Revision == stage.Authorization.Revision &&
		auth.RoleRecord.Revision == stage.Authorization.RoleRevision {
		return stage, nil
	}
	if stage.RoutineSettingNormalized {
		// Reconstructing this stage would repeat external Normalize callbacks.
		// Keep their original exact admission, or reject the stale command.
		return stage, ids.ErrCatalogReplaced
	}
	for _, address := range addresses {
		original := stage.Base.Get(address)
		if original == nil {
			return stage, ids.ErrCatalogReplaced
		}
		key := catalog.DescriptorNameKey(original)
		if alter {
			if auth.Catalog.NameAddress(key) != address {
				return stage, ids.ErrCatalogReplaced
			}
			// Database-global definitions have no namespace predecessor.
			if key.Namespace != (ids.ObjectAddress{}) {
				namespace := stage.Base.Get(key.Namespace)
				if namespace == nil || auth.Catalog.NameAddress(catalog.DescriptorNameKey(namespace)) != key.Namespace {
					return stage, ids.ErrCatalogReplaced
				}
			}
		}
		if current := auth.Catalog.NameAddress(key); current != (ids.ObjectAddress{}) && current != address {
			return stage, ids.ErrCatalogReplaced
		}
	}
	for _, address := range relations {
		original := stage.Base.Get(address)
		if original == nil || auth.Catalog.NameAddress(catalog.DescriptorNameKey(original)) != address {
			return stage, ids.ErrCatalogReplaced
		}
	}
	// No notice from provisional construction is delivered twice. Notices from
	// earlier statements in a retained message remain owned by that message.
	s.Op.Notices = s.Op.Notices[:noticeMark]
	var current *core.CatalogStage
	if _, dictionary := stmt.(*parser.AlterDictionary); dictionary {
		// Dictionary initialization consumes shipped resources outside Mu even
		// when lock admission requires a fresh authority capture.
		e.Mu.Unlock()
		current, err = StageDictionaryDetached(e, s.Op, stmt)
		e.Mu.Lock()
	} else {
		current, err = stageSchemaLocked(e, s.Op, stmt, input, s.Output)
	}
	if err != nil {
		return stage, err
	}
	// Conditional multi-target drops cannot acquire a previously absent target
	// or a successor while another target's lock was pending.
	for _, address := range current.DomainTargets {
		if core.DefinitionObjectClass(address.ClassID) && !slices.Contains(stage.DomainTargets, address) {
			e.DiscardCatalogStage(current)
			return stage, ids.ErrCatalogReplaced
		}
	}
	// ALTER's resolved target is retained even for no-op actions. Replacements
	// and removals must all belong to the original admitted mutation set.
	for _, original := range current.DomainBases {
		if _, relation := original.(*catalog.Relation); relation {
			if _, publication := stmt.(*parser.Publication); publication && !slices.Contains(relations, original.Address()) {
				e.DiscardCatalogStage(current)
				return stage, ids.ErrCatalogReplaced
			}
		}
	}
	for _, original := range current.DomainBases {
		if alter && core.DefinitionObjectClass(original.Address().ClassID) && !slices.Contains(addresses, original.Address()) {
			e.DiscardCatalogStage(current)
			return stage, ids.ErrCatalogReplaced
		}
	}
	for address, descriptor := range current.Descriptors() {
		if core.DefinitionObjectClass(address.ClassID) && current.Base.Get(address) != nil &&
			descriptor != current.Base.Get(address) && !slices.Contains(addresses, address) {
			e.DiscardCatalogStage(current)
			return stage, ids.ErrCatalogReplaced
		}
	}
	for address := range current.Removals() {
		if core.DefinitionObjectClass(address.ClassID) && !slices.Contains(addresses, address) {
			e.DiscardCatalogStage(current)
			return stage, ids.ErrCatalogReplaced
		}
	}
	e.DiscardCatalogStage(stage)
	return current, nil
}
