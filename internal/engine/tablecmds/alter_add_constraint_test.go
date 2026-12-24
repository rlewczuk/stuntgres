package tablecmds_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func alterConstraintOperation(t *testing.T, s *session.Session) *session.Operation {
	t.Helper()
	op, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(op.Done)
	return op
}
func alterConstraintExecuteScope(t *testing.T, e *core.Engine, s *session.Session, q string) (*core.StatementScope, error) {
	t.Helper()
	op := alterConstraintOperation(t, s)
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !scope.Finished {
			_ = scope.Finish(context.Canceled)
		}
	})
	raw, err := parser.Parse(q)
	if err == nil {
		_, err = scope.Execute(raw[0], 0, nil)
	}
	return scope, err
}
func alterConstraintDescriptor(t *testing.T, e *core.Engine, name string) *catalog.Relation {
	t.Helper()
	view := e.CatalogRead()
	return view.MustRelation(catalogRef(t, e, view, name).Address)
}

func TestAlterAddConstraintStableKeys(t *testing.T) {
	e := engine.New()
	s := sessionStart(t, e, nil)
	sessionSQL(t, s, "CREATE TABLE t(a INT UNIQUE,z INT,b INT)")
	sessionSQL(t, s, "ALTER TABLE t DROP z")
	original := alterConstraintDescriptor(t, e, "t")
	before, store := e.Catalog.State, e.Storage.Relations[original.Address()]
	op := alterConstraintOperation(t, s)
	auth, err := core.OperationAuthorization(op)
	if err != nil {
		t.Fatal(err)
	}
	stage := e.BeginCatalogStage(auth.Catalog)
	defer e.DiscardCatalogStage(stage)
	raw, err := parser.Parse("ALTER TABLE t ADD CONSTRAINT added UNIQUE(b,a)")
	if err != nil {
		t.Fatal(err)
	}
	next, err := tablecmds.StageAddedUnique(e, op, auth, stage, original, raw[0].(*parser.AlterTable).Actions[0].Unique)
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Constraints.Unique) != 2 || !slices.Equal(next.Constraints.Unique[1].Attributes, []int32{3, 1}) || next.Constraints.Unique[0].OID != original.Constraints.Unique[0].OID {
		t.Fatal("lost stable keys or incumbent group", next.Constraints.Unique)
	}
	added := next.Constraints.Unique[1]
	index := stage.Get(added.Index).(*catalog.Relation)
	if index.SQLIndex.Parent != next.Address() || index.SQLIndex.Constraint == nil || index.SQLIndex.Constraint.OID != added.OID {
		t.Fatal("missing reciprocal real index", added, index)
	}
	if _, err := e.ValidateCatalogStage(context.Background(), stage); err != nil {
		t.Fatal(err)
	}
	if e.Catalog.State != before || e.Storage.Relations[original.Address()] != store || len(original.Constraints.Unique) != 1 {
		t.Fatal("candidate changed borrowed catalog/storage")
	}
}

