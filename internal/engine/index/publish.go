package index

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

// Return a detached descriptor when a dependent attribute TYPE or schema/owner
// changes. TYPE reconstructs the whole definition using OLD type defaults,
// matching PostgreSQL's captured pg_get_indexdef rather than original spelling.
func EvolveIndex(view catalog.Read, index, oldParent, parent *catalog.Relation, transformations []ColumnTransformation) (*catalog.Relation, error) {
	return evolveIndexRevision(view, index, oldParent, parent, transformations, false)
}

func evolveIndexRevision(
	view catalog.Read,
	index, oldParent, parent *catalog.Relation,
	transformations []ColumnTransformation,
	terminal bool,
) (*catalog.Relation, error) {
	if parent == nil {
		return nil, nil
	}
	if index.SQLIndex.Constraint != nil && !BackingConstraintPresent(parent, index) {
		return nil, nil
	}
	definition := index.SQLIndex
	reconstruct := false
	dependentAttribute := func(attribute int32) bool {
		if !parent.HasAttribute(attribute) {
			return false
		}
		for _, transformation := range transformations {
			if transformation.Attribute == attribute {
				reconstruct = true
				break
			}
		}
		return true
	}
	for i, key := range index.SQLIndex.Keys {
		if key.Derived == nil {
			if !dependentAttribute(key.Attribute) {
				return nil, nil
			}
			continue
		}
		var slots map[int32]int
		for _, dependency := range key.Derived.Dependencies {
			a := dependency.Address
			if a.ClassID == parent.Address().ClassID && a.ObjectID == parent.Address().ObjectID && a.SubID != 0 {
				if !dependentAttribute(a.SubID) {
					return nil, nil
				}
				if !slices.Equal(key.Derived.Attributes, parent.Attributes) && slots == nil {
					slots = make(map[int32]int, len(parent.Attributes))
					for slot, id := range parent.Attributes {
						slots[id] = slot
					}
				}
			}
		}
		if slots == nil {
			continue
		}
		remap := func(ref ids.ObjectRef) ids.ObjectRef { return ref }
		node, err := stored.RemapExpression(key.Derived.Definition, remap, slots)
		if err != nil {
			return nil, err
		}
		execution, err := stored.RemapExpression(key.Derived.Execution, remap, slots)
		if err != nil {
			return nil, err
		}
		if definition == index.SQLIndex {
			copy := *definition
			copy.Keys = append([]catalog.IndexKey(nil), copy.Keys...)
			definition = &copy
		}
		derived := *key.Derived
		derived.Definition, derived.Execution = node, execution
		derived.Attributes = parent.Attributes
		definition.Keys[i].Derived = &derived
	}
	if predicate := definition.Predicate; predicate != nil {
		for _, dependency := range predicate.Dependencies {
			a := dependency.Address
			if a.ClassID == parent.Address().ClassID && a.ObjectID == parent.Address().ObjectID && a.SubID != 0 && !dependentAttribute(a.SubID) {
				return nil, nil
			}
		}
		if !slices.Equal(predicate.Attributes, parent.Attributes) {
			slots := make(map[int32]int, len(parent.Attributes))
			for slot, id := range parent.Attributes {
				slots[id] = slot
			}
			remap := func(ref ids.ObjectRef) ids.ObjectRef { return ref }
			node, err := stored.RemapExpression(predicate.Definition, remap, slots)
			if err != nil {
				return nil, err
			}
			execution, err := stored.RemapExpression(predicate.Execution, remap, slots)
			if err != nil {
				return nil, err
			}
			if definition == index.SQLIndex {
				copy := *definition
				copy.Keys = append([]catalog.IndexKey(nil), copy.Keys...)
				definition = &copy
			}
			copy := *predicate
			copy.Definition, copy.Execution, copy.Attributes = node, execution, parent.Attributes
			definition.Predicate = &copy
		}
	}
	for _, attribute := range definition.Include {
		if !dependentAttribute(attribute) {
			return nil, nil
		}
	}
	if reconstruct {
		if definition == index.SQLIndex {
			next := *definition
			next.Keys = append([]catalog.IndexKey(nil), definition.Keys...)
			definition = &next
		}
		definition.Ready, definition.Valid, definition.Live = true, true, true
		for i, key := range definition.Keys {
			var oldUsage, newUsage sqltype.Usage
			if key.Derived != nil {
				oldUsage, newUsage = key.Derived.Definition.ResultUsage(), key.Derived.Execution.ResultUsage()
			} else {
				oldUsage = oldParent.Columns[slices.Index(oldParent.Attributes, key.Attribute)].Usage
				newUsage = parent.Columns[slices.Index(parent.Attributes, key.Attribute)].Usage
			}
			reconstructed, err := ReconstructIndexKey(view, key, oldUsage, newUsage, definition.MethodIdentity())
			if err != nil {
				return nil, err
			}
			definition.Keys[i] = reconstructed
		}
	}
	// The TYPE expression queue can also enter here with the keys already
	// rebound. Enroll from the final classes, independent of loose support.
	if definition.Method == catalog.GistMethod {
		checked := slices.ContainsFunc(definition.Keys, func(key catalog.IndexKey) bool {
			return extension.IntarrayGiSTClassKind(view, key.Class) != 0
		})
		if checked != definition.CheckedGiSTLeaf {
			if definition == index.SQLIndex {
				next := *definition
				definition = &next
			}
			definition.CheckedGiSTLeaf = checked
		}
	}
	if err := bindIndexProvider(view, parent, definition); err != nil {
		return nil, err
	}
	changed := definition != index.SQLIndex || index.Namespace() != parent.Namespace() || index.Owner != parent.Owner
	for i, key := range definition.Keys {
		usage, err := KeyUsage(parent, key)
		if err != nil {
			return nil, err
		}
		changed = changed || index.Columns[i].Usage != usage
	}
	if !changed {
		return index, nil
	}
	clone := *index
	clone.ObjectNamespace, clone.Owner = parent.Namespace(), parent.Owner
	clone.SQLIndex = definition
	clone.Columns = append([]catalog.Column(nil), index.Columns...)
	for i, key := range definition.Keys {
		usage, err := KeyUsage(parent, key)
		if err != nil {
			return nil, err
		}
		clone.Columns[i].Usage = usage
	}
	for i, attribute := range definition.Include {
		slot := slices.Index(parent.Attributes, attribute)
		clone.Columns[len(definition.Keys)+i].Usage = parent.Columns[slot].Usage
	}
	if reconstruct {
		clone.ColumnMeta.Storage = nil
		if err := CopyColumnStorage(view, parent, &clone); err != nil {
			return nil, err
		}
	}
	clone.ObjectRevision++
	if clone.Revision() == 0 {
		if !terminal {
			return nil, fmt.Errorf("stuntgres: index revision exhausted")
		}
		clone.ObjectRevision = index.Revision()
	}
	return &clone, nil
}

