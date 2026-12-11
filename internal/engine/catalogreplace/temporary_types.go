package catalogreplace

import (
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

// RetainTemporaryBuiltinTypes keeps, in the candidate next, the exact builtin
// type generations and array associations that retained temporary objects
// use: column types, the result types of their defaults, checks, policies,
// generations, index keys and predicates, view queries, literals and casts,
// and every column of an exact captured immutable catalog provider a temporary
// view reads, independently of dependency pinning. A retained builtin keeps
// its builtin generation peers (sqltype.BuiltinGenerationPeers) too, so bound
// operations that check linked descriptors by identity see one generation.
// Imported columns and values are reowned later, never temporary rows. It
// reports candidate changes and exact current generations retained (including
// already-identical candidate descriptors), for the importing type traversal.
// This candidate-only phase precedes CheckTemporaryDependencies so full policy
// runtime manifests can certify exact retained codec generations.
func RetainTemporaryBuiltinTypes(
	current catalog.Read,
	next *catalog.State,
	temporary map[ids.ObjectAddress]catalog.Descriptor,
) (bool, map[sqltype.ID]*sqltype.Descriptor) {
	typesChanged := false
	retained := make(map[sqltype.ID]*sqltype.Descriptor)
	var retainBuiltin func(*sqltype.Descriptor)
	retainBuiltin = func(typ *sqltype.Descriptor) {
		if typ == nil || typ.IsDomain() || typ.IsArray() && typ.Element().IsDomain() ||
			typ.IsInstalledScalar() || typ.IsArray() && typ.Element().IsInstalledScalar() ||
			retained[typ.ID()] != nil {
			return
		}
		address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(typ.ID())}
		source, ok := current.State().Type(address)
		if !ok || source.SQLType != typ {
			return
		}
		imported, ok := next.Type(address)
		if !ok {
			return
		}
		retained[typ.ID()] = typ
		if imported.SQLType != typ {
			copy := *imported
			copy.SQLType = typ
			next.SetDescriptor(address, &copy)
			typesChanged = true
		}
		if typ.IsArray() {
			retainBuiltin(typ.Element())
		}
		if typ.IsComposite() && (typ.IsBuiltin() || typ.Usage().CatalogNullUsage()) {
			for i := range typ.CompositeLen() {
				retainBuiltin(typ.CompositeMember(i).Usage.Type)
			}
		}
		if source.Array != 0 {
			if array, ok := current.State().Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(source.Array)}); ok {
				retainBuiltin(array.SQLType)
			}
		}
		for _, id := range sqltype.BuiltinGenerationPeers(typ.ID()) {
			if peer, ok := current.State().Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(id)}); ok {
				retainBuiltin(peer.SQLType)
			}
		}
	}
	for _, descriptor := range temporary {
		if statistics, ok := descriptor.(*catalog.Statistics); ok {
			for i := range statistics.Expressions.Len() {
				recipe := statistics.Expressions.At(i)
				retainBuiltin(recipe.Usage().Type)
				for _, node := range []expr.Expr{recipe.Definition(), recipe.Execution()} {
					analyze.WalkQueryArgumentExpression(node, func(node expr.Expr) { retainBuiltin(node.ResultUsage().Type) })
				}
				for j := range recipe.DependencyLen() {
					if provider, ok := current.Type(recipe.Dependency(j).Address); ok {
						retainBuiltin(provider.SQLType)
					}
				}
			}
			continue
		}
		if relation, ok := descriptor.(*catalog.Relation); ok {
			for _, column := range relation.Columns {
				retainBuiltin(column.Usage.Type)
			}
			retainExpression := func(node expr.Expr) {
				plan.WalkExpression(node, func(node expr.Expr) { retainBuiltin(node.ResultUsage().Type) })
			}
			for _, definition := range relation.ColumnMeta.Defaults {
				retainExpression(definition.Expression)
			}
			for _, definition := range relation.Constraints.Check {
				retainExpression(definition.Expression)
			}
			for _, policy := range relation.Security.Policies {
				for _, condition := range []*stored.Policy{stored.PolicyOf(policy.Using), stored.PolicyOf(policy.Check)} {
					if condition != nil {
						analyze.WalkQueryArgumentExpression(condition.Expression(), func(node expr.Expr) { retainBuiltin(node.ResultUsage().Type) })
					}
				}
			}
			for _, definition := range relation.ColumnMeta.Generations {
				retainExpression(definition.Expression)
				retainExpression(definition.Planned)
			}
			if index := relation.SQLIndex; index != nil {
				for _, key := range index.Keys {
					// hstore's search strategies take text and text[] even when
					// neither is the concrete type of a retained TEMP column.
					_, texts := key.Class.HstoreGinTypes()
					retainBuiltin(texts)
					if key.Derived != nil {
						retainExpression(key.Derived.Definition)
						retainExpression(key.Derived.Execution)
					}
				}
				if predicate := index.Predicate; predicate != nil {
					retainExpression(predicate.Definition)
					retainExpression(predicate.Execution)
				}
			}
			if definition := stored.ViewOf(relation); definition != nil {
				var retainQuery func(plan.Node)
				retainQuery = func(node plan.Node) {
					if node == nil {
						return
					}
					for _, column := range node.Schema() {
						retainBuiltin(column.Usage.Type)
					}
					plan.QueryExpressions(node, func(expression expr.Expr) {
						plan.WalkExpression(expression, func(expression expr.Expr) {
							retainBuiltin(expression.ResultUsage().Type)
							if child, ok := expression.(plan.SubqueryExpr); ok {
								retainQuery(child.QueryPlan.Root)
							}
						})
					})
					left, right := plan.QueryInputs(node)
					retainQuery(left)
					retainQuery(right)
				}
				retainQuery(definition.Query().Root)
				for _, literal := range definition.Literals() {
					retainBuiltin(literal.ResultUsage().Type)
				}
				for _, usage := range definition.CastUsages() {
					retainBuiltin(usage.Type)
				}
				for ref, captured := range definition.References() {
					address := ref.Address
					address.SubID = 0
					switch provider := current.State().Get(address).(type) {
					case *catalog.Type:
						retainBuiltin(provider.SQLType)
					case *catalog.Relation:
						if ref.Address.SubID != 0 || provider != captured || provider.RelationKind != catalog.CatalogRelation {
							continue
						}
						// The exact immutable catalog provider includes unused columns.
						// Retain their generations too, so imported scalar retagging
						// cannot clone the certified provider on a later replacement.
						for _, column := range provider.Columns {
							retainBuiltin(column.Usage.Type)
						}
					}
				}
			}
		}
	}
	return typesChanged, retained
}

