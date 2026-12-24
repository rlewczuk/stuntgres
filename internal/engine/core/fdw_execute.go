package core

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"
)

// Called at the common physical-target dispatch, after binding/ACL/read-only
// admission but before any physical data view or row-version acquisition.
func (e *Engine) executeForeignCommandAndUnlock(
	s *StatementScope,
	b analyze.Binding,
	execution *admittedCommand,
	parameters []sqltype.Value,
) (Result, error) {
	invoker := view.ViewWriteOf(b.ViewWrite).TargetPrincipal(execution.auth.View)
	var stock *dml.PostgresForeignWrite
	var uses []int
	if execution.postgresFDW {
		planned := dml.PlanPostgresForeignWrite(&b, execution.foreignOp)
		stock, uses = &planned, planned.ScanSlots
	}
	target, err := e.captureForeignSourceLocked(s, b.Ref, b.Relation, invoker, uses, plan.RowMark{})
	if err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	var inheritedForeign []dml.ForeignInheritedTarget
	var localSource *exec.Source
	var localSchema string
	needsTransmission := stock != nil
	if execution.foreignOp != catalog.ForeignInsert && len(s.InheritedTargets) != 0 {
		hasLocal := false
		for _, child := range s.InheritedTargets {
			if child.Relation.RelationKind == catalog.ForeignRelation {
				layout, layoutErr := catalog.InheritanceQueryLayout(b.Relation, child.Relation)
				if layoutErr != nil {
					e.Mu.Unlock()
					return Result{}, layoutErr
				}
				childStock, stockErr := fdw.RelationIsPostgresFDW(execution.auth.Catalog, child.Relation)
				if stockErr != nil {
					e.Mu.Unlock()
					return Result{}, stockErr
				}
				var childPostgres *dml.PostgresForeignWrite
				var childUses []int
				if childStock {
					planned := dml.PlanPostgresForeignChildWrite(&b, child.Ref, child.Relation, layout, execution.foreignOp)
					childPostgres, childUses = &planned, planned.ScanSlots
					needsTransmission = true
				}
				capturedChild, captureErr := e.captureForeignSourceLocked(s, child.Ref, child.Relation, invoker, childUses, plan.RowMark{})
				if captureErr != nil {
					e.Mu.Unlock()
					return Result{}, captureErr
				}
				inheritedForeign = append(inheritedForeign, dml.ForeignInheritedTarget{
					Ref:      child.Ref,
					Relation: child.Relation,
					Layout:   layout,
					Foreign:  capturedChild.Foreign,
					Postgres: childPostgres,
				})
			} else if child.Relation.RelationKind == catalog.TableRelation {
				hasLocal = true
				if err := e.CaptureCheckCommentSnapshotLocked(s, child.Relation); err != nil {
					e.Mu.Unlock()
					return Result{}, err
				}
			}
		}
		if hasLocal {
			refs := s.Command.TargetRefs(b.Ref, b.Relation)
			dataView, viewErr := s.AcquireDataViewsLocked(e, refs)
			if viewErr != nil {
				e.Mu.Unlock()
				return Result{}, viewErr
			}
			localSource, err = s.Command.CaptureSource(s.Op.Context(), dataView, b)
			if err != nil {
				e.Mu.Unlock()
				return Result{}, err
			}
			borrowQueryAuthority(localSource, s)
			e.initializeTemporarySourceLocked(s, localSource)
			e.captureReadSourcesLocked(s, localSource)
			localSchema = execution.auth.Catalog.Get(b.Relation.Namespace()).Name()
		}
	}
	inputs, err := e.CaptureQuerySourcesRelock(s, b.QuerySources, len(b.QuerySources) == 0)
	if err == nil && b.Returning != nil {
		err = e.CaptureCommentSnapshotLocked(s)
	}
	e.Mu.Unlock()
	if err != nil {
		if inputs != nil {
			inputs.Close()
		}
		if localSource != nil {
			localSource.Close()
		}
		return Result{}, err
	}
	s.ReleaseReplacementRead()
	host := s.WriteHost()
	var transmission sqltype.OutputEnvironment
	if needsTransmission {
		_, transmission = host.Environments()
		transmission = postgresFDWOutput(execution.auth, transmission)
	}
	outcome, err := dml.ExecuteForeign(host, dml.ForeignCommand{
		Binding: b, Op: execution.foreignOp, Foreign: target.Foreign, Inputs: inputs, Parameters: parameters,
		Evaluation: execution.evaluation, QueryRoot: execution.queryRoot,
		Catalog: execution.auth.Catalog, Expressions: execution.expressions,
		Postgres: stock, PostgresOutput: transmission,
		InheritedForeign:  inheritedForeign,
		LocalSource:       localSource,
		LocalSchema:       localSchema,
		DefaultOccurrence: execution.evaluation.DefaultOccurrence,
	})
	if err != nil {
		return Result{}, err
	}
	return outcomeResult(outcome), nil
}