// EvolutionReader is what selecting an index for evolution reads: the
// staged replacement and removal of a descriptor. *CatalogStage and
// *dropProvider implement it.
type EvolutionReader interface {
	Removed(ids.ObjectAddress) bool
	Replacement(ids.ObjectAddress) catalog.Descriptor
}

// EvolutionTarget is what evolving an index reads and writes in a drop
// or layout pass. *dropProvider implements it.
type EvolutionTarget interface {
	EvolutionReader
	InputDescriptors() iter.Seq2[ids.ObjectAddress, catalog.Descriptor]
	EvolutionBase() catalog.Read
	IndexLayout(ids.ObjectAddress) (LayoutLineage, bool)
	RecordIndexLayout(ids.ObjectAddress, LayoutLineage)
	TerminalCleanup() bool
	RemoveIndex(ids.ObjectAddress) error
	Replace(catalog.Descriptor) error
}

// EvolutionInput selects an index whose parent a pass replaced or
// removed, and returns the index, its new parent (nil when removed), and
// whether the index itself is staged. The selector is shared and read-only.
func EvolutionInput(provider EvolutionReader, address ids.ObjectAddress, descriptor catalog.Descriptor) (*catalog.Relation, *catalog.Relation, bool, bool) {
	index, ok := descriptor.(*catalog.Relation)
	if !ok || index.SQLIndex == nil || provider.Removed(address) {
		return nil, nil, false, false
	}
	candidate := provider.Replacement(address)
	staged := candidate != nil
	if staged {
		replacement, ok := candidate.(*catalog.Relation)
		if !ok || replacement.SQLIndex == nil {
			return nil, nil, false, false
		}
		index = replacement
	}
	var parent catalog.Descriptor
	if provider.Removed(index.SQLIndex.Parent) {
		parent = nil
	} else if replacement := provider.Replacement(index.SQLIndex.Parent); replacement != nil {
		parent = replacement
	} else {
		return nil, nil, false, false
	}
	relation, _ := parent.(*catalog.Relation)
	return index, relation, staged, true
}

// Prepared and ordinary adapters share the exact evolution/application worker.
func EvolveIndexes(provider EvolutionTarget, typeParent ids.ObjectAddress, transformations []ColumnTransformation) error {
	for address, descriptor := range provider.InputDescriptors() {
		index, parent, staged, affected := EvolutionInput(provider, address, descriptor)
		if !affected {
			continue
		}
		if err := ApplyIndexEvolution(provider, provider.EvolutionBase(), address, index, parent, staged, typeParent, transformations); err != nil {
			return err
		}
	}
	return nil
}

