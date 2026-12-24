package tablecmds_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestUsingIndexBlockedCancellation(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "prepared"}[prepared], func(t *testing.T) {
			e, waiter, parent, idx := usingIndexUnitFixture(t)
			holder := sessionStart(t, e, nil)
			tx := transactionBegin(t, holder)
			ref := catalogRef(t, e, e.CatalogRead(), "t")
			if err := e.Locks.Acquire(context.Background(), holder.Transactions.Ticket, lock.Resource{ObjectRef: ref}, lock.AccessShare); err != nil {
				t.Fatal(err)
			}
			catalog, store, root := e.Catalog.State, e.Storage.Relations[parent.Address()], e.Storage.IndexRoots[idx.Address()]
			entries := slices.Clone(root.Entries)
			for i := range entries {
				entries[i].Keys = slices.Clone(entries[i].Keys)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			var notices []sqlstate.Error
			go func() {
				op, err := waiter.Acquire(ctx)
				if err == nil {
					alter := usingIndexUnitAlter(true)
					if prepared {
						_, err = e.Describe(op, alter)
					}
					if err == nil {
						_, err = e.Execute(op, alter, 0, nil)
					}
					notices = op.DetachNotices()
					op.Done()
				}
				done <- err
			}()
			// Existing lock-manager seam observes actual blocked admission,
			// not a sleep or an already-canceled request.
			lockPending(t, e, 1)
			select {
			case err := <-done:
				t.Fatal("AX waiter completed before cancellation", err)
			default:
			}
			cancel()
			lockAwait(t, done, context.Canceled)
			lockPending(t, e, 0)
			if len(notices) != 0 {
				t.Fatal("blocked cancellation emitted attachment notices", notices)
			}
			if waiter.TransactionState() != session.TxIdle || e.Catalog.State != catalog || e.Storage.Relations[parent.Address()] != store || e.Storage.IndexRoots[idx.Address()] != root || !reflect.DeepEqual(root.Entries, entries) || len(parent.Constraints.Unique) != 0 || idx.SQLIndex.Constraint != nil {
				t.Fatal("blocked cancellation leaked state or aborted connection")
			}
			transactionEnd(t, holder, tx, false)
			lockEmpty(t, e)
			usingIndexUnitExecute(t, e, waiter, usingIndexUnitAlter(true))
			attached := primaryKeyUnitRelation(t, e, "owned")
			if attached.Address() != idx.Address() || !index.BackingConstraintPresent(primaryKeyUnitRelation(t, e, "t"), attached) || e.Storage.Relations[parent.Address()] != store || e.Storage.IndexRoots[idx.Address()] != root {
				t.Fatal("same-session retry lost original group/root")
			}
			if usingIndexUnitExecute(t, e, waiter, primaryKeyUnitInsert(3)).Count != 1 {
				t.Fatal("same-session producer remained canceled")
			}
			lockEmpty(t, e)
		})
	}
}

// Package-entry fixtures use independently built ASTs, not driver SQL. Catalog,
// providers, committed rows, baseline roots and transaction owners are real.
func usingIndexUnitExecute(t *testing.T, e *core.Engine, s *session.Session, statement parser.Statement) core.Result {
	t.Helper()
	op, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	result, err := e.Execute(op, statement, 0, nil)
	if err != nil || result.Rows != nil {
		t.Fatal(result, err)
	}
	return result
}
func usingIndexUnitTable(name string) *parser.CreateTable {
	table := primaryKeyUnitCreate(name, "unused")
	table.Elements = table.Elements[:3]
	return table
}
func usingIndexUnitSeed(t *testing.T, e *core.Engine, s *session.Session) (*catalog.Relation, *catalog.Relation) {
	t.Helper()
	usingIndexUnitExecute(t, e, s, usingIndexUnitTable("t"))
	for _, a := range []int64{1, 2} {
		if r := usingIndexUnitExecute(t, e, s, primaryKeyUnitInsert(a)); r.Count != 1 {
			t.Fatal(r)
		}
	}
	usingIndexUnitExecute(t, e, s, &parser.CreateIndex{Name: parser.Identifier{Text: "prebuilt"}, Table: primaryKeyUnitName("t"), Method: "btree", Unique: true, Keys: []parser.IndexKey{{Column: parser.Identifier{Text: "a"}}, {Column: parser.Identifier{Text: "b"}}}, Include: []parser.IndexKey{{Column: parser.Identifier{Text: "secret"}}}})
	usingIndexUnitExecute(t, e, s, &parser.CreateIndex{Name: parser.Identifier{Text: "sibling"}, Table: primaryKeyUnitName("t"), Method: "btree", Keys: []parser.IndexKey{{Column: parser.Identifier{Text: "b"}}}})
	return primaryKeyUnitRelation(t, e, "t"), primaryKeyUnitRelation(t, e, "prebuilt")
}
func usingIndexUnitFixture(t *testing.T) (*core.Engine, *session.Session, *catalog.Relation, *catalog.Relation) {
	t.Helper()
	e := engine.New()
	s := sessionStart(t, e, nil)
	parent, index := usingIndexUnitSeed(t, e, s)
	return e, s, parent, index
}
func usingIndexUnitAlter(primary bool) *parser.AlterTable {
	return &parser.AlterTable{Name: primaryKeyUnitName("t"), Actions: []parser.AlterTableAction{{Action: parser.AddUsingIndex, Constraint: parser.Identifier{Text: "owned"}, UsingIndex: &parser.UsingIndexConstraint{Name: parser.Identifier{Text: "owned"}, Index: parser.Identifier{Text: "prebuilt"}, Primary: primary}}}}
}

