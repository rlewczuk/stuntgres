package tablecmds

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// alterMiscActions maps an action kind to its step in the misc pass, which runs
// in statement order after every ADD definition exists. A kind without an entry
// has no misc step.
var alterMiscActions = [parser.DropColumnDefault + 1]parser.AlterTableActionKind{
	parser.SetRelationOptions:         parser.SetRelationOptions,
	parser.ResetRelationOptions:       parser.SetRelationOptions,
	parser.ClusterOn:                  parser.ClusterOn,
	parser.SetWithoutCluster:          parser.ClusterOn,
	parser.SetReplicaIdentity:         parser.SetReplicaIdentity,
	parser.EnableTrigger:              parser.EnableTrigger,
	parser.DisableTrigger:             parser.EnableTrigger,
	parser.EnableReplicaTrigger:       parser.EnableTrigger,
	parser.EnableAlwaysTrigger:        parser.EnableTrigger,
	parser.SetColumnStatistics:        parser.SetColumnStatistics,
	parser.SetColumnOptions:           parser.SetColumnStatistics,
	parser.ResetColumnOptions:         parser.SetColumnStatistics,
	parser.SetStorage:                 parser.SetStorage,
	parser.SetCompression:             parser.SetStorage,
	parser.EnableRule:                 parser.EnableRule,
	parser.DisableRule:                parser.EnableRule,
	parser.EnableReplicaRule:          parser.EnableRule,
	parser.EnableAlwaysRule:           parser.EnableRule,
	parser.AlterConstraint:            parser.AlterConstraint,
	parser.AlterConstraintInherit:     parser.AlterConstraint,
	parser.AlterConstraintTiming:      parser.AlterConstraint,
	parser.AlterConstraintEnforcement: parser.AlterConstraint,
	parser.ValidateConstraint:         parser.ValidateConstraint,
}

