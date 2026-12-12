package enginetests_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const (
	intarrayGiSTRangeClass = "gist__int_ops"
	intarrayGiSTBigClass   = "gist__intbig_ops"
	intarrayGiSTNullError  = "array must not contain nulls"
)

func intarrayGiSTSetup(t *testing.T, e *core.Engine) {
	t.Helper()
	enginetest.Run(t, e, "CREATE SCHEMA ia_root")
	enginetest.Run(t, e, "CREATE EXTENSION intarray WITH SCHEMA ia_root")
}

func intarrayGiSTClass(t *testing.T, v catalog.Read, name string) *catalog.OperatorClass {
	t.Helper()
	ns := v.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: "ia_root"})
	class, ok := v.LookupOperatorClass(ns, 783, name)
	if !ok || !class.Origin.Valid(class.Address()) || class.InputType != 1007 || class.Default != (name == intarrayGiSTRangeClass) ||
		(class.StorageType == 0) != (name == intarrayGiSTRangeClass) {
		t.Fatal("missing authentic installed class", name, class)
	}
	return class
}

func intarrayGiSTArray(n int) string {
	var s strings.Builder
	s.WriteByte('{')
	for i := range n {
		if i != 0 {
			s.WriteByte(',')
		}
		s.WriteString(strconv.Itoa(i))
	}
	s.WriteByte('}')
	return s.String()
}

func intarrayGiSTTooBig(max, current int) string {
	return fmt.Sprintf("input array is too big (%d maximum allowed, %d current), use gist__intbig_ops opclass instead", max, current)
}

func intarrayGiSTError(t *testing.T, err error, code, message string) {
	t.Helper()
	var d *sqlstate.Error
	if !errors.As(err, &d) || d.Code != code || d.Message != message {
		t.Fatalf("got %v, want %s %q", err, code, message)
	}
}

func intarrayGiSTReject(t *testing.T, e *core.Engine, s *session.Session, sql, code, message string) {
	t.Helper()
	statement := enginetest.Statement(t, sql)
	var r core.Result
	var err error
	if s != nil {
		op, acquireErr := s.Acquire(t.Context())
		if acquireErr != nil {
			t.Fatal(acquireErr)
		}
		defer op.Done()
		r, err = e.Execute(op, statement, 0, nil)
	} else {
		r, err = enginetest.Execute(e, t.Context(), statement, nil)
	}
	intarrayGiSTError(t, err, code, message)
	if r.Rows != nil || len(r.RowSets) != 0 || r.Count != 0 {
		t.Fatal("failed statement escaped a result", r)
	}
}