// TemporaryHstoreType identifies the two exact codec generations retained
// for live TEMP hstore GIN. Source is the private replay's original carrier,
// which must still be recognized by the ordinary scalar import traversal.
type TemporaryHstoreType struct {
	source, live                   *sqltype.Descriptor
	sourceAddr, liveAddr           ids.ObjectAddress
	sourceArrayAddr, liveArrayAddr ids.ObjectAddress
	namespace                      ids.ObjectAddress
}

func CheckTemporaryHstoreType(current catalog.Read, next *catalog.State, temporary map[ids.ObjectAddress]catalog.Descriptor) (TemporaryHstoreType, error) {
	invalid := func() (TemporaryHstoreType, error) {
		return TemporaryHstoreType{}, fmt.Errorf("stuntgres: catalog replacement changed live temporary hstore GIN type authority")
	}
	candidate := current.WithState(next)
	var result TemporaryHstoreType
	for _, descriptor := range temporary {
		index, ok := descriptor.(*catalog.Relation)
		if !ok || index.SQLIndex == nil || index.SQLIndex.Method != catalog.GinMethod {
			continue
		}
		for _, key := range index.SQLIndex.Keys {
			live, _ := key.Class.HstoreGinTypes()
			if live == nil || live == result.live {
				continue
			}
			liveAddr := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(live.ID())}
			old, ok := current.Type(liveAddr)
			if !ok || old.SQLType != live || old.Array == 0 || result.live != nil {
				return invalid()
			}
			liveArrayAddr := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(old.Array)}
			oldArray, ok := current.Type(liveArrayAddr)
			if !ok || !oldArray.SQLType.IsArray() || oldArray.SQLType.Element() != live {
				return invalid()
			}
			prior, ok := catalog.OriginInstallation(old)
			if !ok || prior.Implementation != extension.StockHstore || old.Origin.Declaration != extension.HstoreTypeSlot {
				return invalid()
			}
			sourceAddr := liveAddr
			if oldExt, ok := current.Extension(prior.Cohort); ok {
				extAddr, found := candidate.LookupName(catalog.DescriptorNameKey(oldExt))
				if !found {
					return invalid()
				}
				sourceExt, ok := candidate.Extension(extAddr)
				if !ok || !sourceExt.Installation.Valid() ||
					sourceExt.Installation.Implementation != prior.Implementation ||
					sourceExt.Installation.Provider != prior.Provider ||
					sourceExt.Installation.Version != prior.Version ||
					len(sourceExt.Installation.Members) != len(prior.Members) {
					return invalid()
				}
				sourceAddr = sourceExt.Installation.Members[extension.HstoreTypeSlot]
			}
			source, ok := candidate.Type(sourceAddr)
			if !ok || !source.SQLType.IsHstore() || source.Array == 0 ||
				source.SQLType.Name() != live.Name() || source.SQLType.SQLName() != live.SQLName() {
				return invalid()
			}
			sourceArrayAddr := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(source.Array)}
			sourceArray, ok := candidate.Type(sourceArrayAddr)
			if !ok || !sourceArray.SQLType.IsArray() || sourceArray.SQLType.Element() != source.SQLType {
				return invalid()
			}
			imported, ok := catalog.OriginInstallation(source)
			if !ok || imported.Implementation != prior.Implementation || imported.Provider != prior.Provider ||
				imported.Version != prior.Version || source.Origin.Declaration != old.Origin.Declaration {
				return invalid()
			}
			for _, check := range [...]struct {
				view catalog.Read
				typ  *catalog.Type
			}{{current, old}, {candidate, source}} {
				if _, _, installed, err := catalog.InstalledTypeIO(check.view, check.typ); err != nil {
					return TemporaryHstoreType{}, err
				} else if !installed {
					return invalid()
				}
			}
			result = TemporaryHstoreType{
				source:          source.SQLType,
				live:            live,
				sourceAddr:      sourceAddr,
				liveAddr:        liveAddr,
				sourceArrayAddr: sourceArrayAddr,
				liveArrayAddr:   liveArrayAddr,
				namespace:       source.Namespace(),
			}
		}
	}
	return result, nil
}