func TestUsingIndexEligibility(t *testing.T) {
	e, s, parent, idx := usingIndexUnitFixture(t)
	raw := &parser.UsingIndexConstraint{Pos: parser.Position{Character: 17}}
	attributes, err := index.UsingIndexEligibility(e.CatalogRead(), parent, idx, raw)
	if err != nil || !slices.Equal(attributes, parent.Attributes[:2]) {
		t.Fatal(attributes, err)
	}
	// Invalid plus nonunique is a valid ready-invalid native descriptor. Its
	// earlier invalid-state diagnostic must not become a nonunique diagnosis.
	invalid := *idx
	definition := *idx.SQLIndex
	definition.Valid, definition.Unique = false, false
	invalid.SQLIndex = &definition
	if err := index.ValidateIndexDefinition(e.CatalogRead(), &invalid); err != nil {
		t.Fatal(err)
	}
	_, err = index.UsingIndexEligibility(e.CatalogRead(), parent, &invalid, raw)
	nullCountUnitDiagnostic(t, err, sqlstate.Error{Code: "55000", Message: `index "prebuilt" is not valid`, Position: "17"})
	// Real associated input wins over its wrong-parent relationship.
	other := primaryKeyUnitCreate("other", "other_pk")
	usingIndexUnitExecute(t, e, s, other)
	owned := primaryKeyUnitRelation(t, e, "other_pk")
	_, err = index.UsingIndexEligibility(e.CatalogRead(), parent, owned, raw)
	nullCountUnitDiagnostic(t, err, sqlstate.Error{Code: "55000", Message: `index "other_pk" is already associated with a constraint`, Position: "17"})
	// Compose independently bound, provider-valid expression and predicate
	// definitions to cover the public concurrent-partial setup boundary privately.
	a := parser.ColumnExpr{Name: primaryKeyUnitName("a")}
	one := parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Integer: 1}}
	zero := parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Integer: 0}}
	usingIndexUnitExecute(t, e, s, &parser.CreateIndex{Name: parser.Identifier{Text: "expression"}, Table: primaryKeyUnitName("t"), Method: "btree", Unique: true, Concurrent: parser.Position{Character: 1}, Keys: []parser.IndexKey{{Expression: parser.OperatorExpr{Name: primaryKeyUnitName("+"), Args: []parser.Expr{a, one}}}}})
	usingIndexUnitExecute(t, e, s, &parser.CreateIndex{Name: parser.Identifier{Text: "partial"}, Table: primaryKeyUnitName("t"), Method: "btree", Keys: []parser.IndexKey{{Column: parser.Identifier{Text: "a"}}}, Predicate: parser.OperatorExpr{Name: primaryKeyUnitName(">"), Args: []parser.Expr{a, zero}}})
	expression := primaryKeyUnitRelation(t, e, "expression")
	partial := primaryKeyUnitRelation(t, e, "partial")
	combined := *expression
	combinedDefinition := *expression.SQLIndex
	combinedDefinition.Predicate = partial.SQLIndex.Predicate
	combined.SQLIndex = &combinedDefinition
	if err := index.ValidateIndexDefinition(e.CatalogRead(), &combined); err != nil {
		t.Fatal(err)
	}
	_, err = index.UsingIndexEligibility(e.CatalogRead(), parent, &combined, raw)
	nullCountUnitDiagnostic(t, err, sqlstate.Error{Code: "42809", Message: `index "expression" contains expressions`, Detail: "Cannot create a primary key or unique constraint using such an index.", Position: "17"})
	nonunique := combined
	nonuniqueDefinition := combinedDefinition
	nonuniqueDefinition.Unique = false
	nonunique.SQLIndex = &nonuniqueDefinition
	if err := index.ValidateIndexDefinition(e.CatalogRead(), &nonunique); err != nil {
		t.Fatal(err)
	}
	_, err = index.UsingIndexEligibility(e.CatalogRead(), parent, &nonunique, raw)
	nullCountUnitDiagnostic(t, err, sqlstate.Error{Code: "42809", Message: `"expression" is not a unique index`, Detail: "Cannot create a primary key or unique constraint using such an index.", Position: "17"})
	// Actual HASH rejects at nonunique. Do not manufacture a unique HASH provider
	// to exercise PostgreSQL's later, native-public-unreachable method branch.
	usingIndexUnitExecute(t, e, s, &parser.CreateIndex{Name: parser.Identifier{Text: "hashed"}, Table: primaryKeyUnitName("t"), Method: "hash", Keys: []parser.IndexKey{{Column: parser.Identifier{Text: "a"}}}})
	hashed := primaryKeyUnitRelation(t, e, "hashed")
	_, err = index.UsingIndexEligibility(e.CatalogRead(), parent, hashed, raw)
	nullCountUnitDiagnostic(t, err, sqlstate.Error{Code: "42809", Message: `"hashed" is not a unique index`, Detail: "Cannot create a primary key or unique constraint using such an index.", Position: "17"})
	if idx.SQLIndex.Constraint != nil || !idx.SQLIndex.Valid || !idx.SQLIndex.Unique || len(parent.Constraints.Unique) != 0 {
		t.Fatal("eligibility mutated source")
	}
}

