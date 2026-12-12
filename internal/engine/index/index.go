package index

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
	"unicode/utf8"

	"stuntgres/internal/sqlstate"
)

type Ordering struct {
	Slots            []int
	Comparisons      []sqltype.IndexComparison
	Keys             []catalog.IndexKey
	Derived          []expr.Expr
	intarrayLimits   []int                        // Per-key leaf validation: zero off, -1 unbounded, positive distinct limit.
	LtreeArrayInputs []*sqltype.Descriptor        // Authenticated gist__ltree_ops key inputs, nil otherwise.
	initializations  []exec.RoutineInitialization // Operation-local, never captured catalog ordering.
	parent           *catalog.Relation
	input            sqltype.InputEnvironment // Borrowed operation-local environment; never captured in catalog/storage.
	// GroupingCompatible is captured at bind time, never resolved per row.
	GroupingCompatible uint32
}

func columnLabel(name string, suffix int) string {
	tail := strconv.Itoa(suffix)
	length := min(len(name), 63-len(tail))
	for length > 0 && length < len(name) && !utf8.RuneStart(name[length]) {
		length--
	}
	return name[:length] + tail
}

func BindIndexOrdering(view catalog.Read, parent *catalog.Relation, definition *catalog.IndexDefinition) (Ordering, error) {
	if definition.Method != catalog.BtreeMethod {
		return Ordering{}, fmt.Errorf("stuntgres: non-btree ordering definition")
	}
	o := Ordering{Slots: make([]int, len(definition.Keys)), Comparisons: make([]sqltype.IndexComparison, len(definition.Keys)), Keys: definition.Keys}
	for i, key := range definition.Keys {
		if key.Derived != nil {
			if definition.Constraint != nil && definition.Constraint.Kind == catalog.UniqueBackingKind {
				attribute, expression, err := CatalogKey(parent, key)
				if err != nil {
					return o, err
				}
				if attribute == 0 || expression != nil {
					return o, fmt.Errorf("stuntgres: expression key in unique backing index")
				}
			}
			if key.Derived.Definition == nil || key.Derived.Execution == nil {
				return o, fmt.Errorf("stuntgres: missing derived index expression")
			}
			if o.Derived == nil {
				o.Derived = make([]expr.Expr, len(definition.Keys))
			}
			o.Slots[i], o.Derived[i] = -1, key.Derived.Execution
			usage, err := KeyUsage(parent, key)
			if err != nil {
				return o, err
			}
			class := key.Class
			if class.Name == "" {
				var exists bool
				class, exists, err = view.DefaultIndexClass(definition.MethodIdentity(), usage.Type)
				if err != nil {
					return o, err
				}
				if !exists {
					return o, defaultClassError(usage.Type.DiagnosticName(), familyMethodName(view, definition.MethodIdentity()))
				}
			}
			if class.MethodOID() != uint32(definition.MethodIdentity()) {
				return o, fmt.Errorf("stuntgres: index operator class method mismatch")
			}
			if groupingCompatible(view, definition.MethodIdentity(), usage, class) {
				o.GroupingCompatible |= 1 << i
			}
			o.Comparisons[i], err = routine.BindIndexOrdering(view, usage, class)
			if err != nil {
				return o, err
			}
			continue
		}
		slot := -1
		for j, attribute := range parent.Attributes {
			if attribute == key.Attribute {
				slot = j
				break
			}
		}
		if slot < 0 {
			return o, fmt.Errorf("stuntgres: index attribute is missing")
		}
		if key.Collation != 0 && parent.Columns[slot].Usage.Type.Usage().Collation.ID == 0 {
			return o, sqlstate.New("42804", "collations are not supported by type "+parent.Columns[slot].Usage.Type.DiagnosticName())
		}
		usage := KeyCollation(parent.Columns[slot].Usage, key)
		class := key.Class
		if class.Name == "" {
			var exists bool
			var err error
			class, exists, err = view.DefaultIndexClass(definition.MethodIdentity(), usage.Type)
			if err != nil {
				return o, err
			}
			if !exists {
				return o, defaultClassError(usage.Type.DiagnosticName(), familyMethodName(view, definition.MethodIdentity()))
			}
		}
		if class.MethodOID() != uint32(definition.MethodIdentity()) {
			return o, fmt.Errorf("stuntgres: index operator class method mismatch")
		}
		if groupingCompatible(view, definition.MethodIdentity(), usage, class) {
			o.GroupingCompatible |= 1 << i
		}
		comparison, err := routine.BindIndexOrdering(view, usage, class)
		if err != nil {
			return o, err
		}
		o.Slots[i], o.Comparisons[i] = slot, comparison
	}
	return o, nil
}

