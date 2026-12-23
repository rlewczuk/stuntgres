package exec

import (
	"context"
	"errors"
	"math"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// errBtreeRoot asks for a full scan: the root does not describe the source.
var errBtreeRoot = errors.New("stuntgres: unusable B-tree root")

// btreeSearch is a lookup with known values. Its spans decide which entries are
// read, its conditions which of the entries and own rows are proposed.
type btreeSearch struct {
	source     *Source
	keys       []catalog.IndexKey
	orderings  []sqltype.IndexComparison // By key; zero where no condition compares.
	conditions []btreeCondition
	lists      [][]sqltype.Value // The wanted values of the leading keys, each in index order.

	at       int // No later span starts before this entry.
	searches int
	entries  int
	own      []int
	ordinals []int
}

// btreeCondition is a condition with its values, which have the type of their key.
type btreeCondition struct {
	key  int
	list bool
	// The wanted values of a list in index order, a NULL for IS NULL; or the
	// values with which a range compares the keys from key on.
	values []sqltype.Value
	typ    *sqltype.Descriptor
	// The rest concerns ranges. Members counts the keys that must not be NULL
	// if they are reached. It exceeds the values by one if the next member
	// compares alike with every value of its key; inclusive says how.
	members          int
	upper, inclusive bool
}

// newBtreeSearch evaluates the probes. A nil result means that a condition is
// NULL for every row; PostgreSQL does not start such a search either.
func newBtreeSearch(ctx context.Context, source *Source, lookup plan.BtreeLookup, evaluation *Context) (*btreeSearch, error) {
	keys := lookup.Index.SQLIndex.Keys
	s := &btreeSearch{source: source, keys: keys, orderings: make([]sqltype.IndexComparison, len(keys)), own: source.ownOrdinals(), ordinals: []int{}}
	bound := make([]bool, len(keys))
	null := false
	for _, condition := range lookup.Conditions {
		for i, usage := range condition.Usages {
			if key := condition.Key + i; !bound[key] {
				ordering, err := routine.BindIndexOrdering(source.View.Catalog(), usage, keys[key].Class)
				if err != nil {
					return nil, err
				}
				s.orderings[key], bound[key] = ordering, true
			}
		}
		c := btreeCondition{key: condition.Key, typ: condition.Usages[0].Type, upper: condition.Upper, inclusive: condition.Inclusive}
		var possible bool
		var err error
		switch condition.Kind {
		case plan.BtreeIsNull:
			c.list, c.values, possible = true, []sqltype.Value{sqltype.Null(c.typ)}, true
		case plan.BtreeIsNotNull:
			c.members, c.inclusive, possible = 1, true, true
		case plan.BtreeList:
			possible, err = s.evaluateList(ctx, &c, condition, evaluation)
		case plan.BtreeRange:
			possible, err = c.evaluateRange(condition, evaluation)
		}
		if err != nil {
			return nil, err
		}
		null = null || !possible
		s.conditions = append(s.conditions, c)
	}
	if null {
		return nil, nil
	}
	combinations := 1
	for _, c := range s.conditions {
		if !c.list || c.key != len(s.lists) {
			continue
		}
		if combinations > 1 && len(c.values) > 1 && combinations*len(c.values) > plan.BtreeSearchLimit {
			break // The conditions still test the entries of the wider spans.
		}
		combinations *= len(c.values)
		s.lists = append(s.lists, c.values)
	}
	return s, nil
}

// evaluateList reports false if no value of the list equals any key.
func (s *btreeSearch) evaluateList(ctx context.Context, c *btreeCondition, condition plan.BtreeCondition, evaluation *Context) (bool, error) {
	var elements []sqltype.Value
	for _, probe := range condition.Probes {
		value, err := probe.Eval(evaluation)
		if err != nil {
			return false, err
		}
		if !condition.Array {
			elements = append(elements, value)
			continue
		}
		for i := range value.ArrayLen() {
			elements = append(elements, value.ArrayElement(i))
		}
	}
	c.list = true
	possible := false
	for _, element := range elements {
		if element.IsNull() {
			continue
		}
		possible = true
		value, side, err := btreeLookupValue(c.typ, element)
		if err != nil {
			return false, err
		}
		if side == 0 {
			c.values = append(c.values, value)
		}
	}
	var failed error
	order := func(a, b sqltype.Value) int {
		n, err := s.order(ctx, c.key, a, b)
		if err != nil {
			failed = err
		}
		return n
	}
	slices.SortFunc(c.values, order)
	c.values = slices.CompactFunc(c.values, func(a, b sqltype.Value) bool { return order(a, b) == 0 })
	return possible, failed
}

// evaluateRange reports false if the comparison is NULL for every key.
func (c *btreeCondition) evaluateRange(condition plan.BtreeCondition, evaluation *Context) (bool, error) {
	for i, probe := range condition.Probes {
		value, err := probe.Eval(evaluation)
		if err != nil {
			return false, err
		}
		if value.IsNull() {
			c.inclusive = false // (a, b) >= (1, NULL) is true for a > 1 only.
			return i != 0, nil
		}
		c.members++
		value, side, err := btreeLookupValue(condition.Usages[i].Type, value)
		if err != nil {
			return false, err
		}
		if side != 0 {
			c.inclusive = c.upper == (side > 0)
			return true, nil
		}
		c.values = append(c.values, value)
	}
	return true, nil
}

// btreeLookupValue gives value the type of the key. An integer outside the
// range of the key equals no key: side is 1 if it is above all, -1 if below.
func btreeLookupValue(key *sqltype.Descriptor, value sqltype.Value) (converted sqltype.Value, side int, err error) {
	switch {
	case value.Type() == key:
		return value, 0, nil
	case plan.BtreeLookupInteger(key):
		n, err := value.Integer()
		if err != nil {
			return sqltype.Value{}, 0, err
		}
		if converted, err = sqltype.Integer(key, n); err == nil {
			return converted, 0, nil
		}
		if n < 0 {
			return sqltype.Value{}, -1, nil
		}
		return sqltype.Value{}, 1, nil
	}
	text, err := value.Text()
	if err != nil {
		return sqltype.Value{}, 0, err
	}
	return sqltype.String(key, text), 0, nil
}

// order compares two values of a key as the index orders them.
func (s *btreeSearch) order(ctx context.Context, key int, a, b sqltype.Value) (int, error) {
	if a.IsNull() || b.IsNull() {
		switch {
		case a.IsNull() == b.IsNull():
			return 0, nil
		case a.IsNull() == s.keys[key].NullsFirst:
			return -1, nil
		}
		return 1, nil
	}
	if a.Type() != b.Type() {
		return 0, errBtreeRoot
	}
	c, err := s.orderings[key].Compare(ctx, a, b, sqltype.InputEnvironment{})
	if s.keys[key].Desc {
		c = -c
	}
	return c, err
}

// matches tests key values, by key position, against every condition.
func (s *btreeSearch) matches(ctx context.Context, keys []sqltype.Value) (bool, error) {
	for i := range s.conditions {
		c := &s.conditions[i]
		test := s.inRange
		if c.list {
			test = s.inList
		}
		if ok, err := test(ctx, c, keys); !ok || err != nil {
			return false, err
		}
	}
	return true, nil
}

func (s *btreeSearch) inList(ctx context.Context, c *btreeCondition, keys []sqltype.Value) (bool, error) {
	var failed error
	_, found := slices.BinarySearchFunc(c.values, keys[c.key], func(value, key sqltype.Value) int {
		n, err := s.order(ctx, c.key, value, key)
		if err != nil {
			failed = err
		}
		return n
	})
	return found, failed
}

func (s *btreeSearch) inRange(ctx context.Context, c *btreeCondition, keys []sqltype.Value) (bool, error) {
	for i := range c.members {
		key := keys[c.key+i]
		if key.IsNull() {
			return false, nil
		}
		if i == len(c.values) {
			break
		}
		n, err := s.order(ctx, c.key+i, key, c.values[i])
		if err != nil {
			return false, err
		}
		if n != 0 {
			return (n < 0 != s.keys[c.key+i].Desc) == c.upper, nil
		}
	}
	return c.inclusive, nil
}

// seek returns the first of the entries from lo to hi that is not before the
// values of the leading keys or, with after, that is behind all equal ones.
func (s *btreeSearch) seek(ctx context.Context, entries []storage.IndexEntry, lo, hi int, values []sqltype.Value, after bool) (int, error) {
	for lo < hi {
		mid := lo + (hi-lo)/2
		keys := entries[mid].Keys
		if len(keys) != len(s.keys) {
			return 0, errBtreeRoot
		}
		c := 0
		for i := 0; i < len(values) && c == 0; i++ {
			var err error
			if c, err = s.order(ctx, i, keys[i], values[i]); err != nil {
				return 0, err
			}
		}
		if c < 0 || after && c == 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, ctx.Err()
}

// run collects the visible ordinals of the matching entries and own rows, in
// source order.
func (s *btreeSearch) run(ctx context.Context, root *storage.IndexRoot, lookup plan.BtreeLookup, evaluation *Context) error {
	if err := s.visit(ctx, root.Entries, nil); err != nil {
		return err
	}
	if err := s.addOwn(ctx, lookup, evaluation); err != nil {
		return err
	}
	slices.Sort(s.ordinals)
	return ctx.Err()
}

// visit searches once for each combination of the lists. As the lists are in
// index order, so are the spans, and they do not overlap.
func (s *btreeSearch) visit(ctx context.Context, entries []storage.IndexEntry, prefix []sqltype.Value) error {
	if len(prefix) < len(s.lists) {
		for _, value := range s.lists[len(prefix)] {
			if err := s.visit(ctx, entries, append(prefix, value)); err != nil {
				return err
			}
		}
		return nil
	}
	s.searches++
	lo, err := s.seek(ctx, entries, s.at, len(entries), prefix, false)
	if err != nil {
		return err
	}
	hi, err := s.seek(ctx, entries, lo, len(entries), prefix, true)
	if err != nil {
		return err
	}
	s.at = hi
	for i := range s.conditions {
		if c := &s.conditions[i]; !c.list && c.key == len(prefix) {
			if lo, hi, err = s.narrow(ctx, entries, lo, hi, prefix, c); err != nil {
				return err
			}
		}
	}
	s.entries += hi - lo
	for i := lo; i < hi; i++ {
		if err := s.addEntry(ctx, &entries[i]); err != nil {
			return err
		}
	}
	return nil
}

// narrow applies a range on the key behind prefix to the entries that have
// prefix. Only members whose keys have the direction of the first one bound a
// contiguous span; the conditions test the others.
func (s *btreeSearch) narrow(ctx context.Context, entries []storage.IndexEntry, lo, hi int, prefix []sqltype.Value, c *btreeCondition) (int, int, error) {
	var err error
	null := append(slices.Clip(prefix), sqltype.Null(c.typ))
	if s.keys[c.key].NullsFirst {
		lo, err = s.seek(ctx, entries, lo, hi, null, true)
	} else {
		hi, err = s.seek(ctx, entries, lo, hi, null, false)
	}
	if err != nil {
		return 0, 0, err
	}
	if len(c.values) == 0 {
		if !c.inclusive {
			hi = lo
		}
		return lo, hi, nil
	}
	n := 1
	for n < len(c.values) && s.keys[c.key+n].Desc == s.keys[c.key].Desc {
		n++
	}
	inclusive := c.inclusive || n < len(c.values)
	edge := append(slices.Clip(prefix), c.values[:n]...)
	if c.upper != s.keys[c.key].Desc {
		hi, err = s.seek(ctx, entries, lo, hi, edge, inclusive)
	} else {
		lo, err = s.seek(ctx, entries, lo, hi, edge, !inclusive)
	}
	return lo, hi, err
}

func (s *btreeSearch) addEntry(ctx context.Context, entry *storage.IndexEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	committed := s.source.Heap.Committed
	if len(entry.Keys) != len(s.keys) || entry.Position < 0 || entry.Position >= len(committed) {
		return errBtreeRoot
	}
	if row := &committed[entry.Position]; row.Row != entry.Row || row.Version != entry.Version {
		return errBtreeRoot
	}
	matches, err := s.matches(ctx, entry.Keys)
	if err != nil || !matches {
		return err
	}
	if ordinal, visible := s.source.committedOrdinal(entry.Position, s.own); visible {
		s.ordinals = append(s.ordinals, ordinal)
	}
	return nil
}

// btreeOwnKeys computes the keys of the statement's own rows.
type btreeOwnKeys struct {
	slots  []int // By key; -1 if exprs has it, or no condition asks for it.
	exprs  []expr.Expr
	values []sqltype.Value
	local  Context
}

// ownKeys prepares the keys that lookup has conditions on. An expression key
// is computed from the filter's own expression, which reads the same frame.
func (s *btreeSearch) ownKeys(lookup plan.BtreeLookup, evaluation *Context) *btreeOwnKeys {
	attributes := s.source.Heap.BtreeLookup.Relation.Attributes
	own := &btreeOwnKeys{slots: make([]int, len(s.keys)), exprs: make([]expr.Expr, len(s.keys)), values: make([]sqltype.Value, len(s.keys)), local: *evaluation}
	for i := range own.slots {
		own.slots[i] = -1
	}
	for _, condition := range lookup.Conditions {
		for i, e := range condition.Operands {
			key := condition.Key + i
			if s.keys[key].Derived == nil {
				if own.slots[key] = slices.Index(attributes, s.keys[key].Attribute); own.slots[key] < 0 {
					own.slots[key] = math.MaxInt // In no row, so the key is not known.
				}
				continue
			}
			if e.ResultUsage().Type != condition.Usages[i].Type {
				e = plan.WithoutRelabels(e)
			}
			own.exprs[key] = e
		}
	}
	return own
}

// compute fills the values for a row. It reports false if one is not known.
func (k *btreeOwnKeys) compute(source *Source, ordinal int) bool {
	row, bound := source.Row(ordinal), false
	for i, e := range k.exprs {
		if e == nil {
			if slot := k.slots[i]; slot >= len(row) {
				return false
			} else if slot >= 0 {
				k.values[i] = row[slot]
			}
			continue
		}
		if !bound {
			k.local.BindQueryRow(source, ordinal)
			bound = true
		}
		var err error
		if k.values[i], err = e.Eval(&k.local); err != nil {
			return false
		}
	}
	return true
}

// addOwn tests the statement's own rows, which no root holds. In doubt a row is
// proposed: the filter then raises the error of a key, or does not.
func (s *btreeSearch) addOwn(ctx context.Context, lookup plan.BtreeLookup, evaluation *Context) error {
	if len(s.own) == 0 {
		return nil
	}
	keys := s.ownKeys(lookup, evaluation)
	for _, ordinal := range s.own {
		if err := ctx.Err(); err != nil {
			return err
		}
		matches := true
		if keys.compute(s.source, ordinal) {
			var err error
			if matches, err = s.matches(ctx, keys.values); errors.Is(err, errBtreeRoot) {
				matches = true
			} else if err != nil {
				return err
			}
		}
		if matches {
			s.ordinals = append(s.ordinals, ordinal)
		}
	}
	return ctx.Err()
}