// ApplyIndexEvolution evolves one selected index: it replaces or removes the
// index and records a slot-only layout lineage.
func ApplyIndexEvolution(
	provider EvolutionTarget,
	bindingView catalog.Read,
	address ids.ObjectAddress,
	index, parent *catalog.Relation,
	staged bool,
	typeParent ids.ObjectAddress,
	transformations []ColumnTransformation,
) error {
	oldParent := provider.EvolutionBase().MustRelation(index.SQLIndex.Parent)
	prior, chained := provider.IndexLayout(address)
	chained = chained && prior.Target == index
	if chained {
		oldParent = prior.TargetParent
	}
	var dependentTypes []ColumnTransformation
	// Layout passes evolve the current candidate without lifecycle repair.
	// Actual TYPE dependencies retain their captured reconstruction semantics.
	if index.SQLIndex.Parent == typeParent && (!staged || UniqueIndexTypeAffected(index.SQLIndex, transformations)) {
		dependentTypes = transformations
	}
	next, err := evolveIndexRevision(bindingView, index, oldParent, parent, dependentTypes, provider.TerminalCleanup())
	if err != nil {
		return err
	}
	if next == nil {
		if err := provider.RemoveIndex(address); err != nil {
			return err
		}
	} else if next != index {
		if err := provider.Replace(next); err != nil {
			return err
		}
	}
	if next != nil && next.SQLIndex.Ready && next.SQLIndex.Live && len(dependentTypes) == 0 && layoutInputsUnchanged(index, oldParent, parent) {
		source, ok := provider.EvolutionBase().Relation(address)
		if chained {
			source, ok = index, true
		}
		if ok && SameIndexKeySemantics(source, index) {
			if chained && next == prior.Target && parent == prior.TargetParent {
				return nil
			}
			lineage := LayoutLineage{Source: source, Target: next, SourceParent: oldParent, TargetParent: parent}
			if chained {
				lineage.Previous = &prior
			}
			provider.RecordIndexLayout(address, lineage)
		}
	}
	return nil
}

// Captured heads are immutable; the copied scalar generation/end-root tuple
// fences every build against row publication, even when catalog is unchanged.
func CaptureIndexStores(relations map[ids.ObjectAddress]*storage.Relation, snapshot *catalog.State) map[ids.ObjectAddress]*storage.Relation {
	var captured map[ids.ObjectAddress]*storage.Relation
	for _, index := range snapshot.Indexes() {
		if index.SQLIndex == nil {
			continue
		}
		if parent, ok := snapshot.Relation(index.SQLIndex.Parent); ok && parent.Partition != nil {
			continue
		}
		if captured == nil {
			captured = make(map[ids.ObjectAddress]*storage.Relation)
		}
		a := index.SQLIndex.Parent
		if captured[a] != nil {
			continue
		}
		if store := relations[a]; store != nil {
			copy := *store
			copy.IndexSource = store
			captured[a] = &copy
		}
	}
	return captured
}

func StoresUnchanged(
	relations, captured map[ids.ObjectAddress]*storage.Relation,
	current, next *catalog.State,
	prepared, previous map[ids.ObjectAddress]*storage.IndexRoot,
) bool {
	if len(prepared) == 0 && len(captured) == 0 {
		return true
	}
	for address, index := range next.Indexes() {
		if index.SQLIndex == nil || prepared != nil && prepared[address] == previous[address] {
			continue
		}
		a := index.SQLIndex.Parent
		if parent, ok := next.Relation(a); ok && parent.Partition != nil {
			continue
		}
		live, old := relations[a], captured[a]
		if current.Get(a) == nil {
			if live != nil || old != nil {
				return false
			}
			continue
		}
		if live == nil || old == nil || live.Generation != old.Generation || live.Ends != old.Ends || len(live.Versions) != len(old.Versions) {
			return false
		}
	}
	return true
}

// IndexPublishRequest selects the index roots of Next to build and validate
// against Publications and Current.
type IndexPublishRequest struct {
	Evaluation     *exec.Context
	Current, Next  *catalog.State
	View           catalog.Read
	Relations      map[ids.ObjectAddress]*storage.Relation
	Roots          map[ids.ObjectAddress]*storage.IndexRoot
	RebuildParents map[ids.ObjectAddress]bool
	RebuildIndexes map[ids.ObjectAddress]*catalog.Relation
	Publications   []RowPublish
	Materialize    bool
	Output         sqltype.OutputEnvironment
	Disclosure     access.View
	Env            DisclosureEnv
	RuntimeOwners  map[ids.ObjectAddress]authorization.PrincipalRef
	Candidates     map[ids.ObjectAddress]RootCandidate
	Progress       ProgressBinding
}