func postgresFDWOutput(auth AuthorizationView, output sqltype.OutputEnvironment) sqltype.OutputEnvironment {
	// Only the spelling authority changes. Keep the actual session's type I/O,
	// and let the stock provider set the transmission formats on its copy.
	path := []ids.ObjectAddress{{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}}
	p := &parallelPresentation{catalog: auth.Catalog, roles: auth.Roles, path: path, collations: path, quoteAll: output.QuoteAllIdentifiers}
	output.Regclass, output.Regtype, output.Regproc = p, p, p
	output.Operator, output.Regcollation, output.RegTS = p, p, p
	return output
}

// foreignTableScope is the statement's foreign-table slot: the foreign scan
// owner and cursor, the FDW participants and modifications of this statement,
// and the hold-cursor promotions owned by this completion.
type foreignTableScope struct {
	holder         *exec.ForeignScanHolder
	cursor         *sqlCursor
	statements     []*fdw.Participant
	admissions     []foreignSourceAdmission
	modifications  []*fdw.Modification
	holdPromotions []*sqlCursor // Exact new promotions owned by this completion.
}

// Successful membership is local to this statement, never retained on a source
// or participant. A distinct captured source/effective caller must still admit.
type foreignSourceAdmission struct {
	source      *exec.ForeignQuerySource
	role        uint32
	participant *fdw.Participant
}

// foreignTables returns the statement's foreignTables slot, allocating it on first use.
func (s *StatementScope) foreignTables() *foreignTableScope {
	if s.foreignTablesSlot == nil {
		s.foreignTablesSlot = new(foreignTableScope)
	}
	return s.foreignTablesSlot
}

// foreignTablesOrZero reads the foreignTables slot; a nil slot reads as zero.
func (s *StatementScope) foreignTablesOrZero() foreignTableScope {
	if s.foreignTablesSlot == nil {
		return foreignTableScope{}
	}
	return *s.foreignTablesSlot
}

// takeHolder detaches the statement's foreign scan holder, if any.
func (f *foreignTableScope) takeHolder() *exec.ForeignScanHolder {
	if f == nil {
		return nil
	}
	owner := f.holder
	f.holder = nil
	return owner
}

// clearStatements forgets the statement's foreign participants.
func (f *foreignTableScope) clearStatements() {
	if f != nil {
		f.statements = nil
		f.admissions = nil
	}
}

// clearHoldPromotions forgets this completion's hold-cursor promotions.
func (f *foreignTableScope) clearHoldPromotions() {
	if f != nil {
		f.holdPromotions = nil
	}
}

// The setters below install a value, allocating the slot only for a
// non-nil value: a missing slot already reads as nil.

func (s *StatementScope) setForeignStatements(statements []*fdw.Participant) {
	if statements != nil || s.foreignTablesSlot != nil {
		f := s.foreignTables()
		f.statements, f.admissions = statements, nil
	}
}

func (s *StatementScope) setForeignHoldPromotions(promotions []*sqlCursor) {
	if promotions != nil || s.foreignTablesSlot != nil {
		s.foreignTables().holdPromotions = promotions
	}
}

func (s *StatementScope) setForeignCursor(cursor *sqlCursor) {
	if cursor != nil || s.foreignTablesSlot != nil {
		s.foreignTables().cursor = cursor
	}
}

type foreignRoutineLexical struct {
	holder *exec.ForeignScanHolder
	cursor *sqlCursor
}

func (f *foreignTableScope) saveRoutineLexical() foreignRoutineLexical {
	if f == nil {
		return foreignRoutineLexical{}
	}
	return foreignRoutineLexical{holder: f.holder, cursor: f.cursor}
}

func (f *foreignTableScope) restoreRoutineLexical(saved foreignRoutineLexical) {
	if f == nil {
		return
	}
	f.holder, f.cursor = saved.holder, saved.cursor
}

// restoreForeignLexical installs the scan owner and cursor saved around a SQL
// routine body; restoring empty values never allocates the slot.
func (s *StatementScope) restoreForeignLexical(saved foreignRoutineLexical) {
	if saved.holder != nil || saved.cursor != nil || s.foreignTablesSlot != nil {
		s.foreignTables().restoreRoutineLexical(saved)
	}
}
