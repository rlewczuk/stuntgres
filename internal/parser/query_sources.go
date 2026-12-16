package parser

import (
	"fmt"
	"strconv"
	"stuntgres/internal/sqlstate"
)

// VisitQuerySources visits each actual SELECT before its children, including
// queries without table leaves, and physical leaf occurrences in binding order.
// The enclosing statement remains authorization authority; query is the actual
// lexical query containing the leaf. Repeated references are not deduplicated.
// Either callback may be nil; a callback error stops traversal.
func VisitQuerySources(
	statement Statement,
	visitQuery func(*Select) error,
	visitTable func(*TableReference, *Select) error,
	classify ...func(*TableReference, bool, string),
) error {
	walker := &querySourceWalker{visitQuery: visitQuery, visitTable: visitTable}
	if len(classify) != 0 {
		walker.classify = classify[0]
	}
	return walker.run(statement)
}

// VisitQueryExpressions visits every raw scalar, including nested query bodies.
func VisitQueryExpressions(statement Statement, inspect func(Expr) error) error {
	return (&querySourceWalker{inspect: inspect}).run(statement)
}

// querySourceWalker holds the callbacks and state of one source traversal.
type querySourceWalker struct {
	visitQuery        func(*Select) error
	visitTable        func(*TableReference, *Select) error
	classify          func(*TableReference, bool, string)
	inspect           func(Expr) error
	resolveCTE        func(*TableReference, *CommonTableExpression, string) error
	recursiveLegality bool
	visible           []*CommonTableExpression
	context           string
	pending           []string
	depth             int
}

// FromTableIndices numbers the table occurrences under from in binding order,
// including nested queries. A traversal error leaves the occurrences visited
// before it.
func FromTableIndices(from FromItem) map[*TableReference]int {
	indices := make(map[*TableReference]int)
	_ = VisitQuerySources(&Select{From: from}, nil, func(table *TableReference, _ *Select) error {
		indices[table] = len(indices)
		return nil
	})
	return indices
}

func (w *querySourceWalker) run(statement Statement) error {
	if explanation, ok := statement.(*Explain); ok {
		statement = explanation.Statement
	}
	switch s := statement.(type) {
	case *CreateView:
		statement = s.Query
	case *CreateQueryTable:
		statement = s.Query
	case *DeclareCursor:
		statement = s.Query
	}
	return w.walk(statement)
}

func (w *querySourceWalker) walk(statement Statement) error {
	oldVisible, oldPending := len(w.visible), len(w.pending)
	defer func() { w.visible = w.visible[:oldVisible]; w.pending = w.pending[:oldPending]; w.depth-- }()
	top := w.depth == 0
	w.depth++
	definitions := StatementWith(statement)
	if _, ok := statement.(*Merge); ok && StatementWithRecursive(statement) {
		return recursiveCTEError("42601", "WITH RECURSIVE is not supported for MERGE statement", Position{})
	}
	for i, definition := range definitions {
		for _, prior := range definitions[:i] {
			if definition.Name.Text == prior.Name.Text {
				return &sqlstate.Error{
					Severity:            "ERROR",
					SeverityUnlocalized: "ERROR",
					Code:                "42712",
					Message:             fmt.Sprintf(`WITH query name "%s" specified more than once`, definition.Name.Text),
					Position:            strconv.Itoa(definition.Name.Pos.Character),
				}
			}
		}
		w.pending = append(w.pending, definition.Name.Text)
	}
	recursive := StatementWithRecursive(statement)
	if w.resolveCTE == nil && recursive {
		if _, err := AnalyzeRecursiveCTEs(statement); err != nil {
			return err
		}
	}
	if recursive {
		for i := range definitions {
			w.visible = append(w.visible, &definitions[i])
		}
	}
	for i, definition := range definitions {
		if !top && ModifyingStatement(definition.Query) {
			return &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "0A000",
				Message:             "WITH clause containing a data-modifying statement must be at the top level",
				Position:            strconv.Itoa(definition.Name.Pos.Character),
			}
		}
		w.pending = w.pending[:oldPending]
		for _, later := range definitions[i:] {
			w.pending = append(w.pending, later.Name.Text)
		}
		if err := w.walk(definition.Query); err != nil {
			return err
		}
		if !recursive {
			w.visible = append(w.visible, &definitions[i])
		}
	}
	w.pending = w.pending[:oldPending]
	return w.statementSources(statement)
}