func groupingCompatible(view catalog.Read, method ids.OID, usage sqltype.Usage, class sqltype.IndexClass) bool {
	defaultClass, ok := view.UniqueDefaultIndexClass(method, usage.Type)
	// Network comparison has no generic grouping provider. A nondefault
	// family may have coarser equality, so its claims share a comparer bucket.
	return ok && usage.Type.BaseType().ID() != sqltype.Inet && usage.Type.BaseType().ID() != sqltype.Cidr && class.SameInferenceIdentity(defaultClass)
}

func ValidateIndexDefinition(view catalog.Read, index *catalog.Relation) error {
	parent, err := validateIndexStructure(view, index)
	if err != nil {
		return err
	}
	if predicate := index.SQLIndex.Predicate; predicate != nil {
		if _, err := (stored.ScalarRenderer{Validation: true, Owner: parent}).SQL(context.Background(), view, predicate.Definition); err != nil {
			return err
		}
	}
	for _, key := range index.SQLIndex.Keys {
		if key.Derived != nil {
			if _, err := (stored.ScalarRenderer{Validation: true, Owner: parent}).SQL(context.Background(), view, key.Derived.Definition); err != nil {
				return err
			}
		}
	}
	return nil
}

// Catalog facts share the shape/provider checks, but not executable SQL-body
// equivalence or SQL deparsing. Their original expression nodes remain frozen.
// Immutability is new-declaration admission, not an existing descriptor's shape:
// its current routine declaration may legitimately be STABLE or VOLATILE.
func validateIndexStructure(view catalog.Read, index *catalog.Relation) (*catalog.Relation, error) {
	d := index.SQLIndex
	if d == nil ||
		len(d.Keys) == 0 ||
		len(d.Keys)+len(d.Include) > 32 ||
		len(index.Columns) != len(d.Keys)+len(d.Include) ||
		d.Parent.SubID != 0 ||
		index.Sequence != nil ||
		index.View != nil {
		return nil, fmt.Errorf("stuntgres: invalid index definition")
	}
	if d.Valid && (!d.Ready || !d.Live) || d.Ready && !d.Live {
		return nil, fmt.Errorf("stuntgres: invalid index publication state")
	}
	parent, ok := view.Relation(d.Parent)
	if !ok ||
		(parent.RelationKind != catalog.TableRelation &&
			parent.RelationKind != catalog.MaterializedViewRelation &&
			parent.RelationKind != catalog.PartitionedRelation &&
			!(catalog.IsCatalogIndexParent(parent) && catalog.IsCatalogIndex(index))) ||
		parent.Owner != index.Owner ||
		parent.Namespace() != index.Namespace() {
		return nil, fmt.Errorf("stuntgres: invalid index parent")
	}
	if d.Constraint != nil {
		if !BackingConstraintPresent(parent, index) || d.Unique != (d.Constraint.Kind == catalog.UniqueBackingKind) {
			return nil, fmt.Errorf("stuntgres: orphan constraint backing index")
		}
	}
	if err := ValidatePartitionIndex(view, index, parent); err != nil {
		return nil, err
	}
	if err := bindIndexProvider(view, parent, d); err != nil {
		return nil, err
	}
	if p := d.Predicate; p != nil {
		if p.Definition == nil ||
			p.Execution == nil ||
			p.Definition.ResultUsage() != p.Execution.ResultUsage() ||
			p.Execution.ResultUsage().Type == nil ||
			p.Execution.ResultUsage().Type.ID() != sqltype.Bool ||
			!slices.Equal(p.Attributes, parent.Attributes) {
			return nil, fmt.Errorf("stuntgres: invalid index predicate")
		}
	}
	for i, key := range d.Keys {
		if key.Derived != nil {
			derived := key.Derived
			if key.Attribute != 0 || derived.Definition == nil || derived.Execution == nil || derived.Definition.ResultUsage() != derived.Execution.ResultUsage() {
				return nil, fmt.Errorf("stuntgres: invalid derived index key")
			}
		}
		usage, err := KeyUsage(parent, key)
		if err != nil {
			return nil, err
		}
		if index.Columns[i].Usage != usage {
			return nil, fmt.Errorf("stuntgres: invalid index key usage")
		}
	}
	for i, attribute := range d.Include {
		slot := slices.Index(parent.Attributes, attribute)
		if slot < 0 || index.Columns[len(d.Keys)+i].Usage != parent.Columns[slot].Usage {
			return nil, fmt.Errorf("stuntgres: invalid included attribute usage")
		}
	}
	return parent, nil
}