// PrepareIndexPublish builds and validates the index roots of next
// against the row publications. view reads next. Duplicate keys are reported
// to disclosure, a view of env recaptured over view; a nil env is trusted
// publication, which has no SQL principal. Runtime owners replace the current
// user of their tables' indexes.
func PrepareIndexPublish(req IndexPublishRequest) (map[ids.ObjectAddress]*storage.IndexRoot, error) {
	evaluation, view, err := prepareIndexPublishEvaluation(req)
	if err != nil {
		return nil, err
	}
	publications, err := preserveIndexPublishRoutineOutputs(req)
	if err != nil {
		return nil, err
	}
	in := &indexPublishInputs{
		ctx:            evaluation.Context,
		current:        req.Current,
		next:           req.Next,
		view:           view,
		relations:      req.Relations,
		roots:          req.Roots,
		rebuildParents: req.RebuildParents,
		rebuildIndexes: req.RebuildIndexes,
		publications:   publications,
		materialize:    req.Materialize,
		output:         req.Output,
		disclosure:     req.Disclosure,
		env:            req.Env,
		runtimeOwners:  req.RuntimeOwners,
		candidates:     req.Candidates,
		evaluation:     evaluation,
		progress:       req.Progress,
	}
	for a, index := range req.Next.Indexes() {
		if index.SQLIndex == nil {
			continue
		}
		plan, skip, err := planIndexPublish(in, a, index)
		if err != nil {
			return nil, err
		}
		if skip {
			continue
		}
		if plan.rebuild {
			err = buildIndexRootAsOwner(in, a, index, plan)
		} else {
			// Merging the caller's own written rows is part of their command.
			err = buildIndexRoot(in, a, index, plan)
		}
		if err != nil {
			return nil, err
		}
	}
	return in.result, nil
}

// buildIndexRootAsOwner reports duplicate keys to the owner too.
func buildIndexRootAsOwner(in *indexPublishInputs, a ids.ObjectAddress, index *catalog.Relation, plan indexPublishPlan) error {
	return asMaintenanceOwner(in.evaluation, plan.parent, func(local *exec.Context) error {
		if local == in.evaluation {
			return buildIndexRoot(in, a, index, plan)
		}
		owned := *in
		owned.evaluation = local
		if in.env != nil {
			env, ok := local.RoutineAuthority.(DisclosureEnv)
			if !ok {
				return fmt.Errorf("stuntgres: owner environment has no disclosure authority")
			}
			owned.env = env
			plan.indexView.State.CurrentUser = plan.parent.Owner
			if index.SQLIndex.HasRuntimeDomainConversion() {
				var err error
				if local.Input.TypeDiagnosticName, err = env.TypeDiagnosticNames(plan.indexView); err != nil {
					return err
				}
			}
		}
		// The result map is shared with in: planning allocated it.
		return buildIndexRoot(&owned, a, index, plan)
	})
}

// indexPublishInputs holds the resolved shared values of one publication.
type indexPublishInputs struct {
	ctx            context.Context
	current, next  *catalog.State
	view           catalog.Read
	relations      map[ids.ObjectAddress]*storage.Relation
	roots          map[ids.ObjectAddress]*storage.IndexRoot
	rebuildParents map[ids.ObjectAddress]bool
	rebuildIndexes map[ids.ObjectAddress]*catalog.Relation
	publications   []RowPublish
	materialize    bool
	output         sqltype.OutputEnvironment
	disclosure     access.View
	env            DisclosureEnv
	runtimeOwners  map[ids.ObjectAddress]authorization.PrincipalRef
	candidates     map[ids.ObjectAddress]RootCandidate
	evaluation     *exec.Context
	progress       ProgressBinding
	result         map[ids.ObjectAddress]*storage.IndexRoot
}

// indexPublishPlan is the result of deciding how one index is published.
type indexPublishPlan struct {
	parent    *catalog.Relation
	old       *catalog.Relation
	indexView access.View
	root      *storage.IndexRoot
	entries   []storage.IndexEntry
	produced  bool
	rebuild   bool
	runtime   bool
	physical  catalog.IndexMethod
}

