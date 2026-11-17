package schemacmds

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// ExecuteSQLRoutineDDL runs CREATE FUNCTION, CREATE PROCEDURE and CREATE
// AGGREGATE through ExecuteSchema.
func ExecuteSQLRoutineDDL(e *core.Engine, scope *core.StatementScope, s parser.Statement, count int) (core.Result, error) {
	result, err := ExecuteSchema(e, scope, scope.Op, s, count, scope.Input)
	if err == nil {
		scope.CompleteUtility()
	}
	return result, err
}

// CREATE and Restore inspect the complete body without opening any producer.
// Standard analysis/freezing is unconditional; validateBody controls only the
// validator's terminal-result checks. Runtime binds only the reached command.
func BindSQLRoutineLocked(
	e *core.Engine,
	op *session.Operation,
	auth core.AuthorizationView,
	d *catalog.Procedure,
	input sqltype.InputEnvironment,
	validateBody bool,
) (last analyze.Binding, resultPlan proc.ResultPlan, err error) {
	if d.SQLBody != nil {
		if err := d.SQLBody.ValidateDefinition(d); err != nil {
			return last, resultPlan, err
		}
		return last, resultPlan, d.SQLBody.Validate(auth.Catalog)
	}
	if d.SQL.Polymorphic() && !d.SQL.Standard {
		// Syntax and closed-formal validation already ran in proc.New. Type
		// analysis requires the actual call signature, never invented arguments.
		return last, resultPlan, nil
	}
	var actions []stored.RuleAction
	if d.SQL.Standard {
		actions = make([]stored.RuleAction, 0, len(d.SQL.Statements))
	}
	for i, statement := range d.SQL.Statements {
		_, calling := statement.(*parser.Call)
		if !sqlRoutineDataCommand(statement) || d.SQL.Standard && calling {
			if d.SQL.Standard {
				return last, resultPlan, sqlstate.New("0A000", core.RoutineCommandTag(statement)+" is not yet supported in unquoted SQL function body")
			}
			// Transaction statements are syntactically valid in quoted bodies;
			// PostgreSQL rejects them only when reached at execution.
			last = analyze.Binding{}
		} else {
			var target parser.ObjectName
			switch syntax := statement.(type) {
			case *parser.Insert:
				target = syntax.Name
			case *parser.Update:
				target = syntax.Name
			case *parser.Delete:
				target = syntax.Name
			case *parser.Merge:
				target = syntax.Name
			}
			var required ids.ObjectRef
			if len(target.Parts) != 0 {
				required, err = e.ResolveReference(auth, target)
				if err != nil {
					return last, resultPlan, err
				}
			}
			last, err = analyze.DescribeRoutine(op.Context(), e.AnalysisHost(op), analyze.DescribeRoutineInput{
				Stmt:           statement,
				Auth:           core.AuthorityOf(auth),
				RequiredRef:    required,
				Input:          input,
				Expected:       analyze.Expected{},
				Admission:      nil,
				Definition:     d.SQL,
				Name:           d.Name(),
				InputCollation: sqltype.CollationRef{},
			})
			if err != nil {
				if d.SQL.Standard {
					return last, resultPlan, err
				}
				return last, resultPlan, exec.SQLRoutineContext(err, d.Name(), false)
			}
			if d.SQL.Standard {
				action, freezeErr := view.FreezeRoutineAction(auth.Catalog, op.Session.SessionToken, statement, last)
				if freezeErr != nil {
					return last, resultPlan, freezeErr
				}
				actions = append(actions, action)
			}
		}
		if validateBody && i == len(d.SQL.Statements)-1 && !d.SQL.Void() {
			resultPlan, err = core.ValidateSQLRoutineTerminal(statement, last, d.SQL.Result, auth, d.SQL)
			if err != nil {
				return last, resultPlan, exec.SQLRoutineContext(err, d.Name(), false)
			}
		}
	}
	if validateBody && len(d.SQL.Statements) == 0 && !d.SQL.Void() {
		name, err := core.CaptureTypeDiagnosticName(auth)
		if err != nil {
			return last, resultPlan, err
		}
		return last, resultPlan, exec.SQLRoutineContext(core.SQLRoutineFinalError(d.SQL.Result, name), d.Name(), false)
	}
	if d.SQL.Standard {
		d.SQLBody = stored.NewRoutineProgram(actions)
	}
	return last, resultPlan, nil
}

func sqlRoutineDataCommand(statement parser.Statement) bool {
	switch statement.(type) {
	case *parser.Call, *parser.Select, *parser.Insert, *parser.Update, *parser.Delete, *parser.Merge:
		return true
	}
	return false
}