func (o Ordering) CompareKeys(ctx context.Context, a, b storage.IndexEntry) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	for i, key := range o.Keys {
		av, bv := a.Keys[i], b.Keys[i]
		if av.IsNull() || bv.IsNull() {
			if av.IsNull() == bv.IsNull() {
				continue
			}
			if av.IsNull() == key.NullsFirst {
				return -1, nil
			}
			return 1, nil
		}
		c, err := o.Comparisons[i].Compare(ctx, av, bv, o.input)
		if err != nil {
			return 0, err
		}
		if key.Desc {
			c = -c
		}
		if c != 0 {
			return c, nil
		}
	}
	return 0, nil
}

func (o Ordering) compare(ctx context.Context, a, b storage.IndexEntry) (int, error) {
	c, err := o.CompareKeys(ctx, a, b)
	if err != nil || c != 0 {
		return c, err
	}
	if a.Row < b.Row {
		return -1, nil
	}
	if a.Row > b.Row {
		return 1, nil
	}
	if a.Version < b.Version {
		return -1, nil
	}
	if a.Version > b.Version {
		return 1, nil
	}
	return 0, nil
}

// BorrowSupport attaches the actual operation, not its subject or a permission
// result. Copies of a bound ordering remain authority-free until this seam.
func (o *Ordering) BorrowSupport(evaluation *exec.Context) {
	o.input = evaluation.FunctionInput()
}

func (o Ordering) FillKeys(values []sqltype.Value, keys []sqltype.Value, evaluation *exec.Context) error {
	for i, slot := range o.Slots {
		var expression expr.Expr
		if slot < 0 {
			expression = o.Derived[i]
		}
		local := evaluation
		var recipe exec.Context
		if slot < 0 && o.parent != nil {
			recipe = RecipeEvaluation(evaluation, o.Keys[i].Derived.Dependencies, o.parent)
			recipe.InitializationPhase = exec.IndexRecipeInitialization
			if o.initializations != nil {
				recipe.RoutineInitialization = o.initializations[i]
			}
			local = &recipe
		}
		value, err := extractIndexKey(slot, expression, values, local)
		if err != nil {
			return err
		}
		if o.intarrayLimits != nil {
			if limit := o.intarrayLimits[i]; limit != 0 {
				if err := sqltype.ValidateIntarrayGiSTKey(local.Context, value, max(0, limit)); err != nil {
					return err
				}
			}
		}
		if i < len(o.LtreeArrayInputs) && o.LtreeArrayInputs[i] != nil {
			if err := sqltype.ValidateLtreeArrayKey(evaluation.Context, value, o.LtreeArrayInputs[i]); err != nil {
				return err
			}
		}
		keys[i] = value
	}
	return nil
}

func (o Ordering) Entry(row storage.RowVersion, evaluation *exec.Context) (storage.IndexEntry, error) {
	keys := make([]sqltype.Value, len(o.Slots))
	if err := o.FillKeys(row.Values, keys, evaluation); err != nil {
		return storage.IndexEntry{}, err
	}
	return storage.IndexEntry{Keys: keys, Row: row.Row, Version: row.Version}, nil
}