func (w *querySourceWalker) statementSources(statement Statement) error {
	switch s := statement.(type) {
	case *Call:
		return w.expression(s.Function)
	case *CreateTrigger:
		if err := w.expression(s.When); err != nil {
			return err
		}
	case *CreateRule:
		if err := w.expression(s.Condition); err != nil {
			return err
		}
		for _, action := range s.Actions {
			if err := (&querySourceWalker{visitQuery: w.visitQuery, visitTable: w.visitTable, classify: w.classify}).run(action); err != nil {
				return err
			}
		}
		return nil
	case *CreatePolicy:
		if err := w.expression(s.Using); err != nil {
			return err
		}
		return w.expression(s.Check)
	case *AlterPolicy:
		if err := w.expression(s.Using); err != nil {
			return err
		}
		return w.expression(s.Check)
	case *PrepareSQL:
		return (&querySourceWalker{visitQuery: w.visitQuery, visitTable: w.visitTable, classify: w.classify}).run(s.Body)
	case *Select:
		return w.queryBody(s)
	case *DeclareCursor:
		return w.walk(s.Query)
	case *CreateView:
		return w.walk(s.Query)
	case *CreateQueryTable:
		return w.walk(s.Query)
	case *Insert:
		return w.insertSources(s)
	case *Merge:
		return w.mergeSources(s)
	case *Update:
		return w.updateSources(s)
	case *Delete:
		return w.deleteSources(s)
	}
	return nil
}

func (w *querySourceWalker) insertSources(s *Insert) error {
	for _, target := range s.Targets {
		if err := w.targetSteps(target.Steps); err != nil {
			return err
		}
	}
	if s.Source != nil {
		var err error
		if s.Source.Select != nil {
			err = w.walk(s.Source.Select)
		} else {
			err = w.values(s.Source.Values)
		}
		if err != nil {
			return err
		}
	} else {
		for _, row := range s.Rows {
			if err := w.expressions(row); err != nil {
				return err
			}
		}
	}
	if s.Conflict != nil && s.Conflict.Update {
		// Match shared assignment binding: every RHS precedes destination
		// subscript analysis, and action WHERE follows the complete SET list.
		for _, assignment := range s.Conflict.Assignments {
			if err := w.expression(assignment.Value); err != nil {
				return err
			}
		}
		for _, assignment := range s.Conflict.Assignments {
			if err := w.targetSteps(assignment.Steps); err != nil {
				return err
			}
		}
		if err := w.expression(s.Conflict.Where); err != nil {
			return err
		}
	}
	return w.returning(s.Returning)
}

func (w *querySourceWalker) mergeSources(s *Merge) error {
	if err := w.from(s.Source, &Select{From: s.Source}); err != nil {
		return err
	}
	if err := w.expression(s.On); err != nil {
		return err
	}
	if err := w.returning(s.Returning); err != nil {
		return err
	}
	for _, arm := range s.Arms {
		if err := w.expression(arm.Condition); err != nil {
			return err
		}
		if err := w.expressions(arm.Values); err != nil {
			return err
		}
		for _, assignment := range arm.Assignments {
			if err := w.targetSteps(assignment.Steps); err != nil {
				return err
			}
			if err := w.expression(assignment.Value); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *querySourceWalker) updateSources(s *Update) error {
	if err := w.from(s.From, &Select{From: s.From}); err != nil {
		return err
	}
	if err := w.expression(s.Where); err != nil {
		return err
	}
	if err := w.returning(s.Returning); err != nil {
		return err
	}
	for _, assignment := range s.Assignments {
		for _, target := range assignment.Targets {
			if err := w.targetSteps(target.Steps); err != nil {
				return err
			}
		}
		if err := w.targetSteps(assignment.Steps); err != nil {
			return err
		}
		if err := w.expression(assignment.Value); err != nil {
			return err
		}
	}
	return nil
}

func (w *querySourceWalker) deleteSources(s *Delete) error {
	if err := w.from(s.Using, &Select{From: s.Using}); err != nil {
		return err
	}
	if err := w.expression(s.Where); err != nil {
		return err
	}
	return w.returning(s.Returning)
}

func (w *querySourceWalker) targetSteps(steps []TargetStep) error {
	for _, step := range steps {
		if step.Subscript == nil {
			continue
		}
		bound := step.Subscript
		if err := w.expression(bound.Lower); err != nil {
			return err
		}
		if err := w.expression(bound.Upper); err != nil {
			return err
		}
	}
	return nil
}