// A blank expectation denotes whole SQL NULL, not the non-NULL empty array.
// Plain keys must be the original boxed datum, not newly formed equal arrays.
func intarrayGiSTMembership(t *testing.T, e *core.Engine, parent, idx *catalog.Relation, name string, want map[int64]string) (cubeGiSTState, map[int64]storage.IndexEntry) {
	t.Helper()
	v := e.CatalogRead()
	class := intarrayGiSTClass(t, v, name)
	identity, ok := v.IndexClass(class.Address().ObjectID)
	d := idx.SQLIndex
	if !ok || d == nil || d.Parent != parent.Address() || d.Method != catalog.GistMethod || d.MethodIdentity() != 783 ||
		!d.Ready || !d.Valid || !d.Live || !d.CheckedGiSTLeaf || !d.RequiresInsertionOutput() ||
		len(d.Keys) != 1 || !d.Keys[0].Class.SameIdentity(identity) {
		t.Fatal("invalid checked GiST definition", idx.Name(), d)
	}
	e.Mu.Lock()
	state := cubeGiSTState{root: e.Storage.IndexRoots[idx.Address()], heap: e.Storage.Relations[parent.Address()]}
	frontier := e.Visibility.CommitSeq()
	e.Mu.Unlock()
	root, heap := state.root, state.heap
	if root == nil || heap == nil || root.Hash != nil || root.Gin != nil || root.Brin != nil || root.Bloom != nil ||
		root.RowEntries != nil || !index.ConstructionMatches(root, idx) || len(root.Entries) != len(want) {
		t.Fatalf("%s: expected %d exact logical GiST members, got %+v", idx.Name(), len(want), root)
	}
	key := d.Keys[0]
	typ := parent.Columns[1].Usage.Type
	if key.Derived == nil && key.Attribute != parent.Attributes[1] {
		t.Fatal("unexpected plain key attribute", key)
	}
	positions := make(map[int]storage.RowVersion, len(want))
	for pos, row := range heap.Versions {
		row = heap.Headers.Apply(row)
		if !visibility.LiveVersion(row, frontier, heap.Ends, nil) {
			continue
		}
		id, err := row.Values[0].Integer()
		if err != nil {
			t.Fatal(err)
		}
		_, member := want[id]
		if member {
			positions[pos] = row
		} else if d.Predicate == nil {
			t.Fatal("ordinary index lost live heap row", id)
		}
	}
	seen := make(map[int64]storage.IndexEntry, len(want))
	for _, entry := range root.Entries {
		row, ok := positions[entry.Position]
		if !ok || entry.Row != row.Row || entry.Version != row.Version || len(entry.Keys) != 1 {
			t.Fatal("entry does not identify a distinct live heap version", idx.Name(), entry)
		}
		delete(positions, entry.Position)
		id, _ := row.Values[0].Integer()
		if _, duplicate := seen[id]; duplicate {
			t.Fatal("multiple members for fixture ID", id)
		}
		value := sqltype.Null(typ)
		if text := want[id]; text != "" {
			var err error
			value, err = typ.Input(t.Context(), text, -1)
			if err != nil {
				t.Fatal(err)
			}
		}
		if !sqltype.SameDatum(entry.Keys[0], value) || key.Derived == nil && entry.Keys[0] != row.Values[1] {
			t.Fatal("member lost its original array shape, content or exact box", idx.Name(), id, entry.Keys[0])
		}
		if d.Predicate != nil && root.Membership[row.Row] != row.Version {
			t.Fatal("partial membership lost live version", idx.Name(), id)
		}
		seen[id] = entry
	}
	if len(positions) != 0 || len(seen) != len(want) {
		t.Fatal("heap and logical root disagree", idx.Name(), positions, seen)
	}
	return state, seen
}