// AnchorIdentities keeps the imported hstore base and array OIDs at the exact
// destination addresses already referenced by live TEMP columns and GIN roots.
func (t TemporaryHstoreType) AnchorIdentities(fixed map[ids.ObjectAddress]ids.ObjectAddress) map[ids.ObjectAddress]ids.ObjectAddress {
	if t.live == nil {
		return fixed
	}
	if fixed == nil {
		fixed = make(map[ids.ObjectAddress]ids.ObjectAddress, 2)
	}
	fixed[t.sourceAddr] = t.liveAddr
	fixed[t.sourceArrayAddr] = t.liveArrayAddr
	return fixed
}

// RetainImportedGeneration runs after scalar import records its ordinary
// source/destination evidence, but before dependent arrays/domains and rows
// are reowned. The retained TEMP rows and roots already use the live carrier.
func (t TemporaryHstoreType) RetainImportedGeneration(next *catalog.State, mapping map[ids.ObjectAddress]ids.ObjectAddress, retained map[sqltype.ID]*sqltype.Descriptor) error {
	if t.live == nil {
		return nil
	}
	checkMap := func(source, target ids.ObjectAddress) bool {
		if mapped, ok := mapping[source]; ok {
			return mapped == target
		}
		return source == target
	}
	if !checkMap(t.sourceAddr, t.liveAddr) || !checkMap(t.sourceArrayAddr, t.liveArrayAddr) {
		return fmt.Errorf("stuntgres: catalog replacement remapped live temporary hstore GIN type authority")
	}
	if target, mapped := mapping[t.namespace]; mapped && target != t.namespace {
		return fmt.Errorf("stuntgres: catalog replacement remapped live temporary hstore GIN type authority")
	}
	d, ok := next.Type(t.sourceAddr)
	if !ok {
		return fmt.Errorf("stuntgres: catalog replacement lost live temporary hstore GIN type generation")
	}
	copy := *d
	copy.SQLType = t.live
	next.SetDescriptor(t.sourceAddr, &copy)
	if retained != nil {
		retained[t.live.ID()] = t.live
	}
	delete(next.ScalarImports(), t.live)
	if t.source != t.live {
		if next.ScalarImports() == nil {
			next.SetScalarImports(make(map[*sqltype.Descriptor]*sqltype.Descriptor))
		}
		next.SetScalarImport(t.source, t.live)
	}
	return nil
}