func prepareIndexPublishEvaluation(req IndexPublishRequest) (*exec.Context, catalog.Read, error) {
	evaluation := req.Evaluation
	evaluation.Catalog, evaluation.Output = req.View, req.Output
	if req.Env == nil && req.View.CatalogOwner() != nil && req.View.CatalogOwner().Sepgsql != nil {
		// Nil env is the existing trusted, no-SQL-principal publication
		// origin, not a way for a client to evade its real factory owner.
		if evaluation.LiveHost() != nil ||
			evaluation.ClosedEvaluation != nil ||
			evaluation.Query != nil ||
			evaluation.RoutineInitialization.Active() ||
			evaluation.RoutineAuthority != nil && evaluation.RoutineAuthority.AdmissionAccess().Sepgsql.Policy != nil {
			return nil, catalog.Read{}, fmt.Errorf("stuntgres: client borrowed internal index publication")
		}
		local, err := exec.InternalIndexPublishEvaluation(evaluation, req.View)
		if err != nil {
			return nil, catalog.Read{}, err
		}
		evaluation = &local
	}
	if req.Env != nil {
		local := *evaluation
		local.RoutineAuthority = req.Env
		evaluation = &local
	}
	return evaluation, req.View, nil
}

func preserveIndexPublishRoutineOutputs(req IndexPublishRequest) ([]RowPublish, error) {
	return preserveRoutineOutputs(req.Publications, req.Candidates, req.RebuildParents, req.RebuildIndexes)
}

func planIndexPublish(in *indexPublishInputs, a ids.ObjectAddress, index *catalog.Relation) (indexPublishPlan, bool, error) {
	parent := in.next.MustRelation(index.SQLIndex.Parent)
	owner, runtime := in.runtimeOwners[parent.Address()]
	indexView := in.disclosure
	if runtime && in.env != nil {
		if _, err := in.disclosure.Roles.Descriptor(owner); err != nil {
			return indexPublishPlan{}, false, err
		}
		indexView.State.CurrentUser = owner
	}
	if parent.Partition != nil {
		if in.current.Get(a) != index {
			if err := in.ctx.Err(); err != nil {
				return indexPublishPlan{}, false, err
			}
		}
		if err := ValidateIndexDefinition(in.view, index); err != nil {
			return indexPublishPlan{}, false, err
		}
		if in.roots[a] != nil {
			return indexPublishPlan{}, false, fmt.Errorf("stuntgres: virtual index has physical storage")
		}
		return indexPublishPlan{}, true, nil
	}
	intent := in.rebuildParents[index.SQLIndex.Parent] || in.rebuildIndexes[a] != nil
	if !index.SQLIndex.Ready && in.rebuildIndexes[a] == nil {
		if in.current.Get(a) != index {
			if err := ValidateIndexDefinition(in.view, index); err != nil {
				return indexPublishPlan{}, false, err
			}
		}
		// A dead index is no longer maintained, but its existing root
		// belongs to the catalog relation until final removal.
		if in.materialize && !index.SQLIndex.Live {
			if root := in.roots[a]; root != nil {
				if in.result == nil {
					in.result = make(map[ids.ObjectAddress]*storage.IndexRoot, len(in.roots))
				}
				in.result[a] = root
			}
		}
		return indexPublishPlan{}, true, nil
	}
	if in.materialize && in.result == nil {
		in.result = make(map[ids.ObjectAddress]*storage.IndexRoot, len(in.roots))
	}
	root := in.roots[a]
	candidate, produced := in.candidates[a]
	if produced && candidate.routineSource != nil && intent {
		// An authenticated preservation receipt is not newly produced
		// physical data for a genuine rebuild. The incumbent builder below
		// supersedes it and evaluates the current executable recipes.
		produced = false
	}
	if produced {
		if candidate.EffectiveRoot() == nil || !candidate.MatchesIndex(index, in.relations[parent.Address()]) {
			return indexPublishPlan{}, false, catalog.Conflict{}
		}
		root = candidate.EffectiveRoot()
	}
	old, _ := in.current.Relation(a)
	if in.roots != nil && root == nil && old != nil && old.SQLIndex.Ready && !intent {
		return indexPublishPlan{}, false, fmt.Errorf("stuntgres: ready index root is missing")
	}
	sameKeys := SameIndexKeySemantics(old, index) || ginPresentationIndexSemantics(old, index)
	rebuild := !produced && (root == nil || old == nil || intent || !sameKeys)
	// Generic parent shape changes cannot heal invalid indexes. Supplied
	// phase roots and ready-invalid maintenance still use the same core.
	if old != nil && !index.SQLIndex.Valid && in.rebuildIndexes[a] == nil && !runtime {
		if root == nil {
			return indexPublishPlan{}, false, fmt.Errorf("stuntgres: ready index root is missing")
		}
		if old != index {
			if err := ValidateIndexDefinition(in.view, index); err != nil {
				return indexPublishPlan{}, false, err
			}
		}
		rebuild = false
	}
	if index.SQLIndex.HasRuntimeDomainConversion() && in.env != nil {
		needsEvaluation := rebuild
		for _, publication := range in.publications {
			if publication.Address != parent.Address() {
				continue
			}
			for _, row := range publication.Writes {
				row = publication.Headers.Apply(row)
				if !RowMaintainsIndex(row, index) || !visibility.LiveVersion(row, ids.CommitSeq(^uint64(0)), nil, publication.Deletion) {
					continue
				}
				if output, ok := row.IndexOutputs[a]; !ok || !OutputMatches(output, index) {
					needsEvaluation = true
					break
				}
			}
			break
		}
		if needsEvaluation {
			var err error
			in.evaluation.Input.TypeDiagnosticName, err = in.env.TypeDiagnosticNames(indexView)
			if err != nil {
				return indexPublishPlan{}, false, err
			}
		}
	}
	physical := index.SQLIndex.Method
	hasPublication := false
	for i := range in.publications {
		if in.publications[i].Address == parent.Address() {
			hasPublication = true
			break
		}
	}
	if in.env != nil && (rebuild || hasPublication) {
		var err error
		physical, err = exec.InitializeIndexMethod(in.evaluation, index.SQLIndex.MethodIdentity())
		if err != nil {
			return indexPublishPlan{}, false, err
		}
	}
	var entries []storage.IndexEntry
	if root != nil {
		entries = root.Entries
	}
	return indexPublishPlan{
		parent:    parent,
		old:       old,
		indexView: indexView,
		root:      root,
		entries:   entries,
		produced:  produced,
		rebuild:   rebuild,
		runtime:   runtime,
		physical:  physical,
	}, false, nil
}