// runMisc runs the misc pass.
func (r *alterTableRun) runMisc(actions []parser.AlterTableAction, statementOnly bool) error {
	for _, action := range actions {
		if err := r.op.Context().Err(); err != nil {
			return err
		}
		if int(action.Action) >= len(alterMiscActions) || alterMiscActions[action.Action] == 0 {
			continue
		}
		var err error
		switch alterMiscActions[action.Action] {
		case parser.SetRelationOptions:
			err = r.miscRelationOptions(action)
		case parser.ClusterOn:
			err = r.miscCluster(action)
		case parser.SetReplicaIdentity:
			err = r.miscReplicaIdentity(action)
		case parser.EnableTrigger:
			err = r.miscTriggerMode(action, statementOnly)
		case parser.SetColumnStatistics:
			err = r.miscColumnStatistics(action)
		case parser.SetStorage:
			err = r.miscColumnStorage(action)
		case parser.EnableRule:
			err = r.miscRuleMode(action)
		case parser.AlterConstraint:
			err = r.miscAlterConstraint(action, statementOnly)
		case parser.ValidateConstraint:
			err = r.miscValidateConstraint(action)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *alterTableRun) miscRelationOptions(action parser.AlterTableAction) error {
	var err error
	if !r.materializedOptions {
		return nil
	}
	before := r.next
	r.next, err = table.RelationOptionsCandidate(r.next, action)
	if err != nil {
		return err
	}
	if len(action.Options) != 0 {
		if err = r.stage.SepgsqlPostAlter(r.next, r.next.Address(), false); err != nil {
			return err
		}
	}
	inheritancePlan(r.scope).RecordAction(before, r.next, action)
	return nil
}

func (r *alterTableRun) miscCluster(action parser.AlterTableAction) error {
	var err error
	r.next, err = table.ClusterCandidate(core.DDLHost{E: r.e, CatalogStage: r.stage}, r.old, r.next, action)
	if err != nil {
		return err
	}
	return nil
}

func (r *alterTableRun) miscReplicaIdentity(action parser.AlterTableAction) error {
	var err error
	if err := r.stage.ReplaceDescriptor(r.next, false, false); err != nil {
		return err
	}
	r.next, err = stageReplicaIdentity(r.e, r.stage, r.next, action)
	if err != nil {
		return err
	}
	return nil
}

func (r *alterTableRun) miscTriggerMode(action parser.AlterTableAction, statementOnly bool) error {
	var err error
	if err := r.stage.ReplaceDescriptor(r.next, false, false); err != nil {
		return err
	}
	only := statementOnly
	if state := inheritancePlan(r.scope); state != nil && !state.Descendant {
		only = state.Only
	}
	r.next, err = stageTriggerMode(r.e, r.scope, r.auth, r.stage, r.next, action, only)
	if err != nil {
		return err
	}
	return nil
}

func (r *alterTableRun) miscColumnStatistics(action parser.AlterTableAction) error {
	var err error
	before := r.next
	r.next, err = table.ColumnStatisticsCandidate(r.next, action)
	if err != nil {
		return err
	}
	if action.Action == parser.SetColumnStatistics && action.StatisticsTarget > 10000 {
		r.op.EmitNotice(
			session.LevelWarning,
			sqlstate.Error{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "22023", Message: "lowering statistics target to 10000"},
		)
	}
	address := r.next.Address()
	address.SubID = r.next.Attributes[r.next.Index[action.Column.Text]]
	if err = r.stage.SepgsqlPostAlter(r.next, address, false); err != nil {
		return err
	}
	inheritancePlan(r.scope).RecordAction(before, r.next, action)
	return nil
}

func (r *alterTableRun) miscColumnStorage(action parser.AlterTableAction) error {
	var err error
	before := r.next
	var slot int
	r.e.Mu.Lock()
	r.next, slot, err = table.ColumnStorageCandidate(r.stage.StageRead(), r.auth, r.next, action)
	r.e.Mu.Unlock()
	if err == nil {
		err = stageColumnStorageIndexes(r.stage, r.next, slot, action.Action)
	}
	if err != nil {
		return err
	}
	address := r.next.Address()
	address.SubID = r.next.Attributes[slot]
	if err = r.stage.SepgsqlPostAlter(r.next, address, false); err != nil {
		return err
	}
	inheritancePlan(r.scope).RecordAction(before, r.next, action)
	return nil
}

func (r *alterTableRun) miscRuleMode(action parser.AlterTableAction) error {
	var err error
	r.next, err = table.RuleModeCandidate(r.next, action)
	if err != nil {
		return err
	}
	if err = r.stage.SepgsqlPostAlter(r.next, r.next.Address(), false); err != nil {
		return err
	}
	return nil
}

func (r *alterTableRun) miscAlterConstraint(action parser.AlterTableAction, statementOnly bool) error {
	var err error
	if parser.IsAlterConstraint(action.Action) {
		only := statementOnly
		if plan := inheritancePlan(r.scope); plan != nil {
			only = plan.Only && !plan.Descendant
		}
		if err := table.CheckAlterConstraint(r.next, action, only); err != nil {
			return err
		}
		if action.InheritabilitySet {
			before := r.next
			r.next, err = table.AlterConstraintInheritCandidate(r.next, action.Constraint.Text, action.NoInherit)
			if err != nil {
				return err
			}
			inheritancePlan(r.scope).RecordAction(before, r.next, action)
		}
		if action.Action == parser.AlterConstraint || action.InheritabilitySet && !action.EnforcementSet && !action.DeferrabilitySet && !action.InitiallySet {
			return nil
		}
	}
	if parser.IsAlterConstraint(action.Action) && (action.DeferrabilitySet || action.InitiallySet) && !action.EnforcementSet {
		r.next, err = table.AlterConstraintTimingCandidate(r.next, action.Constraint.Text, action.Deferrable, action.InitiallyDeferred)
		if err != nil {
			return err
		}
		return nil
	}
	if parser.IsAlterConstraint(action.Action) && action.EnforcementSet {
		var scan *catalog.ForeignKeyConstraint
		before := r.next
		r.e.Mu.Lock()
		r.next, scan, err = table.EnforceConstraintCandidate(core.DDLHost{E: r.e, CatalogStage: r.stage}, r.next, action.Constraint.Text, action.NotEnforced)
		r.e.Mu.Unlock()
		if err != nil {
			return err
		}
		if scan != nil {
			r.foreignKeyHistory = append(r.foreignKeyHistory, table.AlterForeignKeyScan{ForeignKeyConstraint: *scan})
		}
		if r.next != before && action.NotEnforced {
			for _, key := range r.next.Constraints.ForeignKeys {
				if key.Name != action.Constraint.Text {
					continue
				}
				for i := range r.foreignKeyHistory {
					if r.foreignKeyHistory[i].OID == key.OID {
						r.foreignKeyHistory[i].Disabled = true
					}
				}
				break
			}
		}
		if action.DeferrabilitySet || action.InitiallySet {
			r.next, err = table.AlterConstraintTimingCandidate(r.next, action.Constraint.Text, action.Deferrable, action.InitiallyDeferred)
			if err != nil {
				return err
			}
		}
		return nil
	}
	return nil
}

func (r *alterTableRun) miscValidateConstraint(action parser.AlterTableAction) error {
	if plan := inheritancePlan(r.scope); plan != nil && plan.Descendant {
		mapped, mapErr := table.ValidationChildAction(r.next, action)
		if mapErr != nil {
			return mapErr
		}
		action = mapped
	}
	before := r.next
	promoted, selected, selectErr := table.ValidateConstraintCandidate(r.next, action.Constraint.Text)
	if selectErr != nil {
		return selectErr
	}
	plan := inheritancePlan(r.scope)
	if plan != nil && !plan.Descendant && plan.Only && len(plan.Targets) > 1 && selected.Recursive() {
		return sqlstate.New("42P16", "constraint must be validated on child tables too")
	}
	r.next = promoted
	plan.RecordAction(before, r.next, action)
	if before == r.next {
		return nil
	}
	switch {
	case selected.Check != nil:
		r.validatedChecks = append(r.validatedChecks, *selected.Check)
	case selected.NotNull != nil:
		r.validatedNotNull = append(r.validatedNotNull, *selected.NotNull)
	case selected.ForeignKey != nil:
		admitted := *selected.ForeignKey
		admitted.NotValid = false
		r.foreignKeyHistory = append(r.foreignKeyHistory, table.AlterForeignKeyScan{ForeignKeyConstraint: admitted})
	}
	return nil
}