func TestUsingIndexImmutableGroup(t *testing.T) {
	for _, primary := range []bool{false, true} {
		t.Run(map[bool]string{false: "unique", true: "primary"}[primary], func(t *testing.T) {
			e, s, _, idx := usingIndexUnitFixture(t)
			// Existing NN and descriptor comment are created through their existing real
			// providers; the public COMMENT ON INDEX witness lives in reference/admin.
			usingIndexUnitExecute(t, e, s, &parser.AlterTable{Name: primaryKeyUnitName("t"), Actions: []parser.AlterTableAction{{Action: parser.SetNotNull, Column: parser.Identifier{Text: "a"}}}})
			copyIndex := *idx
			copyIndex.ObjectRevision++
			copyIndex.Comment = "retained backing comment"
			stage := e.BeginCatalogStage(e.CatalogRead())
			defer e.DiscardCatalogStage(stage)
			if err := stage.Replace(&copyIndex); err != nil {
				t.Fatal(err)
			}
			prepared, err := e.ValidateCatalogStage(context.Background(), stage)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := publishCatalog(e, prepared, core.PublishToken{Epoch: e.Catalog.State.Epoch()}); err != nil {
				t.Fatal(err)
			}
			parent := primaryKeyUnitRelation(t, e, "t")
			idx = primaryKeyUnitRelation(t, e, "prebuilt")
			sibling := primaryKeyUnitRelation(t, e, "sibling")
			store, root, siblingRoot := e.Storage.Relations[parent.Address()], e.Storage.IndexRoots[idx.Address()], e.Storage.IndexRoots[sibling.Address()]
			sourceColumns, sourceNN := slices.Clone(parent.Columns), slices.Clone(parent.Constraints.NotNull)
			sourceEntries := slices.Clone(root.Entries)
			for i := range sourceEntries {
				sourceEntries[i].Keys = slices.Clone(sourceEntries[i].Keys)
			}
			usingIndexUnitExecute(t, e, s, usingIndexUnitAlter(primary))
			next := primaryKeyUnitRelation(t, e, "t")
			attached := primaryKeyUnitRelation(t, e, "owned")
			if next == parent || attached == idx || next.Address() != parent.Address() || attached.Address() != idx.Address() || e.Storage.Relations[parent.Address()] != store || e.Storage.IndexRoots[idx.Address()] != root || e.Storage.IndexRoots[sibling.Address()] != siblingRoot || e.Catalog.State.Get(sibling.Address()) != sibling {
				t.Fatal("metadata attachment copied/reminted storage, roots or sibling")
			}
			if len(next.Constraints.Unique) != 1 || next.Constraints.Unique[0].OID == 0 || next.Constraints.Unique[0].Index != idx.Address() || !index.BackingConstraintPresent(next, attached) || attached.SQLIndex.Constraint.Primary != primary || attached.Comment != idx.Comment || attached.Owner != idx.Owner || attached.Namespace() != idx.Namespace() {
				t.Fatal("nonreciprocal or lossy attachment")
			}
			if &next.Attributes[0] != &parent.Attributes[0] || &attached.SQLIndex.Keys[0] != &idx.SQLIndex.Keys[0] || &attached.SQLIndex.Include[0] != &idx.SQLIndex.Include[0] || !reflect.DeepEqual(root.Entries, sourceEntries) {
				t.Fatal("copied or mutated immutable vectors/root entries")
			}
			if !reflect.DeepEqual(parent.Columns, sourceColumns) || !reflect.DeepEqual(parent.Constraints.NotNull, sourceNN) || len(parent.Constraints.Unique) != 0 || idx.Name() != "prebuilt" || idx.SQLIndex.Constraint != nil {
				t.Fatal("source descriptor changed")
			}
			if next.Constraints.NotNull[0].OID != sourceNN[0].OID || next.Columns[2].Nullable != true {
				t.Fatal("lost existing NN or included payload became NN")
			}
			if primary && (len(next.Constraints.NotNull) != 2 || next.Columns[0].Nullable || next.Columns[1].Nullable) {
				t.Fatal("missing key-only NN")
			}
			if !primary && len(next.Constraints.NotNull) != 1 {
				t.Fatal("UNIQUE added NN")
			}
			usingIndexUnitExecute(t, e, s, &parser.CreateTable{Name: primaryKeyUnitName("copied"), Elements: []parser.TableElement{{Like: &parser.TableLike{Name: primaryKeyUnitName("t"), Options: []parser.LikeOption{{Name: "all", Including: true}}}}}})
			copied := primaryKeyUnitRelation(t, e, "copied")
			copiedIndex := e.Catalog.State.MustRelation(copied.Constraints.Unique[0].Index)
			if copiedIndex.Address() == attached.Address() || copied.Constraints.Unique[0].OID == next.Constraints.Unique[0].OID || copiedIndex.Comment != attached.Comment || !index.BackingConstraintPresent(copied, copiedIndex) || e.Storage.IndexRoots[copiedIndex.Address()] == root || len(e.Storage.IndexRoots[copiedIndex.Address()].Entries) != 0 || e.Catalog.State.Get(attached.Address()) != attached || e.Storage.IndexRoots[attached.Address()] != root {
				t.Fatal("LIKE lost backing metadata, reused identity/data or mutated source")
			}
		})
	}
}