func TestAlterAddConstraintValidationSelection(t *testing.T) {
	e := engine.New()
	s := sessionStart(t, e, nil)
	sessionSQL(t, s, "CREATE TABLE t(a INT,b INT)")
	sessionSQL(t, s, "INSERT INTO t VALUES(NULL,1),(-1,1)")
	sessionSQL(t, s, "ALTER TABLE t ADD CONSTRAINT nn NOT NULL a NOT VALID,ADD CONSTRAINT ck CHECK(a>0) NOT VALID")
	d := alterConstraintDescriptor(t, e, "t")
	if d.Columns[0].Nullable || !d.Constraints.NotNull[0].NotValid || !d.Constraints.Check[0].NotValid {
		t.Fatal("invalid means unenforced or flags lost", d)
	}
	v := table.NewAlterRowValidator(d, "public")
	v.Checks = table.ValidCheckTraversal(d)
	if len(v.NotNull) != 0 || len(v.Checks.Constraints.Check) != 0 {
		t.Fatal("historical selection contains invalid jobs", v)
	}
	evaluation := exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1}}
	for _, row := range e.Storage.Relations[d.Address()].Versions {
		if err := v.Validate(row.Values, &evaluation); err != nil {
			t.Fatal(err)
		}
	}
	row := e.Storage.Relations[d.Address()].Versions[1]
	failed, err := table.ValidateCheckRow(d, row.Values, &evaluation)
	if err != nil || failed == nil || failed.Name != "ck" {
		t.Fatal("ordinary DML lost invalid CHECK enforcement", failed, err)
	}
	oldNN, oldCK := d.Constraints.NotNull[0].OID, d.Constraints.Check[0].OID
	sessionSQL(t, s, "ALTER TABLE t ALTER b TYPE BIGINT")
	unrelated := alterConstraintDescriptor(t, e, "t")
	if unrelated.Constraints.NotNull[0].OID != oldNN || unrelated.Constraints.Check[0].OID != oldCK {
		t.Fatal("unrelated TYPE recreated identity")
	}
	sessionSQL(t, s, "ALTER TABLE t ALTER a TYPE BIGINT")
	related := alterConstraintDescriptor(t, e, "t")
	if related.Constraints.NotNull[0].OID == oldNN || related.Constraints.Check[0].OID == oldCK || !related.Constraints.NotNull[0].NotValid || !related.Constraints.Check[0].NotValid {
		t.Fatal("affected rebuild lost identity/validity", related)
	}
	if d.Constraints.NotNull[0].OID != oldNN || d.Constraints.Check[0].OID != oldCK {
		t.Fatal("retained descriptor mutated")
	}
}

func TestAlterAddConstraintForeignKeyAdmission(t *testing.T) {
	e := engine.New()
	s := sessionStart(t, e, nil)
	sessionSQL(t, s, "CREATE TABLE t(a INT)")
	sessionSQL(t, s, "INSERT INTO t VALUES(1)")
	original := alterConstraintDescriptor(t, e, "t")
	scope, err := alterConstraintExecuteScope(t, e, s, "ALTER TABLE t ADD CONSTRAINT fk FOREIGN KEY(a) REFERENCES t(a),ADD CONSTRAINT key UNIQUE(a)")
	if err != nil {
		_ = scope.Finish(err)
		t.Fatal(err)
	}
	if len(tablecmds.ForeignKeysOrZero(scope).AlterKeys) != 1 || tablecmds.ForeignKeysOrZero(scope).AlterKeys[0].Target.Address != original.Address() || tablecmds.ForeignKeysOrZero(scope).AlterKeys[0].Index != (ids.ObjectAddress{}) {
		t.Fatal("invented preexisting self provider", tablecmds.ForeignKeysOrZero(scope).AlterKeys)
	}
	candidate := scope.StatementCatalog().Descriptors[original.Address()].(*catalog.Relation)
	if len(candidate.Constraints.ForeignKeys) != 1 || candidate.Constraints.ForeignKeys[0].Index != candidate.Constraints.Unique[0].Index {
		t.Fatal("FK did not bind completed real key", candidate)
	}
	foreignKeyHeldMode(t, e, e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), original.Address()), 0, scope.LockTicket, lock.AccessExclusive)
	if len(original.Constraints.ForeignKeys) != 0 || len(original.Constraints.Unique) != 0 {
		t.Fatal("published before Finish")
	}
	if err := scope.Finish(nil); err != nil {
		t.Fatal(err)
	}
	scope.Op.Done()
	lockEmpty(t, e)
}

func TestAlterAddConstraintAtomicity(t *testing.T) {
	e := engine.New()
	s := sessionStart(t, e, nil)
	sessionSQL(t, s, "CREATE TABLE t(a INT UNIQUE,b INT)")
	sessionSQL(t, s, "INSERT INTO t VALUES(1,1),(2,1)")
	original := alterConstraintDescriptor(t, e, "t")
	before, store := e.Catalog.State, e.Storage.Relations[original.Address()]
	root := e.Storage.IndexRoots[original.Constraints.Unique[0].Index]
	op := alterConstraintOperation(t, s)
	auth, err := core.OperationAuthorization(op)
	if err != nil {
		t.Fatal(err)
	}
	stage := e.BeginCatalogStage(auth.Catalog)
	defer e.DiscardCatalogStage(stage)
	raw, err := parser.Parse("ALTER TABLE t ADD CONSTRAINT bad UNIQUE(b)")
	if err != nil {
		t.Fatal(err)
	}
	next, err := tablecmds.StageAddedUnique(e, op, auth, stage, original, raw[0].(*parser.AlterTable).Actions[0].Unique)
	if err != nil {
		t.Fatal(err)
	}
	_, err = index.ValidateAlterIndexBuilds(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background(), Catalog: e.StageRead(stage)}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1}}, auth.View, core.DisclosureEnv(&auth), e.StageRead(stage), next, store, nil, nil, "public", sqltype.OutputEnvironment{}, nil, nil, []ids.ObjectAddress{next.Constraints.Unique[1].Index}, false, nil)
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != "23505" {
		t.Fatal("no real private root validation", err)
	}
	if e.Catalog.State != before || e.Storage.Relations[original.Address()] != store || e.Storage.IndexRoots[original.Constraints.Unique[0].Index] != root || len(original.Constraints.Unique) != 1 {
		t.Fatal("failed candidate changed catalog/roots")
	}
}