// Bottom-up merge sort propagates comparison/cancellation failures. No callback
// is allowed to fail after publication, and published vectors are never sorted.
func (o Ordering) Sort(ctx context.Context, entries []storage.IndexEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(entries) < 2 {
		return nil
	}
	scratch := make([]storage.IndexEntry, len(entries))
	src, dst := entries, scratch
	for width := 1; width < len(entries); width *= 2 {
		for lo := 0; lo < len(entries); lo += 2 * width {
			mid, hi := min(lo+width, len(entries)), min(lo+2*width, len(entries))
			a, b := lo, mid
			for at := lo; at < hi; at++ {
				if err := ctx.Err(); err != nil {
					return err
				}
				take := b == hi
				if a < mid && b < hi {
					c, err := o.compare(ctx, src[a], src[b])
					if err != nil {
						return err
					}
					take = c <= 0
				}
				if a < mid && take {
					dst[at] = src[a]
					a++
				} else {
					dst[at] = src[b]
					b++
				}
			}
		}
		src, dst = dst, src
	}
	copy(entries, src)
	return nil
}

func BuildIndexRoot(
	evaluation *exec.Context,
	parent *catalog.Relation,
	d *catalog.IndexDefinition,
	store *storage.Relation,
	capture *BuildCapture,
) (*storage.IndexRoot, error) {
	if d.Method == catalog.HashMethod {
		return BuildHashIndexRoot(evaluation, parent, d, store, true, capture)
	}
	if d.Method == catalog.BloomMethod {
		return nil, fmt.Errorf("stuntgres: bloom requires descriptor-aware signature construction")
	}
	entries, err := BuildIndexEntries(evaluation, parent, d, store, capture)
	if err != nil {
		return nil, err
	}
	if d.Method == catalog.GinMethod {
		return ginRoot(evaluation.Context, evaluation.Catalog, parent, d, entries, newConstruction(d), evaluation.FunctionInput())
	}
	if d.Method == catalog.GistMethod && indexHasLtreeArrayGiST(evaluation.Catalog, d) {
		return ltreeArrayGiSTRoot(evaluation.Context, ltreeArrayGiSTRootInput{
			View:       evaluation.Catalog,
			Parent:     parent,
			Definition: d,
			Entries:    entries,
			Store:      store,
			Generation: store.Generation,
			Prefix:     len(store.Versions),
			Ends:       store.Ends,
			Old:        nil,
		})
	}
	return NewLogicalIndexRoot(d, entries), nil
}