func buildIndexRoot(in *indexPublishInputs, a ids.ObjectAddress, index *catalog.Relation, plan indexPublishPlan) error {
	var root *storage.IndexRoot
	var entries []storage.IndexEntry
	logical := false
	var err error
	switch {
	case plan.physical == catalog.GinMethod:
		root, err = buildGinIndexRoot(in, a, index, plan)
	case plan.physical == catalog.GistMethod && indexHasLtreeArrayGiST(in.view, index.SQLIndex):
		root, err = buildLtreeGiSTIndexRoot(in, a, index, plan)
	case plan.physical == catalog.BloomMethod:
		root, err = buildBloomIndexRoot(in, a, index, plan)
	case plan.physical == catalog.BrinMethod:
		root, err = buildBrinIndexRoot(in, a, index, plan)
	case plan.physical == catalog.HashMethod:
		root, err = buildHashIndexRoot(in, a, index, plan)
	default:
		logical = true
		root, entries, err = buildBtreeIndexRoot(in, a, index, plan)
	}
	if err != nil {
		return err
	}
	in.progress.Complete(a)
	if in.materialize {
		if logical && root == nil {
			root = NewLogicalIndexRoot(index.SQLIndex, entries)
		}
		in.result[a] = root
	}
	return nil
}

func buildGinIndexRoot(in *indexPublishInputs, a ids.ObjectAddress, index *catalog.Relation, plan indexPublishPlan) (*storage.IndexRoot, error) {
	parent, old, root := plan.parent, plan.old, plan.root
	produced, rebuild := plan.produced, plan.rebuild
	var err error
	if !rebuild && old != nil && old != index {
		oldParent, ok := in.current.Relation(old.SQLIndex.Parent)
		if !ok {
			return nil, fmt.Errorf("stuntgres: missing GIN presentation parent")
		}
		root, err = RebindGinPresentationRoot(in.view.WithState(in.current), in.view, oldParent, parent, old, index, root)
		if err != nil {
			return nil, err
		}
	}
	if rebuild {
		if err := ValidateIndexDefinition(in.view, index); err != nil {
			return nil, err
		}
		capture := BuildCapture{Index: index, Progress: in.progress.ObserverFor(a)}
		root, err = BuildIndexRoot(in.evaluation, parent, index.SQLIndex, in.relations[parent.Address()], &capture)
		if err != nil {
			return nil, err
		}
	}
	for i := range in.publications {
		if in.publications[i].Address != parent.Address() {
			continue
		}
		reconstruct := !produced && (in.rebuildParents[parent.Address()] || old == nil) && index.SQLIndex.Valid
		merged, mergeErr := MergeGinIndexRoot(in.evaluation, parent, index, root, &in.publications[i], reconstruct, in.materialize)
		if mergeErr != nil {
			return nil, mergeErr
		}
		if merged != nil {
			root = merged
		}
		break
	}
	return root, nil
}