func TestIntarrayGiSTLogicalMembership(t *testing.T) {
	e := engine.New()
	intarrayGiSTSetup(t, e)
	wide := intarrayGiSTArray(504)
	for _, q := range []string{
		"CREATE TABLE ia_rows(id integer, a integer[], payload integer[])",
		"INSERT INTO ia_rows VALUES(1,'{2,1,2}','{NULL}'),(2,'{2,1,2}',NULL),(3,'{}',NULL),(4,NULL,NULL),(5,'[0:1]={2,1}',NULL),(6,'{{2,1},{1,2}}',NULL)",
		"CREATE INDEX ia_rows_i ON ia_rows USING gist(a ia_root.gist__int_ops (numranges='1.5')) INCLUDE(payload)",
		"CREATE TABLE ia_wide(id integer, a integer[])",
		"INSERT INTO ia_wide VALUES(1,'" + wide + "')",
		"CREATE INDEX ia_wide_i ON ia_wide USING gist(a ia_root.gist__intbig_ops (siglen=1))",
	} {
		enginetest.Run(t, e, q)
	}
	parent, idx := gistCopyRelation(t, e, "ia_rows"), gistCopyRelation(t, e, "ia_rows_i")
	wideParent, wideIdx := gistCopyRelation(t, e, "ia_wide"), gistCopyRelation(t, e, "ia_wide_i")
	wideState, _ := intarrayGiSTMembership(t, e, wideParent, wideIdx, intarrayGiSTBigClass, map[int64]string{1: wide})
	defer cubeGiSTHoldRoot(t, wideState.root)()
	want := map[int64]string{1: "{2,1,2}", 2: "{2,1,2}", 3: "{}", 4: "", 5: "[0:1]={2,1}", 6: "{{2,1},{1,2}}"}
	original, first := intarrayGiSTMembership(t, e, parent, idx, intarrayGiSTRangeClass, want)
	defer cubeGiSTHoldRoot(t, original.root)()
	if first[1].Row == first[2].Row || first[1].Version == first[2].Version {
		t.Fatal("duplicate values collapsed into one membership")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	progress := &cubeGiSTCancelBuild{cancel: cancel}
	eval := &exec.Context{EvalStatement: exec.EvalStatement{Context: ctx, Catalog: e.CatalogRead()}}
	candidate, err := index.BuildRelationIndexRoot(eval, parent, idx, catalog.GistMethod, original.heap, &index.BuildCapture{Progress: progress})
	if !errors.Is(err, context.Canceled) || candidate != nil || progress.visited != 1 || progress.finished {
		t.Fatal("deterministic cancellation did not stop an actual GiST build", err, candidate, progress)
	}
	unchanged := func(wantState cubeGiSTState) {
		t.Helper()
		if state, _ := intarrayGiSTMembership(t, e, parent, idx, intarrayGiSTRangeClass, want); state != wantState {
			t.Fatal("failed or private work replaced committed heap/root")
		}
	}
	unchanged(original)

	enginetest.Run(t, e, "UPDATE ia_rows SET a='{3,2,1,3}' WHERE id=1")
	want[1] = "{3,2,1,3}"
	updated, second := intarrayGiSTMembership(t, e, parent, idx, intarrayGiSTRangeClass, want)
	if updated.root == original.root || second[1].Row != first[1].Row || second[1].Version == first[1].Version || second[2].Version != first[2].Version {
		t.Fatal("UPDATE did not advance exactly the changed live version")
	}
	defer cubeGiSTHoldRoot(t, updated.root)()
	enginetest.Run(t, e, "DELETE FROM ia_rows WHERE id=2")
	delete(want, 2)
	deleted, _ := intarrayGiSTMembership(t, e, parent, idx, intarrayGiSTRangeClass, want)
	if deleted.root == updated.root {
		t.Fatal("DELETE did not advance membership")
	}
	defer cubeGiSTHoldRoot(t, deleted.root)()

	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "BEGIN")
	enginetest.SessionSQL(t, s, "INSERT INTO ia_rows VALUES(7,'{3,1,2,3}','{NULL}')")
	private := s.Transactions.Writes[parent.Address()]
	if len(private) != 1 {
		t.Fatal("missing real transaction-private insertion", private)
	}
	produced, ok := private[0].IndexOutputs[idx.Address()]
	if !ok || !produced.Member || !index.OutputMatches(produced, idx) || len(produced.Keys) != 1 || produced.Keys[0] != private[0].Values[1] {
		t.Fatal("private plain insertion lacks its produced exact key", produced)
	}
	stagedRow := private[0]
	stagedRow.IndexOutputs = nil
	staged := map[ids.ObjectAddress][]storage.RowVersion{parent.Address(): {stagedRow}}
	privateView := e.CatalogRead()
	privateEval := &exec.Context{EvalStatement: exec.EvalStatement{Context: t.Context(), Catalog: privateView}}
	if err := index.ValidatePrivateExpressions(privateEval, privateView, staged, nil); err != nil {
		t.Fatal("fallback private producer rejected a valid key", err)
	}
	if output := staged[parent.Address()][0].IndexOutputs[idx.Address()]; !output.Member ||
		!index.OutputMatches(output, idx) || !slices.Equal(output.Keys, private[0].Values[1:2]) {
		t.Fatal("fallback private producer lost the exact key", output)
	}
	enginetest.SessionSQL(t, s, "SAVEPOINT ia_saved")
	intarrayGiSTReject(t, e, s, "INSERT INTO ia_rows VALUES(8,'{}',NULL),(9,'{1,2,3,4,1}',NULL) RETURNING id", "54000", intarrayGiSTTooBig(3, 4))
	enginetest.SessionSQL(t, s, "ROLLBACK TO ia_saved")
	intarrayGiSTReject(t, e, s, "UPDATE ia_rows SET a=CASE WHEN id=6 THEN '{1,2,3,4,NULL}'::integer[] ELSE '{8}'::integer[] END WHERE id IN (1,6) RETURNING id", "22004", intarrayGiSTNullError)
	enginetest.SessionSQL(t, s, "ROLLBACK TO ia_saved")
	if current := s.Transactions.Writes[parent.Address()]; len(current) != 1 || current[0].Version != private[0].Version {
		t.Fatal("rejected batch leaked private writes", current)
	}
	unchanged(deleted)
	enginetest.SessionSQL(t, s, "COMMIT")
	want[7] = "{3,1,2,3}"
	committed, third := intarrayGiSTMembership(t, e, parent, idx, intarrayGiSTRangeClass, want)
	if committed.root == deleted.root || third[7].Row != private[0].Row || third[7].Version != private[0].Version || &third[7].Keys[0] != &produced.Keys[0] {
		t.Fatal("Finish did not publish the surviving produced version/key", third[7], private[0])
	}
	intarrayGiSTReject(t, e, nil, "INSERT INTO ia_wide VALUES(2,'{NULL}') RETURNING id", "22004", intarrayGiSTNullError)
	if current, _ := intarrayGiSTMembership(t, e, wideParent, wideIdx, intarrayGiSTBigClass, map[int64]string{1: wide}); current != wideState {
		t.Fatal("unrelated or rejected writes advanced the signature publication")
	}

	enginetest.Run(t, e, "CREATE TABLE ia_partial(id integer, a integer[], payload integer[], active boolean)")
	enginetest.Run(t, e, "INSERT INTO ia_partial VALUES(1,'{NULL}',NULL,false),(2,'{2,1}','{NULL}',true)")
	partialParent := gistCopyRelation(t, e, "ia_partial")
	view := e.CatalogRead()
	beforeHeap, rootCount := e.Storage.Relations[partialParent.Address()], len(e.Storage.IndexRoots)
	partialSQL := "CREATE INDEX ia_partial_i ON ia_partial USING gist((a || '{}'::integer[]) ia_root.gist__int_ops(numranges=1)) INCLUDE(payload) WHERE active"
	intarrayGiSTReject(t, e, nil, partialSQL, "54000", intarrayGiSTTooBig(1, 2))
	if e.CatalogRead().State() != view.State() || e.Storage.Relations[partialParent.Address()] != beforeHeap || len(e.Storage.IndexRoots) != rootCount {
		t.Fatal("failed expression build published a catalog or storage change")
	}
	enginetest.Run(t, e, "UPDATE ia_partial SET a='{2,2}' WHERE id=2")
	enginetest.Run(t, e, partialSQL)
	partialIdx := gistCopyRelation(t, e, "ia_partial_i")
	if partialIdx.SQLIndex.Keys[0].Derived == nil || len(partialIdx.SQLIndex.Include) != 1 {
		t.Fatal("fixture did not build an expression with INCLUDE")
	}
	partialWant := map[int64]string{2: "{2,2}"}
	partial, _ := intarrayGiSTMembership(t, e, partialParent, partialIdx, intarrayGiSTRangeClass, partialWant)
	defer cubeGiSTHoldRoot(t, partial.root)()
	intarrayGiSTReject(t, e, nil, "UPDATE ia_partial SET active=true WHERE id=1 RETURNING id", "22004", intarrayGiSTNullError)
	if current, _ := intarrayGiSTMembership(t, e, partialParent, partialIdx, intarrayGiSTRangeClass, partialWant); current != partial {
		t.Fatal("failed partial-key update advanced the publication")
	}
	enginetest.Run(t, e, "INSERT INTO ia_partial VALUES(3,'{NULL}','{NULL}',false),(4,'{9,9}','{NULL}',true)")
	partialWant[4] = "{9,9}"
	intarrayGiSTMembership(t, e, partialParent, partialIdx, intarrayGiSTRangeClass, partialWant)
	enginetest.LockEmpty(t, e)
}

