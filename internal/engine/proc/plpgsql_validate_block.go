package proc

import (
	"maps"
	"reflect"
	"slices"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// checkBlock checks a block: its control, declarations, statements and exception handlers.
func (c *plValidator) checkBlock(block *PLBlock, raw *parser.PLBlock, scopes []*PLBlock, initialBindings ...map[string]int) error {
	if block == nil || raw == nil || block.FunctionScope || block.Syntax != raw || block.Label != raw.Label.Text || len(block.Statements) != len(raw.Statements) {
		return invalidPLProgram()
	}
	if block.Control == nil ||
		c.controls[block.Control] ||
		block.Control.ID != c.nextControl ||
		block.Control.Loop != raw.IsLoop ||
		raw.EndLabel.Text != "" && raw.EndLabel.Text != raw.Label.Text ||
		raw.IsLoop && (len(raw.Declarations) != 0 || len(raw.Handlers) != 0) {
		return invalidPLProgram()
	}
	c.controls[block.Control] = true
	c.nextControl++
	visible := &PLBlock{Label: block.Label, Bindings: make(map[string]int), Control: block.Control}
	if len(initialBindings) != 0 {
		maps.Copy(visible.Bindings, initialBindings[0])
	}
	scopes = append(scopes, visible)
	initial := 0
	for _, decl := range raw.Declarations {
		if _, exists := visible.Bindings[decl.Name.Text]; exists {
			return invalidPLProgram()
		}
		if decl.Alias != nil {
			if decl.Collation != nil {
				return invalidPLProgram()
			}
			target, err := c.p.ResolveTarget(decl.Alias, scopes)
			if err != nil || len(target.Steps) != 0 || block.Bindings[decl.Name.Text] != target.Slot {
				return invalidPLProgram()
			}
			visible.Bindings[decl.Name.Text] = target.Slot
			continue
		}
		if initial >= len(block.Declarations) || c.slot >= len(c.p.Variables) {
			return invalidPLProgram()
		}
		initializer := block.Declarations[initial]
		v := c.p.Variables[c.slot]
		if initializer.Slot != c.slot ||
			initializer.Start != decl.DefaultStart ||
			initializer.End != decl.DefaultEnd ||
			initializer.Delimiter != decl.DefaultDelimiter ||
			block.Bindings[decl.Name.Text] != c.slot ||
			v.Name != decl.Name.Text ||
			v.Role != PLOrdinarySlot ||
			v.Constant != decl.Constant ||
			v.NotNull != decl.NotNull ||
			!reflect.DeepEqual(initializer.Expression, decl.Default) ||
			!c.matchQuery(initializer.Query, decl.Default) {
			return invalidPLProgram()
		}
		if !plSourceSpan(c.d.Source, decl.Default, decl.DefaultStart, decl.DefaultEnd, decl.DefaultDelimiter) {
			return invalidPLProgram()
		}
		if decl.Default == nil {
			if initializer.Scope != nil {
				return invalidPLProgram()
			}
		} else if !samePLScope(initializer.Scope, visible) {
			return invalidPLProgram()
		}
		if err := c.diagnostics.expression(c.p, c.d.Source, decl.DefaultStart, decl.DefaultEnd, scopes); err != nil {
			return invalidPLProgram()
		}
		if decl.Cursor != nil {
			if err := c.checkCursorDeclaration(scopes, visible, decl, v); err != nil {
				return err
			}
		} else {
			if v.Cursor != nil || v.Record && v.Usage != (sqltype.Usage{}) && (v.Usage.Type == nil || v.Usage.Type.ID() != sqltype.Record) {
				return invalidPLProgram()
			}
			inherit := !v.Record && v.Usage.Collation.ID != 0 && len(decl.Type.Copy.Parts) == 0
			if len(decl.Type.Copy.Parts) > 0 && !decl.Type.Row {
				if source, found := c.p.Lookup(plNames(decl.Type.Copy), scopes); found {
					inherit = c.p.Variables[source].InheritInputCollation
				}
			}
			if decl.Collation != nil {
				if v.Record || !v.Usage.Valid() || v.Usage.Type.Usage().Collation.ID == 0 || v.Usage.Collation.ID == 0 || !v.Usage.Collation.Valid() {
					return invalidPLProgram()
				}
				inherit = false
			}
			if v.InheritInputCollation != inherit {
				return invalidPLProgram()
			}
			visible.Bindings[decl.Name.Text] = c.slot
			c.slot++
		}
		initial++
	}
	if initial != len(block.Declarations) || !maps.Equal(visible.Bindings, block.Bindings) {
		return invalidPLProgram()
	}
	if err := c.checkStatements(block.Statements, raw.Statements, scopes); err != nil {
		return err
	}
	return c.checkHandlers(block, raw, scopes)
}

// checkCursorDeclaration checks a cursor declaration: its recipe, scopes and argument slots.
func (c *plValidator) checkCursorDeclaration(scopes []*PLBlock, visible *PLBlock, decl parser.PLDeclaration, v PLVariable) error {
	recipe := v.Cursor
	if decl.Collation != nil ||
		recipe == nil ||
		recipe.Syntax != decl.Cursor ||
		recipe.Slot != c.slot ||
		v.Record ||
		v.Usage.Type == nil ||
		v.Usage.Type.ID() != sqltype.Refcursor ||
		v.InheritInputCollation ||
		len(recipe.Arguments) != len(decl.Cursor.Arguments) ||
		len(recipe.Scopes) != len(scopes)+1 {
		return invalidPLProgram()
	}
	if !plQuerySpan(c.d.Source, decl.Cursor.Query, decl.Cursor.QueryStart, decl.Cursor.QueryEnd, decl.Cursor.QueryDelimiter) {
		return invalidPLProgram()
	}
	for i, scope := range scopes {
		if !samePLScope(recipe.Scopes[i], scope) {
			return invalidPLProgram()
		}
	}
	argumentScope := recipe.Scopes[len(scopes)]
	if argumentScope == nil || argumentScope.Label != decl.Name.Text || len(argumentScope.Bindings) != len(recipe.Arguments) {
		return invalidPLProgram()
	}
	cursorSlot := c.slot
	c.slot++
	argumentVisible := &PLBlock{Label: decl.Name.Text, Bindings: make(map[string]int)}
	argumentScopes := append(scopes, argumentVisible)
	for i, arg := range decl.Cursor.Arguments {
		if c.slot >= len(c.p.Variables) || recipe.Arguments[i] != c.slot {
			return invalidPLProgram()
		}
		argument := c.p.Variables[c.slot]
		bound, ok := argumentScope.Bindings[arg.Name.Text]
		inherit := argument.Usage.Collation.ID != 0 && len(arg.Type.Copy.Parts) == 0
		if len(arg.Type.Copy.Parts) > 0 && !arg.Type.Row {
			if source, found := c.p.Lookup(plNames(arg.Type.Copy), argumentScopes); found {
				inherit = c.p.Variables[source].InheritInputCollation
			}
		}
		if arg.Collation != nil ||
			!ok ||
			bound != c.slot ||
			argument.Name != arg.Name.Text ||
			argument.Role != plCursorArgumentSlot ||
			argument.Record ||
			argument.Constant ||
			argument.NotNull ||
			argument.Cursor != nil ||
			argument.InheritInputCollation != inherit {
			return invalidPLProgram()
		}
		if _, exists := argumentVisible.Bindings[arg.Name.Text]; exists {
			return invalidPLProgram()
		}
		argumentVisible.Bindings[arg.Name.Text] = c.slot
		c.slot++
	}
	if !samePLScope(argumentScope, argumentVisible) {
		return invalidPLProgram()
	}
	if err := c.diagnostics.cursorDeclaration(c.p, c.d.Source, decl.Cursor, argumentScopes); err != nil {
		return invalidPLProgram()
	}
	visible.Bindings[decl.Name.Text] = cursorSlot
	return nil
}

// checkHandlers checks the exception handlers of a block and their SQLSTATE and SQLERRM slots.
func (c *plValidator) checkHandlers(block *PLBlock, raw *parser.PLBlock, scopes []*PLBlock) error {
	if len(block.Handlers) != len(raw.Handlers) {
		return invalidPLProgram()
	}
	if len(raw.Handlers) == 0 {
		if block.HandlerScope != nil {
			return invalidPLProgram()
		}
		return nil
	}
	scope := block.HandlerScope
	if scope == nil ||
		scope.Control != nil ||
		scope.FunctionScope ||
		scope.Syntax != nil ||
		scope.Label != "" ||
		len(scope.Bindings) != 2 ||
		len(scope.Declarations) != 0 ||
		len(scope.Statements) != 0 ||
		len(scope.Handlers) != 0 ||
		scope.HandlerScope != nil {
		return invalidPLProgram()
	}
	for _, name := range []string{"sqlstate", "sqlerrm"} {
		if c.slot >= len(c.p.Variables) {
			return invalidPLProgram()
		}
		v := c.p.Variables[c.slot]
		bound, found := scope.Bindings[name]
		if !found ||
			bound != c.slot ||
			v.Name != name ||
			!v.Constant ||
			v.Record ||
			v.NotNull ||
			v.InheritInputCollation ||
			v.Role != PLOrdinarySlot ||
			v.Cursor != nil ||
			!v.Usage.Valid() ||
			v.Usage.Type.ID() != sqltype.Text {
			return invalidPLProgram()
		}
		c.slot++
	}
	handlerScopes := append(scopes, scope)
	for i, handler := range block.Handlers {
		rawHandler := &raw.Handlers[i]
		if handler.Syntax != rawHandler || len(handler.Conditions) != len(rawHandler.Conditions) || len(handler.Conditions) == 0 {
			return invalidPLProgram()
		}
		for j, condition := range handler.Conditions {
			want, err := compilePLCondition(rawHandler.Conditions[j])
			if err != nil || condition.Others != want.Others || !slices.Equal(condition.Codes, want.Codes) {
				return invalidPLProgram()
			}
		}
		if err := c.checkStatements(handler.Statements, rawHandler.Statements, handlerScopes); err != nil {
			return err
		}
	}
	return nil
}

// checkConditionalStatement checks the instruction of an IF or CASE statement.
func (c *plValidator) checkConditionalStatement(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	kind := plInstructionIf
	if raw.Case != nil {
		kind = plInstructionCase
	}
	if !onlyPLInstructionPayload(instruction, raw, kind) {
		return invalidPLProgram()
	}
	checked, conditional := instruction.If, raw.If
	if raw.Case != nil {
		if instruction.If != nil {
			return invalidPLProgram()
		}
		checked, conditional = instruction.Case, raw.Case
	} else if instruction.Case != nil || conditional.Search.Expression != nil {
		return invalidPLProgram()
	}
	if err := c.checkConditional(checked, conditional, conditional.Search.Expression != nil, scopes); err != nil {
		return err
	}
	return nil
}

// checkConditional checks an IF or CASE statement: its search, arms and ELSE list.
func (c *plValidator) checkConditional(checked *plConditional, raw *parser.PLConditional, simple bool, scopes []*PLBlock) error {
	if checked == nil ||
		len(raw.Arms) == 0 ||
		len(checked.Arms) != len(raw.Arms) ||
		checked.HasElse != raw.HasElse ||
		!raw.HasElse && len(raw.Else) != 0 ||
		!plSourceSpan(c.d.Source, raw.Search.Expression, raw.Search.Start, raw.Search.End, raw.Search.Delimiter) ||
		!c.matchQuery(checked.Search, raw.Search.Expression) {
		return invalidPLProgram()
	}
	if err := c.diagnostics.expression(c.p, c.d.Source, raw.Search.Start, raw.Search.End, scopes); err != nil {
		return invalidPLProgram()
	}
	if simple {
		if checked.SearchSlot != c.searches {
			return invalidPLProgram()
		}
		c.searches++
	} else if checked.SearchSlot != -1 || checked.SearchName != "" {
		return invalidPLProgram()
	}
	for i, arm := range raw.Arms {
		branch := checked.Arms[i]
		if len(arm.Conditions) == 0 || !simple && len(arm.Conditions) != 1 {
			return invalidPLProgram()
		}
		for _, item := range arm.Conditions {
			if !plSourceSpan(c.d.Source, item.Expression, item.Start, item.End, item.Delimiter) {
				return invalidPLProgram()
			}
			if err := c.diagnostics.expression(c.p, c.d.Source, item.Start, item.End, scopes); err != nil {
				return invalidPLProgram()
			}
		}
		first := arm.Conditions[0].Expression
		if first == nil {
			return invalidPLProgram()
		}
		if simple {
			if branch.Query == nil ||
				c.queries[branch.Query] ||
				!plQueryShape(branch.Query, first.SourcePosition()) ||
				!plPrivateReferences(branch.Query, PLSearchName(checked.SearchSlot)) {
				return invalidPLProgram()
			}
			in, ok := branch.Query.Targets[0].(parser.InListExpr)
			pos := first.SourcePosition()
			left := parser.ColumnExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: PLSearchName(checked.SearchSlot), Pos: pos}}}, Pos: pos}
			if !ok ||
				in.Negate ||
				len(in.Items) != len(arm.Conditions) ||
				!reflect.DeepEqual(in.Left, left) ||
				in.Pos != plSearchOperatorPosition(c.d.Source, checked.SearchSlot) ||
				branch.OperatorPosition != in.Pos {
				return invalidPLProgram()
			}
			for j, item := range arm.Conditions {
				if item.Expression == nil || !reflect.DeepEqual(in.Items[j], item.Expression) {
					return invalidPLProgram()
				}
			}
			c.queries[branch.Query] = true
		} else if !c.matchQuery(branch.Query, first) ||
			branch.DiagnosticQuery != "" ||
			branch.OperatorPosition != (parser.Position{}) ||
			branch.DiagnosticOperator != 0 ||
			branch.DiagnosticItems != 0 {
			return invalidPLProgram()
		}
		if err := c.checkStatements(branch.Statements, arm.Statements, scopes); err != nil {
			return err
		}
	}
	if err := c.checkStatements(checked.Else, raw.Else, scopes); err != nil {
		return err
	}
	if simple {
		if checked.SearchName != c.diagnostics.finishCase(c.slot-1) {
			return invalidPLProgram()
		}
		prefix := "\"" + checked.SearchName + "\" IN ("
		for i, arm := range raw.Arms {
			branch := checked.Arms[i]
			start := arm.Conditions[0].Start.Offset
			end := arm.Conditions[len(arm.Conditions)-1].End.Offset
			if branch.DiagnosticQuery != prefix+c.d.Source[start:end]+")" ||
				branch.DiagnosticOperator != len(checked.SearchName)+4 ||
				branch.DiagnosticItems != len(prefix)+1 {
				return invalidPLProgram()
			}
		}
	}
	return nil
}

func samePLScope(a, b *PLBlock) bool {
	return a != nil &&
		b != nil &&
		a.Control == nil &&
		a.Label == b.Label &&
		a.FunctionScope == b.FunctionScope &&
		a.Syntax == nil &&
		len(a.Declarations) == 0 &&
		len(a.Statements) == 0 &&
		a.HandlerScope == nil &&
		len(a.Handlers) == 0 &&
		maps.Equal(a.Bindings, b.Bindings)
}