func TestAlterAddConstraintLocks(t *testing.T) {
	e := engine.New()
	a, b, c := sessionStart(t, e, nil), sessionStart(t, e, nil), sessionStart(t, e, nil)
	sessionSQL(t, c, "CREATE TABLE p(id INT PRIMARY KEY)")
	sessionSQL(t, c, "CREATE TABLE t(a INT)")
	ref := catalogRef(t, e, e.CatalogRead(), "t")
	before := e.Catalog.State
	tx := transactionBegin(t, a)
	sessionSQL(t, a, "LOCK TABLE t IN ACCESS EXCLUSIVE MODE")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := lockAsync(e, b, ctx, "ALTER TABLE t ADD CONSTRAINT fk FOREIGN KEY(a) REFERENCES p NOT VALID", false)
	joined := false
	defer func() {
		cancel()
		if !joined {
			lockAwait(t, done, context.Canceled)
		}
	}()
	lockPending(t, e, 1)
	lockState := e.Locks.Inspect()
	entry := lockState.Resources[lock.Resource{ObjectRef: ref}]
	queued := false
	if entry != nil {
		for _, request := range entry.Pending {
			queued = queued || !request.Terminal && request.Mode == lock.ShareRowExclusive && request.Ticket != a.Transactions.Ticket
		}
	}
	if !queued {
		t.Fatal("ADD FK did not queue its exact child table SRE request")
	}
	if e.Catalog.State != before {
		t.Fatal("queued candidate published")
	}
	cancel()
	lockAwait(t, done, context.Canceled)
	joined = true
	transactionEnd(t, a, tx, false)
	lockEmpty(t, e)
	tx = transactionBegin(t, b)
	sessionSQL(t, b, "ALTER TABLE t ADD CONSTRAINT fk FOREIGN KEY(a) REFERENCES p NOT VALID")
	foreignKeyHeldMode(t, e, ref, 0, b.Transactions.Ticket, lock.ShareRowExclusive)
	foreignKeyHeldMode(t, e, catalogRef(t, e, e.CatalogRead(), "p"), 0, b.Transactions.Ticket, lock.ShareRowExclusive)
	transactionEnd(t, b, tx, false)
	lockEmpty(t, e)
}