func TestIntarrayGiSTOptionCapture(t *testing.T) {
	e := engine.New()
	intarrayGiSTSetup(t, e)
	v := e.CatalogRead()
	rangeFact := intarrayGiSTClass(t, v, intarrayGiSTRangeClass)
	bigFact := intarrayGiSTClass(t, v, intarrayGiSTBigClass)
	rangeClass, _ := v.IndexClass(rangeFact.Address().ObjectID)
	bigClass, _ := v.IndexClass(bigFact.Address().ObjectID)
	raw := func(name, value string) []parser.ViewOption {
		return []parser.ViewOption{{Name: parser.Identifier{Text: name}, Value: value, HasValue: true}}
	}
	for _, tc := range []struct {
		class      sqltype.IndexClass
		name, text string
		value      int64
	}{
		{rangeClass, "numranges", "01", 1}, {rangeClass, "numranges", "1.5", 2},
		{rangeClass, "numranges", "100", 100}, {rangeClass, "numranges", "252", 252},
		{bigClass, "siglen", "1", 1}, {bigClass, "siglen", "0032", 26},
		{bigClass, "siglen", "252", 252}, {bigClass, "siglen", "2024", 2024},
	} {
		got, err := index.BindClassOptions(v, tc.class, raw(tc.name, tc.text))
		if want := (catalog.IndexClassOptions{Name: tc.name, Value: tc.value, Text: tc.text}); err != nil || got != want {
			t.Fatal(tc, got, err)
		}
	}
	for _, class := range []sqltype.IndexClass{rangeClass, bigClass} {
		if o, err := index.BindClassOptions(v, class, nil); o != (catalog.IndexClassOptions{}) || err != nil {
			t.Fatal("absent rule synthesized an explicit capture", o, err)
		}
	}
	_, err := index.BindClassOptions(v, bigClass, raw("numranges", "1"))
	intarrayGiSTError(t, err, "22023", `unrecognized parameter "numranges"`)
	_, err = index.BindClassOptions(v, rangeClass, raw("numranges=", "1"))
	intarrayGiSTError(t, err, "22023", `invalid option name "numranges=": must not contain "="`)
	_, err = index.BindClassOptions(v, rangeClass, append(raw("numranges", "1"), raw("numranges", "abc")...))
	intarrayGiSTError(t, err, "22023", `parameter "numranges" specified more than once`)
	for _, text := range []string{"NaN", "1kB", "2147483648"} {
		_, err := index.BindClassOptions(v, rangeClass, raw("numranges", text))
		intarrayGiSTError(t, err, "22023", `invalid value for integer option "numranges": `+text)
	}
	member, ok := v.FamilySupport(rangeFact.Family, 1007, 1007, 10)
	bigMember, bigOK := v.FamilySupport(bigFact.Family, 1007, 1007, 10)
	if !ok || !bigOK {
		t.Fatal("missing genuine options members", member, bigMember)
	}
	for _, alter := range []func(*catalog.State){
		func(state *catalog.State) { state.RemoveDescriptor(member.Address()) },
		func(state *catalog.State) {
			foreign := *member
			foreign.Function = bigMember.Function
			state.SetDescriptor(foreign.Address(), &foreign)
		},
		func(state *catalog.State) {
			foreign := *member
			foreign.Family = bigFact.Family
			state.SetDescriptor(foreign.Address(), &foreign)
		},
	} {
		state := catalog.CloneState(v.State())
		alter(state)
		changed := catalog.NewRead(v.CatalogOwner(), state)
		if got, err := index.BindClassOptions(changed, rangeClass, raw("numranges", "1")); err == nil || got != (catalog.IndexClassOptions{}) {
			t.Fatal("changed callback conferred option authority", got, err)
		}
	}
	alias := *rangeFact
	alias.ObjectAddress.ObjectID, alias.Default, alias.Origin, alias.Extension = 190001, false, nil, ids.ObjectAddress{}
	state := catalog.CloneState(v.State())
	state.SetDescriptor(alias.Address(), &alias)
	aliasView := catalog.NewRead(v.CatalogOwner(), state)
	lookalike, ok := aliasView.IndexClass(alias.Address().ObjectID)
	if !ok {
		t.Fatal("ordinary lookalike not available")
	}
	if _, err := index.BindClassOptions(aliasView, lookalike, raw("numranges", "1")); err == nil {
		t.Fatal("lookalike acquired stock options from matching spelling and family")
	}
	if got, err := index.BindClassOptions(v, rangeClass, raw("numranges", "1")); err != nil || got.Value != 1 {
		t.Fatal("held captured support changed", got, err)
	}

	for _, tc := range []struct {
		table, key string
		limit      int
	}{
		{"ia_default", "a", 199},
		{"ia_rounded", "a ia_root.gist__int_ops(numranges='1.5')", 3},
		{"ia_max", "a ia_root.gist__int_ops(numranges=252)", 503},
	} {
		enginetest.Run(t, e, "CREATE TABLE "+tc.table+"(id integer, a integer[])")
		enginetest.Run(t, e, "CREATE INDEX "+tc.table+"_i ON "+tc.table+" USING gist("+tc.key+")")
		accepted := intarrayGiSTArray(tc.limit)
		enginetest.Run(t, e, "INSERT INTO "+tc.table+" VALUES(1,'"+accepted+"')")
		parent, idx := gistCopyRelation(t, e, tc.table), gistCopyRelation(t, e, tc.table+"_i")
		want := map[int64]string{1: accepted}
		before, _ := intarrayGiSTMembership(t, e, parent, idx, intarrayGiSTRangeClass, want)
		intarrayGiSTReject(t, e, nil, "INSERT INTO "+tc.table+" VALUES(2,'"+intarrayGiSTArray(tc.limit+1)+"')", "54000", intarrayGiSTTooBig(tc.limit, tc.limit+1))
		if current, _ := intarrayGiSTMembership(t, e, parent, idx, intarrayGiSTRangeClass, want); before != current {
			t.Fatal("failed option-bound write published changes", tc)
		}
		if tc.limit == 3 {
			currentView := e.CatalogRead()
			compression, ok := currentView.FamilySupport(rangeFact.Family, 1007, 1007, 3)
			if !ok {
				t.Fatal("missing actual compression row")
			}
			loose := catalog.CloneState(currentView.State())
			loose.RemoveDescriptor(compression.Address())
			dWithoutCompression := *idx.SQLIndex
			dWithoutCompression.Keys = slices.Clone(dWithoutCompression.Keys)
			dWithoutCompression.Keys[0].ClassOptions = catalog.IndexClassOptions{Name: "numranges", Value: 1, Text: "1"}
			eval := &exec.Context{EvalStatement: exec.EvalStatement{Context: t.Context(), Catalog: catalog.NewRead(currentView.CatalogOwner(), loose)}}
			entries, err := index.BuildIndexEntries(eval, parent, &dWithoutCompression, before.heap, nil)
			if err != nil || len(entries) != 1 || !dWithoutCompression.RequiresInsertionOutput() {
				t.Fatal("admission flag acted as authority for an absent compression row", entries, err)
			}
			d := *idx.SQLIndex
			d.Keys = slices.Clone(d.Keys)
			d.Keys[0].ClassOptions.Value++
			eval.Catalog = currentView
			if got, err := index.BuildIndexEntries(eval, parent, &d, before.heap, nil); err == nil || got != nil {
				t.Fatal("builder trusted a stored capture inconsistent with its lexical text", got, err)
			}
		}
	}
}