func buildLtreeGiSTIndexRoot(in *indexPublishInputs, a ids.ObjectAddress, index *catalog.Relation, plan indexPublishPlan) (*storage.IndexRoot, error) {
	parent, old, root := plan.parent, plan.old, plan.root
	produced, rebuild := plan.produced, plan.rebuild
	var err error
	if rebuild {
		if err := ValidateIndexDefinition(in.view, index); err != nil {
			return nil, err
		}
		capture := BuildCapture{Index: index, Progress: in.progress.ObserverFor(a)}
		root, err = BuildLtreeArrayGiSTIndexRoot(in.evaluation, parent, index, in.relations[parent.Address()], in.materialize, &capture)
		if err != nil {
			return nil, err
		}
	}
	for i := range in.publications {
		if in.publications[i].Address != parent.Address() {
			continue
		}
		reconstruct := !produced && (in.rebuildParents[parent.Address()] || old == nil) && index.SQLIndex.Valid
		merged, err := MergeLtreeArrayGiSTIndexRoot(in.evaluation, parent, index, root, &in.publications[i], reconstruct, in.materialize)
		if err != nil {
			return nil, err
		}
		if merged != nil {
			root = merged
		}
		break
	}
	return root, nil
}

func buildBloomIndexRoot(in *indexPublishInputs, a ids.ObjectAddress, index *catalog.Relation, plan indexPublishPlan) (*storage.IndexRoot, error) {
	parent, old, root := plan.parent, plan.old, plan.root
	produced, rebuild := plan.produced, plan.rebuild
	var err error
	if rebuild {
		if err := ValidateIndexDefinition(in.view, index); err != nil {
			return nil, err
		}
		capture := BuildCapture{Index: index, Progress: in.progress.ObserverFor(a)}
		root, err = BuildBloomIndexRoot(in.evaluation, parent, index, in.relations[parent.Address()], in.materialize, &capture)
		if err != nil {
			return nil, err
		}
	}
	for i := range in.publications {
		if in.publications[i].Address != parent.Address() {
			continue
		}
		reconstruct := !produced && (in.rebuildParents[parent.Address()] || old == nil) && index.SQLIndex.Valid
		root, err = MergeBloomIndexRoot(in.evaluation, parent, index, root, &in.publications[i], reconstruct, in.materialize)
		if err != nil {
			return nil, err
		}
		break
	}
	return root, nil
}

func buildBrinIndexRoot(in *indexPublishInputs, a ids.ObjectAddress, index *catalog.Relation, plan indexPublishPlan) (*storage.IndexRoot, error) {
	parent, old, root := plan.parent, plan.old, plan.root
	produced, rebuild := plan.produced, plan.rebuild
	var err error
	if rebuild {
		if err := ValidateIndexDefinition(in.view, index); err != nil {
			return nil, err
		}
		capture := BuildCapture{Index: index, Progress: in.progress.ObserverFor(a)}
		root, err = BuildBrinIndexRoot(in.evaluation, parent, index, in.relations[parent.Address()], in.materialize, &capture)
		if err != nil {
			return nil, err
		}
	}
	for i := range in.publications {
		if in.publications[i].Address != parent.Address() {
			continue
		}
		reconstruct := !produced && (in.rebuildParents[parent.Address()] || old == nil) && index.SQLIndex.Valid
		root, err = MergeBrinIndexRoot(in.evaluation, parent, index, root, &in.publications[i], reconstruct, in.materialize)
		if err != nil {
			return nil, err
		}
		break
	}
	return root, nil
}

func buildHashIndexRoot(in *indexPublishInputs, a ids.ObjectAddress, index *catalog.Relation, plan indexPublishPlan) (*storage.IndexRoot, error) {
	parent, old, root, indexView := plan.parent, plan.old, plan.root, plan.indexView
	produced, rebuild, runtime := plan.produced, plan.rebuild, plan.runtime
	var err error
	if rebuild {
		if err := ValidateIndexDefinition(in.view, index); err != nil {
			return nil, err
		}
		capture := BuildCapture{Index: index, Progress: in.progress.ObserverFor(a)}
		root, err = BuildHashIndexRoot(in.evaluation, parent, index.SQLIndex, in.relations[parent.Address()], in.materialize || index.SQLIndex.IsExclusion(), &capture)
		if err != nil {
			return nil, err
		}
	}
	for i := range in.publications {
		if in.publications[i].Address != parent.Address() {
			continue
		}
		reconstruct := !produced && (in.rebuildParents[parent.Address()] || old == nil) && index.SQLIndex.Valid
		root, err = MergeHashIndexRoot(in.evaluation, parent, index, root, &in.publications[i], reconstruct, in.materialize || index.SQLIndex.IsExclusion())
		if err != nil {
			return nil, err
		}
		break
	}
	if index.SQLIndex.IsExclusion() {
		namespace := in.next.MustNamespace(parent.Namespace())
		if err := (KeyCheck{
			Parent:   parent,
			Index:    index,
			Schema:   namespace.Name(),
			Output:   in.output,
			View:     &indexView,
			Env:      in.env,
			Building: rebuild && !runtime,
			Input:    in.evaluation.FunctionInput(),
		}).Root(in.ctx, root); err != nil {
			return nil, err
		}
	}
	return root, nil
}