func TestUsingIndexCombinedTypeAttachment(t *testing.T) {
	for _, primary := range []bool{false, true} {
		for _, change := range []struct {
			column, target string
			slot           int
			usage          sqltype.ID
		}{{"a", "bigint", 0, sqltype.Int8}, {"secret", "varchar", 2, sqltype.VarChar}} {
			for _, typeFirst := range []bool{false, true} {
				for _, collision := range []bool{false, true} {
					name := map[bool]string{false: "unique", true: "primary"}[primary] + "/" + change.column + "/" + map[bool]string{false: "attach_first", true: "type_first"}[typeFirst] + "/" + map[bool]string{false: "success", true: "collision"}[collision]
					t.Run(name, func(t *testing.T) {
						e, s, parent, idx := usingIndexUnitFixture(t)
						if collision {
							usingIndexUnitExecute(t, e, s, usingIndexUnitTable("owned"))
						}
						catalog, store, root := e.Catalog.State, e.Storage.Relations[parent.Address()], e.Storage.IndexRoots[idx.Address()]
						entries := slices.Clone(root.Entries)
						for i := range entries {
							entries[i].Keys = slices.Clone(entries[i].Keys)
						}
						alter := usingIndexUnitAlter(primary)
						typeAction := parser.AlterTableAction{Action: parser.AlterColumnType, Column: parser.Identifier{Text: change.column}, TypeName: parser.TypeName{Name: change.target}}
						if typeFirst {
							alter.Actions = append([]parser.AlterTableAction{typeAction}, alter.Actions...)
						} else {
							alter.Actions = append(alter.Actions, typeAction)
						}
						op, err := s.Acquire(context.Background())
						if err != nil {
							t.Fatal(err)
						}
						result, err := e.Execute(op, alter, 0, nil)
						op.Done()
						if collision {
							var diagnostic *sqlstate.Error
							if !errors.As(err, &diagnostic) || diagnostic.Code != "42P07" || diagnostic.Message != `relation "owned" already exists` {
								t.Fatal(result, err)
							}
							if e.Catalog.State != catalog || e.Storage.Relations[parent.Address()] != store || e.Storage.IndexRoots[idx.Address()] != root || !reflect.DeepEqual(root.Entries, entries) || primaryKeyUnitRelation(t, e, "prebuilt") != idx {
								t.Fatal("failed combined TYPE attachment published a candidate")
							}
							retry := usingIndexUnitAlter(primary)
							retry.Actions[0].Constraint = parser.Identifier{}
							retry.Actions[0].UsingIndex.Name = parser.Identifier{}
							usingIndexUnitExecute(t, e, s, retry)
							if primaryKeyUnitRelation(t, e, "prebuilt").Address() != idx.Address() {
								t.Fatal("collision retired the original index")
							}
							return
						}
						if err != nil || result.Rows != nil || result.Count != 0 {
							t.Fatal(result, err)
						}
						current, backing := primaryKeyUnitRelation(t, e, "t"), primaryKeyUnitRelation(t, e, "owned")
						if current.Address() != parent.Address() || backing.Address() == idx.Address() || !index.BackingConstraintPresent(current, backing) || len(current.Constraints.Unique) != 1 || current.Constraints.Unique[0].Index != backing.Address() || current.Columns[change.slot].Usage.Type.ID() != change.usage || backing.Columns[change.slot].Usage.Type.ID() != change.usage || len(e.Storage.IndexRoots[backing.Address()].Entries) != 2 {
							t.Fatal("combined TYPE attachment lost reminted reciprocal identity, type or rows")
						}
						if len(parent.Constraints.Unique) != 0 || idx.SQLIndex.Constraint != nil || idx.Columns[change.slot].Usage.Type.ID() == change.usage || !reflect.DeepEqual(root.Entries, entries) {
							t.Fatal("combined TYPE attachment mutated original descriptors/root")
						}
						if primary && (current.Columns[0].Nullable || current.Columns[1].Nullable || !current.Columns[2].Nullable) {
							t.Fatal("combined TYPE attachment lost key-only NN")
						}
						if usingIndexUnitExecute(t, e, s, primaryKeyUnitInsert(3)).Count != 1 {
							t.Fatal("combined TYPE attachment lost healthy producer")
						}
					})
				}
			}
		}
	}
}

func TestUsingIndexPrivateOverlay(t *testing.T) {
	t.Run("metadata_only_commit", func(t *testing.T) {
		e, s, parent, idx := usingIndexUnitFixture(t)
		store, root := e.Storage.Relations[parent.Address()], e.Storage.IndexRoots[idx.Address()]
		entries := slices.Clone(root.Entries)
		for i := range entries {
			entries[i].Keys = slices.Clone(entries[i].Keys)
		}
		tx := transactionBegin(t, s)
		usingIndexUnitExecute(t, e, s, usingIndexUnitAlter(true))
		if _, exists := s.Transactions.Journal().Storage[parent.Address()]; exists {
			t.Fatal("metadata attachment registered an index rebuild shape")
		}
		if index.JournalIndexesOrZero(s.Transactions.Journal()).UniqueRoots[idx.Address()] != nil || e.Storage.IndexRoots[idx.Address()] != root || e.Storage.Relations[parent.Address()] != store || len(parent.Constraints.Unique) != 0 {
			t.Fatal("metadata attachment copied a private baseline or leaked")
		}
		if !transactionEnd(t, s, tx, true).Committed {
			t.Fatal("metadata commit rolled back")
		}
		current := primaryKeyUnitRelation(t, e, "owned")
		if current.Address() != idx.Address() || !index.BackingConstraintPresent(primaryKeyUnitRelation(t, e, "t"), current) || e.Storage.IndexRoots[idx.Address()] != root || e.Storage.Relations[parent.Address()] != store || !reflect.DeepEqual(root.Entries, entries) {
			t.Fatal("metadata-only commit rebuilt roots/storage or changed entries")
		}
	})
	e, s, parent, idx := usingIndexUnitFixture(t)
	committedStore, committedRoot := e.Storage.Relations[parent.Address()], e.Storage.IndexRoots[idx.Address()]
	tx := transactionBegin(t, s)
	usingIndexUnitExecute(t, e, s, &parser.AlterTable{Name: primaryKeyUnitName("t"), Actions: []parser.AlterTableAction{{Action: parser.AlterColumnType, Column: parser.Identifier{Text: "a"}, TypeName: parser.TypeName{Name: "bigint"}}}})
	earlier := s.Transactions.Journal()
	privateRoot := index.JournalIndexesOrZero(earlier).UniqueRoots[idx.Address()]
	privateStore := earlier.Storage[parent.Address()].Shape.Replacement
	if privateRoot == nil || privateRoot == committedRoot || privateStore == nil {
		t.Fatal("real prior TYPE roots absent")
	}
	usingIndexUnitExecute(t, e, s, &parser.SavepointControl{Kind: parser.CreateSavepoint, Name: parser.Identifier{Text: "before"}})
	usingIndexUnitExecute(t, e, s, usingIndexUnitAlter(true))
	attached := s.Transactions.Journal()
	if attached == earlier || index.JournalIndexesOrZero(attached).UniqueRoots[idx.Address()] != privateRoot || attached.Storage[parent.Address()].Shape.Replacement != privateStore || earlier.Descriptors[idx.Address()].(*catalog.Relation).SQLIndex.Constraint != nil || attached.Originals[parent.Address()] != parent || attached.Originals[idx.Address()] != idx || e.Catalog.State.Get(parent.Address()) != parent || e.Catalog.State.Get(idx.Address()) != idx {
		t.Fatal("private attachment copied roots, changed originals or leaked")
	}
	usingIndexUnitExecute(t, e, s, &parser.SavepointControl{Kind: parser.CreateSavepoint, Name: parser.Identifier{Text: "attached"}})
	usingIndexUnitExecute(t, e, s, &parser.AlterTableRenameConstraint{Name: primaryKeyUnitName("t"), Constraint: parser.Identifier{Text: "owned"}, NewName: parser.Identifier{Text: "later"}})
	if attached.Descriptors[idx.Address()].Name() != "owned" || s.Transactions.Journal().Descriptors[idx.Address()].Name() != "later" {
		t.Fatal("rename mutated saved overlay")
	}
	usingIndexUnitExecute(t, e, s, &parser.SavepointControl{Kind: parser.RollbackSavepoint, Name: parser.Identifier{Text: "attached"}})
	if s.Transactions.Journal() != attached {
		t.Fatal("savepoint did not restore exact attachment overlay")
	}
	usingIndexUnitExecute(t, e, s, &parser.SavepointControl{Kind: parser.RollbackSavepoint, Name: parser.Identifier{Text: "before"}})
	if s.Transactions.Journal() != earlier || earlier.Descriptors[idx.Address()].Name() != "prebuilt" {
		t.Fatal("attachment rollback lost prior private roots")
	}
	usingIndexUnitExecute(t, e, s, usingIndexUnitAlter(true))
	if !transactionEnd(t, s, tx, true).Committed {
		t.Fatal("commit rolled back")
	}
	current := primaryKeyUnitRelation(t, e, "owned")
	// Earlier TYPE, not attachment, legitimately reconstructs at final publication.
	committed := e.Storage.IndexRoots[idx.Address()]
	if current.Address() != idx.Address() || committed == committedRoot || len(committed.Entries) != 2 || committed.Entries[0].Keys[0].Type().ID() != sqltype.Int8 || e.Storage.Relations[parent.Address()] != privateStore || len(parent.Constraints.Unique) != 0 || len(committedRoot.Entries) != 2 || len(committedStore.Versions) != 2 {
		t.Fatal("TYPE/attachment commit lost its real data or mutated old snapshot")
	}
}