func TestAlterAddConstraintControls(t *testing.T) {
	e := engine.New()
	s := sessionStart(t, e, nil)
	for _, q := range []string{"CREATE TABLE p(id INT PRIMARY KEY)", "INSERT INTO p VALUES(1)", "CREATE TABLE t(a INT,b INT,pid INT)", "INSERT INTO t VALUES(0,NULL,9)", "ALTER TABLE t ADD CONSTRAINT ck CHECK(a>0) NO INHERIT NOT VALID,ADD CONSTRAINT nn NOT NULL b NOT VALID,ADD CONSTRAINT fk FOREIGN KEY(pid) REFERENCES p NOT VALID"} {
		sessionSQL(t, s, q)
	}
	var dump bytes.Buffer
	if err := engine.Dump(context.Background(), e, &dump); err != nil {
		t.Fatal(err)
	}
	text := dump.String()
	rowAt := strings.Index(text, `INSERT INTO "public"."t"`)
	for _, name := range []string{"ck", "nn", "fk"} {
		at := strings.Index(text, `ALTER TABLE "public"."t" ADD CONSTRAINT "`+name+`"`)
		if at <= rowAt {
			t.Fatal("invalid constraint precedes actual ordinary row", name, text)
		}
	}
	sourceState := e.Catalog.State
	source := alterConstraintDescriptor(t, e, "t")
	sourceStore := e.Storage.Relations[source.Address()]
	sourceNN, sourceCK, sourceFK := source.Constraints.NotNull[0].OID, source.Constraints.Check[0].OID, source.Constraints.ForeignKeys[0].OID
	op := alterConstraintOperation(t, s)
	auth, err := core.OperationAuthorization(op)
	if err != nil {
		t.Fatal(err)
	}
	malformed := e.BeginCatalogStage(auth.Catalog)
	invalid := *source
	invalid.Constraints.ForeignKeys = slices.Clone(source.Constraints.ForeignKeys)
	invalid.Constraints.ForeignKeys[0].Index = source.Address()
	if err := malformed.Replace(&invalid); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ValidateCatalogStage(context.Background(), malformed); err == nil {
		t.Fatal("NOT VALID bypassed actual supporting-index manifest validation")
	}
	e.DiscardCatalogStage(malformed)
	op.Done()
	if source.Constraints.ForeignKeys[0].Index == source.Address() || e.Catalog.State != sourceState || e.Storage.Relations[source.Address()] != sourceStore {
		t.Fatal("malformed stage changed borrowed source")
	}
	target := engine.New()
	owner := sessionStart(t, target, nil)
	sessionSQL(t, owner, "CREATE TABLE sentinel(a INT)")
	sessionSQL(t, owner, "INSERT INTO sentinel VALUES(91)")
	sentinel := alterConstraintDescriptor(t, target, "sentinel")
	before, store, epoch := target.Catalog.State, target.Storage.Relations[sentinel.Address()], target.Catalog.State.Epoch()
	if err := engine.Restore(context.Background(), target, strings.NewReader(text+"ALTER TABLE public.t ADD CONSTRAINT late FOREIGN KEY(pid) REFERENCES public.absent NOT VALID;")); err == nil {
		t.Fatal("late missing provider silently accepted")
	}
	if target.Catalog.State != before || target.Storage.Relations[sentinel.Address()] != store || target.Catalog.State.Epoch() != epoch {
		t.Fatal("failed import changed sentinel/incarnation")
	}
	if err := engine.Restore(context.Background(), target, strings.NewReader(text)); err != nil {
		t.Fatal(err)
	}
	restored := alterConstraintDescriptor(t, target, "t")
	if !restored.Constraints.NotNull[0].NotValid || !restored.Constraints.Check[0].NotValid || !restored.Constraints.ForeignKeys[0].NotValid || restored.Constraints.ForeignKeys[0].Target != alterConstraintDescriptor(t, target, "p").Address() {
		t.Fatal("remap lost validity/relationships", restored)
	}
	var again bytes.Buffer
	if err := engine.Dump(context.Background(), target, &again); err != nil {
		t.Fatal(err)
	}
	if again.String() != text {
		t.Fatal("noncanonical invalid replay", text, again.String())
	}
	if e.Catalog.State != sourceState || e.Storage.Relations[source.Address()] != sourceStore || alterConstraintDescriptor(t, e, "t") != source || source.Constraints.NotNull[0].OID != sourceNN || source.Constraints.Check[0].OID != sourceCK || source.Constraints.ForeignKeys[0].OID != sourceFK {
		t.Fatal("target import mutated borrowed source state/storage/identities")
	}
}

func catalogRef(t *testing.T, e *core.Engine, view catalog.Read, name string) ids.ObjectRef {
	t.Helper()
	e.Mu.Lock()
	ref, err := e.ResolveReference(catalogAuthorization(e, view), parser.ObjectName{Parts: []parser.Identifier{{Text: "public"}, {Text: name}}})
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func foreignKeyHeldMode(t *testing.T, e *core.Engine, ref ids.ObjectRef, row ids.RowID, ticket *lock.Ticket, want lock.Mode) {
	t.Helper()
	lockState := e.Locks.Inspect()
	entry := lockState.Resources[lock.Resource{ObjectRef: ref, Row: row}]
	var actual lock.Mode
	if entry != nil {
		actual = entry.Holders[ticket].Mode
	}
	if actual != want {
		t.Fatal("exact canonical parent row grant", ref, row, actual, want)
	}
}
