package proc

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
	"unicode/utf8"
)

// plValidator is one ValidateDefinition walk: the checked program and its definition, the
// diagnostic datums replayed in compile order, the next variable slot, CASE search slot and
// control number the walk expects, and the queries and controls already matched.
type plValidator struct {
	p              *PLProgram
	d              *Definition
	diagnostics    *plDiagnosticDatums
	slot           int
	searches       int
	queries        map[*parser.Select]bool
	controls       map[*plControl]bool
	nextControl    int
	queryLoopStart parser.Position
}

// ValidateDefinition validates the complete immutable checked layout. Typed
// descriptor ownership is checked separately by the catalog procedure provider.
func (p *PLProgram) ValidateDefinition(d *Definition) error {
	if p == nil ||
		d == nil ||
		d.Kind != PLpgSQLBody ||
		d.PL != p ||
		p.Syntax == nil ||
		p.Syntax != d.PLSyntax ||
		p.Root == nil ||
		!p.Root.FunctionScope ||
		p.Root.Syntax != nil ||
		len(p.Root.Statements) != 1 ||
		p.Root.Statements[0].Block == nil ||
		p.FormalCount != len(d.Formals) ||
		p.Function != d.Name ||
		p.Source != d.Source ||
		p.SearchCount < 0 {
		return invalidPLProgram()
	}
	if p.Root.Label != p.Function ||
		len(p.Root.Declarations) != 0 ||
		len(p.Root.Handlers) != 0 ||
		p.Root.HandlerScope != nil ||
		p.Root.Statements[0].Syntax != nil ||
		!emptyPLInstructionPayload(p.Root.Statements[0]) {
		return invalidPLProgram()
	}
	if p.Root.Control == nil || p.Root.Control.ID != 1 || p.Root.Control.Loop || p.Syntax.IsLoop {
		return invalidPLProgram()
	}
	nextControl := 2
	controls := map[*plControl]bool{p.Root.Control: true}
	bindings := p.FormalCount
	formalBindings := make(map[string]int)
	if p.Invocation != d.Invocation || d.Invocation > EventTriggerInvocation {
		return invalidPLProgram()
	}
	if d.Invocation != OrdinaryInvocation && (p.Procedure || len(d.Formals) != 0 || d.Result.Type == nil) {
		return invalidPLProgram()
	}
	if d.Invocation == EventTriggerInvocation {
		if d.Result.Type.ID() != sqltype.EventTrigger || len(p.Variables) < len(eventTriggerNames) {
			return invalidPLProgram()
		}
		bindings = len(eventTriggerNames)
		for i, name := range eventTriggerNames {
			v := p.Variables[i]
			if v.Name != name ||
				v.Record ||
				v.Constant ||
				v.NotNull ||
				v.InheritInputCollation ||
				v.Role != PLOrdinarySlot ||
				v.Cursor != nil ||
				v.Usage.Type == nil ||
				v.Usage.Type.ID() != sqltype.Text ||
				v.Usage != v.Usage.Type.Usage() {
				return invalidPLProgram()
			}
			formalBindings[name] = i
		}
	}
	if d.Invocation == DMLTriggerInvocation {
		if d.Result.Type.ID() != sqltype.Trigger || len(p.Variables) < TriggerSlotCount {
			return invalidPLProgram()
		}
		bindings = TriggerSlotCount
		for i, name := range triggerNames {
			v := p.Variables[i]
			if v.Name != name || v.Record != (i < 2) || v.Constant || v.NotNull || v.InheritInputCollation || v.Role != PLOrdinarySlot || v.Cursor != nil {
				return invalidPLProgram()
			}
			formalBindings[name] = i
			if i >= 2 {
				if v.Usage.Type == nil || uint32(v.Usage.Type.ID()) != triggerTypes[i] || v.Usage != v.Usage.Type.Usage() {
					return invalidPLProgram()
				}
			}
		}
	}
	if len(d.OutputFormals) == 0 && (d.PolymorphicResult || sqltype.PolymorphicFamily(d.Result.Type.ID()) != 0) {
		if len(p.Variables) <= bindings {
			return invalidPLProgram()
		}
		v := p.Variables[bindings]
		if v.Name != "$0" || v.Usage != d.Result || v.Record || v.Constant || v.NotNull || !v.InheritInputCollation || v.Role != PLOrdinarySlot || v.Cursor != nil {
			return invalidPLProgram()
		}
		formalBindings["$0"] = bindings
		bindings++
	}
	if p.FoundSlot != bindings || len(p.Variables) <= bindings {
		return invalidPLProgram()
	}
	for i, formal := range d.Formals {
		v := p.Variables[i]
		if v.Name != formal.Name ||
			v.Usage != formal.Usage ||
			v.Record != (formal.Usage.Type.ID() == sqltype.Record) ||
			v.Constant ||
			v.NotNull ||
			v.Role != PLOrdinarySlot ||
			v.Cursor != nil ||
			v.InheritInputCollation != (formal.Usage.Collation.ID != 0 || sqltype.PolymorphicFamily(formal.Usage.Type.ID()) != 0) {
			return invalidPLProgram()
		}
		positional := "$" + strconv.Itoa(i+1)
		if _, exists := formalBindings[positional]; exists {
			return invalidPLProgram()
		}
		formalBindings[positional] = i
		if formal.Name != "" {
			if _, exists := formalBindings[formal.Name]; exists {
				return invalidPLProgram()
			}
			formalBindings[formal.Name] = i
		}
	}
	if !maps.Equal(formalBindings, p.Root.Bindings) || p.Root.Label != p.Function || len(p.Root.Declarations) != 0 {
		return invalidPLProgram()
	}
	var diagnostics plDiagnosticDatums
	found := p.Variables[p.FoundSlot]
	if found.Name != "found" ||
		found.Role != PLFoundSlot ||
		found.Record ||
		found.Constant ||
		found.NotNull ||
		found.Cursor != nil ||
		found.InheritInputCollation ||
		!found.Usage.Valid() ||
		found.Usage.Type.ID() != sqltype.Bool {
		return invalidPLProgram()
	}
	slot := bindings + 1
	queries := make(map[*parser.Select]bool)
	c := plValidator{
		p:              p,
		d:              d,
		diagnostics:    &diagnostics,
		slot:           slot,
		queries:        queries,
		controls:       controls,
		queryLoopStart: parser.Position{Character: 1},
		nextControl:    nextControl,
	}
	if err := c.checkBlock(p.Root.Statements[0].Block, p.Syntax, []*PLBlock{p.Root}); err != nil {
		return err
	}
	if c.slot != len(p.Variables) || c.searches != p.SearchCount {
		return invalidPLProgram()
	}
	return nil
}