func TestUsingIndexPublicationFences(t *testing.T) {
	for _, phase := range []string{"validation", "finish"} {
		for _, change := range []string{"cancel", "reset", "restore", "collision", "parent_descriptor", "index_descriptor", "authorization"} {
			t.Run(phase+"/"+change, func(t *testing.T) {
				e, s, parent, index := usingIndexUnitFixture(t)
				store, root := e.Storage.Relations[parent.Address()], e.Storage.IndexRoots[index.Address()]
				var dump bytes.Buffer
				if err := engine.Dump(context.Background(), e, &dump); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				mutate := func() {
					switch change {
					case "cancel":
						cancel()
					case "reset":
						if err := engine.Reset(context.Background(), e); err != nil {
							t.Fatal(err)
						}
						usingIndexUnitSeed(t, e, sessionStart(t, e, nil))
					case "restore":
						if err := engine.Restore(context.Background(), e, bytes.NewReader(dump.Bytes())); err != nil {
							t.Fatal(err)
						}
					case "collision":
						usingIndexUnitExecute(t, e, sessionStart(t, e, nil), usingIndexUnitTable("owned"))
					case "parent_descriptor", "index_descriptor":
						original := parent
						if change == "index_descriptor" {
							original = index
						}
						e.Mu.Lock()
						copyDescriptor := *original
						copyDescriptor.ObjectRevision++
						copyDescriptor.Comment = "concurrent replacement"
						state := catalog.CloneState(e.Catalog.State)
						state.SetDescriptor(original.Address(), &copyDescriptor)
						e.Catalog.PublishLocked(state)
						e.Mu.Unlock()
					case "authorization":
						usingIndexUnitExecute(t, e, sessionStart(t, e, nil), &parser.CreateRole{Name: parser.Identifier{Text: "changed_authority"}, DefaultLogin: true})
					}
				}
				provider := e.Catalog.Providers[ids.RelationClassID]
				if phase == "validation" {
					var once sync.Once
					e.Catalog.Providers[ids.RelationClassID] = alterDropProvider{Provider: provider, callback: func() { once.Do(func() { e.Catalog.Providers[ids.RelationClassID] = provider; mutate() }) }}
				}
				op, err := s.Acquire(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer op.Done()
				scope, err := e.StartStatement(op)
				if err != nil {
					t.Fatal(err)
				}
				_, err = scope.Execute(usingIndexUnitAlter(true), 0, nil)
				if phase == "finish" {
					if err != nil {
						scope.Finish(err)
						t.Fatal(err)
					}
					mutate()
				}
				err = scope.Finish(err)
				if err == nil {
					t.Fatal("publication fence missing")
				}
				if change == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if change == "reset" || change == "restore" {
					if !errors.Is(err, ids.ErrCatalogReplaced) {
						t.Fatal(err)
					}
					current := primaryKeyUnitRelation(t, e, "t")
					standalone := primaryKeyUnitRelation(t, e, "prebuilt")
					if len(current.Constraints.Unique) != 0 || len(current.Constraints.NotNull) != 0 || standalone.SQLIndex.Constraint != nil {
						t.Fatal("old candidate leaked into replacement epoch")
					}
					return
				}
				if change != "index_descriptor" && e.Catalog.State.Get(index.Address()) != index || change != "parent_descriptor" && e.Catalog.State.Get(parent.Address()) != parent || e.Storage.Relations[parent.Address()] != store || e.Storage.IndexRoots[index.Address()] != root || len(parent.Constraints.Unique) != 0 || len(parent.Constraints.NotNull) != 0 || index.SQLIndex.Constraint != nil {
					t.Fatal("failed publication leaked an attachment, NN, storage or root")
				}
				liveParent := e.Catalog.State.MustRelation(parent.Address())
				liveIndex := e.Catalog.State.MustRelation(index.Address())
				if len(liveParent.Constraints.Unique) != 0 || len(liveParent.Constraints.NotNull) != 0 || liveIndex.SQLIndex.Constraint != nil || liveIndex.Name() != "prebuilt" {
					t.Fatal("replacement descriptor retained failed candidate")
				}
			})
		}
	}
	t.Run("successful_finish_no_retroactive_cancel", func(t *testing.T) {
		e, s, parent, idx := usingIndexUnitFixture(t)
		root := e.Storage.IndexRoots[idx.Address()]
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		op, err := s.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer op.Done()
		scope, err := e.StartStatement(op)
		if err != nil {
			t.Fatal(err)
		}
		_, err = scope.Execute(usingIndexUnitAlter(true), 0, nil)
		if err = scope.Finish(err); err != nil {
			t.Fatal(err)
		}
		cancel()
		if primaryKeyUnitRelation(t, e, "owned").Address() != idx.Address() || !index.BackingConstraintPresent(primaryKeyUnitRelation(t, e, "t"), primaryKeyUnitRelation(t, e, "owned")) || e.Storage.IndexRoots[idx.Address()] != root || len(parent.Constraints.Unique) != 0 {
			t.Fatal("successful effect undone by later cancellation")
		}
	})
}

func TestUsingIndexIncludeLifecycle(t *testing.T) {
	t.Run("semantic_var_like", usingIndexUnitVarLifecycle)
	e, s, _, index := usingIndexUnitFixture(t)
	usingIndexUnitExecute(t, e, s, usingIndexUnitAlter(true))
	parent := primaryKeyUnitRelation(t, e, "t")
	constraint := parent.Constraints.Unique[0]
	if len(constraint.Attributes) != 2 || len(index.SQLIndex.Include) != 1 {
		t.Fatal("INCLUDE entered conkey")
	}
	for _, entry := range e.Storage.IndexRoots[index.Address()].Entries {
		if len(entry.Keys) != 2 {
			t.Fatal("INCLUDE entered equality root")
		}
	}
	edges, err := pgcatalog.CollectDepend(context.Background(), e.CatalogRead(), core.NewCatalogRuntime(core.CatalogRuntimeFields{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, attribute := range parent.Attributes {
		target := parent.Address()
		target.SubID = attribute
		if !slices.Contains(edges, pgcatalog.DependEdge{Dependent: ids.ObjectAddress{ClassID: 2606, ObjectID: constraint.OID}, Referenced: target, DepType: 'a'}) {
			t.Fatal("missing key/include auto dependency", target)
		}
	}
	usingIndexUnitExecute(t, e, s, &parser.AlterTableRenameColumn{Name: primaryKeyUnitName("t"), Column: parser.Identifier{Text: "secret"}, NewName: parser.Identifier{Text: "current_secret"}})
	renamed := primaryKeyUnitRelation(t, e, "t")
	oldIndex := primaryKeyUnitRelation(t, e, "owned")
	oldNN := slices.Clone(renamed.Constraints.NotNull)
	if oldIndex.Columns[2].Name != "secret" {
		t.Fatal("rename changed physical backing label")
	}
	if text, err := (stored.Deparser{Catalog: e.CatalogRead()}).UniqueConstraintSQL(renamed, &renamed.Constraints.Unique[0]); err != nil || text != "PRIMARY KEY (a, b) INCLUDE (current_secret)" {
		t.Fatal(text, err)
	}
	usingIndexUnitExecute(t, e, s, &parser.AlterTable{Name: primaryKeyUnitName("t"), Actions: []parser.AlterTableAction{{Action: parser.AlterColumnType, Column: parser.Identifier{Text: "current_secret"}, TypeName: parser.TypeName{Name: "varchar"}}}})
	typed := primaryKeyUnitRelation(t, e, "t")
	backing := primaryKeyUnitRelation(t, e, "owned")
	if typed.Address() != renamed.Address() || typed.Constraints.Unique[0].OID == constraint.OID || backing.Address() == oldIndex.Address() || !reflect.DeepEqual(typed.Constraints.NotNull, oldNN) || backing.Columns[2].Usage.Type.ID() != sqltype.VarChar || backing.Columns[2].Name != "current_secret" || backing.Columns[2].OriginTable != uint32(backing.Address().ObjectID) || oldIndex.Columns[2].Usage.Type.ID() != sqltype.Text || len(e.Storage.IndexRoots[backing.Address()].Entries) != 2 {
		t.Fatal("INCLUDE TYPE did not rebuild reciprocal current metadata immutably")
	}
	usingIndexUnitExecute(t, e, s, &parser.AlterTable{Name: primaryKeyUnitName("t"), Actions: []parser.AlterTableAction{{Action: parser.DropColumn, Column: parser.Identifier{Text: "current_secret"}, Mode: parser.DropRestrict}}})
	dropped := primaryKeyUnitRelation(t, e, "t")
	if len(dropped.Constraints.Unique) != 0 || !reflect.DeepEqual(dropped.Constraints.NotNull, oldNN) || len(dropped.Columns) != 2 || dropped.Columns[0].Nullable || dropped.Columns[1].Nullable || e.Catalog.State.Get(backing.Address()) != nil || e.Storage.IndexRoots[backing.Address()] != nil || len(typed.Constraints.Unique) != 1 {
		t.Fatal("INCLUDE DROP retained group or removed key NN/mutated source")
	}
}

func usingIndexUnitVarLifecycle(t *testing.T) {
	e, s, _, _ := usingIndexUnitFixture(t)
	usingIndexUnitExecute(t, e, s, &parser.DropIndex{Names: []parser.ObjectName{primaryKeyUnitName("prebuilt")}})
	usingIndexUnitExecute(t, e, s, &parser.CreateIndex{Name: parser.Identifier{Text: "prebuilt"}, Table: primaryKeyUnitName("t"), Method: "btree", Unique: true, Concurrent: parser.Position{Character: 1}, Keys: []parser.IndexKey{{Expression: parser.ColumnExpr{Name: primaryKeyUnitName("a")}}}, Include: []parser.IndexKey{{Column: parser.Identifier{Text: "secret"}}}})
	// CREATE deliberately normalizes a bare Var to a plain attribute. Bind the
	// typed expression through its real provider and publish that valid derived
	// representation explicitly, rather than depending on incidental parser shape.
	parentInput := primaryKeyUnitRelation(t, e, "t")
	primitive := primaryKeyUnitRelation(t, e, "prebuilt")
	bindOp, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	auth, err := core.OperationAuthorization(bindOp)
	if err != nil {
		bindOp.Done()
		t.Fatal(err)
	}
	e.Mu.Lock()
	rawExpression := parser.ColumnExpr{Name: primaryKeyUnitName("a")}
	transformed, err := tablecmds.TransformIndexExpression(e, bindOp, sqltype.InputEnvironment{}, auth, parentInput, rawExpression, nil)
	var derived *catalog.DerivedIndexKey
	if err == nil {
		derived, _, err = tablecmds.CompleteIndexExpression(tablecmds.TableHost{core.DDLHost{E: e, Op: bindOp}}, auth, parentInput, rawExpression, transformed)
	}
	e.Mu.Unlock()
	bindOp.Done()
	if err != nil {
		t.Fatal(err)
	}
	candidate := *primitive
	candidate.ObjectRevision++
	definition := *primitive.SQLIndex
	definition.Keys = slices.Clone(definition.Keys)
	definition.Keys[0].Attribute, definition.Keys[0].Derived = 0, derived
	candidate.SQLIndex = &definition
	stage := e.BeginCatalogStage(e.CatalogRead())
	defer e.DiscardCatalogStage(stage)
	if err := stage.Replace(&candidate); err != nil {
		t.Fatal(err)
	}
	prepared, err := e.ValidateCatalogStage(context.Background(), stage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publishCatalog(e, prepared, core.PublishToken{Epoch: e.Catalog.State.Epoch()}); err != nil {
		t.Fatal(err)
	}
	source := primaryKeyUnitRelation(t, e, "prebuilt")
	if source.SQLIndex.Keys[0].Attribute != 0 || source.SQLIndex.Keys[0].Derived == nil {
		t.Fatal("not a real bound semantic Var")
	}
	usingIndexUnitExecute(t, e, s, usingIndexUnitAlter(true))
	parent := primaryKeyUnitRelation(t, e, "t")
	keyParent := parent
	usingIndexUnitExecute(t, e, s, &parser.AlterTable{Name: primaryKeyUnitName("t"), Actions: []parser.AlterTableAction{{Action: parser.AlterColumnType, Column: parser.Identifier{Text: "a"}, TypeName: parser.TypeName{Name: "bigint"}}}})
	parent = primaryKeyUnitRelation(t, e, "t")
	keyBacking := primaryKeyUnitRelation(t, e, "owned")
	if keyBacking.Address() == source.Address() || parent.Constraints.Unique[0].OID == keyParent.Constraints.Unique[0].OID || parent.Constraints.NotNull[0].OID == keyParent.Constraints.NotNull[0].OID || keyBacking.SQLIndex.Keys[0].Attribute != 0 || keyBacking.SQLIndex.Keys[0].Derived.Execution.ResultUsage().Type.ID() != sqltype.Int8 || keyBacking.Columns[0].Usage.Type.ID() != sqltype.Int8 || source.Columns[0].Usage.Type.ID() != sqltype.Int4 {
		t.Fatal("semantic Var key TYPE lost fresh identity/usage or mutated source")
	}
	if !slices.Equal(parent.Constraints.Unique[0].Attributes, parent.Attributes[:1]) {
		t.Fatal("semantic Var not mapped into conkey")
	}
	usingIndexUnitExecute(t, e, s, &parser.CreateTable{Name: primaryKeyUnitName("copied"), Elements: []parser.TableElement{{Like: &parser.TableLike{Name: primaryKeyUnitName("t"), Options: []parser.LikeOption{{Name: "all", Including: true}}}}}})
	copied := primaryKeyUnitRelation(t, e, "copied")
	copyIndex := e.Catalog.State.MustRelation(copied.Constraints.Unique[0].Index)
	copyRoot := e.Storage.IndexRoots[copyIndex.Address()]
	if copyIndex.Address() == keyBacking.Address() || copyIndex.SQLIndex.Keys[0].Attribute != 0 || copyIndex.SQLIndex.Keys[0].Derived == nil || copyIndex.SQLIndex.Keys[0].Derived.Execution.ResultUsage().Type.ID() != sqltype.Int8 || !index.BackingConstraintPresent(copied, copyIndex) || len(copyRoot.Entries) != 0 {
		t.Fatal("LIKE did not independently remap actual Var/include metadata")
	}
	usingIndexUnitExecute(t, e, s, &parser.AlterTable{Name: primaryKeyUnitName("t"), Actions: []parser.AlterTableAction{{Action: parser.AlterColumnType, Column: parser.Identifier{Text: "secret"}, TypeName: parser.TypeName{Name: "varchar"}}}})
	typed := primaryKeyUnitRelation(t, e, "t")
	current := primaryKeyUnitRelation(t, e, "owned")
	if current.Address() == keyBacking.Address() || current.SQLIndex.Keys[0].Attribute != 0 || !slices.Equal(typed.Constraints.Unique[0].Attributes, typed.Attributes[:1]) || !reflect.DeepEqual(typed.Constraints.NotNull, parent.Constraints.NotNull) || current.Columns[1].Usage.Type.ID() != sqltype.VarChar || copyIndex.Columns[1].Usage.Type.ID() != sqltype.Text {
		t.Fatal("semantic Var/include TYPE lost independent key or NN mapping")
	}
	usingIndexUnitExecute(t, e, s, &parser.DropTable{Names: []parser.ObjectName{primaryKeyUnitName("t")}, Mode: parser.DropRestrict})
	insert := primaryKeyUnitInsert(3)
	insert.Name = primaryKeyUnitName("copied")
	if result := usingIndexUnitExecute(t, e, s, insert); result.Count != 1 {
		t.Fatal(result)
	}
	op, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	_, err = e.Execute(op, insert, 0, nil)
	nullCountUnitDiagnostic(t, err, sqlstate.Error{Code: "23505", Message: `duplicate key value violates unique constraint "` + copied.Constraints.Unique[0].Name + `"`, Detail: "Key (a)=(3) already exists.", Schema: "public", Table: "copied", Constraint: copied.Constraints.Unique[0].Name})
	if len(copyRoot.Entries) != 0 || len(e.Storage.IndexRoots[copyIndex.Address()].Entries) != 1 || len(source.SQLIndex.Include) != 1 || source.SQLIndex.Constraint != nil {
		t.Fatal("copy enforcement mutated held source/baseline")
	}
}

func TestUsingIndexRestoreGeneration(t *testing.T) {
	e, s, _, _ := usingIndexUnitFixture(t)
	usingIndexUnitExecute(t, e, s, usingIndexUnitAlter(true))
	var dump bytes.Buffer
	if err := engine.Dump(context.Background(), e, &dump); err != nil {
		t.Fatal(err)
	}
	// Deliberately diverge after Dump so success cannot be a no-op replay.
	usingIndexUnitExecute(t, e, s, primaryKeyUnitInsert(3))
	before := e.CatalogRead()
	parent, idx := primaryKeyUnitRelation(t, e, "t"), primaryKeyUnitRelation(t, e, "owned")
	parentRef, indexRef := catalogRef(t, e, before, "t"), catalogRef(t, e, before, "owned")
	constraintRef := parentRef.Domain().Ref(before.Epoch(), ids.ObjectAddress{ClassID: 2606, ObjectID: parent.Constraints.Unique[0].OID})
	store, root := e.Storage.Relations[parent.Address()], e.Storage.IndexRoots[idx.Address()]
	versions := slices.Clone(store.Versions)
	columns, constraints := slices.Clone(parent.Columns), slices.Clone(parent.Constraints.Unique)
	entries := slices.Clone(root.Entries)
	for i := range entries {
		entries[i].Keys = slices.Clone(entries[i].Keys)
	}
	if len(entries) != 3 {
		t.Fatal("missing changed pre-Restore data", len(entries))
	}
	if err := engine.Restore(context.Background(), e, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	after := e.CatalogRead()
	current, backing := primaryKeyUnitRelation(t, e, "t"), primaryKeyUnitRelation(t, e, "owned")
	if len(current.Constraints.Unique) != 1 || current.Constraints.Unique[0].OID == 0 || current.Constraints.Unique[0].OID == current.Address().ObjectID || current.Constraints.Unique[0].OID == backing.Address().ObjectID {
		t.Fatal("Restore lost valid cross-object constraint identity", current.Constraints.Unique)
	}
	currentParentRef, currentIndexRef := catalogRef(t, e, after, "t"), catalogRef(t, e, after, "owned")
	currentConstraintRef := currentParentRef.Domain().Ref(after.Epoch(), ids.ObjectAddress{ClassID: 2606, ObjectID: current.Constraints.Unique[0].OID})
	if after.Epoch() != before.Epoch()+1 || currentParentRef == parentRef || currentIndexRef == indexRef || currentConstraintRef == constraintRef || current.Address() != parent.Address() {
		t.Fatal("Restore did not establish fresh group generation at retained parent", before.Epoch(), after.Epoch(), constraintRef, currentConstraintRef)
	}
	if current == parent || backing == idx || e.Storage.Relations[current.Address()] == store || e.Storage.IndexRoots[backing.Address()] == root || len(e.Storage.IndexRoots[backing.Address()].Entries) != 2 || !index.BackingConstraintPresent(current, backing) {
		t.Fatal("Restore transplanted old descriptor/storage/root or lost reciprocal data")
	}
	if current.Columns[0].Nullable || current.Columns[1].Nullable || !current.Columns[2].Nullable || len(backing.SQLIndex.Keys) != 2 || len(backing.SQLIndex.Include) != 1 {
		t.Fatal("Restore lost key-only NN or physical INCLUDE")
	}
	if before.Get(parent.Address()) != parent || before.Get(idx.Address()) != idx || !reflect.DeepEqual(parent.Columns, columns) || !reflect.DeepEqual(parent.Constraints.Unique, constraints) || !reflect.DeepEqual(store.Versions, versions) || !reflect.DeepEqual(root.Entries, entries) {
		t.Fatal("Restore mutated captured predecessor generation")
	}
	var redump bytes.Buffer
	if err := engine.Dump(context.Background(), e, &redump); err != nil || redump.String() != dump.String() {
		t.Fatal("Restore failed canonical roundtrip", err, redump.String())
	}
	// The real old session now targets new storage, and the discarded key is reusable.
	usingIndexUnitExecute(t, e, s, primaryKeyUnitInsert(3))
	if len(e.Storage.IndexRoots[backing.Address()].Entries) != 3 || !reflect.DeepEqual(root.Entries, entries) {
		t.Fatal("retained session did not target fresh enforcement root")
	}
}