func BuildIndexEntries(
	evaluation *exec.Context,
	parent *catalog.Relation,
	d *catalog.IndexDefinition,
	store *storage.Relation,
	capture *BuildCapture,
) ([]storage.IndexEntry, error) {
	if d.Method == catalog.BrinMethod {
		return nil, fmt.Errorf("stuntgres: BRIN requires descriptor-aware summary construction")
	}
	ctx := evaluation.Context
	o, err := bindIndexKeys(evaluation.Catalog, parent, d)
	if err != nil {
		return nil, err
	}
	if store == nil {
		return nil, fmt.Errorf("stuntgres: index parent storage is missing")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	heapAccess := capture.beginHeapScan(evaluation, parent)
	entries := make([]storage.IndexEntry, 0, len(store.Versions))
	var progress BuildProgress
	if capture != nil {
		progress = capture.Progress
	}
	if progress != nil {
		progress.ScanStart(len(store.Versions), d.Method)
	}
	var preparation ExecutionPreparation
	for position, row := range store.Versions {
		row = store.Headers.Apply(row)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// The utility's fetched SnapshotAny version precedes index membership,
		// key NULL handling and build visibility filtering.
		heapAccess.Record(0, 1, 0)
		if visibility.LiveVersion(row, ids.CommitSeq(^uint64(0)), store.Ends, nil) {
			matches, err := preparation.PredicateMatches(evaluation, parent, d, row.Values, &o, nil)
			if err != nil {
				return nil, err
			}
			if capture != nil && capture.Outputs != nil {
				capture.Outputs[position] = storage.IndexOutput{Index: capture.Index, Member: matches}
			}
			if !matches {
				if progress != nil {
					progress.ScanDone(position + 1)
				}
				continue
			}
			if err := preparation.PrepareKeys(evaluation, parent, d, &o, nil); err != nil {
				return nil, err
			}
			entry, err := o.Entry(row, evaluation)
			if err != nil {
				return nil, err
			}
			entry.Position = position
			if capture != nil && capture.Outputs != nil {
				capture.Outputs[position].Keys = entry.Keys
			}
			entries = append(entries, entry)
		}
		if progress != nil {
			progress.ScanDone(position + 1)
		}
	}
	if progress != nil {
		progress.ScanFinish(len(entries), d.Method)
	}
	if d.Method == catalog.BtreeMethod {
		if err := o.Sort(ctx, entries); err != nil {
			return nil, err
		}
	}
	return entries, nil
}

func MergeIndexRoot(
	evaluation *exec.Context,
	parent, index *catalog.Relation,
	old []storage.IndexEntry,
	p *RowPublish,
	reconstruct, materialize, building bool,
	schema string,
	output sqltype.OutputEnvironment,
	view *access.View,
	env access.Environment,
) (*storage.IndexRoot, error) {
	ctx := evaluation.Context
	d := index.SQLIndex
	if d.Method == catalog.BrinMethod {
		return nil, fmt.Errorf("stuntgres: BRIN requires summary publication")
	}
	if d.Method == catalog.GinMethod {
		return nil, fmt.Errorf("stuntgres: GIN requires inverted publication")
	}
	validate := (d.Unique || d.IsExclusion()) && (d.Constraint != nil || d.Valid || reconstruct)
	o, err := bindIndexKeys(evaluation.Catalog, parent, d)
	if err != nil {
		return nil, err
	}
	added, ended, err := collectIndexDelta(evaluation, parent, index, p, reconstruct, &o)
	if err != nil {
		return nil, err
	}
	if len(added) == 0 && len(ended) == 0 {
		if validate {
			if err := ValidateUniqueEntries(ctx, parent, index, old, schema, output, view, env, building, o); err != nil {
				return nil, err
			}
		}
		// No changed root to install; the publisher keeps its actual predecessor.
		return nil, ctx.Err()
	}
	if d.Method == catalog.GistMethod || d.Method == catalog.SpgistMethod || d.Method == catalog.BloomMethod {
		// Preserve immutable predecessor entries and cached produced keys.
		// Validation needs the complete candidate membership even in PREPARE.
		entries := make([]storage.IndexEntry, 0, len(old)+len(added))
		for _, entry := range old {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if ended[entry.Version] != entry.Row {
				entries = append(entries, entry)
			}
		}
		entries = append(entries, added...)
		root := logicalIndexRoot(d, entries, nil)
		if validate {
			if err := ValidateExclusionRoot(ctx, parent, index, root, schema, output, view, env, building, o.input); err != nil {
				return nil, err
			}
		}
		if !materialize {
			return nil, ctx.Err()
		}
		return root, ctx.Err()
	}
	if err := o.Sort(ctx, added); err != nil {
		return nil, err
	}
	var entries []storage.IndexEntry
	if materialize {
		entries = make([]storage.IndexEntry, 0, len(old)+len(added))
	}
	var previous storage.IndexEntry
	havePrevious := false
	accept := func(entry storage.IndexEntry) error {
		if havePrevious && validate {
			if err := validateUniquePair(ctx, parent, index, previous, entry, schema, output, view, env, building, o); err != nil {
				return err
			}
		}
		previous, havePrevious = entry, true
		if materialize {
			entries = append(entries, entry)
		}
		return nil
	}
	j := 0
	for _, entry := range old {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if ended[entry.Version] == entry.Row {
			continue
		}
		for j < len(added) {
			c, err := o.compare(ctx, added[j], entry)
			if err != nil {
				return nil, err
			}
			if c > 0 {
				break
			}
			if err := accept(added[j]); err != nil {
				return nil, err
			}
			j++
		}
		if err := accept(entry); err != nil {
			return nil, err
		}
	}
	for ; j < len(added); j++ {
		if err := accept(added[j]); err != nil {
			return nil, err
		}
	}
	if !materialize {
		return nil, ctx.Err()
	}
	return logicalIndexRoot(d, entries, nil), ctx.Err()
}