// invalidPLProgram is the error of every ValidateDefinition check.
func invalidPLProgram() error { return fmt.Errorf("stuntgres: invalid checked PL program") }

// matchQuery reports whether checked is the private query of the raw expression and was not matched before.
func (c *plValidator) matchQuery(checked *parser.Select, raw parser.Expr, alias ...parser.Identifier) bool {
	if raw == nil {
		return checked == nil && (len(alias) == 0 || alias[0] == (parser.Identifier{}))
	}
	if checked == nil ||
		c.queries[checked] ||
		!plQueryShape(checked, raw.SourcePosition(), alias...) ||
		!reflect.DeepEqual(checked.Targets[0], raw) ||
		!plPrivateReferences(checked, "") {
		return false
	}
	c.queries[checked] = true
	return true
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

// checkStatements checks a statement list against its checked instructions in order.
func (c *plValidator) checkStatements(instructions []PLInstruction, statements []parser.PLStatement, scopes []*PLBlock) error {
	if len(instructions) != len(statements) {
		return invalidPLProgram()
	}
	for i, instruction := range instructions {
		raw := &statements[i]
		if err := c.checkInstructionShape(scopes, instruction, raw); err != nil {
			return err
		}
		switch {
		case raw.ReturnNext != nil:
			if err := c.checkReturnNext(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Transaction != nil:
			empty := instruction
			empty.Transaction = nil
			if instruction.Block != nil ||
				raw.Expression != nil ||
				!emptyPLInstructionPayload(empty) ||
				*instruction.Transaction != *raw.Transaction ||
				!parser.ValidPLTransaction(raw.Transaction, raw.Pos) {
				return invalidPLProgram()
			}
		case raw.Dynamic != nil:
			empty := instruction
			empty.Dynamic = nil
			if instruction.Block != nil ||
				raw.Expression != nil ||
				!emptyPLInstructionPayload(empty) ||
				!c.p.validDynamic(c.d, raw, instruction.Dynamic, scopes, c.diagnostics) {
				return invalidPLProgram()
			}
		case raw.Diagnostics != nil:
			if err := c.checkGetDiagnostics(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.SQL != nil:
			if err := c.checkSQL(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Into != nil:
			if err := c.checkInto(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Raise != nil || raw.Assert != nil:
			if err := c.checkRaiseOrAssert(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.IntegerFor != nil:
			if err := c.checkIntegerFor(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Foreach != nil:
			if err := c.checkForeach(scopes, instruction, raw); err != nil {
				return err
			}
		case instruction.QueryLoop != nil:
			if err := c.checkQueryLoop(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.While != nil:
			if err := c.checkWhile(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Loop != nil:
			if !raw.Loop.IsLoop ||
				instruction.Block != nil ||
				instruction.Query != nil ||
				instruction.If != nil ||
				instruction.Case != nil ||
				instruction.Cursor != nil ||
				instruction.Target.Slot != 0 ||
				len(instruction.Target.Steps) != 0 ||
				raw.Expression != nil ||
				c.checkBlock(instruction.Loop, raw.Loop, scopes) != nil {
				return invalidPLProgram()
			}
		case raw.Transfer != nil:
			target, err := resolvePLControl(raw.Transfer, raw.Pos, scopes)
			if err != nil ||
				target != instruction.Transfer ||
				instruction.Block != nil ||
				instruction.If != nil ||
				instruction.Case != nil ||
				instruction.Cursor != nil ||
				instruction.Target.Slot != 0 ||
				len(instruction.Target.Steps) != 0 ||
				!c.matchQuery(instruction.Query, raw.Expression, raw.Transfer.Alias) {
				return invalidPLProgram()
			}
		case raw.Cursor != nil:
			if err := c.checkCursor(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Block != nil:
			if raw.Block.IsLoop || !emptyPLInstructionPayload(instruction) || c.checkBlock(instruction.Block, raw.Block, scopes) != nil {
				return invalidPLProgram()
			}
		case raw.If != nil || raw.Case != nil:
			if err := c.checkConditionalStatement(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Rethrow:
			if raw.Expression != nil || instruction.Block != nil || !emptyPLInstructionPayload(instruction) {
				return invalidPLProgram()
			}
		default:
			if err := c.checkAssignmentOrReturn(scopes, instruction, raw); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkInstructionShape checks that the instruction belongs to the statement, has the same
// payload kinds, matches its target and expression diagnostics, and has exactly one variant.
func (c *plValidator) checkInstructionShape(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	if instruction.Syntax != raw ||
		raw.Pos.Offset < 0 ||
		raw.Pos.Offset >= len(c.d.Source) ||
		raw.Pos.Character <= 0 ||
		!plSourceSpan(c.d.Source, raw.Expression, raw.ExpressionStart, raw.ExpressionEnd, raw.ExpressionDelimiter) {
		return invalidPLProgram()
	}
	if (instruction.ReturnNext != nil) != (raw.ReturnNext != nil) {
		return invalidPLProgram()
	}
	if (instruction.Transaction != nil) != (raw.Transaction != nil) {
		return invalidPLProgram()
	}
	if (instruction.Dynamic != nil) != (raw.Dynamic != nil) {
		return invalidPLProgram()
	}
	if (instruction.Diagnostics != nil) != (raw.Diagnostics != nil) {
		return invalidPLProgram()
	}
	if (instruction.SQL != nil) != (raw.SQL != nil) {
		return invalidPLProgram()
	}
	if (instruction.Into != nil) != (raw.Into != nil) {
		return invalidPLProgram()
	}
	if (instruction.IntegerFor != nil) != (raw.IntegerFor != nil) {
		return invalidPLProgram()
	}
	if (instruction.While != nil) != (raw.While != nil) {
		return invalidPLProgram()
	}
	if raw.Cursor != nil && raw.QueryLoop != nil && !raw.QueryLoop.HasCursorAlternative(raw.Cursor) {
		return invalidPLProgram()
	}
	cursor := c.p.useCursorStatement(raw, scopes)
	queryLoop := raw.QueryLoop != nil && !cursor
	if (instruction.Foreach != nil) != (raw.Foreach != nil) ||
		(instruction.QueryLoop != nil) != queryLoop ||
		(instruction.Cursor != nil) != cursor ||
		(instruction.Loop != nil) != (raw.Loop != nil) ||
		(instruction.Transfer != nil) != (raw.Transfer != nil) {
		return invalidPLProgram()
	}
	if (instruction.Raise != nil) != (raw.Raise != nil) || (instruction.Assert != nil) != (raw.Assert != nil) {
		return invalidPLProgram()
	}
	if err := c.diagnostics.target(c.p, c.d.Source, raw, scopes); err != nil {
		return invalidPLProgram()
	}
	if err := c.diagnostics.expression(c.p, c.d.Source, raw.ExpressionStart, raw.ExpressionEnd, scopes); err != nil {
		return invalidPLProgram()
	}
	variants := 0
	for _, present := range []bool{
		raw.Transaction != nil,
		raw.Dynamic != nil,
		raw.Diagnostics != nil,
		raw.SQL != nil,
		raw.Into != nil,
		raw.IntegerFor != nil,
		raw.Foreach != nil,
		raw.Raise != nil,
		raw.Assert != nil,
		queryLoop,
		raw.Block != nil,
		raw.Loop != nil,
		raw.While != nil,
		raw.Transfer != nil,
		raw.If != nil,
		raw.Case != nil,
		cursor,
		raw.Return,
		raw.ReturnNext != nil,
		raw.Rethrow,
		raw.Target != nil,
	} {
		if present {
			variants++
		}
	}
	if variants != 1 {
		return invalidPLProgram()
	}
	return nil
}

// checkReturnNext checks a RETURN NEXT instruction.
func (c *plValidator) checkReturnNext(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	value := raw.ReturnNext
	empty := instruction
	empty.ReturnNext = nil
	if !c.d.ReturnsSet ||
		len(c.d.OutputFormals) != 0 ||
		instruction.Block != nil ||
		raw.Expression != nil ||
		!emptyPLInstructionPayload(empty) ||
		value.Expression == nil ||
		!plSourceSpan(c.d.Source, value.Expression, value.Start, value.End, value.Delimiter) {
		return invalidPLProgram()
	}
	checked, err := c.p.compileReturnNext(value.Expression, scopes)
	if err != nil || checked.Slot != instruction.ReturnNext.Slot {
		return invalidPLProgram()
	}
	return nil
}

// checkGetDiagnostics checks a GET DIAGNOSTICS instruction.
func (c *plValidator) checkGetDiagnostics(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	if !validPLDiagnosticsSource(c.d.Source, raw.Pos, raw.Diagnostics) {
		return invalidPLProgram()
	}
	empty := instruction
	empty.Diagnostics = nil
	expected, err := c.p.compileDiagnostics(raw.Diagnostics, scopes)
	if err != nil ||
		raw.Diagnostics.Pos != raw.Pos ||
		instruction.Block != nil ||
		raw.Expression != nil ||
		!emptyPLInstructionPayload(empty) ||
		!reflect.DeepEqual(expected, instruction.Diagnostics) {
		return invalidPLProgram()
	}
	if c.diagnostics.diagnostics(c.p, c.d.Source, raw.Diagnostics, scopes) != nil {
		return invalidPLProgram()
	}
	return nil
}

// checkSQL checks a static SQL instruction.
func (c *plValidator) checkSQL(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	q, checked := raw.SQL, instruction.SQL
	empty := instruction
	empty.SQL = nil
	if checked == nil ||
		checked.Query != q.Query ||
		checked.Kind != q.Kind ||
		q.Kind == parser.PLReturnQuerySQL && !c.d.ReturnsSet ||
		instruction.Block != nil ||
		raw.Expression != nil ||
		!emptyPLInstructionPayload(empty) ||
		!validPLSQLSource(c.d.Source, raw.Pos, q) {
		return invalidPLProgram()
	}
	if c.diagnostics.expression(c.p, c.d.Source, q.Start, q.End, scopes) != nil {
		return invalidPLProgram()
	}
	return nil
}

// checkInto checks a SELECT INTO instruction and its targets.
func (c *plValidator) checkInto(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	q, checked := raw.Into, instruction.Into
	empty := instruction
	empty.Into = nil
	position, supported := plQueryLoopPosition(q.Query)
	if !supported ||
		checked == nil ||
		checked.Query != q.Query ||
		checked.Strict != q.Strict ||
		instruction.Block != nil ||
		!emptyPLInstructionPayload(empty) ||
		raw.Expression != nil ||
		!validPLIntoSource(c.d.Source, q, position) {
		return invalidPLProgram()
	}
	expected, err := c.p.compileInto(q, scopes)
	if err != nil || len(expected.Targets) != len(checked.Targets) {
		return invalidPLProgram()
	}
	for j, target := range expected.Targets {
		if !reflect.DeepEqual(target, checked.Targets[j]) {
			return invalidPLProgram()
		}
	}
	if c.diagnostics.into(c.p, c.d.Source, q, checked, scopes) != nil {
		return invalidPLProgram()
	}
	return nil
}

// checkRaiseOrAssert checks a RAISE or ASSERT instruction and its operand queries.
func (c *plValidator) checkRaiseOrAssert(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	empty := instruction
	empty.Raise, empty.Assert = nil, nil
	if instruction.Block != nil || raw.Expression != nil || !emptyPLInstructionPayload(empty) {
		return invalidPLProgram()
	}
	operand := func(value parser.PLExpression, checked *parser.Select, required bool) bool {
		return (!required || value.Expression != nil) &&
			value.Alias == (parser.Identifier{}) &&
			plSourceSpan(c.d.Source, value.Expression, value.Start, value.End, value.Delimiter) &&
			c.matchQuery(checked, value.Expression) &&
			c.diagnostics.expression(c.p, c.d.Source, value.Start, value.End, scopes) == nil
	}
	if raw.Raise != nil {
		if !c.p.validRaise(raw.Raise, instruction.Raise, raw.Pos) {
			return invalidPLProgram()
		}
		for i, value := range raw.Raise.Arguments {
			if !operand(value, instruction.Raise.Arguments[i], true) {
				return invalidPLProgram()
			}
		}
		for i, option := range raw.Raise.Options {
			if !operand(option.Value, instruction.Raise.Options[i].Query, true) {
				return invalidPLProgram()
			}
		}
	} else if !operand(raw.Assert.Condition, instruction.Assert.Condition, true) || !operand(raw.Assert.Message, instruction.Assert.Message, false) {
		return invalidPLProgram()
	}
	return nil
}

// checkIntegerFor checks an integer FOR loop, its counter slot and its body.
func (c *plValidator) checkIntegerFor(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	q, checked := raw.IntegerFor, instruction.IntegerFor
	empty := instruction
	empty.IntegerFor = nil
	if checked == nil ||
		instruction.Block != nil ||
		!emptyPLInstructionPayload(empty) ||
		raw.Expression != nil ||
		len(q.Targets) != 1 ||
		q.Targets[0] == nil ||
		len(q.TargetCommas) != 0 ||
		q.Body == nil ||
		!q.Body.IsLoop ||
		checked.Reverse != q.Reverse ||
		c.slot >= len(c.p.Variables) ||
		checked.Counter != c.slot {
		return invalidPLProgram()
	}
	name, err := c.p.integerForName(q.Targets[0], q.Lower.Start, scopes)
	if err != nil || checked.Name != name || c.diagnostics.integerFor(c.p, c.d.Source, q, scopes) != nil {
		return invalidPLProgram()
	}
	for i, operand := range []parser.PLExpression{q.Lower, q.Upper, q.Step} {
		checkedQuery := []*parser.Select{checked.Lower, checked.Upper, checked.Step}[i]
		if i < 2 && operand.Expression == nil ||
			!plSourceSpan(c.d.Source, operand.Expression, operand.Start, operand.End, operand.Delimiter) ||
			!c.matchQuery(checkedQuery, operand.Expression, operand.Alias) {
			return invalidPLProgram()
		}
	}
	if !plIntegerForDelimiters(c.d.Source, q) {
		return invalidPLProgram()
	}
	v := c.p.Variables[c.slot]
	if v.Name != name ||
		v.Role != PLIntegerForSlot ||
		v.Record ||
		v.Constant ||
		v.NotNull ||
		v.Cursor != nil ||
		v.InheritInputCollation ||
		!v.Usage.Valid() ||
		v.Usage.Type.ID() != sqltype.Int4 ||
		v.Usage != v.Usage.Type.Usage() {
		return invalidPLProgram()
	}
	counter := c.slot
	c.slot++
	if c.checkBlock(checked.Body, q.Body, scopes, map[string]int{name: counter}) != nil {
		return invalidPLProgram()
	}
	return nil
}

// checkForeach checks a FOREACH loop, its targets and its body.
func (c *plValidator) checkForeach(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	q, checked := raw.Foreach, instruction.Foreach
	empty := instruction
	empty.Foreach = nil
	if checked == nil || instruction.Block != nil || !emptyPLInstructionPayload(empty) || raw.Expression != nil ||
		len(q.Targets) == 0 || q.Source.Expression == nil || q.Source.Alias != (parser.Identifier{}) ||
		!plSourceSpan(c.d.Source, q.Source.Expression, q.Source.Start, q.Source.End, q.Source.Delimiter) ||
		q.Source.Delimiter.Offset+4 > len(c.d.Source) || !strings.EqualFold(c.d.Source[q.Source.Delimiter.Offset:q.Source.Delimiter.Offset+4], "loop") ||
		q.Body == nil || !q.Body.IsLoop || checked.Slice != q.Slice || checked.SliceSpecified != q.SliceSpecified || checked.SlicePos != q.SlicePos ||
		!q.SliceSpecified && (q.Slice != 0 || q.SlicePos != (parser.Position{})) || !c.matchQuery(checked.Query, q.Source.Expression) {
		return invalidPLProgram()
	}
	targets, err := c.p.foreachTargets(q, scopes)
	if err != nil ||
		!reflect.DeepEqual(targets, checked.Targets) ||
		c.diagnostics.foreach(c.p, q, scopes) != nil ||
		c.checkBlock(checked.Body, q.Body, scopes) != nil {
		return invalidPLProgram()
	}
	return nil
}

// checkQueryLoop checks a FOR-over-query loop, its destinations and its body.
func (c *plValidator) checkQueryLoop(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	q := raw.QueryLoop
	checked := instruction.QueryLoop
	empty := instruction
	empty.QueryLoop = nil
	position, supported := plQueryLoopPosition(q.Query)
	if checked == nil ||
		!supported ||
		c.p.queryForSourceError(q, scopes) != nil ||
		q.TrailingComma != (parser.Position{}) ||
		!plSourceRange(c.d.Source, position, q.Start, q.End, q.Delimiter) ||
		q.Delimiter.Offset+4 > len(c.d.Source) ||
		!strings.EqualFold(c.d.Source[q.Delimiter.Offset:q.Delimiter.Offset+4], "loop") ||
		q.Body == nil ||
		!q.Body.IsLoop ||
		q.Body.Pos != q.Delimiter ||
		checked.Query != q.Query ||
		instruction.Block != nil ||
		raw.Expression != nil ||
		!emptyPLInstructionPayload(empty) ||
		!c.advanceQueryLoopStart(raw.Pos) {
		return invalidPLProgram()
	}
	expected, err := c.diagnostics.queryLoop(c.p, raw.Pos, q, scopes)
	if err != nil || expected.WholeRow != checked.WholeRow ||
		!slices.EqualFunc(expected.Targets, checked.Targets, func(a, b PLTarget) bool {
			return a.Slot == b.Slot && slices.EqualFunc(a.Steps, b.Steps, samePLTargetStep)
		}) ||
		c.checkBlock(checked.Body, q.Body, scopes) != nil {
		return invalidPLProgram()
	}
	return nil
}

// Statement lists, nested bodies, conditional arms and exception handlers
// are visited in source order. Count only the gap from the last FOR anchor.
func (c *plValidator) advanceQueryLoopStart(pos parser.Position) bool {
	prev := c.queryLoopStart
	source := c.d.Source
	if pos.Offset <= prev.Offset || !utf8.RuneStart(source[pos.Offset]) ||
		pos.Character != prev.Character+utf8.RuneCountInString(source[prev.Offset:pos.Offset]) {
		return false
	}
	c.queryLoopStart = pos
	return true
}

// checkWhile checks a WHILE loop and its body.
func (c *plValidator) checkWhile(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	q, checked := raw.While, instruction.While
	empty := instruction
	empty.While = nil
	condition := q.Condition
	if checked == nil || instruction.Block != nil || !emptyPLInstructionPayload(empty) || raw.Expression != nil ||
		condition.Expression == nil || !plSourceSpan(c.d.Source, condition.Expression, condition.Start, condition.End, condition.Delimiter) ||
		condition.Delimiter.Offset+4 > len(c.d.Source) || !strings.EqualFold(c.d.Source[condition.Delimiter.Offset:condition.Delimiter.Offset+4], "loop") ||
		q.Body == nil || !q.Body.IsLoop || q.Body.Pos != condition.Delimiter ||
		!c.matchQuery(checked.Condition, condition.Expression, condition.Alias) {
		return invalidPLProgram()
	}
	if c.diagnostics.expression(c.p, c.d.Source, condition.Start, condition.End, scopes) != nil || c.checkBlock(checked.Body, q.Body, scopes) != nil {
		return invalidPLProgram()
	}
	return nil
}

// checkCursor checks a cursor instruction and, for a cursor FOR loop, its record slot and body.
func (c *plValidator) checkCursor(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	if instruction.Block != nil ||
		instruction.If != nil ||
		instruction.Case != nil ||
		instruction.Query != nil ||
		instruction.Cursor == nil ||
		instruction.Target.Slot != 0 ||
		len(instruction.Target.Steps) != 0 ||
		raw.Expression != nil {
		return invalidPLProgram()
	}
	if !c.p.validCursorInstruction(raw.Cursor, instruction.Cursor, scopes) {
		return invalidPLProgram()
	}
	if err := c.diagnostics.cursor(c.p, c.d.Source, raw.Cursor, instruction.Cursor, scopes); err != nil {
		return invalidPLProgram()
	}
	if query := instruction.Cursor.ArgumentQuery; query != nil {
		if c.queries[query] {
			return invalidPLProgram()
		}
		c.queries[query] = true
	}
	if raw.Cursor.Loop != nil {
		if !raw.Cursor.Loop.IsLoop || instruction.Cursor.Loop == nil || instruction.Cursor.Loop.Control != nil {
			return invalidPLProgram()
		}
		loop := instruction.Cursor.Loop
		if c.slot >= len(c.p.Variables) ||
			instruction.Cursor.LoopSlot != c.slot ||
			loop == nil ||
			loop.FunctionScope ||
			loop.Syntax != nil ||
			loop.Label != "" ||
			len(loop.Declarations) != 0 ||
			len(loop.Statements) != 1 ||
			loop.Statements[0].Syntax != nil ||
			!emptyPLInstructionPayload(loop.Statements[0]) ||
			len(loop.Bindings) != 1 ||
			loop.Bindings[raw.Cursor.LoopName.Text] != c.slot ||
			loop.HandlerScope != nil ||
			len(loop.Handlers) != 0 {
			return invalidPLProgram()
		}
		v := c.p.Variables[c.slot]
		if v.Name != raw.Cursor.LoopName.Text ||
			!v.Record ||
			v.Role != plLoopRecordSlot ||
			v.Usage != (sqltype.Usage{}) ||
			v.Constant ||
			v.NotNull ||
			v.Cursor != nil ||
			v.InheritInputCollation {
			return invalidPLProgram()
		}
		c.slot++
		if err := c.checkBlock(loop.Statements[0].Block, raw.Cursor.Loop, append(scopes, loop)); err != nil {
			return err
		}
	} else if instruction.Cursor.Loop != nil || instruction.Cursor.LoopSlot != -1 {
		return invalidPLProgram()
	}
	return nil
}

// checkConditionalStatement checks the instruction of an IF or CASE statement.
func (c *plValidator) checkConditionalStatement(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	if instruction.Query != nil ||
		instruction.Block != nil ||
		instruction.Cursor != nil ||
		instruction.Target.Slot != 0 ||
		len(instruction.Target.Steps) != 0 ||
		raw.Expression != nil {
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

// checkAssignmentOrReturn checks an assignment target or a RETURN against the result policy.
func (c *plValidator) checkAssignmentOrReturn(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	if instruction.Block != nil ||
		instruction.If != nil ||
		instruction.Case != nil ||
		instruction.Cursor != nil ||
		!c.matchQuery(instruction.Query, raw.Expression) {
		return invalidPLProgram()
	}
	if !raw.Return {
		target, err := c.p.ResolveTarget(raw.Target, scopes)
		if err != nil ||
			raw.InvalidAssignmentHead() != "" ||
			target.Slot < 0 ||
			target.Slot >= len(c.p.Variables) ||
			target.Slot != instruction.Target.Slot ||
			!slices.EqualFunc(target.Steps, instruction.Target.Steps, samePLTargetStep) ||
			c.p.Variables[target.Slot].Constant {
			return invalidPLProgram()
		}
	}
	if raw.Return {
		if instruction.Target.Slot != 0 || len(instruction.Target.Steps) != 0 {
			return invalidPLProgram()
		}
		policy := PLReturnPolicy(c.d.Result, len(c.d.OutputFormals), c.p.Procedure)
		if raw.Expression != nil && (policy.Code != "" || c.d.ReturnsSet) ||
			raw.Expression == nil && !c.d.ReturnsSet && !c.p.Procedure && !c.d.Void() && c.d.Invocation != EventTriggerInvocation && len(c.d.OutputFormals) == 0 {
			return invalidPLProgram()
		}
	}
	return nil
}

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

func plQueryShape(query *parser.Select, pos parser.Position, alias ...parser.Identifier) bool {
	if query == nil || len(query.Targets) != 1 {
		return false
	}
	expected := parser.Select{Targets: query.Targets, Pos: pos}
	if len(alias) != 0 && alias[0].Text != "" {
		expected.Labels = alias
	}
	return reflect.DeepEqual(query, &expected)
}

func plPrivateReferences(query *parser.Select, allowed string) bool {
	count := 0
	err := parser.VisitQueryExpressions(query, func(raw parser.Expr) error {
		column, ok := raw.(parser.ColumnExpr)
		if !ok {
			return nil
		}
		for _, part := range column.Name.Parts {
			if strings.ContainsRune(part.Text, 0) {
				if allowed == "" || len(column.Name.Parts) != 1 || part.Text != allowed {
					return fmt.Errorf("stuntgres: foreign PL search reference")
				}
				count++
			}
		}
		return nil
	})
	if allowed != "" {
		return err == nil && count == 1
	}
	return err == nil && count == 0
}

func plSourceSpan(source string, raw parser.Expr, start, end, delimiter parser.Position) bool {
	if raw == nil {
		return start == (parser.Position{}) && end == (parser.Position{}) && delimiter == (parser.Position{})
	}
	return plSourceRange(source, raw.SourcePosition(), start, end, delimiter)
}

func plSourceRange(source string, position, start, end, delimiter parser.Position) bool {
	if start.Character <= 0 ||
		end.Character < start.Character ||
		delimiter.Character < end.Character ||
		start.Offset < 0 ||
		start.Offset >= end.Offset ||
		end.Offset > delimiter.Offset ||
		delimiter.Offset > len(source) {
		return false
	}
	if position.Offset < start.Offset || position.Offset >= end.Offset {
		return false
	}
	// Check local character deltas without recounting the preceding body.
	// The positioned raw node anchors the immutable grammar-owned span.
	return position.Character == start.Character+utf8.RuneCountInString(source[start.Offset:position.Offset]) &&
		end.Character == position.Character+utf8.RuneCountInString(source[position.Offset:end.Offset]) &&
		delimiter.Character == end.Character+utf8.RuneCountInString(source[end.Offset:delimiter.Offset])
}

func plQuerySpan(source string, raw *parser.Select, start, end, delimiter parser.Position) bool {
	if raw == nil {
		return plSourceSpan(source, nil, start, end, delimiter)
	}
	return plSourceRange(source, raw.Pos, start, end, delimiter)
}

func samePLTargetStep(a, b parser.TargetStep) bool {
	if (a.Field == nil) != (b.Field == nil) || a.Subscript != b.Subscript {
		return false
	}
	return a.Field == nil || *a.Field == *b.Field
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

// SameLayout excludes typed Usage, which the caller compares through its mapping
// authority; every cursor recipe, target and implicit namespace remains semantic.
func (p *PLProgram) SameLayout(other *PLProgram) bool {
	if p == nil || other == nil {
		return p == other
	}
	if p.FormalCount != other.FormalCount ||
		p.FoundSlot != other.FoundSlot ||
		p.SearchCount != other.SearchCount ||
		p.Invocation != other.Invocation ||
		p.Function != other.Function ||
		p.Procedure != other.Procedure ||
		p.Source != other.Source ||
		len(p.Variables) != len(other.Variables) ||
		!reflect.DeepEqual(p.Root, other.Root) {
		return false
	}
	for i, v := range p.Variables {
		if v.Role != other.Variables[i].Role || !reflect.DeepEqual(v.Cursor, other.Variables[i].Cursor) {
			return false
		}
	}
	return true
}

func (p *PLProgram) validCursorInstruction(raw *parser.PLCursorStatement, in *PLCursorInstruction, scopes []*PLBlock) bool {
	if (raw.Action == parser.PLForCursor) != (raw.Loop != nil) {
		return false
	}
	if !plQuerySpan(p.Source, raw.Query, raw.QueryStart, raw.QueryEnd, raw.QueryDelimiter) ||
		!plSourceSpan(p.Source, raw.Command, raw.CommandStart, raw.CommandEnd, raw.CommandDelimiter) ||
		!plSourceSpan(p.Source, raw.Motion.Count, raw.Motion.CountStart, raw.Motion.CountEnd, raw.Motion.CountDelimiter) {
		return false
	}
	for _, value := range raw.Using {
		if value.Expression == nil || !plSourceSpan(p.Source, value.Expression, value.Start, value.End, value.Delimiter) {
			return false
		}
	}
	for _, actual := range raw.Arguments {
		if actual.Expression == nil || !plSourceSpan(p.Source, actual.Expression, actual.Start, actual.End, actual.Delimiter) {
			return false
		}
	}
	var targetSource parser.Expr
	if len(raw.Targets) != 0 {
		targetSource = raw.Targets[0]
	}
	if !plSourceSpan(p.Source, targetSource, raw.TargetsStart, raw.TargetsEnd, raw.TargetsDelimiter) {
		return false
	}
	target, err := p.ResolveTarget(raw.Variable, scopes)
	if err != nil || len(target.Steps) != 0 || target.Slot != in.Slot || in.Slot < 0 || in.Slot >= len(p.Variables) {
		return false
	}
	v := p.Variables[in.Slot]
	if v.Record || !v.Usage.Valid() || v.Usage.Type.ID() != sqltype.Refcursor || raw.Action < parser.PLOpenCursor || raw.Action > parser.PLForCursor {
		return false
	}
	if raw.Action == parser.PLFetchCursor && raw.Motion.Counted {
		return false
	}
	if len(raw.Targets) != len(in.Targets) {
		return false
	}
	for i, source := range raw.Targets {
		target, err := p.ResolveTarget(source, scopes)
		if err != nil || !reflect.DeepEqual(target, in.Targets[i]) || p.Variables[target.Slot].Constant {
			return false
		}
	}
	if raw.Action != parser.PLOpenCursor && raw.Action != parser.PLForCursor {
		return len(in.Arguments) == 0 && in.ArgumentQuery == nil
	}
	if v.Cursor == nil {
		return raw.Action != parser.PLForCursor && !raw.HasArguments && len(in.Arguments) == 0 && in.ArgumentQuery == nil && (raw.Query != nil || raw.Command != nil)
	}
	recipe := v.Cursor
	if raw.Query != nil ||
		raw.Command != nil ||
		len(in.Arguments) != len(recipe.Arguments) ||
		len(raw.Arguments) != len(recipe.Arguments) ||
		raw.HasArguments != (len(recipe.Arguments) > 0) {
		return false
	}
	for j, slot := range recipe.Arguments {
		found := false
		for i, actual := range raw.Arguments {
			matches := actual.Name.Text == p.Variables[slot].Name
			if actual.Name.Text == "" {
				matches = i == j
			}
			if !matches {
				continue
			}
			if found ||
				in.Arguments[j].Slot != slot ||
				in.Arguments[j].Scope != nil ||
				in.Arguments[j].Query != nil ||
				in.Arguments[j].Start != actual.Start ||
				in.Arguments[j].End != actual.End ||
				in.Arguments[j].Delimiter != actual.Delimiter ||
				!reflect.DeepEqual(in.Arguments[j].Expression, actual.Expression) {
				return false
			}
			found = true
		}
		if !found {
			return false
		}
	}
	return reflect.DeepEqual(in.ArgumentQuery, p.cursorArgumentQuery(in.Arguments, raw.Arguments)) &&
		(in.ArgumentQuery == nil || plPrivateReferences(in.ArgumentQuery, ""))
}

func emptyPLInstructionPayload(in PLInstruction) bool {
	return in.ReturnNext == nil &&
		in.Transaction == nil &&
		in.Dynamic == nil &&
		in.Diagnostics == nil &&
		in.SQL == nil &&
		in.Into == nil &&
		in.IntegerFor == nil &&
		in.Foreach == nil &&
		in.Raise == nil &&
		in.Assert == nil &&
		in.QueryLoop == nil &&
		in.Query == nil &&
		in.Cursor == nil &&
		in.If == nil &&
		in.Case == nil &&
		in.Loop == nil &&
		in.While == nil &&
		in.Transfer == nil &&
		in.Target.Slot == 0 &&
		len(in.Target.Steps) == 0
}