func buildBtreeIndexRoot(in *indexPublishInputs, a ids.ObjectAddress, index *catalog.Relation, plan indexPublishPlan) (*storage.IndexRoot, []storage.IndexEntry, error) {
	parent, old, root, entries, indexView := plan.parent, plan.old, plan.root, plan.entries, plan.indexView
	produced, rebuild, runtime := plan.produced, plan.rebuild, plan.runtime
	var err error
	if rebuild {
		if err := ValidateIndexDefinition(in.view, index); err != nil {
			return nil, nil, err
		}
		// Required ordering/uniqueness scratch is not an installation
		// root. PREPARE returns neither a root wrapper nor a root map.
		capture := BuildCapture{Index: index, Progress: in.progress.ObserverFor(a)}
		entries, err = BuildIndexEntries(in.evaluation, parent, index.SQLIndex, in.relations[parent.Address()], &capture)
		if err != nil {
			return nil, nil, err
		}
		root = nil
		if index.SQLIndex.Unique || index.SQLIndex.IsExclusion() {
			// Namespace metadata belongs to integrity diagnostics, not ordinary
			// key construction. Replacement also accepts reduced validated
			// parent/index catalogues for ordinary nonintegrity roots.
			namespace := in.next.MustNamespace(parent.Namespace())
			ordering, err := bindIndexKeys(in.view, parent, index.SQLIndex)
			if err != nil {
				return nil, nil, err
			}
			ordering.BorrowSupport(in.evaluation)
			if err := (KeyCheck{
				Parent:   parent,
				Index:    index,
				Schema:   namespace.Name(),
				Output:   in.output,
				View:     &indexView,
				Env:      in.env,
				Building: !runtime,
				Input:    ordering.input,
			}).entries(in.ctx, entries, ordering); err != nil {
				return nil, nil, err
			}
		}
	}
	for i := range in.publications {
		if in.publications[i].Address != parent.Address() {
			continue
		}
		schema := ""
		if index.SQLIndex.Unique || index.SQLIndex.IsExclusion() {
			schema = in.next.MustNamespace(parent.Namespace()).Name()
		}
		reconstruct := !produced && (in.rebuildParents[parent.Address()] || old == nil) && index.SQLIndex.Valid
		merged, err := MergeIndexRoot(in.evaluation, KeyCheck{
			Parent: parent,
			Index:  index,
			Schema: schema,
			Output: in.output,
			View:   &indexView,
			Env:    in.env,
		}, entries, &in.publications[i], reconstruct, in.materialize)
		if err != nil {
			return nil, nil, err
		}
		if merged != nil {
			if !rebuild && root != nil {
				merged.Construction = root.Construction
			} else if rebuild {
				merged.Construction = newConstruction(index.SQLIndex)
			}
			root = merged
		}
		break
	}
	return root, entries, nil
}

// A backing-constraint rename changes a wrapper, not key/provider semantics.
// Keep roots only when method, key/null-policy and predicate identities are unchanged.
func SameIndexKeySemantics(a, b *catalog.Relation) bool {
	if a == nil || b == nil || a.Address() != b.Address() {
		return false
	}
	if a == b {
		return true
	}
	if !sameIndexDefinitionSemantics(a.SQLIndex, b.SQLIndex) || len(a.Columns) != len(b.Columns) {
		return false
	}
	for i, column := range a.Columns {
		if column.Usage != b.Columns[i].Usage {
			return false
		}
	}
	return true
}

func sameIndexDefinitionSemantics(a, b *catalog.IndexDefinition) bool {
	return a != nil &&
		b != nil &&
		a.Method == b.Method &&
		a.MethodIdentity() == b.MethodIdentity() &&
		a.Parent == b.Parent &&
		slices.Equal(a.Keys, b.Keys) &&
		slices.Equal(a.Include, b.Include) &&
		slices.Equal(a.Exclusion, b.Exclusion) &&
		a.Unique == b.Unique &&
		a.NullsNotDistinct == b.NullsNotDistinct &&
		a.Predicate == b.Predicate
}

// Only changed roots require a storage fence. Unchanged siblings may have
// committed while preparation ran; retain their newest immutable roots.
func PreserveUnchangedIndexRoots(prepared, previous, live map[ids.ObjectAddress]*storage.IndexRoot) {
	for address, root := range prepared {
		if root == previous[address] {
			prepared[address] = live[address]
		}
	}
}
